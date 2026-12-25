package cmd

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func RunBuild(args []string) error {
	projectDir := "."
	outputDir := ""
	clientName := ""

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-o" || arg == "--output":
			if i+1 >= len(args) {
				printErr("Missing value for "+arg, "")
				return fmt.Errorf("missing value for %s", arg)
			}
			i++
			outputDir = args[i]
		case strings.HasPrefix(arg, "-o="):
			outputDir = strings.TrimPrefix(arg, "-o=")
		case strings.HasPrefix(arg, "--output="):
			outputDir = strings.TrimPrefix(arg, "--output=")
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

	layout, err := loadProjectLayout(projectDir)
	if err != nil {
		printErr("Config", err.Error())
		return err
	}

	if outputDir == "" {
		outputDir = layout.Server.BuildOut
	}

	serverDir := layout.Server.Dir
	rustBackend := layout.Server.Lang == "rust"
	webClient, err := layout.pickWebClient(clientName)
	if err != nil {
		printErr("Config", err.Error())
		return err
	}
	clientDir := ""
	if webClient != nil {
		clientDir = webClient.Dir
	}

	if !rustBackend && !fileExists(filepath.Join(serverDir, "main.go")) {
		printErr("Validate project", "server entrypoint not found in "+serverDir)
		return fmt.Errorf("not a gapp project (server entrypoint not found in %s)", serverDir)
	}
	if clientDir != "" && !fileExists(filepath.Join(clientDir, "package.json")) {
		printErr("Validate project", "package.json not found in "+clientDir)
		return fmt.Errorf("not a gapp project (package.json not found in %s)", clientDir)
	}
	printOK("Validate project")

	// Ensure codegen is up to date before building
	if fileExists(layout.Proto) {
		if err := RunCodegen(codegenArgsForProject(projectDir)); err != nil {
			return fmt.Errorf("codegen failed: %w", err)
		}
	}

	absOutput, err := filepath.Abs(outputDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(absOutput), 0755); err != nil {
		printErr("Create output parent directory", err.Error())
		return err
	}

	// Create staging dir next to outputDir so final rename stays on the same filesystem
	tmpDir, err := os.MkdirTemp(filepath.Dir(absOutput), ".gapp-build-*")
	if err != nil {
		printErr("Create staging directory", err.Error())
		return err
	}
	cleanup := func() { _ = os.RemoveAll(tmpDir) }

	// Step 1: Build web client if present
	if clientDir != "" {
		npmCmd := exec.Command("npm", "run", "build")
		npmCmd.Dir = clientDir
		if out, err := npmCmd.CombinedOutput(); err != nil {
			cleanup()
			printErr("Build client (npm run build)", strings.TrimSpace(string(out)))
			return fmt.Errorf("client build failed: %w", err)
		}
		printOK("Build client (npm run build)")
	}

	// Step 2: Build server (with Cargo workspace discovery via `cargo metadata`)
	serverBin := filepath.Join(tmpDir, "server")
	if rustBackend {
		cargoInfo, err := resolveCargoTarget(serverDir, layout.Server.CargoPackage, layout.Server.CargoBin)
		if err != nil {
			cleanup()
			printErr("Inspect Cargo workspace", err.Error())
			return err
		}
		cargoArgs := cargoCommandArgs([]string{"build", "--release"}, cargoInfo.Package, cargoInfo.BinName)
		cargoCmd := exec.Command("cargo", cargoArgs...)
		cargoCmd.Dir = serverDir
		if out, err := cargoCmd.CombinedOutput(); err != nil {
			cleanup()
			printErr("Build server (cargo build --release)", strings.TrimSpace(string(out)))
			return fmt.Errorf("server build failed: %w", err)
		}
		builtBin := filepath.Join(cargoInfo.TargetDir, "release", cargoInfo.BinName)
		if err := copyFile(builtBin, serverBin); err != nil {
			cleanup()
			printErr("Copy Rust server binary", err.Error())
			return err
		}
		_ = os.Chmod(serverBin, 0755)
		printOK("Build server (cargo build --release)")
	} else {
		goCmd := exec.Command("go", "build", "-o", serverBin, ".")
		goCmd.Dir = serverDir
		if out, err := goCmd.CombinedOutput(); err != nil {
			cleanup()
			printErr("Build server (go build)", strings.TrimSpace(string(out)))
			return fmt.Errorf("server build failed: %w", err)
		}
		printOK("Build server (go build)")
	}

	// Step 3: Copy built public assets → tmpDir/public/ (when web client or assets dir exists)
	if clientDir != "" || fileExists(layout.Server.Assets) {
		if err := copyDir(layout.Server.Assets, filepath.Join(tmpDir, "public")); err != nil {
			cleanup()
			printErr("Copy public assets", err.Error())
			return fmt.Errorf("copying public dir: %w", err)
		}
		printOK("Copy public assets")
	}

	// Step 4: Swap staging dir into place safely
	backupDir := ""
	if _, err := os.Stat(absOutput); err == nil {
		backupDir = absOutput + ".bak-tmp"
		_ = os.RemoveAll(backupDir)
		if err := os.Rename(absOutput, backupDir); err != nil {
			cleanup()
			printErr("Finalize output", err.Error())
			return fmt.Errorf("moving existing output: %w", err)
		}
	}
	if err := os.Rename(tmpDir, absOutput); err != nil {
		if backupDir != "" {
			_ = os.Rename(backupDir, absOutput)
		}
		cleanup()
		printErr("Finalize output", err.Error())
		return fmt.Errorf("rename failed: %w", err)
	}
	if backupDir != "" {
		_ = os.RemoveAll(backupDir)
	}

	fmt.Printf("%s✓%s %sBuild complete → %s/%s\n\n", colorGreen, colorReset, colorBold, outputDir, colorReset)
	fmt.Printf("%s  Run with:%s\n", colorDim, colorReset)
	fmt.Printf("%s    cd %s && ./server%s\n", colorDim, outputDir, colorReset)
	return nil
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		return copyFile(path, target)
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}

	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()

	_, err = io.Copy(out, in)
	return err
}
