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
	protoFlag := fs.String("proto", "proto", "Proto directory or file path")
	goOutFlag := fs.String("go-out", "server/generated", "Go output directory")
	tsOutFlag := fs.String("ts-out", "client/src/generated", "TypeScript output directory")
	routesDirFlag := fs.String("routes-dir", "client/src/routes", "Routes directory for preload config")
	preloadOutFlag := fs.String("preload-out", "server/generated/preload_routes.go", "Preload config output path")
	forceFlag := fs.Bool("force", false, "Force codegen even if proto hasn't changed")
	preloadOnlyFlag := fs.Bool("preload-only", false, "Only generate preload routes config, skip proto compilation")

	if err := fs.Parse(args); err != nil {
		return err
	}

	routesDir := *routesDirFlag
	preloadOut := *preloadOutFlag

	if !*preloadOnlyFlag {
		protoPath := *protoFlag
		goOut := *goOutFlag
		tsOut := *tsOutFlag

		info, err := os.Stat(protoPath)
		if err != nil {
			printErr("Proto path: "+protoPath, "not found")
			return fmt.Errorf("proto path not found: %s", protoPath)
		}

		var protoDir string
		var protoFiles []string
		if info.IsDir() {
			protoDir = protoPath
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
			protoDir = filepath.Dir(protoPath)
			protoFiles = []string{filepath.Base(protoPath)}
		}

		projectDir := filepath.Dir(protoDir)
		if filepath.Base(protoDir) != "proto" {
			projectDir = "."
		}

		outputsExist := fileExists(filepath.Join(tsOut, "preload.ts"))
		for _, pf := range protoFiles {
			base := strings.TrimSuffix(pf, ".proto")
			if !fileExists(filepath.Join(goOut, filepath.FromSlash(base)+".pb.go")) ||
				!fileExists(filepath.Join(tsOut, filepath.FromSlash(base)+".ts")) {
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
			if err := os.MkdirAll(goOut, 0755); err != nil {
				return err
			}
			if err := os.MkdirAll(tsOut, 0755); err != nil {
				return err
			}

			// Step 1: Compile proto(s) with protocompile
			req, err := codegen.CompileProtos(protoDir, protoFiles)
			if err != nil {
				printErr("Proto compilation", err.Error())
				return fmt.Errorf("proto compilation failed: %w", err)
			}
			printOK("Proto compilation")

			// Step 2: Generate Go structs + typed gapp service interfaces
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

			// Step 3: Generate TypeScript code via protoc-gen-ts_proto (binary-only)
			tsPlugin, err := findTsProtoPlugin(tsOut, projectDir)
			if err != nil {
				printErr("TypeScript codegen", err.Error())
				return err
			}
			tsResp, err := codegen.RunPlugin(
				req,
				tsPlugin,
				"outputServices=default,esModuleInterop=true,useOptionals=messages,outputJsonMethods=false",
			)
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

			if currentHash != "" {
				_ = codegen.WriteHash(projectDir, currentHash)
			}
		} else {
			printOK("Proto unchanged, skipping compilation (use --force to re-run)")
		}
	}

	// Step 4: Regenerate server preload routes config (writes only if changed)
	if routesDir != "" && preloadOut != "" {
		if _, err := os.Stat(routesDir); err == nil {
			routes, err := codegen.ScanRoutes(routesDir)
			if err != nil {
				printErr("Preload config", err.Error())
				return fmt.Errorf("preload config generation failed: %w", err)
			}

			pkgName := filepath.Base(filepath.Dir(preloadOut))
			goCode := codegen.GeneratePreloadGo(routes, pkgName)

			changed, err := codegen.WriteFileIfChanged(preloadOut, []byte(goCode))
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
	}

	return nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func findTsProtoPlugin(tsOutDir, projectDir string) (string, error) {
	if projectDir != "" {
		candidate := filepath.Join(projectDir, "client", "node_modules", ".bin", "protoc-gen-ts_proto")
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
	return "", fmt.Errorf("protoc-gen-ts_proto not found. Run: cd client && npm install")
}
