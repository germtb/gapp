package cmd

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/germtb/gapp/cmd/gapp/internal/codegen"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"
)

func RunCodegen(args []string) error {
	fs := flag.NewFlagSet("codegen", flag.ContinueOnError)
	projectFlag := fs.String("project", ".", "Project root directory (reads gapp.json if present)")
	clientFlag := fs.String("client", "", "Only generate for a specific named client from gapp.json")
	backendFlag := fs.String("backend", "", "Server language: go or rust (auto-detected if empty)")
	protoFlag := fs.String("proto", "", "Proto directory or file path")
	goOutFlag := fs.String("go-out", "", "Go server output directory override")
	rustOutFlag := fs.String("rust-out", "", "Rust server output directory override")
	tsOutFlag := fs.String("ts-out", "", "TypeScript client output directory override")
	swiftOutFlag := fs.String("swift-out", "", "Swift client output directory override")
	kotlinOutFlag := fs.String("kotlin-out", "", "Kotlin client output directory override")
	routesDirFlag := fs.String("routes-dir", "", "Routes directory override for preload scanning")
	preloadOutFlag := fs.String("preload-out", "", "Preload routes output path override")
	preloadOnlyFlag := fs.Bool("preload-only", false, "Only generate preload routes, skip proto compilation")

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

	serverLang := layout.Server.Lang
	if setFlags["backend"] {
		serverLang = *backendFlag
	}
	protoPath := layout.Proto
	if setFlags["proto"] {
		protoPath = *protoFlag
	}

	serverOut := layout.Server.Out
	if serverLang == "rust" && setFlags["rust-out"] {
		serverOut = *rustOutFlag
	} else if serverLang == "go" && setFlags["go-out"] {
		serverOut = *goOutFlag
	} else if setFlags["backend"] && *backendFlag != layout.Server.Lang {
		if serverLang == "rust" {
			serverOut = filepath.Join(layout.Server.Dir, "src", "generated")
		} else {
			serverOut = filepath.Join(layout.Server.Dir, "generated")
		}
	}

	preloadOut := layout.Server.PreloadOut
	if setFlags["preload-out"] {
		preloadOut = *preloadOutFlag
	} else if (serverLang == "rust" && setFlags["rust-out"]) || (serverLang == "go" && setFlags["go-out"]) || setFlags["backend"] {
		if serverLang == "rust" {
			preloadOut = filepath.Join(serverOut, "preload_routes.rs")
		} else {
			preloadOut = filepath.Join(serverOut, "preload_routes.go")
		}
	}

	// Build client list applying optional --client / --ts-out / --swift-out CLI overrides
	clients := append([]resolvedClient(nil), layout.Clients...)
	if setFlags["ts-out"] {
		updated := false
		for i := range clients {
			if clients[i].Lang == "ts" {
				clients[i].Out = *tsOutFlag
				updated = true
				break
			}
		}
		if !updated {
			clients = append(clients, resolvedClient{Name: "web", Lang: "ts", Out: *tsOutFlag})
		}
	}
	if setFlags["swift-out"] {
		updated := false
		for i := range clients {
			if clients[i].Lang == "swift" {
				clients[i].Out = *swiftOutFlag
				updated = true
				break
			}
		}
		if !updated {
			clients = append(clients, resolvedClient{Name: "swift", Lang: "swift", Out: *swiftOutFlag})
		}
	}
	if setFlags["kotlin-out"] {
		updated := false
		for i := range clients {
			if clients[i].Lang == "kotlin" {
				clients[i].Out = *kotlinOutFlag
				updated = true
				break
			}
		}
		if !updated {
			clients = append(clients, resolvedClient{Name: "kotlin", Lang: "kotlin", Out: *kotlinOutFlag})
		}
	}
	if *clientFlag != "" {
		var filtered []resolvedClient
		for _, c := range clients {
			if c.Name == *clientFlag {
				filtered = append(filtered, c)
			}
		}
		if len(filtered) == 0 {
			return fmt.Errorf("client %q not found in gapp.json", *clientFlag)
		}
		clients = filtered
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

		// Step 1: Compile proto(s) with protocompile
		req, err := codegen.CompileProtos(protoDir, protoFiles)
		if err != nil {
			printErr("Proto compilation", err.Error())
			return fmt.Errorf("proto compilation failed: %w", err)
		}
		for _, streamMethod := range codegen.StreamingRPCs(req, protoFiles) {
			printWarn("Skipping client-only streaming RPC " + streamMethod + " (gapp supports unary, server-streaming, and bidirectional streaming)")
		}
		printOK("Proto compilation")

		// Step 2: Server codegen (unless restricted to a single --client)
		if *clientFlag == "" {
			if serverLang == "rust" {
				if err := os.MkdirAll(serverOut, 0755); err != nil {
					return err
				}
				rustOpts := codegen.RustOptions{
					ExternPaths: layout.Server.ExternPaths,
				}
				if _, err := codegen.WriteFileIfChanged(filepath.Join(serverOut, "mod.rs"), []byte(codegen.GenerateRustMod(req, protoFiles, rustOpts))); err != nil {
					printErr("Rust codegen", err.Error())
					return err
				}
				if _, err := codegen.WriteFileIfChanged(filepath.Join(serverOut, "service.rs"), []byte(codegen.GenerateRustService(req, protoFiles, rustOpts))); err != nil {
					printErr("Rust codegen", err.Error())
					return err
				}
				printOK("Server (rust) → " + serverOut)
			} else {
				if err := os.MkdirAll(serverOut, 0755); err != nil {
					return err
				}
				goResp, err := codegen.RunGoPlugin(req, "paths=source_relative")
				if err != nil {
					printErr("Go codegen", err.Error())
					return fmt.Errorf("Go codegen failed: %w", err)
				}
				goWritten, err := codegen.WriteResponse(goResp, serverOut)
				if err != nil {
					printErr("Go codegen", err.Error())
					return fmt.Errorf("writing Go output: %w", err)
				}

				goKeep := make(map[string]struct{}, len(goWritten)+len(protoFiles)+1)
				for _, f := range goWritten {
					goKeep[filepath.ToSlash(f)] = struct{}{}
				}
				if preloadOut != "" {
					if rel, err := filepath.Rel(serverOut, preloadOut); err == nil {
						goKeep[filepath.ToSlash(rel)] = struct{}{}
					}
				}

				goPkg := filepath.Base(serverOut)
				for _, pf := range protoFiles {
					if svcGo := codegen.GenerateServiceGo(req, pf, goPkg); svcGo != "" {
						base := strings.TrimSuffix(filepath.FromSlash(pf), ".proto")
						svcRel := filepath.ToSlash(base + "_gapp.pb.go")
						svcPath := filepath.Join(serverOut, filepath.FromSlash(svcRel))
						if _, err := codegen.WriteFileIfChanged(svcPath, []byte(svcGo)); err != nil {
							printErr("Go service interface codegen", err.Error())
							return fmt.Errorf("writing %s: %w", svcPath, err)
						}
						goKeep[svcRel] = struct{}{}
					}
				}
				_ = codegen.CleanStaleGenerated(serverOut, []string{".pb.go"}, goKeep)
				printOK("Server (go) → " + serverOut)
			}
		}

		// Step 3: Client codegen for every configured client target
		for _, client := range clients {
			clientReq, clientProtos, err := selectClientProtos(req, protoFiles, client)
			if err != nil {
				printErr("Client "+client.Name, err.Error())
				return err
			}
			switch client.Lang {
			case "ts":
				if err := os.MkdirAll(client.Out, 0755); err != nil {
					return err
				}
				tsPlugin, err := findTsProtoPlugin(client.Out, projectDir, client.Dir)
				if err != nil {
					printErr("Client "+client.Name+" (ts)", err.Error())
					return err
				}
				tsParam := mergePluginOptions([]string{
					"outputServices=default",
					"esModuleInterop=true",
					"useOptionals=messages",
					"outputJsonMethods=false",
					"addGrpcMetadata=true",
					"metadataType=t:RpcCallOptions@@gapp/client",
				}, client.Options)
				tsResp, err := codegen.RunPlugin(codegen.StripStreamingMethods(clientReq), tsPlugin, tsParam)
				if err != nil {
					printErr("Client "+client.Name+" (ts)", err.Error())
					return fmt.Errorf("TypeScript codegen failed for %s: %w", client.Name, err)
				}
				tsWritten, err := codegen.WriteResponse(tsResp, client.Out)
				if err != nil {
					printErr("Client "+client.Name+" (ts)", err.Error())
					return fmt.Errorf("writing TypeScript output for %s: %w", client.Name, err)
				}

				preloadTS := codegen.GeneratePreloadTS(clientReq, clientProtos...)
				if _, err := codegen.WriteFileIfChanged(filepath.Join(client.Out, "preload.ts"), []byte(preloadTS)); err != nil {
					printErr("Client "+client.Name+" preload decoders", err.Error())
					return fmt.Errorf("writing preload.ts: %w", err)
				}

				tsKeep := make(map[string]struct{}, len(tsWritten)+1)
				for _, f := range tsWritten {
					tsKeep[filepath.ToSlash(f)] = struct{}{}
				}
				tsKeep["preload.ts"] = struct{}{}
				_ = codegen.CleanStaleGenerated(client.Out, []string{".ts"}, tsKeep)
				printOK(fmt.Sprintf("Client %s (ts) → %s", client.Name, client.Out))

			case "swift":
				if err := os.MkdirAll(client.Out, 0755); err != nil {
					return err
				}
				swiftPlugin, err := exec.LookPath("protoc-gen-swift")
				if err != nil {
					printErr("Client "+client.Name+" (swift)", "protoc-gen-swift not found (install: brew install swift-protobuf)")
					return fmt.Errorf("protoc-gen-swift not found: %w", err)
				}
				swiftParam := mergePluginOptions([]string{"Visibility=Public"}, client.Options)
				swiftResp, err := codegen.RunPlugin(clientReq, swiftPlugin, swiftParam)
				if err != nil {
					printErr("Client "+client.Name+" (swift)", err.Error())
					return fmt.Errorf("Swift codegen failed for %s: %w", client.Name, err)
				}
				swiftWritten, err := codegen.WriteResponse(swiftResp, client.Out)
				if err != nil {
					printErr("Client "+client.Name+" (swift)", err.Error())
					return fmt.Errorf("writing Swift output for %s: %w", client.Name, err)
				}
				svcSwift, err := codegen.GenerateSwiftService(clientReq, clientProtos, codegen.SwiftOptions{
					Visibility:     codegen.ParseSwiftVisibility(swiftParam),
					IdentityFields: client.IdentityFields,
				})
				if err != nil {
					err = fmt.Errorf("clients.%s.%w", client.Name, err)
					printErr("Client "+client.Name+" service codegen", err.Error())
					return err
				}
				if _, err := codegen.WriteFileIfChanged(filepath.Join(client.Out, "GappService.swift"), []byte(svcSwift)); err != nil {
					printErr("Client "+client.Name+" service codegen", err.Error())
					return err
				}
				swiftKeep := make(map[string]struct{}, len(swiftWritten)+1)
				for _, f := range swiftWritten {
					swiftKeep[filepath.ToSlash(f)] = struct{}{}
				}
				swiftKeep["GappService.swift"] = struct{}{}
				_ = codegen.CleanStaleGenerated(client.Out, []string{".swift"}, swiftKeep)
				printOK(fmt.Sprintf("Client %s (swift) → %s", client.Name, client.Out))

			case "kotlin":
				if err := os.MkdirAll(client.Out, 0755); err != nil {
					return err
				}
				svcKt := codegen.GenerateKotlinService(clientReq, clientProtos, codegen.KotlinOptions{
					Package: client.Package,
				})
				if _, err := codegen.WriteFileIfChanged(filepath.Join(client.Out, "GappService.kt"), []byte(svcKt)); err != nil {
					printErr("Client "+client.Name+" (kotlin)", err.Error())
					return err
				}
				printOK(fmt.Sprintf("Client %s (kotlin) → %s", client.Name, client.Out))
			}
		}
	}

	// Step 4: Scan TypeScript client route directories and emit server preload routes file
	if preloadOut != "" && *clientFlag == "" {
		var routeDirs []string
		if setFlags["routes-dir"] {
			if *routesDirFlag != "" {
				routeDirs = []string{*routesDirFlag}
			}
		} else {
			routeDirs = layout.routeDirs()
		}

		var routes []codegen.RoutePreload
		var globals []codegen.RpcSpec
		routeOwner := make(map[string]string)
		seenGlobals := make(map[string]struct{})
		for _, rd := range routeDirs {
			if _, err := os.Stat(rd); err != nil {
				continue
			}
			r, g, err := codegen.ScanPreloads(rd)
			if err != nil {
				printErr("Preload config", err.Error())
				return fmt.Errorf("preload config generation failed (%s): %w", rd, err)
			}
			for _, rp := range r {
				if prev, dup := routeOwner[rp.Path]; dup && prev != rd {
					err := fmt.Errorf("duplicate preload route pattern %q across %s and %s (set \"routes\": \"\" on a client in gapp.json to opt out)", rp.Path, prev, rd)
					printErr("Preload config", err.Error())
					return err
				}
				routeOwner[rp.Path] = rd
				routes = append(routes, rp)
			}
			for _, gs := range g {
				key := canonicalRpcSpecKey(gs)
				if _, dup := seenGlobals[key]; dup {
					continue
				}
				seenGlobals[key] = struct{}{}
				globals = append(globals, gs)
			}
		}

		var outCode string
		if serverLang == "rust" {
			outCode = codegen.GeneratePreloadRust(routes, globals...)
		} else {
			pkgName := filepath.Base(filepath.Dir(preloadOut))
			outCode = codegen.GeneratePreloadGo(routes, pkgName, globals...)
		}

		changed, err := codegen.WriteFileIfChanged(preloadOut, []byte(outCode))
		if err != nil {
			printErr("Preload config", err.Error())
			return fmt.Errorf("writing preload config: %w", err)
		}
		switch {
		case !changed:
			printOK("Preload config unchanged")
		case len(routes) == 0 && len(globals) == 0:
			printOK("Preload config → " + preloadOut + " (no preloaded routes)")
		default:
			printOK("Preload config → " + preloadOut)
		}
	}

	return nil
}

