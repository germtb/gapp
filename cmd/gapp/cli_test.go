package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/germtb/gapp/cmd/gapp/internal/codegen"
	"github.com/germtb/gapp/cmd/gapp/scaffold"
)

func TestInitGeneratesReactProject(t *testing.T) {
	dir := t.TempDir()
	projectDir := filepath.Join(dir, "test-app")

	config := scaffold.ProjectConfig{
		Name:      "test-app",
		Module:    "test-app",
		Framework: scaffold.FrameworkReact,
	}

	files, err := scaffold.Generate(config, projectDir)
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("No files generated")
	}

	expectedFiles := []string{
		"proto/service.proto",
		"server/go.mod",
		"server/main.go",
		"Dockerfile",
		"client/package.json",
		"client/tsconfig.json",
		"client/vite.config.ts",
		"client/index.html",
		"client/src/main.tsx",
		"client/src/rpc.ts",
		"client/src/rpcTypes.ts",
		"client/src/stores/ItemStore.ts",
		"client/src/routes/HomeRoute.tsx",
	}
	for _, f := range expectedFiles {
		if _, err := os.Stat(filepath.Join(projectDir, f)); os.IsNotExist(err) {
			t.Errorf("Expected file not found: %s", f)
		}
	}

	protoContent, _ := os.ReadFile(filepath.Join(projectDir, "proto/service.proto"))
	if !strings.Contains(string(protoContent), "package test_app;") {
		t.Error("Proto file does not contain sanitized package name")
	}

	pkgContent, _ := os.ReadFile(filepath.Join(projectDir, "client/package.json"))
	if !strings.Contains(string(pkgContent), `"@gapp/react"`) {
		t.Error("React package.json should contain @gapp/react")
	}
	if strings.Contains(string(pkgContent), `"rxjs"`) {
		t.Error("React package.json should not contain rxjs")
	}
}

func TestInitGeneratesVanillaProject(t *testing.T) {
	dir := t.TempDir()
	projectDir := filepath.Join(dir, "testapp")

	_, err := scaffold.Generate(scaffold.ProjectConfig{
		Name:      "testapp",
		Module:    "testapp",
		Framework: scaffold.FrameworkVanilla,
	}, projectDir)
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}

	for _, f := range []string{"client/src/main.ts", "client/src/routes/HomeRoute.ts"} {
		if _, err := os.Stat(filepath.Join(projectDir, f)); os.IsNotExist(err) {
			t.Errorf("Expected vanilla file not found: %s", f)
		}
	}
	for _, f := range []string{"client/src/main.tsx", "client/src/routes/HomeRoute.tsx"} {
		if _, err := os.Stat(filepath.Join(projectDir, f)); err == nil {
			t.Errorf("React file should not exist in vanilla project: %s", f)
		}
	}

	pkgContent, _ := os.ReadFile(filepath.Join(projectDir, "client/package.json"))
	if strings.Contains(string(pkgContent), `"react"`) || strings.Contains(string(pkgContent), `"rxjs"`) {
		t.Error("Vanilla package.json should not contain react or rxjs")
	}
}

func TestScaffoldedServerCodegenAndGoBuild(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	projectDir := filepath.Join(dir, "testapp")
	_, err = scaffold.Generate(scaffold.ProjectConfig{
		Name:           "testapp",
		Module:         "testapp",
		Framework:      scaffold.FrameworkReact,
		GappServerPath: repoRoot,
	}, projectDir)
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}

	req, err := codegen.CompileProto(filepath.Join(projectDir, "proto"), "service.proto")
	if err != nil {
		t.Fatalf("CompileProto failed: %v", err)
	}

	goOut := filepath.Join(projectDir, "server", "generated")
	goResp, err := codegen.RunGoPlugin(req, "paths=source_relative")
	if err != nil {
		t.Fatalf("RunGoPlugin failed: %v", err)
	}
	if _, err := codegen.WriteResponse(goResp, goOut); err != nil {
		t.Fatalf("WriteResponse failed: %v", err)
	}
	svcGo := codegen.GenerateServiceGo(req, "service.proto", "generated")
	if err := os.WriteFile(filepath.Join(goOut, "service_gapp.pb.go"), []byte(svcGo), 0644); err != nil {
		t.Fatal(err)
	}

	routes, err := codegen.ScanRoutes(filepath.Join(projectDir, "client", "src", "routes"))
	if err != nil {
		t.Fatalf("ScanRoutes failed: %v", err)
	}
	preloadGo := codegen.GeneratePreloadGo(routes, "generated")
	if err := os.WriteFile(filepath.Join(goOut, "preload_routes.go"), []byte(preloadGo), 0644); err != nil {
		t.Fatal(err)
	}

	// Verify the generated Go server actually compiles against local github.com/germtb/gapp
	tidy := exec.Command("go", "mod", "tidy")
	tidy.Dir = filepath.Join(projectDir, "server")
	if out, err := tidy.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy failed: %v\n%s", err, out)
	}

	build := exec.Command("go", "build", ".")
	build.Dir = filepath.Join(projectDir, "server")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("scaffolded server go build failed: %v\n%s", err, out)
	}
}

func TestCodegenHashDirInvalidatesOnImportedProto(t *testing.T) {
	dir := t.TempDir()
	protoDir := filepath.Join(dir, "proto")
	_ = os.MkdirAll(protoDir, 0755)
	_ = os.WriteFile(filepath.Join(protoDir, "service.proto"), []byte(`syntax = "proto3";`), 0644)
	_ = os.WriteFile(filepath.Join(protoDir, "types.proto"), []byte(`syntax = "proto3";`), 0644)

	h1, err := codegen.HashProtoDir(protoDir)
	if err != nil || h1 == "" {
		t.Fatalf("HashProtoDir failed: %v", err)
	}

	if err := codegen.WriteHash(dir, h1); err != nil {
		t.Fatal(err)
	}
	if got := codegen.ReadStoredHash(dir); got != h1 {
		t.Fatalf("ReadStoredHash = %q, want %q", got, h1)
	}

	_ = os.WriteFile(filepath.Join(protoDir, "types.proto"), []byte(`syntax = "proto3"; message Foo {}`), 0644)
	h2, err := codegen.HashProtoDir(protoDir)
	if err != nil {
		t.Fatal(err)
	}
	if h2 == h1 {
		t.Error("HashProtoDir should change when any .proto file in protoDir changes")
	}
}
