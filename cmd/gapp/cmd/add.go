package cmd

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/germtb/gapp/cmd/gapp/scaffold"
)

// RunAdd adds a component (currently `gapp add client <react|vanilla|ios|kotlin>`) to an existing gapp project.
func RunAdd(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: gapp add client <react|vanilla|ios|kotlin> [--name name] [--dir dir] [--project .]")
	}
	switch args[0] {
	case "client":
		return runAddClient(args[1:])
	default:
		return fmt.Errorf("unknown add target %q (supported: client)", args[0])
	}
}

func runAddClient(args []string) error {
	fs := flag.NewFlagSet("add client", flag.ContinueOnError)
	projectFlag := fs.String("project", ".", "Project root directory")
	nameFlag := fs.String("name", "", "Client name in gapp.json (defaults: web for react/vanilla, ios for ios)")
	dirFlag := fs.String("dir", "", "Target client directory (relative to project root)")
	noInstallFlag := fs.Bool("no-install", false, "Skip npm install and codegen after scaffolding")

	valueFlags := map[string]bool{"project": true, "name": true, "dir": true}
	if err := fs.Parse(reorderCallArgs(args, valueFlags)); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return fmt.Errorf("usage: gapp add client <react|vanilla|ios|kotlin> [--name name] [--dir dir] [--project .]")
	}

	spec, err := scaffold.NormalizeClientSpec(scaffold.ClientSpec{
		Kind: scaffold.ClientKind(pos[0]),
		Name: *nameFlag,
		Dir:  *dirFlag,
	})
	if err != nil {
		printErr(err.Error(), "")
		return err
	}

	projectDir := *projectFlag
	cfg, err := loadOrInitConfigFile(projectDir)
	if err != nil {
		printErr("Config", err.Error())
		return err
	}
	if _, exists := cfg.Clients[spec.Name]; exists {
		return fmt.Errorf("client %q already exists in gapp.json (use --name to choose a different name)", spec.Name)
	}
	targetDir := filepath.Join(projectDir, spec.Dir)
	if _, err := os.Stat(targetDir); err == nil {
		return fmt.Errorf("directory %s already exists (use --dir to choose a different path)", spec.Dir)
	}

	absProject, _ := filepath.Abs(projectDir)
	projectName := filepath.Base(absProject)
	protoDir := resolveFromRoot(projectDir, cfg.Proto)
	if cfg.Proto == "" {
		protoDir = filepath.Join(projectDir, "proto")
	}

	gappClientPath, gappReactPath, gappServerPath, gappRustPath, gappSwiftPath, gappKotlinPath := resolveGappPackages()
	scCfg := scaffold.ProjectConfig{
		Name:            projectName,
		WithStarterDemo: hasStarterAppService(protoDir),
		GappClientPath:  gappClientPath,
		GappReactPath:   gappReactPath,
		GappServerPath:  gappServerPath,
		GappRustPath:    gappRustPath,
		GappSwiftPath:   gappSwiftPath,
		GappKotlinPath:  gappKotlinPath,
	}

	files, meta, err := scaffold.AddClient(scCfg, spec, projectDir)
	if err != nil {
		printErr("Add client", err.Error())
		return err
	}

	if cfg.Clients == nil {
		cfg.Clients = make(map[string]ClientConfig)
	}
	cfg.Clients[meta.Name] = clientConfigFromMeta(meta)
	if err := writeProjectConfig(projectDir, cfg); err != nil {
		printErr("Write gapp.json", err.Error())
		return err
	}

	if !*noInstallFlag {
		if err := setupAddedClients(projectDir, []scaffold.ClientMeta{meta}); err != nil {
			return err
		}
		printInfo("Running codegen...")
		if err := RunCodegen(codegenArgsForProject(projectDir)); err != nil {
			printErr("codegen failed", err.Error())
			return fmt.Errorf("codegen failed: %w", err)
		}
	}

	printOK(fmt.Sprintf("Added client %q (%s) → %s/", meta.Name, spec.Kind, meta.Dir))
	for _, f := range files {
		fmt.Printf("%s    %s%s\n", colorDim, f, colorReset)
	}
	return nil
}

func clientConfigFromMeta(m scaffold.ClientMeta) ClientConfig {
	return ClientConfig{
		Lang: m.Lang,
		Dir:  m.Dir,
		Out:  m.Out,
	}
}

func loadOrInitConfigFile(projectDir string) (ProjectConfigFile, error) {
	cfgPath := filepath.Join(projectDir, "gapp.json")
	if data, err := os.ReadFile(cfgPath); err == nil {
		var cfg ProjectConfigFile
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cfg); err != nil {
			return ProjectConfigFile{}, fmt.Errorf("parsing %s: %w", cfgPath, err)
		}
		if cfg.Clients == nil {
			cfg.Clients = make(map[string]ClientConfig)
		}
		return cfg, nil
	} else if !os.IsNotExist(err) {
		return ProjectConfigFile{}, err
	}

	// No gapp.json yet: seed from detected default layout so existing server/client stay intact
	layout, err := loadProjectLayout(projectDir)
	if err != nil {
		return ProjectConfigFile{}, err
	}
	cfg := ProjectConfigFile{
		Proto: "proto",
		Server: &ServerConfig{
			Lang: layout.Server.Lang,
			Dir:  "server",
		},
		Clients: make(map[string]ClientConfig),
	}
	if fileExists(filepath.Join(projectDir, "client")) {
		cfg.Clients["web"] = ClientConfig{Lang: "ts", Dir: "client"}
	}
	return cfg, nil
}

func writeProjectConfig(projectDir string, cfg ProjectConfigFile) error {
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return os.WriteFile(filepath.Join(projectDir, "gapp.json"), raw, 0644)
}

func setupAddedClients(projectDir string, metas []scaffold.ClientMeta) error {
	for _, m := range metas {
		if m.NeedsNpm {
			printInfo(fmt.Sprintf("Installing dependencies for client %q (%s)...", m.Name, m.Dir))
			npmCmd := exec.Command("npm", "install")
			npmCmd.Dir = filepath.Join(projectDir, filepath.FromSlash(m.Dir))
			npmCmd.Stderr = os.Stderr
			if err := npmCmd.Run(); err != nil {
				printErr("npm install failed", err.Error())
				return fmt.Errorf("npm install failed in %s: %w", m.Dir, err)
			}
		}
	}
	return nil
}

func hasStarterAppService(protoDir string) bool {
	data, err := os.ReadFile(filepath.Join(protoDir, "service.proto"))
	if err != nil {
		return false
	}
	return strings.Contains(string(data), "service AppService")
}