// selectClientProtos narrows a client's codegen request to `client.Protos` plus transitive local imports.
func selectClientProtos(req *pluginpb.CodeGeneratorRequest, allProtos []string, client resolvedClient) (*pluginpb.CodeGeneratorRequest, []string, error) {
	if len(client.Protos) == 0 {
		return req, allProtos, nil
	}
	localSet := make(map[string]bool, len(allProtos))
	for _, p := range allProtos {
		localSet[p] = true
	}
	byName := make(map[string]*descriptorpb.FileDescriptorProto, len(req.ProtoFile))
	for _, fd := range req.ProtoFile {
		byName[fd.GetName()] = fd
	}

	visited := make(map[string]bool)
	var selected []string
	var visit func(name string)
	visit = func(name string) {
		if visited[name] || !localSet[name] {
			return
		}
		visited[name] = true
		if fd := byName[name]; fd != nil {
			for _, dep := range fd.Dependency {
				visit(dep)
			}
		}
		selected = append(selected, name)
	}
	for _, raw := range client.Protos {
		p := filepath.ToSlash(raw)
		if !localSet[p] {
			return nil, nil, fmt.Errorf("clients.%s.protos: proto file %q not found", client.Name, raw)
		}
		visit(p)
	}
	slices.Sort(selected)
	return &pluginpb.CodeGeneratorRequest{
		FileToGenerate: selected,
		ProtoFile:      req.ProtoFile,
	}, selected, nil
}

func canonicalRpcSpecKey(s codegen.RpcSpec) string {
	var b strings.Builder
	b.WriteString(s.Method)
	if s.Inline {
		b.WriteString("|inline")
	}
	if len(s.Params) > 0 {
		keys := make([]string, 0, len(s.Params))
		for k := range s.Params {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			b.WriteByte('|')
			b.WriteString(k)
			b.WriteByte('=')
			b.WriteString(s.Params[k])
		}
	}
	return b.String()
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

	return "", fmt.Errorf("protoc-gen-ts_proto not found; run 'npm install' in your TypeScript client directory or install ts-proto")
}
