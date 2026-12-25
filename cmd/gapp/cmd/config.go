package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// CodegenConfig holds optional per-language codegen tuning exposed through gapp.json.
type CodegenConfig struct {
	TS    TSCodegenConfig    `json:"ts,omitempty"`
	Swift SwiftCodegenConfig `json:"swift,omitempty"`
	Rust  RustCodegenConfig  `json:"rust,omitempty"`
}

type TSCodegenConfig struct {
	Options []string `json:"options,omitempty"` // extra/override protoc-gen-ts_proto opts (e.g. "snakeToCamel=false")
}

type SwiftCodegenConfig struct {
	Options        []string          `json:"options,omitempty"`        // extra/override protoc-gen-swift opts (e.g. "Visibility=Internal")
	IdentityFields map[string]string `json:"identityFields,omitempty"` // proto full message name -> scalar field name for SwiftUI Identifiable
}

type RustCodegenConfig struct {
	ExternPaths     map[string]string `json:"externPaths,omitempty"`     // proto path -> Rust path (matching prost_build::Config::extern_path)
	TypeAttributes  map[string]string `json:"typeAttributes,omitempty"`  // proto path -> Rust attribute (matching prost_build::Config::type_attribute)
	FieldAttributes map[string]string `json:"fieldAttributes,omitempty"` // proto field path -> Rust attribute (matching prost_build::Config::field_attribute)
	BTreeMap        []string          `json:"btreeMap,omitempty"`        // proto paths using BTreeMap instead of HashMap
	SharedModels    []string          `json:"sharedModels,omitempty"`    // optional .proto files compiled in a shared models crate
}

type PreloadRpcConfig struct {
	Method string            `json:"method"`
	Params map[string]string `json:"params,omitempty"`
	Inline bool              `json:"inline,omitempty"`
}

type PreloadRouteConfig struct {
	Path string             `json:"path"`
	Rpcs []PreloadRpcConfig `json:"rpcs,omitempty"`
}

// PreloadsConfig allows declaring preload routes explicitly in gapp.json (e.g. when using TanStack Router).
type PreloadsConfig struct {
	Global []PreloadRpcConfig   `json:"global,omitempty"`
	Routes []PreloadRouteConfig `json:"routes,omitempty"`
}

// ProjectConfigFile represents optional gapp.json at a project root for custom layouts & Cargo workspaces.
type ProjectConfigFile struct {
	Backend      string          `json:"backend,omitempty"`      // "go" | "rust"
	Proto        string          `json:"proto,omitempty"`        // default: "proto"
	Server       string          `json:"server,omitempty"`       // default: "server"
	Client       string          `json:"client,omitempty"`       // default: "client"
	GoOut        string          `json:"goOut,omitempty"`        // default: "<server>/generated"
	RustOut      string          `json:"rustOut,omitempty"`      // default: "<server>/src/generated"
	TSOut        string          `json:"tsOut,omitempty"`        // default: "<client>/src/generated"
	SwiftOut     string          `json:"swiftOut,omitempty"`     // optional
	RoutesDir    string          `json:"routesDir,omitempty"`    // default: "<client>/src/routes"
	PreloadOut   string          `json:"preloadOut,omitempty"`   // default: "<goOut>/preload_routes.go" or "<rustOut>/preload_routes.rs"
	CargoPackage string          `json:"cargoPackage,omitempty"` // optional workspace member package (-p)
	CargoBin     string          `json:"cargoBin,omitempty"`     // optional binary target (--bin)
	AssetsDir    string          `json:"assetsDir,omitempty"`    // built client assets dir (default: "<server>/public")
	BuildOut     string          `json:"buildOut,omitempty"`     // default: "build"
	Codegen      CodegenConfig   `json:"codegen,omitempty"`
	Preloads     *PreloadsConfig `json:"preloads,omitempty"`
}

type resolvedLayout struct {
	ProjectDir   string
	Backend      string
	Proto        string
	ServerDir    string
	ClientDir    string
	GoOut        string
	RustOut      string
	TSOut        string
	SwiftOut     string
	RoutesDir    string
	PreloadOut   string
	CargoPackage string
	CargoBin     string
	AssetsDir    string
	BuildOut     string
	Codegen      CodegenConfig
	Preloads     *PreloadsConfig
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
	cfgPath := filepath.Join(projectDir, "gapp.json")
	if data, err := os.ReadFile(cfgPath); err == nil {
		if err := json.Unmarshal(data, &cfg); err != nil {
			return resolvedLayout{}, fmt.Errorf("parsing %s: %w", cfgPath, err)
		}
	}

	serverRel := cfg.Server
	if serverRel == "" {
		serverRel = "server"
	}
	clientRel := cfg.Client
	if clientRel == "" {
		clientRel = "client"
	}
	protoRel := cfg.Proto
	if protoRel == "" {
		protoRel = "proto"
	}

	serverDir := resolveFromRoot(projectDir, serverRel)
	clientDir := resolveFromRoot(projectDir, clientRel)
	protoDir := resolveFromRoot(projectDir, protoRel)

	backend := cfg.Backend
	if backend == "" {
		if fileExists(filepath.Join(serverDir, "Cargo.toml")) || fileExists(filepath.Join(projectDir, "Cargo.toml")) && !fileExists(filepath.Join(serverDir, "main.go")) {
			backend = "rust"
		} else {
			backend = "go"
		}
	}

	goOut := resolveFromRoot(projectDir, cfg.GoOut)
	if goOut == "" {
		goOut = filepath.Join(serverDir, "generated")
	}
	rustOut := resolveFromRoot(projectDir, cfg.RustOut)
	if rustOut == "" {
		rustOut = filepath.Join(serverDir, "src", "generated")
	}
	tsOut := resolveFromRoot(projectDir, cfg.TSOut)
	if tsOut == "" {
		tsOut = filepath.Join(clientDir, "src", "generated")
	}
	swiftOut := resolveFromRoot(projectDir, cfg.SwiftOut)

	routesDir := resolveFromRoot(projectDir, cfg.RoutesDir)
	if routesDir == "" {
		routesDir = filepath.Join(clientDir, "src", "routes")
	}

	preloadOut := resolveFromRoot(projectDir, cfg.PreloadOut)
	if preloadOut == "" {
		if backend == "rust" {
			preloadOut = filepath.Join(rustOut, "preload_routes.rs")
		} else {
			preloadOut = filepath.Join(goOut, "preload_routes.go")
		}
	}

	assetsDir := resolveFromRoot(projectDir, cfg.AssetsDir)
	if assetsDir == "" {
		assetsDir = filepath.Join(serverDir, "public")
	}
	buildOut := resolveFromRoot(projectDir, cfg.BuildOut)
	if buildOut == "" {
		buildOut = filepath.Join(projectDir, "build")
	}

	return resolvedLayout{
		ProjectDir:   projectDir,
		Backend:      backend,
		Proto:        protoDir,
		ServerDir:    serverDir,
		ClientDir:    clientDir,
		GoOut:        goOut,
		RustOut:      rustOut,
		TSOut:        tsOut,
		SwiftOut:     swiftOut,
		RoutesDir:    routesDir,
		PreloadOut:   preloadOut,
		CargoPackage: cfg.CargoPackage,
		CargoBin:     cfg.CargoBin,
		AssetsDir:    assetsDir,
		BuildOut:     buildOut,
		Codegen:      cfg.Codegen,
		Preloads:     cfg.Preloads,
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
