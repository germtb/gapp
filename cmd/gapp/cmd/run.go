package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type managedProc struct {
	cmd      *exec.Cmd
	done     chan struct{}
	stopping atomic.Bool
}

func stopProcessGroup(p *managedProc) {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return
	}
	p.stopping.Store(true)
	terminateProcessGroup(p.cmd, false)
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		terminateProcessGroup(p.cmd, true)
		<-p.done
	}
}

func RunRun(args []string) error {
	projectDir := "."
	port := os.Getenv("PORT")
	clientName := ""

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--port" || arg == "-p":
			if i+1 >= len(args) {
				printErr("Missing value for "+arg, "")
				return fmt.Errorf("missing value for %s", arg)
			}
			i++
			port = args[i]
		case strings.HasPrefix(arg, "--port="):
			port = strings.TrimPrefix(arg, "--port=")
		case strings.HasPrefix(arg, "-p="):
			port = strings.TrimPrefix(arg, "-p=")
		case arg == "--client":
			if i+1 >= len(args) {
				printErr("Missing value for "+arg, "")
				return fmt.Errorf("missing value for %s", arg)
			}
			i++
			clientName = args[i]
		case strings.HasPrefix(arg, "--client="):
			clientName = strings.TrimPrefix(arg, "--client=")
		case strings.HasPrefix(arg, "-"):
			printErr("Unknown flag: "+arg, "")
			return fmt.Errorf("unknown flag: %s", arg)
		default:
			projectDir = arg
		}
	}

	if port == "" {
		port = "8080"
	}

	layout, err := loadProjectLayout(projectDir)
	if err != nil {
		printErr("Config", err.Error())
		return err
	}

	serverDir := layout.Server.Dir
	rustBackend := layout.Server.Lang == "rust"
	webClient, err := layout.pickWebClient(clientName)
	if err != nil {
		printErr("Config", err.Error())
		return err
	}
	clientDir := ""
	if webClient != nil && fileExists(filepath.Join(webClient.Dir, "package.json")) {
		clientDir = webClient.Dir
	}

	if !rustBackend && !fileExists(filepath.Join(serverDir, "main.go")) {
		printErr("Not a gapp project (server entrypoint not found in "+serverDir+")", "")
		return fmt.Errorf("server entrypoint not found in %s", serverDir)
	}

	var printMu sync.Mutex
	logPrefix := func(tag, color, line string) {
		printMu.Lock()
		fmt.Printf("%s[%s]%s %s\n", color, tag, colorReset, line)
		printMu.Unlock()
	}

	// Run initial codegen synchronously so generated files exist before starting server & vite
	protoDir := layout.Proto
	routesDirs := layout.routeDirs()
	if fileExists(protoDir) {
		logPrefix("gapp", colorCyan, "Running initial codegen...")
		if err := RunCodegen(codegenArgsForProject(projectDir)); err != nil {
			logPrefix("gapp", colorYellow, "Codegen warning: "+err.Error())
		}
	}

	startProc := func(tag, color, name string, cmdArgs []string, dir string, extraEnv []string) *managedProc {
		cmd := exec.Command(name, cmdArgs...)
		cmd.Dir = dir
		cmd.Env = append(append(os.Environ(), "FORCE_COLOR=1"), extraEnv...)
		configureProcessGroup(cmd)

		r, w, err := os.Pipe()
		if err != nil {
			logPrefix(tag, colorRed, "failed to create pipe: "+err.Error())
			return nil
		}
		cmd.Stdout = w
		cmd.Stderr = w

		if err := cmd.Start(); err != nil {
			logPrefix(tag, colorRed, "failed to start: "+err.Error())
			_ = r.Close()
			_ = w.Close()
			return nil
		}
		_ = w.Close()

		proc := &managedProc{cmd: cmd, done: make(chan struct{})}

		go func() {
			defer r.Close()
			reader := bufio.NewReader(r)
			for {
				line, err := reader.ReadString('\n')
				if len(line) > 0 {
					logPrefix(tag, color, strings.TrimRight(line, "\r\n"))
				}
				if err != nil {
					if err != io.EOF {
						logPrefix(tag, colorRed, "read error: "+err.Error())
					}
					return
				}
			}
		}()

		go func() {
			err := cmd.Wait()
			close(proc.done)
			if proc.stopping.Load() {
				return
			}
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				logPrefix(tag, colorRed, fmt.Sprintf("Process exited (code %d)", exitErr.ExitCode()))
			} else if err != nil {
				logPrefix(tag, colorRed, "Process exited: "+err.Error())
			} else {
				logPrefix(tag, colorYellow, "Process exited")
			}
		}()

		return proc
	}

	serverEnv := []string{"PORT=" + port}
	clientEnv := []string{"GAPP_SERVER_URL=http://localhost:" + port}

	var mu sync.Mutex
	var serverProc *managedProc
	var clientProc *managedProc

	startServer := func() {
		if rustBackend {
			cargoArgs := cargoCommandArgs([]string{"run"}, layout.Server.CargoPackage, layout.Server.CargoBin)
			logPrefix("gapp", colorCyan, fmt.Sprintf("Starting server: cargo %s (%s, port %s)", strings.Join(cargoArgs, " "), serverDir, port))
			serverProc = startProc("server", colorGreen, "cargo", cargoArgs, serverDir, serverEnv)
		} else {
			logPrefix("gapp", colorCyan, fmt.Sprintf("Starting server: go run . (%s, port %s)", serverDir, port))
			serverProc = startProc("server", colorGreen, "go", []string{"run", "."}, serverDir, serverEnv)
		}
	}

	restartServer := func() {
		mu.Lock()
		defer mu.Unlock()
		logPrefix("gapp", colorCyan, "Server file change detected, restarting server...")
		stopProcessGroup(serverProc)
		startServer()
	}

	mu.Lock()
	startServer()
	if clientDir != "" {
		viteName, viteArgs := findViteCommand(clientDir)
		logPrefix("gapp", colorCyan, "Starting client: "+viteName+" ("+clientDir+")")
		clientProc = startProc("client", colorYellow, viteName, viteArgs, clientDir, clientEnv)
	}
	mu.Unlock()

	var srvWatcherErr error
	if rustBackend {
		srvWatcher, err := WatchRustFiles(serverDir, 400*time.Millisecond, restartServer)
		srvWatcherErr = err
		if srvWatcher != nil {
			defer srvWatcher.Close()
		}
	} else {
		srvWatcher, err := WatchGoFiles(serverDir, 300*time.Millisecond, restartServer)
		srvWatcherErr = err
		if srvWatcher != nil {
			defer srvWatcher.Close()
		}
	}
	if srvWatcherErr != nil {
		logPrefix("gapp", colorYellow, "Server watcher failed: "+srvWatcherErr.Error())
	}

	if fileExists(protoDir) {
		var codegenMu sync.Mutex
		cgWatcher, err := WatchCodegenFiles(protoDir, routesDirs, filepath.Join(projectDir, "gapp.json"), 500*time.Millisecond, func() {
			codegenMu.Lock()
			defer codegenMu.Unlock()
			logPrefix("gapp", colorCyan, "Proto/route/config change detected, running codegen...")
			if err := RunCodegen(codegenArgsForProject(projectDir)); err != nil {
				logPrefix("gapp", colorRed, "Codegen error: "+err.Error())
			}
		})
		if err != nil {
			logPrefix("gapp", colorYellow, "Codegen watcher failed: "+err.Error())
		} else {
			defer cgWatcher.Close()
		}
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	<-sigCh
	logPrefix("gapp", colorCyan, "Shutting down...")

	mu.Lock()
	sp, cp := serverProc, clientProc
	mu.Unlock()
	stopProcessGroup(sp)
	stopProcessGroup(cp)
	return nil
}

func findViteCommand(clientDir string) (string, []string) {
	absDir, err := filepath.Abs(clientDir)
	if err == nil {
		for {
			candidate := filepath.Join(absDir, "node_modules", ".bin", "vite")
			if fileExists(candidate) {
				return candidate, nil
			}
			parent := filepath.Dir(absDir)
			if parent == absDir {
				break
			}
			absDir = parent
		}
	}
	return "npx", []string{"vite"}
}
