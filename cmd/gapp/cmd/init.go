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
	var name, module, framework string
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
		case arg == "--framework":
			if i+1 >= len(args) {
				printErr("Missing value for --framework", "")
				return fmt.Errorf("missing value for --framework")
			}
			i++
			framework = args[i]
		case strings.HasPrefix(arg, "--framework="):
			framework = strings.TrimPrefix(arg, "--framework=")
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
		printErr("usage: gapp init <name> --framework react|vanilla", "")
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

	var fw scaffold.Framework
	switch framework {
	case "react":
		fw = scaffold.FrameworkReact
	case "vanilla":
		fw = scaffold.FrameworkVanilla
	case "":
		if skipConfirm {
			fw = scaffold.FrameworkReact
		} else {
			printErr("Missing --framework flag", "")
			fmt.Printf("\n%s  gapp init %s --framework react    # React + TypeScript%s\n", colorDim, name, colorReset)
			fmt.Printf("%s  gapp init %s --framework vanilla  # Plain TypeScript%s\n", colorDim, name, colorReset)
			fmt.Printf("%s  gapp init %s -y                   # Default (react)%s\n", colorDim, name, colorReset)
			return fmt.Errorf("missing --framework flag")
		}
	default:
		printErr(fmt.Sprintf("Unknown framework %q (use react or vanilla)", framework), "")
		return fmt.Errorf("unknown framework %q", framework)
	}

	gappClientPath, gappReactPath, gappServerPath := resolveGappPackages()

	config := scaffold.ProjectConfig{
		Name:           name,
		Module:         module,
		Framework:      fw,
		GappClientPath: gappClientPath,
		GappReactPath:  gappReactPath,
		GappServerPath: gappServerPath,
	}

	files, err := scaffold.Generate(config, dir)
	if err != nil {
		printErr(err.Error(), "")
		return err
	}

	printInfo("Installing client dependencies...")
	npmCmd := exec.Command("npm", "install")
	npmCmd.Dir = filepath.Join(dir, "client")
	npmCmd.Stderr = os.Stderr
	if err := npmCmd.Run(); err != nil {
		printErr("npm install failed", err.Error())
		return fmt.Errorf("npm install failed: %w", err)
	}

	printInfo("Running codegen...")
	codegenArgs := codegenArgsForProject(dir)
	if err := RunCodegen(codegenArgs); err != nil {
		printErr("codegen failed", err.Error())
		return fmt.Errorf("codegen failed: %w", err)
	}

	printInfo("Resolving server dependencies...")
	tidyCmd := exec.Command("go", "mod", "tidy")
	tidyCmd.Dir = filepath.Join(dir, "server")
	tidyCmd.Stderr = os.Stderr
	if err := tidyCmd.Run(); err != nil {
		printErr("go mod tidy failed", err.Error())
		return fmt.Errorf("go mod tidy failed: %w", err)
	}

	printOK(fmt.Sprintf("Created %s/ (%s)", name, fw))
	for _, f := range files {
		fmt.Printf("%s    %s%s\n", colorDim, f, colorReset)
	}
	fmt.Printf("\n%s  Next steps:%s\n", colorBold, colorReset)
	fmt.Printf("%s    cd %s%s%s\n", colorDim, colorCyan, name, colorReset)
	fmt.Printf("%s    gapp run%s\n", colorDim, colorReset)
	return nil
}

func codegenArgsForProject(projectDir string) []string {
	return []string{
		"--proto", filepath.Join(projectDir, "proto"),
		"--go-out", filepath.Join(projectDir, "server", "generated"),
		"--ts-out", filepath.Join(projectDir, "client", "src", "generated"),
		"--routes-dir", filepath.Join(projectDir, "client", "src", "routes"),
		"--preload-out", filepath.Join(projectDir, "server", "generated", "preload_routes.go"),
	}
}

// resolveGappPackages walks up from the running binary to detect a local gapp dev checkout.
func resolveGappPackages() (clientPath, reactPath, serverPath string) {
	exe, err := os.Executable()
	if err != nil {
		return "", "", ""
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return "", "", ""
	}

	dir := filepath.Dir(exe)
	for range 4 {
		clientDir := filepath.Join(dir, "client")
		reactDir := filepath.Join(dir, "react")
		if fileExists(filepath.Join(dir, "go.mod")) &&
			fileExists(filepath.Join(clientDir, "package.json")) &&
			fileExists(filepath.Join(reactDir, "package.json")) {
			return clientDir, reactDir, dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", "", ""
}
