package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// ServerConfig configures the gapp server target in gapp.json.
type ServerConfig struct {
	Lang            string            `json:"lang,omitempty"`            // "go" | "rust" (auto-detected if omitted)
	Dir             string            `json:"dir,omitempty"`             // default: "server"
	Out             string            `json:"out,omitempty"`             // default: "<dir>/generated" (Go) or "<dir>/src/generated" (Rust)
	PreloadOut      string            `json:"preloadOut,omitempty"`      // default: "<out>/preload_routes.{go,rs}"
	Assets          string            `json:"assets,omitempty"`          // built web assets dir (default: "<dir>/public")
	BuildOut        string            `json:"buildOut,omitempty"`        // default: "build"
	CargoPackage    string            `json:"cargoPackage,omitempty"`    // Cargo workspace member (-p)
	CargoBin        string            `json:"cargoBin,omitempty"`        // Cargo binary target (--bin)
	SharedModels    []string          `json:"sharedModels,omitempty"`    // Rust: .proto files compiled in a shared models crate
	ExternPaths     map[string]string `json:"externPaths,omitempty"`     // Rust: proto path -> Rust path (prost_build::Config::extern_path)
	TypeAttributes  map[string]string `json:"typeAttributes,omitempty"`  // Rust: proto path -> Rust attribute
	FieldAttributes map[string]string `json:"fieldAttributes,omitempty"` // Rust: proto field path -> Rust attribute
	BTreeMap        []string          `json:"btreeMap,omitempty"`        // Rust: proto paths using BTreeMap
}

// ClientConfig configures one named client target in gapp.json (e.g. "web", "admin", "ios", "android").
type ClientConfig struct {
	Lang           string            `json:"lang"`                     // "ts" | "swift" | "kotlin"
	Dir            string            `json:"dir,omitempty"`            // client root directory
	Out            string            `json:"out,omitempty"`            // generated output directory
	Package        string            `json:"package,omitempty"`        // Kotlin: package name for GappService.kt
	Routes         *string           `json:"routes,omitempty"`         // TS routes dir (nil -> "<dir>/src/routes"; "" disables preload scanning)
	Protos         []string          `json:"protos,omitempty"`         // optional subset of .proto files (transitive imports included automatically)
	Options        []string          `json:"options,omitempty"`        // extra/override protoc plugin options
	IdentityFields map[string]string `json:"identityFields,omitempty"` // Swift: proto full message name -> scalar field for Identifiable
}

// DefaultSchemaURL points IDE validators at the canonical gapp.json JSON Schema.
const DefaultSchemaURL = "https://raw.githubusercontent.com/germtb/gapp/main/gapp.schema.json"

// ProjectConfigFile represents optional gapp.json at a repository root.
type ProjectConfigFile struct {
	Schema  string                  `json:"$schema,omitempty"`
	Proto   string                  `json:"proto,omitempty"`   // default: "proto"
	Server  *ServerConfig           `json:"server,omitempty"`  // default: { dir: "server" }
	Clients map[string]ClientConfig `json:"clients,omitempty"` // named client targets
}

type resolvedServer struct {
	Lang            string
	Dir             string
	Out             string
	PreloadOut      string
	Assets          string
	BuildOut        string
	CargoPackage    string
	CargoBin        string
	SharedModels    []string
	ExternPaths     map[string]string
	TypeAttributes  map[string]string
	FieldAttributes map[string]string
	BTreeMap        []string
}

type resolvedClient struct {
	Name           string
	Lang           string
	Dir            string
	Out            string
	Package        string
	Routes         string
	Protos         []string
	Options        []string
	IdentityFields map[string]string
}

type resolvedLayout struct {
	ProjectDir string
	Proto      string
	Server     resolvedServer
	Clients    []resolvedClient // sorted by Name for deterministic codegen
}

// pickWebClient returns the selected TypeScript web client (by name if given, else first TS client with a Dir).
func (l resolvedLayout) pickWebClient(name string) (*resolvedClient, error) {
	if name != "" {
		for i := range l.Clients {
			if l.Clients[i].Name == name {
				if l.Clients[i].Lang != "ts" {
					return nil, fmt.Errorf("client %q has lang %q (expected \"ts\" web client)", name, l.Clients[i].Lang)
				}
				return &l.Clients[i], nil
			}
		}
		return nil, fmt.Errorf("client %q not found in gapp.json", name)
	}
	for i := range l.Clients {
		if l.Clients[i].Lang == "ts" && l.Clients[i].Dir != "" {
			return &l.Clients[i], nil
		}
	}
	return nil, nil
}

