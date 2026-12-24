package cmd

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/germtb/gapp/cmd/gapp/internal/codegen"
)

func RunCodegen(args []string) error {
	fs := flag.NewFlagSet("codegen", flag.ContinueOnError)
	projectFlag := fs.String("project", ".", "Project root directory (reads gapp.json if present)")
	backendFlag := fs.String("backend", "", "Server backend: go or rust (auto-detected if empty)")
	protoFlag := fs.String("proto", "", "Proto directory or file path")
	goOutFlag := fs.String("go-out", "", "Go output directory")
	rustOutFlag := fs.String("rust-out", "", "Rust output directory")
	tsOutFlag := fs.String("ts-out", "", "TypeScript output directory")
	swiftOutFlag := fs.String("swift-out", "", "Optional Swift output directory (runs protoc-gen-swift + GappService.swift)")
	routesDirFlag := fs.String("routes-dir", "", "Routes directory for preload config")
	preloadOutFlag := fs.String("preload-out", "", "Preload config output path (auto-detected per backend)")
	forceFlag := fs.Bool("force", false, "Force codegen even if proto hasn't changed")
	preloadOnlyFlag := fs.Bool("preload-only", false, "Only generate preload routes config, skip proto compilation")

	if err := fs.Parse(args); err != nil {
		return err
	}

	setFlags := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })

	layout, err := loadProjectLayout(*projectFlag)
	if err != nil {
		printErr("Config", err.Error())
		return err
	}

	backend := layout.Backend
	if setFlags["backend"] {
		backend = *backendFlag
	}
	protoPath := layout.Proto
	if setFlags["proto"] {
		protoPath = *protoFlag
	}
	goOut := layout.GoOut
	if setFlags["go-out"] {
		goOut = *goOutFlag
	}
	rustOut := layout.RustOut
	if setFlags["rust-out"] {
		rustOut = *rustOutFlag
	}
	tsOut := layout.TSOut
	if setFlags["ts-out"] {
		tsOut = *tsOutFlag
	}
	swiftOut := layout.SwiftOut
	if setFlags["swift-out"] {
		swiftOut = *swiftOutFlag
	}
	routesDir := layout.RoutesDir
	if setFlags["routes-dir"] {
		routesDir = *routesDirFlag
	}

	preloadOut := layout.PreloadOut
	if setFlags["preload-out"] {
		preloadOut = *preloadOutFlag
	} else if setFlags["rust-out"] && backend == "rust" {
		preloadOut = filepath.Join(rustOut, "preload_routes.rs")
	} else if setFlags["go-out"] && backend == "go" {
		preloadOut = filepath.Join(goOut, "preload_routes.go")
	} else if setFlags["backend"] {
		if backend == "rust" {
			preloadOut = filepath.Join(rustOut, "preload_routes.rs")
		} else {
			preloadOut = filepath.Join(goOut, "preload_routes.go")
		}
	}

	protoDir := protoPath
	if info, err := os.Stat(protoPath); err == nil && !info.IsDir() {
		protoDir = filepath.Dir(protoPath)
	}
	projectDir := layout.ProjectDir
	if !setFlags["project"] && filepath.Base(protoDir) == "proto" {
		projectDir = filepath.Dir(protoDir)
	}

	if !*preloadOnlyFlag {
		info, err := os.Stat(protoPath)
		if err != nil {
			printErr("Proto path: "+protoPath, "not found")
			return fmt.Errorf("proto path not found: %s", protoPath)
		}

		var protoFiles []string
		if info.IsDir() {
			protoFiles, err = codegen.FindProtoFiles(protoDir)
			if err != nil {
				printErr("Scanning proto directory", err.Error())
				return err
			}
			if len(protoFiles) == 0 {
				printErr("Proto directory: "+protoDir, "no .proto files found")
				return fmt.Errorf("no .proto files found in %s", protoDir)
			}
		} else {
			protoFiles = []string{filepath.Base(protoPath)}
		}

		outputsExist := fileExists(filepath.Join(tsOut, "preload.ts"))
		if swiftOut != "" && !fileExists(filepath.Join(swiftOut, "GappService.swift")) {
			outputsExist = false
		}
		if backend == "rust" {
			if !fileExists(filepath.Join(rustOut, "mod.rs")) || !fileExists(filepath.Join(rustOut, "service.rs")) {
				outputsExist = false
			}
		}
		for _, pf := range protoFiles {
			base := strings.TrimSuffix(pf, ".proto")
			if !fileExists(filepath.Join(tsOut, filepath.FromSlash(base)+".ts")) {
				outputsExist = false
				break
			}
			if backend == "go" && !fileExists(filepath.Join(goOut, filepath.FromSlash(base)+".pb.go")) {
				outputsExist = false
				break
			}
		}

		protoChanged := *forceFlag || !outputsExist
		var currentHash string
		if h, err := codegen.HashProtoDir(protoDir); err == nil {
			currentHash = h
			if !protoChanged {
				protoChanged = currentHash != codegen.ReadStoredHash(projectDir)
			}
		} else {
			protoChanged = true
		}

		if protoChanged {
			if err := os.MkdirAll(tsOut, 0755); err != nil {
				return err
			}

			// Step 1: Compile proto(s) with protocompile
			req, err := codegen.CompileProtos(protoDir, protoFiles)
			if err != nil {
				printErr("Proto compilation", err.Error())
				return fmt.Errorf("proto compilation failed: %w", err)
			}
			for _, streamMethod := range codegen.StreamingRPCs(req, protoFiles) {
				printWarn("Skipping streaming RPC " + streamMethod + " (gapp codegen supports unary RPCs only)")
			}
			printOK("Proto compilation")

			// Step 2: Backend server codegen (Go or Rust)
			if backend == "rust" {
				if err := os.MkdirAll(rustOut, 0755); err != nil {
					return err
				}
				if _, err := codegen.WriteFileIfChanged(filepath.Join(rustOut, "mod.rs"), []byte(codegen.GenerateRustMod(req, protoFiles))); err != nil {
					printErr("Rust codegen", err.Error())
					return err
				}
				if _, err := codegen.WriteFileIfChanged(filepath.Join(rustOut, "service.rs"), []byte(codegen.GenerateRustService(req, protoFiles, codegen.RustOptions{
					ExternPaths: layout.Codegen.Rust.ExternPaths,
				}))); err != nil {
					printErr("Rust codegen", err.Error())
					return err
				}
				printOK("Rust codegen → " + rustOut)
			} else {
				if err := os.MkdirAll(goOut, 0755); err != nil {
					return err
				}
				goResp, err := codegen.RunGoPlugin(req, "paths=source_relative")
				if err != nil {
					printErr("Go codegen", err.Error())
					return fmt.Errorf("Go codegen failed: %w", err)
				}
				goWritten, err := codegen.WriteResponse(goResp, goOut)
				if err != nil {
					printErr("Go codegen", err.Error())
					return fmt.Errorf("writing Go output: %w", err)
				}

				goKeep := make(map[string]struct{}, len(goWritten)+len(protoFiles)+1)
				for _, f := range goWritten {
					goKeep[filepath.ToSlash(f)] = struct{}{}
				}
				if preloadOut != "" {
					if rel, err := filepath.Rel(goOut, preloadOut); err == nil {
						goKeep[filepath.ToSlash(rel)] = struct{}{}
					}
				}

				goPkg := filepath.Base(goOut)
				for _, pf := range protoFiles {
					if svcGo := codegen.GenerateServiceGo(req, pf, goPkg); svcGo != "" {
						base := strings.TrimSuffix(filepath.FromSlash(pf), ".proto")
						svcRel := filepath.ToSlash(base + "_gapp.pb.go")
						svcPath := filepath.Join(goOut, filepath.FromSlash(svcRel))
						if _, err := codegen.WriteFileIfChanged(svcPath, []byte(svcGo)); err != nil {
							printErr("Go service interface codegen", err.Error())
							return fmt.Errorf("writing %s: %w", svcPath, err)
						}
						goKeep[svcRel] = struct{}{}
					}
				}
				_ = codegen.CleanStaleGenerated(goOut, []string{".pb.go"}, goKeep)
				printOK("Go codegen → " + goOut)
			}

			// Step 3: Generate TypeScript code via protoc-gen-ts_proto (binary-only)
			tsPlugin, err := findTsProtoPlugin(tsOut, projectDir, layout.ClientDir)
			if err != nil {
				printErr("TypeScript codegen", err.Error())
				return err
			}
			tsParam := mergePluginOptions([]string{
				"outputServices=default",
				"esModuleInterop=true",
				"useOptionals=messages",
				"outputJsonMethods=false",
				"addGrpcMetadata=true",
				"metadataType=t:RpcCallOptions@@gapp/client",
			}, layout.Codegen.TS.Options)
			tsResp, err := codegen.RunPlugin(req, tsPlugin, tsParam)
			if err != nil {
				printErr("TypeScript codegen", err.Error())
				return fmt.Errorf("TypeScript codegen failed: %w", err)
			}
			tsWritten, err := codegen.WriteResponse(tsResp, tsOut)
			if err != nil {
				printErr("TypeScript codegen", err.Error())
				return fmt.Errorf("writing TypeScript output: %w", err)
			}

			preloadTS := codegen.GeneratePreloadTS(req, protoFiles...)
			if _, err := codegen.WriteFileIfChanged(filepath.Join(tsOut, "preload.ts"), []byte(preloadTS)); err != nil {
				printErr("TypeScript preload decoders", err.Error())
				return fmt.Errorf("writing preload.ts: %w", err)
			}

			tsKeep := make(map[string]struct{}, len(tsWritten)+1)
			for _, f := range tsWritten {
				tsKeep[filepath.ToSlash(f)] = struct{}{}
			}
			tsKeep["preload.ts"] = struct{}{}
			_ = codegen.CleanStaleGenerated(tsOut, []string{".ts"}, tsKeep)
			printOK("TypeScript codegen → " + tsOut)

			// Step 3b: Optional Swift codegen via protoc-gen-swift + GappService.swift
			if swiftOut != "" {
				if err := os.MkdirAll(swiftOut, 0755); err != nil {
					return err
				}
				swiftPlugin, err := exec.LookPath("protoc-gen-swift")
				if err != nil {
					printErr("Swift codegen", "protoc-gen-swift not found (install: brew install swift-protobuf)")
					return fmt.Errorf("protoc-gen-swift not found: %w", err)
				}
				swiftParam := mergePluginOptions([]string{"Visibility=Public"}, layout.Codegen.Swift.Options)
				swiftResp, err := codegen.RunPlugin(req, swiftPlugin, swiftParam)
				if err != nil {
					printErr("Swift codegen", err.Error())
					return fmt.Errorf("Swift codegen failed: %w", err)
				}
				swiftWritten, err := codegen.WriteResponse(swiftResp, swiftOut)
				if err != nil {
					printErr("Swift codegen", err.Error())
					return fmt.Errorf("writing Swift output: %w", err)
				}
				svcSwift := codegen.GenerateSwiftService(req, protoFiles, codegen.SwiftOptions{
					Identifiable: layout.Codegen.Swift.Identifiable,
				})
				if _, err := codegen.WriteFileIfChanged(filepath.Join(swiftOut, "GappService.swift"), []byte(svcSwift)); err != nil {
					printErr("Swift service codegen", err.Error())
					return err
				}
				swiftKeep := make(map[string]struct{}, len(swiftWritten)+1)
				for _, f := range swiftWritten {
					swiftKeep[filepath.ToSlash(f)] = struct{}{}
				}
				swiftKeep["GappService.swift"] = struct{}{}
				_ = codegen.CleanStaleGenerated(swiftOut, []string{".swift"}, swiftKeep)
				printOK("Swift codegen → " + swiftOut)
			}

			if currentHash != "" {
				_ = codegen.WriteHash(projectDir, currentHash)
			}
		} else {
			printOK("Proto unchanged, skipping compilation (use --force to re-run)")
		}
	}

	// Step 4: Always emit a valid preload routes file (even if routesDir does not exist)
	if preloadOut != "" {
		var routes []codegen.RoutePreload
		if routesDir != "" {
			if _, err := os.Stat(routesDir); err == nil {
				var err error
				routes, err = codegen.ScanRoutes(routesDir)
				if err != nil {
					printErr("Preload config", err.Error())
					return fmt.Errorf("preload config generation failed: %w", err)
				}
			}
		}

		var outCode string
		if backend == "rust" {
			outCode = codegen.GeneratePreloadRust(routes)
		} else {
			pkgName := filepath.Base(filepath.Dir(preloadOut))
			outCode = codegen.GeneratePreloadGo(routes, pkgName)
		}

		changed, err := codegen.WriteFileIfChanged(preloadOut, []byte(outCode))
		if err != nil {
			printErr("Preload config", err.Error())
			return fmt.Errorf("writing preload config: %w", err)
		}
		switch {
		case !changed:
			printOK("Preload config unchanged")
		case len(routes) == 0:
			printOK("Preload config → " + preloadOut + " (no preloaded routes)")
		default:
			printOK("Preload config → " + preloadOut)
		}
	}

	return nil
}

