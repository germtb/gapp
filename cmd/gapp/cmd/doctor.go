package cmd

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/germtb/gapp/cmd/gapp/internal/codegen"
)

// RunDoctor inspects a gapp project for config, toolchain, preload, generated-file staleness, and version mismatches.
func RunDoctor(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	projectFlag := fs.String("project", ".", "Project root directory (reads gapp.json if present)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	issues := 0
	warnings := 0
	fail := func(label, msg string) {
		printErr(label, msg)
		issues++
	}
	warn := func(label, msg string) {
		printWarn(label + ": " + msg)
		warnings++
	}

	// 1. Validate gapp.json / project layout
	layout, err := loadProjectLayout(*projectFlag)
	if err != nil {
		fail("Config", err.Error())
		return fmt.Errorf("doctor found %d issue(s)", issues)
	}
	printOK(fmt.Sprintf("Config (%s server, %d client(s))", layout.Server.Lang, len(layout.Clients)))

	// 2. Check server toolchain
	switch layout.Server.Lang {
	case "go":
		if _, err := exec.LookPath("go"); err != nil {
			fail("Toolchain", "go not found on PATH")
		} else {
			printOK("Toolchain (go)")
		}
	case "rust":
		if _, err := exec.LookPath("cargo"); err != nil {
			fail("Toolchain", "cargo not found on PATH")
		} else {
			printOK("Toolchain (cargo)")
		}
	}

	// 3. Compile proto/ & validate services
	protoDir := layout.Proto
	var protoFiles []string
	if info, err := os.Stat(layout.Proto); err != nil {
		fail("Proto", fmt.Sprintf("path not found: %s", layout.Proto))
	} else if info.IsDir() {
		protoFiles, err = codegen.FindProtoFiles(protoDir)
		if err != nil {
			fail("Proto", err.Error())
		} else if len(protoFiles) == 0 {
			fail("Proto", "no .proto files found in "+protoDir)
		}
	} else {
		protoDir = filepath.Dir(layout.Proto)
		protoFiles = []string{filepath.Base(layout.Proto)}
	}

	declaredUnary := make(map[string]bool)
	if len(protoFiles) > 0 {
		req, err := codegen.CompileProtos(protoDir, protoFiles)
		if err != nil {
			fail("Proto", err.Error())
		} else if err := codegen.ValidateServices(req, protoFiles); err != nil {
			fail("Proto", err.Error())
		} else {
			printOK(fmt.Sprintf("Proto (%d file(s), valid services)", len(protoFiles)))
			targetSet := make(map[string]bool, len(protoFiles))
			for _, f := range protoFiles {
				targetSet[f] = true
			}
			for _, fd := range req.ProtoFile {
				if !targetSet[fd.GetName()] {
					continue
				}
				for _, svc := range fd.Service {
					for _, m := range svc.Method {
						if !m.GetClientStreaming() && !m.GetServerStreaming() {
							declaredUnary[svc.GetName()+"/"+m.GetName()] = true
						}
					}
				}
			}

			// 4. Check staleness of server generated service bindings
			if layout.Server.Out != "" {
				switch layout.Server.Lang {
				case "go":
					goPkg := filepath.Base(layout.Server.Out)
					for _, pf := range protoFiles {
						want := codegen.GenerateServiceGo(req, pf, goPkg)
						if want == "" {
							continue
						}
						name := strings.TrimSuffix(filepath.Base(pf), ".proto") + "_gapp.pb.go"
						checkStale(filepath.Join(layout.Server.Out, name), []byte(want), warn)
					}
				case "rust":
					want := codegen.GenerateRustService(req, protoFiles, codegen.RustOptions{
						ExternPaths: layout.Server.ExternPaths,
					})
					checkStale(filepath.Join(layout.Server.Out, "service.rs"), []byte(want), warn)
				}
			}

			// 5. Check each client toolchain & generated file staleness
			for _, c := range layout.Clients {
				clientReq, clientProtos, err := selectClientProtos(req, protoFiles, c)
				if err != nil {
					fail("Client "+c.Name, err.Error())
					continue
				}
				switch c.Lang {
				case "ts":
					if _, err := findTsProtoPlugin(c.Out, layout.ProjectDir, c.Dir); err != nil {
						fail("Client "+c.Name+" (ts)", err.Error())
					} else {
						printOK("Client " + c.Name + " plugin (protoc-gen-ts_proto)")
					}
					want := codegen.GeneratePreloadTS(clientReq, clientProtos...)
					checkStale(filepath.Join(c.Out, "preload.ts"), []byte(want), warn)
				case "swift":
					if _, err := exec.LookPath("protoc-gen-swift"); err != nil {
						fail("Client "+c.Name+" (swift)", "protoc-gen-swift not found (brew install swift-protobuf)")
					} else {
						printOK("Client " + c.Name + " plugin (protoc-gen-swift)")
					}
					swiftParam := mergePluginOptions([]string{"Visibility=Public"}, c.Options)
					want, err := codegen.GenerateSwiftService(clientReq, clientProtos, codegen.SwiftOptions{
						Visibility:     codegen.ParseSwiftVisibility(swiftParam),
						IdentityFields: c.IdentityFields,
					})
					if err != nil {
						fail("Client "+c.Name+" (swift)", err.Error())
					} else {
						checkStale(filepath.Join(c.Out, "GappService.swift"), []byte(want), warn)
					}
				case "kotlin":
					hasGradle := false
					if c.Dir != "" && fileExists(filepath.Join(c.Dir, "gradlew")) {
						hasGradle = true
					} else if _, err := exec.LookPath("gradle"); err == nil {
						hasGradle = true
					}
					if !hasGradle {
						warn("Client "+c.Name+" (kotlin)", "neither gradlew nor gradle found on PATH")
					} else {
						printOK("Client " + c.Name + " toolchain (gradle)")
					}
					want := codegen.GenerateKotlinService(clientReq, clientProtos, codegen.KotlinOptions{Package: c.Package})
					checkStale(filepath.Join(c.Out, "GappService.kt"), []byte(want), warn)
				}
			}
		}
	}

	// 6. Validate preload routes against declared proto RPCs + staleness
	routeDirs := layout.routeDirs()
	if len(routeDirs) > 0 {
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
				fail("Preloads", fmt.Sprintf("%s: %v", rd, err))
				continue
			}
			for _, rp := range r {
				if prev, dup := routeOwner[rp.Path]; dup && prev != rd {
					fail("Preloads", fmt.Sprintf("duplicate route %q across %s and %s", rp.Path, prev, rd))
				}
				routeOwner[rp.Path] = rd
				routes = append(routes, rp)
				for _, spec := range rp.Rpcs {
					if len(declaredUnary) > 0 && !declaredUnary[spec.Method] {
						fail("Preloads", fmt.Sprintf("route %q references unknown unary RPC %q", rp.Path, spec.Method))
					}
				}
			}
			for _, gs := range g {
				if len(declaredUnary) > 0 && !declaredUnary[gs.Method] {
					fail("Preloads", fmt.Sprintf("globalRpcs references unknown unary RPC %q", gs.Method))
				}
				key := gs.Method + "|" + fmt.Sprint(gs.Inline)
				if _, dup := seenGlobals[key]; !dup {
					seenGlobals[key] = struct{}{}
					globals = append(globals, gs)
				}
			}
		}
		if layout.Server.PreloadOut != "" {
			var want string
			if layout.Server.Lang == "rust" {
				want = codegen.GeneratePreloadRust(routes, globals...)
			} else {
				want = codegen.GeneratePreloadGo(routes, filepath.Base(filepath.Dir(layout.Server.PreloadOut)), globals...)
			}
			checkStale(layout.Server.PreloadOut, []byte(want), warn)
		}
	}

	// 7. Check gapp version alignment across server & client manifests
	versions := collectGappVersions(layout)
	if len(versions) > 0 {
		unique := make(map[string]bool)
		for _, v := range versions {
			unique[v] = true
		}
		if len(unique) > 1 {
			var parts []string
			for k, v := range versions {
				parts = append(parts, fmt.Sprintf("%s=%s", k, v))
			}
			slices.Sort(parts)
			warn("Versions", "mismatched gapp versions ("+strings.Join(parts, ", ")+")")
		} else {
			for _, v := range versions {
				printOK("Versions aligned (" + v + ")")
				break
			}
		}
	}

	if issues > 0 {
		return fmt.Errorf("doctor found %d issue(s) and %d warning(s)", issues, warnings)
	}
	if warnings > 0 {
		printWarn(fmt.Sprintf("Doctor completed with %d warning(s)", warnings))
	} else {
		printOK("All checks passed")
	}
	return nil
}