func (l resolvedLayout) routeDirs() []string {
	var dirs []string
	for _, c := range l.Clients {
		if c.Lang == "ts" && c.Routes != "" {
			dirs = append(dirs, c.Routes)
		}
	}
	return dirs
}

func resolveFromRoot(root, p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(root, p)
}

// loadProjectLayout reads <projectDir>/gapp.json if present and fills defaults.
func loadProjectLayout(projectDir string) (resolvedLayout, error) {
	if projectDir == "" {
		projectDir = "."
	}
	var cfg ProjectConfigFile
	hasConfig := false
	cfgPath := filepath.Join(projectDir, "gapp.json")
	if data, err := os.ReadFile(cfgPath); err == nil {
		hasConfig = true
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cfg); err != nil {
			return resolvedLayout{}, fmt.Errorf("parsing %s: %w", cfgPath, err)
		}
	} else if !os.IsNotExist(err) {
		return resolvedLayout{}, err
	}

	protoRel := cfg.Proto
	if protoRel == "" {
		protoRel = "proto"
	}
	protoDir := resolveFromRoot(projectDir, protoRel)

	var srvCfg ServerConfig
	if cfg.Server != nil {
		srvCfg = *cfg.Server
	}
	serverRel := srvCfg.Dir
	if serverRel == "" {
		serverRel = "server"
	}
	serverDir := resolveFromRoot(projectDir, serverRel)

	serverLang := srvCfg.Lang
	if serverLang == "" {
		if fileExists(filepath.Join(serverDir, "Cargo.toml")) || (fileExists(filepath.Join(projectDir, "Cargo.toml")) && !fileExists(filepath.Join(serverDir, "main.go"))) {
			serverLang = "rust"
		} else {
			serverLang = "go"
		}
	}
	if serverLang != "go" && serverLang != "rust" {
		return resolvedLayout{}, fmt.Errorf("unsupported server.lang %q (supported: go, rust)", serverLang)
	}

	serverOut := resolveFromRoot(projectDir, srvCfg.Out)
	if serverOut == "" {
		if serverLang == "rust" {
			serverOut = filepath.Join(serverDir, "src", "generated")
		} else {
			serverOut = filepath.Join(serverDir, "generated")
		}
	}

	preloadOut := resolveFromRoot(projectDir, srvCfg.PreloadOut)
	if preloadOut == "" {
		if serverLang == "rust" {
			preloadOut = filepath.Join(serverOut, "preload_routes.rs")
		} else {
			preloadOut = filepath.Join(serverOut, "preload_routes.go")
		}
	}

	assetsDir := resolveFromRoot(projectDir, srvCfg.Assets)
	if assetsDir == "" {
		assetsDir = filepath.Join(serverDir, "public")
	}
	buildOut := resolveFromRoot(projectDir, srvCfg.BuildOut)
	if buildOut == "" {
		buildOut = filepath.Join(projectDir, "build")
	}

	var clients []resolvedClient
	if cfg.Clients != nil {
		names := make([]string, 0, len(cfg.Clients))
		for name := range cfg.Clients {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			c := cfg.Clients[name]
			if c.Lang != "ts" && c.Lang != "swift" && c.Lang != "kotlin" {
				return resolvedLayout{}, fmt.Errorf("client %q: unsupported lang %q (supported: ts, swift, kotlin)", name, c.Lang)
			}
			dir := resolveFromRoot(projectDir, c.Dir)
			out := resolveFromRoot(projectDir, c.Out)
			routes := ""
			if c.Routes != nil {
				routes = resolveFromRoot(projectDir, *c.Routes)
			}
			switch c.Lang {
			case "ts":
				if out == "" && dir != "" {
					out = filepath.Join(dir, "src", "generated")
				}
				if c.Routes == nil && dir != "" {
					routes = filepath.Join(dir, "src", "routes")
				}
				if out == "" {
					return resolvedLayout{}, fmt.Errorf("client %q: must specify dir or out", name)
				}
			case "swift":
				if out == "" && dir != "" {
					out = filepath.Join(dir, "Generated")
				}
				if out == "" {
					return resolvedLayout{}, fmt.Errorf("client %q: must specify dir or out", name)
				}
			case "kotlin":
				if out == "" && dir != "" {
					out = filepath.Join(dir, "src", "main", "kotlin", "generated")
				}
				if out == "" {
					return resolvedLayout{}, fmt.Errorf("client %q: must specify dir or out", name)
				}
			}
			clients = append(clients, resolvedClient{
				Name:           name,
				Lang:           c.Lang,
				Dir:            dir,
				Out:            out,
				Package:        c.Package,
				Routes:         routes,
				Protos:         c.Protos,
				Options:        c.Options,
				IdentityFields: c.IdentityFields,
			})
		}
	} else {
		// Default single web client when gapp.json is omitted (or clients omitted with client/ present)
		defaultClientDir := filepath.Join(projectDir, "client")
		if !hasConfig || fileExists(defaultClientDir) {
			clients = append(clients, resolvedClient{
				Name:   "web",
				Lang:   "ts",
				Dir:    defaultClientDir,
				Out:    filepath.Join(defaultClientDir, "src", "generated"),
				Routes: filepath.Join(defaultClientDir, "src", "routes"),
			})
		}
	}

	return resolvedLayout{
		ProjectDir: projectDir,
		Proto:      protoDir,
		Server: resolvedServer{
			Lang:            serverLang,
			Dir:             serverDir,
			Out:             serverOut,
			PreloadOut:      preloadOut,
			Assets:          assetsDir,
			BuildOut:        buildOut,
			CargoPackage:    srvCfg.CargoPackage,
			CargoBin:        srvCfg.CargoBin,
			SharedModels:    srvCfg.SharedModels,
			ExternPaths:     srvCfg.ExternPaths,
			TypeAttributes:  srvCfg.TypeAttributes,
			FieldAttributes: srvCfg.FieldAttributes,
			BTreeMap:        srvCfg.BTreeMap,
		},
		Clients: clients,
	}, nil
}

