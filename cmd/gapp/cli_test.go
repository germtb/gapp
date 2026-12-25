package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/germtb/gapp/cmd/gapp/cmd"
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

func TestCodegenMultiClientGappJsonAndStrictUnknownFields(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "server", "generated"), 0755)
	_ = os.MkdirAll(filepath.Join(dir, "web", "src", "routes"), 0755)
	_ = os.MkdirAll(filepath.Join(dir, "admin", "src", "routes"), 0755)
	_ = os.WriteFile(filepath.Join(dir, "web", "src", "routes", "index.ts"), []byte(`
export const router = new Router([
  { path: "/posts/:slug", factory: () => ({ rpcs: [{ method: "app.Posts/GetPost", params: { slug: ":slug" } }] }) },
], { globalRpcs: [{ method: "app.Account/GetMe", preload: "inline" }] });
`), 0644)
	_ = os.WriteFile(filepath.Join(dir, "admin", "src", "routes", "index.ts"), []byte(`
export const router = new Router([
  { path: "/admin", factory: () => ({ rpcs: [{ method: "app.Admin/Stats" }] }) },
], { globalRpcs: [{ method: "app.Account/GetMe", preload: "inline" }] });
`), 0644)
	_ = os.MkdirAll(filepath.Join(dir, "sdk", "src", "routes"), 0755)
	_ = os.WriteFile(filepath.Join(dir, "sdk", "src", "routes", "index.ts"), []byte(`
export const routes = [{ path: "/posts/:slug", rpcs: [{ method: "app.Sdk/Shadow" }] }];
`), 0644)
	_ = os.WriteFile(filepath.Join(dir, "gapp.json"), []byte(`{
  "proto": "proto",
  "server": { "lang": "go", "dir": "server" },
  "clients": {
    "web": { "lang": "ts", "dir": "web" },
    "admin": { "lang": "ts", "dir": "admin" },
    "sdk": { "lang": "ts", "dir": "sdk", "routes": "" },
    "ios": { "lang": "swift", "out": "ios/App/Generated" }
  }
}`), 0644)

	if err := cmd.RunCodegen([]string{"--project", dir, "--preload-only"}); err != nil {
		t.Fatalf("RunCodegen --preload-only failed: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "server", "generated", "preload_routes.go"))
	if err != nil {
		t.Fatal(err)
	}
	out := string(raw)
	if strings.Count(out, `{Method: "app.Account/GetMe", Params: nil, Inline: true}`) != 1 {
		t.Fatalf("expected deduplicated global GetMe, got:\n%s", out)
	}
	if strings.Contains(out, "app.Sdk/Shadow") {
		t.Fatalf("opted-out sdk client routes should not be scanned:\n%s", out)
	}
	for _, want := range []string{`Pattern: "/posts/:slug"`, `Pattern: "/admin"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("generated preload_routes.go missing %q:\n%s", want, out)
		}
	}

	// Colliding route patterns across two active TS clients must error cleanly
	_ = os.WriteFile(filepath.Join(dir, "gapp.json"), []byte(`{
  "proto": "proto",
  "server": { "lang": "go", "dir": "server" },
  "clients": {
    "web": { "lang": "ts", "dir": "web" },
    "sdk": { "lang": "ts", "dir": "sdk" }
  }
}`), 0644)
	if err := cmd.RunCodegen([]string{"--project", dir, "--preload-only"}); err == nil || !strings.Contains(err.Error(), "duplicate preload route pattern") {
		t.Fatalf("expected duplicate route collision error, got: %v", err)
	}

	// Legacy flat keys must be rejected cleanly by strict decoding
	badDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(badDir, "gapp.json"), []byte(`{"client":"web"}`), 0644)
	if err := cmd.RunCodegen([]string{"--project", badDir, "--preload-only"}); err == nil {
		t.Fatalf("expected unknown legacy field \"client\" to fail parsing")
	}
}

func TestGeneratePreloadTSExportsDecodersAndReadInline(t *testing.T) {
	dir := t.TempDir()
	protoContent := `syntax = "proto3";
package app.greet;
message HelloReq { string name = 1; }
message HelloResp { string message = 1; }
service Greeter { rpc SayHello(HelloReq) returns (HelloResp); }
`
	_ = os.WriteFile(filepath.Join(dir, "greet.proto"), []byte(protoContent), 0644)
	req, err := codegen.CompileProtos(dir, []string{"greet.proto"})
	if err != nil {
		t.Fatal(err)
	}
	ts := codegen.GeneratePreloadTS(req, "greet.proto")
	for _, want := range []string{
		"export const requestDecoders: DecoderMap",
		"export const responseDecoders: DecoderMap",
		"export function readInline(",
		"export function hydrate(",
	} {
		if !strings.Contains(ts, want) {
			t.Fatalf("generated preload.ts missing %q:\n%s", want, ts)
		}
	}
}

func TestRunCallCurlStyleFlagsAndTrailingRpcPath(t *testing.T) {
	dir := t.TempDir()
	protoDir := filepath.Join(dir, "proto")
	_ = os.MkdirAll(protoDir, 0755)
	_ = os.WriteFile(filepath.Join(protoDir, "greet.proto"), []byte(`syntax = "proto3";
package app.greet;
message HelloReq { string name = 1; }
message HelloResp { string message = 1; }
service Greeter { rpc SayHello(HelloReq) returns (HelloResp); }
`), 0644)

	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		// Echo protobuf bytes back: HelloReq field 1 (string) has the exact same wire format as HelloResp field 1 (string)!
		w.Header().Set("Content-Type", "application/x-protobuf")
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	// Capture stdout from RunCall
	oldStdout := os.Stdout
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = pw
	callErr := cmd.RunCall([]string{
		srv.URL + "/rpc/",
		"app.greet.Greeter/SayHello",
		`{"name":"world"}`,
		"-H", "Authorization: Bearer tok-123",
		"--proto", protoDir,
	})
	_ = pw.Close()
	os.Stdout = oldStdout
	outBytes, _ := io.ReadAll(pr)

	if callErr != nil {
		t.Fatalf("RunCall failed: %v", callErr)
	}
	if gotPath != "/rpc/app.greet.Greeter/SayHello" {
		t.Fatalf("got path %q, want /rpc/app.greet.Greeter/SayHello", gotPath)
	}
	if gotAuth != "Bearer tok-123" {
		t.Fatalf("got auth %q, want Bearer tok-123", gotAuth)
	}
	var decoded map[string]string
	if err := json.Unmarshal(outBytes, &decoded); err != nil || decoded["message"] != "world" {
		t.Fatalf("unexpected stdout JSON (%v):\n%s", err, string(outBytes))
	}
}
