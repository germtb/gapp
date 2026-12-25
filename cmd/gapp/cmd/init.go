package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/germtb/gapp/cmd/gapp/scaffold"
)

func RunInit(args []string) error {
	var name, module, serverFlag, clientsFlag string
	var skipConfirm bool

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--module":
			if i+1 >= len(args) {
				printErr("Missing value for --module", "")
				return fmt.Errorf("missing value for --module")
			}
			i++
			module = args[i]
		case strings.HasPrefix(arg, "--module="):
			module = strings.TrimPrefix(arg, "--module=")
		case arg == "--server":
			if i+1 >= len(args) {
				printErr("Missing value for --server", "")
				return fmt.Errorf("missing value for --server")
			}
			i++
			serverFlag = args[i]
		case strings.HasPrefix(arg, "--server="):
			serverFlag = strings.TrimPrefix(arg, "--server=")
		case arg == "--clients":
			if i+1 >= len(args) {
				printErr("Missing value for --clients", "")
				return fmt.Errorf("missing value for --clients")
			}
			i++
			clientsFlag = args[i]
		case strings.HasPrefix(arg, "--clients="):
			clientsFlag = strings.TrimPrefix(arg, "--clients=")
		case arg == "-y":
			skipConfirm = true
		case strings.HasPrefix(arg, "-"):
			printErr("Unknown flag: "+arg, "")
			return fmt.Errorf("unknown flag: %s", arg)
		default:
			if name != "" {
				printErr("Unexpected argument: "+arg, "")
				return fmt.Errorf("unexpected argument: %s", arg)
			}
			name = arg
		}
	}

	if name == "" {
		printErr("usage: gapp init <name> --clients react|vanilla|ios[,...] [--server go|rust]", "")
		return fmt.Errorf("missing project name")
	}
	if strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		printErr("Invalid project name: "+name, "name must be a single directory name")
		return fmt.Errorf("invalid project name: %s", name)
	}
	if module == "" {
		module = name
	}

	dir := filepath.Join(".", name)
	if _, err := os.Stat(dir); err == nil {
		printErr("Directory "+name+" already exists", "")
		return fmt.Errorf("directory %s already exists", name)
	}

	var clients []scaffold.ClientSpec
	if clientsFlag == "" {
		if skipConfirm {
			clients = []scaffold.ClientSpec{{Kind: scaffold.ClientReact}}
		} else {
			printErr("Missing --clients flag", "")
			fmt.Printf("\n%s  gapp init %s --clients react [--server go|rust]%s\n", colorDim, name, colorReset)
			fmt.Printf("%s  gapp init %s --clients react,ios [--server go|rust]%s\n", colorDim, name, colorReset)
			fmt.Printf("%s  gapp init %s --clients ios [--server go|rust]%s\n", colorDim, name, colorReset)
			fmt.Printf("%s  gapp init %s -y%s\n", colorDim, name, colorReset)
			return fmt.Errorf("missing --clients flag")
		}
	} else {
		var err error
		clients, err = scaffold.ParseClientList(clientsFlag)
		if err != nil {
			printErr(err.Error(), "")
			return err
		}
	}

	var srvLang scaffold.ServerLang
	switch serverFlag {
	case "", "go":
		srvLang = scaffold.ServerGo
	case "rust":
		srvLang = scaffold.ServerRust
	default:
		printErr(fmt.Sprintf("Unknown server %q (use go or rust)", serverFlag), "")
		return fmt.Errorf("unknown server %q", serverFlag)
	}

	gappClientPath, gappReactPath, gappServerPath, gappRustPath, gappSwiftPath, gappKotlinPath := resolveGappPackages()

	config := scaffold.ProjectConfig{
		Name:           name,
		Module:         module,
		Server:         srvLang,
		Clients:        clients,
		GappClientPath: gappClientPath,
		GappReactPath:  gappReactPath,
		GappServerPath: gappServerPath,
		GappRustPath:   gappRustPath,
		GappSwiftPath:  gappSwiftPath,
		GappKotlinPath: gappKotlinPath,
	}

	files, metas, err := scaffold.Generate(config, dir)
	if err != nil {
		printErr(err.Error(), "")
		return err
	}

	cfgFile := ProjectConfigFile{
		Schema: DefaultSchemaURL,
		Proto:  "proto",
		Server: &ServerConfig{
			Lang: string(srvLang),
			Dir:  "server",
		},
		Clients: make(map[string]ClientConfig, len(metas)),
	}
	for _, m := range metas {
		cfgFile.Clients[m.Name] = clientConfigFromMeta(m)
	}
	if err := writeProjectConfig(dir, cfgFile); err != nil {
		printErr("Write gapp.json", err.Error())
		return err
	}
	files = append(files, "gapp.json")

	if err := setupAddedClients(dir, metas); err != nil {
		return err
	}

	printInfo("Running codegen...")
	if err := RunCodegen(codegenArgsForProject(dir)); err != nil {
		printErr("codegen failed", err.Error())
		return fmt.Errorf("codegen failed: %w", err)
	}

	if srvLang == scaffold.ServerRust {
		printInfo("Checking Rust server dependencies...")
		cargoCmd := exec.Command("cargo", "check")
		cargoCmd.Dir = filepath.Join(dir, "server")
		cargoCmd.Stderr = os.Stderr
		if err := cargoCmd.Run(); err != nil {
			printErr("cargo check failed", err.Error())
			return fmt.Errorf("cargo check failed: %w", err)
		}
	} else {
		printInfo("Resolving Go server dependencies...")
		tidyCmd := exec.Command("go", "mod", "tidy")
		tidyCmd.Dir = filepath.Join(dir, "server")
		tidyCmd.Stderr = os.Stderr
		if err := tidyCmd.Run(); err != nil {
			printErr("go mod tidy failed", err.Error())
			return fmt.Errorf("go mod tidy failed: %w", err)
		}
	}

	var labels []string
	for _, c := range config.Clients {
		labels = append(labels, string(c.Kind))
	}
	printOK(fmt.Sprintf("Created %s/ (server: %s, clients: %s)", name, srvLang, strings.Join(labels, ", ")))
	for _, f := range files {
		fmt.Printf("%s    %s%s\n", colorDim, f, colorReset)
	}
	fmt.Printf("\n%s  Next steps:%s\n", colorBold, colorReset)
	fmt.Printf("%s    cd %s%s%s\n", colorDim, colorCyan, name, colorReset)
	fmt.Printf("%s    gapp run%s\n", colorDim, colorReset)
	for _, m := range metas {
		if m.NeedsSwift {
			fmt.Printf("%s    open %s/Package.swift%s\n", colorDim, m.Dir, colorReset)
		}
	}
	return nil
}

