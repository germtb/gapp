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
	"time"

	"github.com/germtb/gapp/cmd/gapp/cmd"
	"github.com/germtb/gapp/cmd/gapp/internal/codegen"
	"github.com/germtb/gapp/cmd/gapp/scaffold"
)

func TestInitGeneratesReactProject(t *testing.T) {
	dir := t.TempDir()
	projectDir := filepath.Join(dir, "test-app")

	config := scaffold.ProjectConfig{
		Name:    "test-app",
		Module:  "test-app",
		Clients: []scaffold.ClientSpec{{Kind: scaffold.ClientReact}},
	}

	files, metas, err := scaffold.Generate(config, projectDir)
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}
	if len(files) == 0 || len(metas) != 1 {
		t.Fatalf("unexpected generated files/metas: %d / %d", len(files), len(metas))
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
		"client/src/client.ts",
		"client/src/main.tsx",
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

	homeContent, _ := os.ReadFile(filepath.Join(projectDir, "client/src/routes/HomeRoute.tsx"))
	if !strings.Contains(string(homeContent), `"test_app.AppService/GetItems"`) {
		t.Errorf("HomeRoute.tsx should use canonical qualified method name:\n%s", string(homeContent))
	}

	pkgContent, _ := os.ReadFile(filepath.Join(projectDir, "client/package.json"))
	if !strings.Contains(string(pkgContent), `"@gapp/react"`) {
		t.Error("React package.json should contain @gapp/react")
	}
}