func checkStale(path string, want []byte, warn func(label, msg string)) {
	got, err := os.ReadFile(path)
	if err != nil {
		warn("Generated file missing", path+" (run 'gapp codegen')")
		return
	}
	if !bytes.Equal(got, want) {
		warn("Generated file stale", path+" (run 'gapp codegen')")
	}
}

var (
	reGoModGapp  = regexp.MustCompile(`github\.com/germtb/gapp\s+v([0-9]+\.[0-9]+\.[0-9]+(?:-[^\s]+)?)`)
	reCargoGapp  = regexp.MustCompile(`gapp\s*=\s*\{[^}]*tag\s*=\s*"v?([0-9]+\.[0-9]+\.[0-9]+(?:-[^"]+)?)"`)
	reSwiftGapp  = regexp.MustCompile(`github\.com/germtb/gapp[^)]*(?:from|exact):\s*"v?([0-9]+\.[0-9]+\.[0-9]+(?:-[^"]+)?)"`)
	reKotlinGapp = regexp.MustCompile(`com\.github\.germtb:gapp:v?([0-9]+\.[0-9]+\.[0-9]+(?:-[^"')]+)?)`)
)

func collectGappVersions(layout resolvedLayout) map[string]string {
	found := make(map[string]string)
	if layout.Server.Dir != "" {
		if b, err := os.ReadFile(filepath.Join(layout.Server.Dir, "go.mod")); err == nil {
			if m := reGoModGapp.FindSubmatch(b); len(m) == 2 {
				found["go.mod"] = string(m[1])
			}
		}
		if b, err := os.ReadFile(filepath.Join(layout.Server.Dir, "Cargo.toml")); err == nil {
			if m := reCargoGapp.FindSubmatch(b); len(m) == 2 {
				found["Cargo.toml"] = string(m[1])
			}
		}
	}
	for _, c := range layout.Clients {
		if c.Dir == "" {
			continue
		}
		switch c.Lang {
		case "ts":
			if b, err := os.ReadFile(filepath.Join(c.Dir, "package.json")); err == nil {
				var pkg struct {
					Dependencies map[string]string `json:"dependencies"`
				}
				if json.Unmarshal(b, &pkg) == nil {
					for _, dep := range []string{"@gapp/client", "@gapp/react"} {
						if raw := strings.TrimLeft(pkg.Dependencies[dep], "^~"); raw != "" && !strings.HasPrefix(raw, "file:") {
							found[c.Name+":"+dep] = raw
						}
					}
				}
			}
		case "swift":
			if b, err := os.ReadFile(filepath.Join(c.Dir, "Package.swift")); err == nil {
				if m := reSwiftGapp.FindSubmatch(b); len(m) == 2 {
					found[c.Name+":Package.swift"] = string(m[1])
				}
			}
		case "kotlin":
			if b, err := os.ReadFile(filepath.Join(c.Dir, "build.gradle.kts")); err == nil {
				if m := reKotlinGapp.FindSubmatch(b); len(m) == 2 {
					found[c.Name+":build.gradle.kts"] = string(m[1])
				}
			}
		}
	}
	return found
}