// mergePluginOptions overlays key=value overrides onto defaults while preserving order.
func mergePluginOptions(defaults, overrides []string) string {
	if len(overrides) == 0 {
		return strings.Join(defaults, ",")
	}
	out := append([]string(nil), defaults...)
	indexByKey := make(map[string]int, len(out))
	for i, kv := range out {
		if k, _, ok := strings.Cut(kv, "="); ok {
			indexByKey[k] = i
		} else {
			indexByKey[kv] = i
		}
	}
	for _, raw := range overrides {
		kv := strings.TrimSpace(raw)
		if kv == "" {
			continue
		}
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			k = kv
		}
		if idx, exists := indexByKey[k]; exists {
			out[idx] = kv
		} else {
			indexByKey[k] = len(out)
			out = append(out, kv)
		}
	}
	return strings.Join(out, ",")
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func findTsProtoPlugin(tsOutDir, projectDir, clientDir string) (string, error) {
	candidates := []string{}
	if clientDir != "" {
		candidates = append(candidates, filepath.Join(clientDir, "node_modules", ".bin", "protoc-gen-ts_proto"))
	}
	if projectDir != "" {
		candidates = append(candidates, filepath.Join(projectDir, "client", "node_modules", ".bin", "protoc-gen-ts_proto"))
	}
	for _, candidate := range candidates {
		if fileExists(candidate) {
			return filepath.Abs(candidate)
		}
	}

	absDir, err := filepath.Abs(tsOutDir)
	if err == nil {
		for {
			candidate := filepath.Join(absDir, "node_modules", ".bin", "protoc-gen-ts_proto")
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

	if path, err := exec.LookPath("protoc-gen-ts_proto"); err == nil {
		return path, nil
	}
	return "", fmt.Errorf("protoc-gen-ts_proto not found. Run: npm install in your client directory")
}