func codegenArgsForProject(projectDir string) []string {
	return []string{"--project", projectDir}
}

// resolveGappPackages walks up from the running binary to detect a local gapp dev checkout.
func resolveGappPackages() (clientPath, reactPath, serverPath, rustPath, swiftPath, kotlinPath string) {
	exe, err := os.Executable()
	if err != nil {
		return "", "", "", "", "", ""
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return "", "", "", "", "", ""
	}

	dir := filepath.Dir(exe)
	for range 4 {
		clientDir := filepath.Join(dir, "client")
		reactDir := filepath.Join(dir, "react")
		rustDir := filepath.Join(dir, "rust")
		kotlinDir := filepath.Join(dir, "kotlin")
		if fileExists(filepath.Join(dir, "go.mod")) &&
			fileExists(filepath.Join(clientDir, "package.json")) &&
			fileExists(filepath.Join(reactDir, "package.json")) {
			if fileExists(filepath.Join(rustDir, "Cargo.toml")) {
				rustPath = rustDir
			}
			if fileExists(filepath.Join(dir, "Package.swift")) {
				swiftPath = dir
			}
			if fileExists(filepath.Join(kotlinDir, "build.gradle.kts")) {
				kotlinPath = kotlinDir
			}
			return clientDir, reactDir, dir, rustPath, swiftPath, kotlinPath
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", "", "", "", "", ""
}