func TestInitGeneratesVanillaProject(t *testing.T) {
	dir := t.TempDir()
	projectDir := filepath.Join(dir, "testapp")

	_, _, err := scaffold.Generate(scaffold.ProjectConfig{
		Name:    "testapp",
		Module:  "testapp",
		Clients: []scaffold.ClientSpec{{Kind: scaffold.ClientVanilla}},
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
	if strings.Contains(string(pkgContent), `"react"`) {
		t.Error("Vanilla package.json should not contain react")
	}
}

func TestInitMultiClientReactAndIOSAndAddClient(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	// 1. Scaffold server + iOS only (no client/ dir, server-only Dockerfile)
	iosOnlyDir := filepath.Join(t.TempDir(), "mobile-app")
	_, metas, err := scaffold.Generate(scaffold.ProjectConfig{
		Name:          "mobile-app",
		Module:        "mobile-app",
		Server:        scaffold.ServerGo,
		Clients:       []scaffold.ClientSpec{{Kind: scaffold.ClientIOS}},
		GappSwiftPath: repoRoot,
	}, iosOnlyDir)
	if err != nil {
		t.Fatalf("Generate ios-only failed: %v", err)
	}
	if len(metas) != 1 || metas[0].Name != "ios" || metas[0].Out != "ios/Sources/App/Generated" {
		t.Fatalf("unexpected ios meta: %+v", metas)
	}
	for _, f := range []string{
		"ios/Package.swift",
		"ios/Sources/App/App.swift",
		"ios/Sources/App/AppModel.swift",
		"ios/Sources/App/ContentView.swift",
	} {
		if _, err := os.Stat(filepath.Join(iosOnlyDir, f)); err != nil {
			t.Fatalf("missing expected ios file %s: %v", f, err)
		}
	}
	if _, err := os.Stat(filepath.Join(iosOnlyDir, "client")); err == nil {
		t.Fatal("ios-only scaffold should not create client/ directory")
	}
	dockerfile, _ := os.ReadFile(filepath.Join(iosOnlyDir, "Dockerfile"))
	if strings.Contains(string(dockerfile), "client-builder") {
		t.Fatalf("ios-only Dockerfile should not include web client-builder stage:\n%s", string(dockerfile))
	}
	appModel, _ := os.ReadFile(filepath.Join(iosOnlyDir, "ios/Sources/App/AppModel.swift"))
	if !strings.Contains(string(appModel), "[MobileApp_Item]") {
		t.Fatalf("AppModel.swift missing expected SwiftProtoPrefix type:\n%s", string(appModel))
	}

	// 2. `gapp add client ios` on an existing React project updates gapp.json while preserving web
	existing := filepath.Join(t.TempDir(), "my-app")
	if _, _, err := scaffold.Generate(scaffold.ProjectConfig{
		Name:    "my-app",
		Module:  "my-app",
		Clients: []scaffold.ClientSpec{{Kind: scaffold.ClientReact}},
	}, existing); err != nil {
		t.Fatal(err)
	}
	if err := cmd.RunAdd([]string{"client", "ios", "--project", existing, "--no-install"}); err != nil {
		t.Fatalf("gapp add client ios failed: %v", err)
	}
	cfgRaw, err := os.ReadFile(filepath.Join(existing, "gapp.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cfgRaw), `"web"`) || !strings.Contains(string(cfgRaw), `"ios"`) || !strings.Contains(string(cfgRaw), `"ios/Sources/App/Generated"`) {
		t.Fatalf("unexpected gapp.json after add client ios:\n%s", string(cfgRaw))
	}
	// Duplicate client name must fail cleanly
	if err := cmd.RunAdd([]string{"client", "ios", "--project", existing, "--no-install"}); err == nil {
		t.Fatal("expected duplicate client error on second add client ios")
	}

	// 3. `gapp add client react --name admin --dir admin` on a custom-proto project (no service.proto)
	custom := filepath.Join(t.TempDir(), "custom-app")
	_ = os.MkdirAll(filepath.Join(custom, "proto"), 0755)
	_ = os.MkdirAll(filepath.Join(custom, "server"), 0755)
	_ = os.WriteFile(filepath.Join(custom, "proto", "tasks.proto"), []byte(`syntax = "proto3"; package tasks;`), 0644)
	if err := cmd.RunAdd([]string{"client", "react", "--name", "admin", "--dir", "admin", "--project", custom, "--no-install"}); err != nil {
		t.Fatalf("gapp add client react --name admin failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(custom, "admin", "src", "stores", "ItemStore.ts")); err == nil {
		t.Fatal("custom-proto add client should not generate starter ItemStore.ts referencing nonexistent service.proto")
	}
	adminMain, _ := os.ReadFile(filepath.Join(custom, "admin", "src", "main.tsx"))
	if strings.Contains(string(adminMain), "ItemStore") {
		t.Fatalf("custom-proto admin/src/main.tsx should not import ItemStore:\n%s", string(adminMain))
	}
}

func TestScaffoldedServerCodegenAndGoBuild(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	projectDir := filepath.Join(dir, "testapp")
	_, _, err = scaffold.Generate(scaffold.ProjectConfig{
		Name:           "testapp",
		Module:         "testapp",
		Clients:        []scaffold.ClientSpec{{Kind: scaffold.ClientReact}},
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
  "$schema": "https://raw.githubusercontent.com/germtb/gapp/main/gapp.schema.json",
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
message Router { string id = 1; }
service Greeter { rpc SayHello(HelloReq) returns (Router); }
`
	_ = os.WriteFile(filepath.Join(dir, "greet.proto"), []byte(protoContent), 0644)
	req, err := codegen.CompileProtos(dir, []string{"greet.proto"})
	if err != nil {
		t.Fatal(err)
	}
	ts := codegen.GeneratePreloadTS(req, "greet.proto")
	for _, want := range []string{
		"Router as Router_1,",
		"Router_1.decode(bytes)",
		"export function createClient(",
		"abstract class ClientStore<State, RpcResult = any, Action = never, RpcRequest = any> extends BaseStore<State, RpcResult, Action, RpcRequest>",
		`"app.greet.Greeter": createRpcProxy(new GreeterClientImpl(transport), { registry }),`,
		`Greeter: serviceClients["app.greet.Greeter"],`,
		"export const requestDecoders: DecoderMap",
		"export const responseDecoders: DecoderMap",
		"export function createRouter<Metadata>(",
		"export function readInline(",
		"export function hydrate(",
		"return { Store: ClientStore, registry, transport, rpc, [CLIENT_SERVICES]: serviceClients };",
	} {
		if !strings.Contains(ts, want) {
			t.Fatalf("generated preload.ts missing %q:\n%s", want, ts)
		}
	}
	if strings.Contains(ts, "export function configure") {
		t.Fatalf("generated preload.ts should not export global configure():\n%s", ts)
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

func TestWatchCodegenFilesSingleRouteFile(t *testing.T) {
	dir := t.TempDir()
	protoDir := filepath.Join(dir, "proto")
	srcDir := filepath.Join(dir, "web", "src")
	_ = os.MkdirAll(protoDir, 0755)
	_ = os.MkdirAll(srcDir, 0755)
	preloadsFile := filepath.Join(srcDir, "preloads.ts")
	_ = os.WriteFile(preloadsFile, []byte("export const preloadRoutes = [];\n"), 0644)

	triggered := make(chan struct{}, 1)
	w, err := cmd.WatchCodegenFiles(protoDir, []string{preloadsFile}, filepath.Join(dir, "gapp.json"), 20*time.Millisecond, func() {
		select {
		case triggered <- struct{}{}:
		default:
		}
	})
	if err != nil {
		t.Fatalf("WatchCodegenFiles failed: %v", err)
	}
	defer w.Close()

	if err := os.WriteFile(preloadsFile, []byte("export const preloadRoutes = [{ path: '/', rpcs: [] }];\n"), 0644); err != nil {
		t.Fatal(err)
	}
	select {
	case <-triggered:
	case <-time.After(2 * time.Second):
		t.Fatal("editing single-file routes target did not trigger WatchCodegenFiles")
	}
}

func TestCodegenClientProtosSubsetWithTransitiveImports(t *testing.T) {
	dir := t.TempDir()
	protoDir := filepath.Join(dir, "proto")
	webDir := filepath.Join(dir, "web")
	_ = os.MkdirAll(protoDir, 0755)
	_ = os.MkdirAll(filepath.Join(dir, "server", "generated"), 0755)
	_ = os.MkdirAll(filepath.Join(webDir, "src", "generated"), 0755)

	// Locate protoc-gen-ts_proto from docs/client/node_modules (or PATH); skip TS plugin execution in Go-only CI
	repoRoot, _ := filepath.Abs(filepath.Join("..", ".."))
	docsNodeMods := filepath.Join(repoRoot, "docs", "client", "node_modules")
	if _, err := os.Stat(filepath.Join(docsNodeMods, ".bin", "protoc-gen-ts_proto")); err == nil {
		_ = os.Symlink(docsNodeMods, filepath.Join(webDir, "node_modules"))
	} else if _, err := exec.LookPath("protoc-gen-ts_proto"); err != nil {
		t.Skip("protoc-gen-ts_proto not installed")
	}

	_ = os.WriteFile(filepath.Join(protoDir, "models.proto"), []byte(`syntax = "proto3";
package app;
option go_package = "./generated";
message Task { string id = 1; }
`), 0644)
	_ = os.WriteFile(filepath.Join(protoDir, "tasks.proto"), []byte(`syntax = "proto3";
package app;
option go_package = "./generated";
import "models.proto";
message Empty {}
service Tasks { rpc GetTask(Empty) returns (Task); }
`), 0644)
	_ = os.WriteFile(filepath.Join(protoDir, "admin.proto"), []byte(`syntax = "proto3";
package app;
option go_package = "./generated";
message AdminReq {}
message AdminResp {}
service Admin { rpc GetStats(AdminReq) returns (AdminResp); }
`), 0644)

	_ = os.WriteFile(filepath.Join(dir, "gapp.json"), []byte(`{
  "proto": "proto",
  "server": { "lang": "go", "dir": "server" },
  "clients": {
    "web": { "lang": "ts", "dir": "web", "protos": ["tasks.proto"] }
  }
}`), 0644)

	if err := cmd.RunCodegen([]string{"--project", dir}); err != nil {
		t.Fatalf("RunCodegen failed: %v", err)
	}

	// web must have tasks.ts + transitive models.ts, and must NOT have admin.ts or Admin in preload.ts
	if _, err := os.Stat(filepath.Join(webDir, "src", "generated", "tasks.ts")); err != nil {
		t.Fatalf("expected tasks.ts: %v", err)
	}
	if _, err := os.Stat(filepath.Join(webDir, "src", "generated", "models.ts")); err != nil {
		t.Fatalf("expected transitive models.ts: %v", err)
	}
	if _, err := os.Stat(filepath.Join(webDir, "src", "generated", "admin.ts")); err == nil {
		t.Fatal("admin.ts should not be generated when clients.web.protos excludes admin.proto")
	}
	preloadRaw, _ := os.ReadFile(filepath.Join(webDir, "src", "generated", "preload.ts"))
	if strings.Contains(string(preloadRaw), "Admin") || !strings.Contains(string(preloadRaw), "app.Tasks/GetTask") {
		t.Fatalf("unexpected web preload.ts:\n%s", string(preloadRaw))
	}
}

func TestCodegenStreamingRPCsAcrossAllTargetsAndGoCompile(t *testing.T) {
	repoRoot, _ := filepath.Abs(filepath.Join("..", ".."))
	dir := t.TempDir()
	protoDir := filepath.Join(dir, "proto")
	_ = os.MkdirAll(protoDir, 0755)
	_ = os.WriteFile(filepath.Join(protoDir, "chat.proto"), []byte(`syntax = "proto3";
package app.chat;
option go_package = "./generated";

message ClientEvent { string text = 1; }
message ServerEvent { string text = 1; }
message WatchReq { string room = 1; }
message UploadChunk { bytes data = 1; }
message UploadSummary { int32 count = 1; }

service Chat {
  rpc Connect(stream ClientEvent) returns (stream ServerEvent);
  rpc Watch(WatchReq) returns (stream ServerEvent);
  rpc Upload(stream UploadChunk) returns (UploadSummary);
}
`), 0644)

	req, err := codegen.CompileProtos(protoDir, []string{"chat.proto"})
	if err != nil {
		t.Fatal(err)
	}

	// Only client-only Upload should trigger warning
	warns := codegen.StreamingRPCs(req, []string{"chat.proto"})
	if len(warns) != 1 || warns[0] != "app.chat.Chat/Upload" {
		t.Fatalf("unexpected streaming warnings: %v", warns)
	}

	// 1. Go service codegen + verify it compiles against local gapp!
	goSvc := codegen.GenerateServiceGo(req, "chat.proto", "generated")
	for _, want := range []string{
		"type ChatStreamServer interface",
		"Connect(ctx context.Context, conn *gapp.WsConn[ClientEvent, *ServerEvent, *ClientEvent])",
		"Watch(ctx context.Context, req *WatchReq, conn *gapp.WsConn[WatchReq, *ServerEvent, *WatchReq])",
		"func RegisterChatStreams(mux *http.ServeMux, cfg gapp.WsConfig, srv ChatStreamServer)",
		`"/ws/app.chat.Chat/Connect"`,
		`"/ws/app.chat.Chat/Watch"`,
	} {
		if !strings.Contains(goSvc, want) {
			t.Fatalf("Go stream codegen missing %q:\n%s", want, goSvc)
		}
	}
	goResp, err := codegen.RunGoPlugin(req, "paths=source_relative")
	if err != nil {
		t.Fatal(err)
	}
	srvDir := filepath.Join(dir, "srv")
	genDir := filepath.Join(srvDir, "generated")
	_ = os.MkdirAll(genDir, 0755)
	if _, err := codegen.WriteResponse(goResp, genDir); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(genDir, "chat_gapp.pb.go"), []byte(goSvc), 0644)
	_ = os.WriteFile(filepath.Join(srvDir, "go.mod"), []byte("module streamtest\n\ngo 1.24\n\nrequire github.com/germtb/gapp v0.0.0\n\nreplace github.com/germtb/gapp => "+repoRoot+"\n"), 0644)
	_ = os.WriteFile(filepath.Join(srvDir, "main.go"), []byte(`package main
import (
	"context"
	"net/http"
	"github.com/germtb/gapp"
	pb "streamtest/generated"
)
type chatSrv struct{}
func (chatSrv) Connect(ctx context.Context, conn *gapp.WsConn[pb.ClientEvent, *pb.ServerEvent, *pb.ClientEvent]) {}
func (chatSrv) Watch(ctx context.Context, req *pb.WatchReq, conn *gapp.WsConn[pb.WatchReq, *pb.ServerEvent, *pb.WatchReq]) {}
func main() {
	mux := http.NewServeMux()
	pb.RegisterChatStreams(mux, gapp.WsConfig{}, chatSrv{})
}
`), 0644)
	tidy := exec.Command("go", "mod", "tidy")
	tidy.Dir = srvDir
	if out, err := tidy.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy failed: %v\n%s", err, out)
	}
	build := exec.Command("go", "build", ".")
	build.Dir = srvDir
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("generated Go stream server failed to build: %v\n%s", err, out)
	}

	// 2. Rust service codegen
	rustSvc := codegen.GenerateRustService(req, []string{"chat.proto"})
	for _, want := range []string{
		"pub trait ChatStreamServer",
		"fn connect(&self, conn: WsConn<",
		"fn watch(&self, req:",
		"pub fn register_chat_streams<S: ChatStreamServer>",
		`"/ws/app.chat.Chat/Connect"`,
		`"/ws/app.chat.Chat/Watch"`,
	} {
		if !strings.Contains(rustSvc, want) {
			t.Fatalf("Rust stream codegen missing %q:\n%s", want, rustSvc)
		}
	}

	// 3. TypeScript preload.ts streams codegen
	tsOut := codegen.GeneratePreloadTS(req, "chat.proto")
	for _, want := range []string{
		"const streams = {",
		"Connect(options?: StreamOptions<ServerEvent, ClientEvent>)",
		"Watch(request: Partial<WatchReq> = {}, options?: StreamOptions<ServerEvent, WatchReq>)",
		`deriveWsUrl(rpcUrl, "app.chat.Chat/Connect")`,
		`deriveWsUrl(rpcUrl, "app.chat.Chat/Watch")`,
		"ws.send(initMsg);",
		"return { Store: ClientStore, registry, transport, rpc, streams, [CLIENT_SERVICES]: serviceClients };",
	} {
		if !strings.Contains(tsOut, want) {
			t.Fatalf("TS stream codegen missing %q:\n%s", want, tsOut)
		}
	}

	// 4. Swift service codegen
	swiftOut, err := codegen.GenerateSwiftService(req, []string{"chat.proto"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"public struct ChatClient: Sendable",
		"public func connect(",
		"-> GappWebSocket<App_Chat_ServerEvent, App_Chat_ClientEvent>",
		"public func watch(",
		"_ request: App_Chat_WatchReq = .init()",
		"initialMessage: request",
	} {
		if !strings.Contains(swiftOut, want) {
			t.Fatalf("Swift stream codegen missing %q:\n%s", want, swiftOut)
		}
	}

	// 5. Kotlin service codegen (unary + bidi + server-streaming) + add client android
	ktOut := codegen.GenerateKotlinService(req, []string{"chat.proto"}, codegen.KotlinOptions{Package: "com.example.chat"})
	for _, want := range []string{
		"package com.example.chat",
		"class ChatClient(val client: GappClient)",
		"fun connect(",
		"GappWebSocket<app.chat.ChatOuterClass.ServerEvent, app.chat.ChatOuterClass.ClientEvent>",
		"fun watch(",
		"initialMessage = request",
		`"app.chat.Chat/Connect"`,
	} {
		if !strings.Contains(ktOut, want) {
			t.Fatalf("Kotlin stream codegen missing %q:\n%s", want, ktOut)
		}
	}

	androidProj := filepath.Join(t.TempDir(), "droid-app")
	_ = os.MkdirAll(filepath.Join(androidProj, "proto"), 0755)
	_ = os.MkdirAll(filepath.Join(androidProj, "server"), 0755)
	_ = os.WriteFile(filepath.Join(androidProj, "proto", "service.proto"), []byte(`syntax = "proto3";
package droid;
option java_multiple_files = true;
message Item { string id = 1; }
message GetItemsRequest {}
message GetItemsResponse { repeated Item items = 1; }
service AppService { rpc GetItems(GetItemsRequest) returns (GetItemsResponse); }
`), 0644)
	if err := cmd.RunAdd([]string{"client", "kotlin", "--project", androidProj, "--no-install"}); err != nil {
		t.Fatalf("gapp add client kotlin failed: %v", err)
	}
	if err := cmd.RunCodegen([]string{"--project", androidProj, "--client", "kotlin"}); err != nil {
		t.Fatalf("gapp codegen --client kotlin failed: %v", err)
	}
	ktSvcRaw, err := os.ReadFile(filepath.Join(androidProj, "kotlin", "src", "main", "kotlin", "generated", "GappService.kt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ktSvcRaw), "suspend fun getItems(") || !strings.Contains(string(ktSvcRaw), "droid.GetItemsResponse") {
		t.Fatalf("unexpected generated GappService.kt:\n%s", string(ktSvcRaw))
	}
}