type cargoTargetInfo struct {
	TargetDir string
	Package   string
	BinName   string
}

type cargoMetadataJSON struct {
	TargetDirectory string `json:"target_directory"`
	Packages        []struct {
		Name         string `json:"name"`
		ManifestPath string `json:"manifest_path"`
		Targets      []struct {
			Name string   `json:"name"`
			Kind []string `json:"kind"`
		} `json:"targets"`
	} `json:"packages"`
}

// resolveCargoTarget uses `cargo metadata --no-deps` to find the workspace target dir and binary name.
func resolveCargoTarget(serverDir, wantPkg, wantBin string) (cargoTargetInfo, error) {
	cmd := exec.Command("cargo", "metadata", "--no-deps", "--format-version", "1")
	cmd.Dir = serverDir
	out, err := cmd.Output()
	if err != nil {
		return cargoTargetInfo{}, fmt.Errorf("cargo metadata failed: %w", err)
	}

	var meta cargoMetadataJSON
	if err := json.Unmarshal(out, &meta); err != nil {
		return cargoTargetInfo{}, fmt.Errorf("parsing cargo metadata: %w", err)
	}

	absManifest, _ := filepath.Abs(filepath.Join(serverDir, "Cargo.toml"))

	for _, pkg := range meta.Packages {
		match := false
		if wantPkg != "" {
			match = pkg.Name == wantPkg
		} else {
			pkgManifest, _ := filepath.Abs(pkg.ManifestPath)
			match = pkgManifest == absManifest
		}
		if !match {
			continue
		}

		binName := wantBin
		if binName == "" {
			for _, tgt := range pkg.Targets {
				for _, k := range tgt.Kind {
					if k == "bin" {
						binName = tgt.Name
						break
					}
				}
				if binName != "" {
					break
				}
			}
		}
		if binName == "" {
			binName = pkg.Name
		}
		return cargoTargetInfo{
			TargetDir: meta.TargetDirectory,
			Package:   pkg.Name,
			BinName:   binName,
		}, nil
	}

	// Fallback: single-crate workspace or first binary package
	for _, pkg := range meta.Packages {
		for _, tgt := range pkg.Targets {
			for _, k := range tgt.Kind {
				if k == "bin" && (wantBin == "" || tgt.Name == wantBin) {
					return cargoTargetInfo{
						TargetDir: meta.TargetDirectory,
						Package:   pkg.Name,
						BinName:   tgt.Name,
					}, nil
				}
			}
		}
	}

	return cargoTargetInfo{}, fmt.Errorf("could not locate Cargo binary package (package=%q, bin=%q) in %s", wantPkg, wantBin, serverDir)
}

func cargoCommandArgs(base []string, pkg, bin string) []string {
	args := append([]string{}, base...)
	if pkg != "" {
		args = append(args, "-p", pkg)
	}
	if bin != "" && !strings.EqualFold(bin, "") {
		args = append(args, "--bin", bin)
	}
	return args
}
