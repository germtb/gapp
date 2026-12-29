package codegen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseRouteFileQuotesUnquotedKeysAndComments(t *testing.T) {
	dir := t.TempDir()

	src := `// path: "/ignored-comment"
/* rpcs: [{ method: "Ignored" }] */
export const userRoute = {
  path: '/users/:id' as const,
  factory: () => ({
    component: UserPage,
    rpcs: [
      { method: 'GetUser', params: { id: ':id', "extra": ':id' } },
      { method: "GetUserPosts" },
    ] satisfies AppRpcDeclaration[],
  }),
};

export const settingsRoute = {
  path: "/users/settings",
  factory: () => ({
    rpcs: [{ method: "GetSettings" }],
  }),
};

export const aboutRoute = {
  path: "/about",
  factory: () => ({
    component: AboutPage,
  }),
};
`
	file := filepath.Join(dir, "UserRoute.tsx")
	if err := os.WriteFile(file, []byte(src), 0644); err != nil {
		t.Fatal(err)
	}

	routes, err := ParseRouteFile(file)
	if err != nil {
		t.Fatalf("ParseRouteFile failed: %v", err)
	}
	if len(routes) != 3 {
		t.Fatalf("len(routes) = %d, want 3: %+v", len(routes), routes)
	}
	if routes[0].Path != "/users/:id" || len(routes[0].Rpcs) != 2 {
		t.Fatalf("routes[0] = %+v", routes[0])
	}
	if routes[0].Rpcs[0].Method != "GetUser" || routes[0].Rpcs[0].Params["id"] != ":id" || routes[0].Rpcs[0].Params["extra"] != ":id" {
		t.Errorf("routes[0].Rpcs[0] = %+v", routes[0].Rpcs[0])
	}
	if routes[1].Path != "/users/settings" || routes[1].Rpcs[0].Method != "GetSettings" {
		t.Errorf("routes[1] = %+v", routes[1])
	}
	if routes[2].Path != "/about" || len(routes[2].Rpcs) != 0 {
		t.Errorf("routes[2] = %+v", routes[2])
	}
}

func TestParseRouteFileRespectsPreloadFalse(t *testing.T) {
	dir := t.TempDir()
	src := `export const routes = [
  {
    path: "/league",
    factory: () => ({
      rpcs: [
        { method: "cards.Events/HallOfFame", preload: true },
        { method: "cards.Events/GetLeague", preload: false },
        { method: "cards.Matches/Leaderboard" },
      ],
    }),
  },
];`
	file := filepath.Join(dir, "routes.ts")
	if err := os.WriteFile(file, []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	routes, err := ParseRouteFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(routes) != 1 || len(routes[0].Rpcs) != 2 {
		t.Fatalf("expected 2 preloadable rpcs, got %+v", routes)
	}
	if routes[0].Rpcs[0].Method != "cards.Events/HallOfFame" || routes[0].Rpcs[1].Method != "cards.Matches/Leaderboard" {
		t.Fatalf("unexpected rpcs: %+v", routes[0].Rpcs)
	}
}

func TestParseAndGenerateGlobalAndInlinePreloads(t *testing.T) {
	dir := t.TempDir()
	src := `export const createRouter = () => new Router([
  { path: "/", factory: () => ({ screen: "home" }) },
  { path: "/league", factory: () => ({ rpcs: [{ method: "cards.Events/HallOfFame" }, { method: "cards.Events/GetLeague", preload: false }] }) },
], {
  globalRpcs: [{ method: "cards.Account/GetMe", preload: "inline" }],
});`
	file := filepath.Join(dir, "index.ts")
	if err := os.WriteFile(file, []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	routes, globals, err := ScanPreloads(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(globals) != 1 || globals[0].Method != "cards.Account/GetMe" || !globals[0].Inline {
		t.Fatalf("unexpected globals: %+v", globals)
	}

	goCode := GeneratePreloadGo(routes, "generated", globals...)
	if !strings.Contains(goCode, `var GlobalPreloads = []gapp.RpcSpec{`) || !strings.Contains(goCode, `{Method: "cards.Account/GetMe", Params: nil, Inline: true}`) {
		t.Fatalf("unexpected Go preload output:\n%s", goCode)
	}

	rustCode := GeneratePreloadRust(routes, globals...)
	if !strings.Contains(rustCode, "pub fn global_preloads() -> Vec<RpcSpec>") || !strings.Contains(rustCode, "inline: true,") {
		t.Fatalf("unexpected Rust preload output:\n%s", rustCode)
	}
}

func TestParseRouteFileNoRpcs(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "NotARoute.tsx")
	_ = os.WriteFile(file, []byte(`export function NotARoute() { return null; }`), 0644)

	routes, err := ParseRouteFile(file)
	if err != nil {
		t.Fatalf("ParseRouteFile failed: %v", err)
	}
	if len(routes) != 0 {
		t.Errorf("expected 0 routes, got %+v", routes)
	}
}

func TestParseRouteFilePlainPathAndRpcsWithoutFactory(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "preloads.ts")
	src := `
import type { AppRpcDeclaration } from "../generated/preload";

export const globalRpcs: AppRpcDeclaration[] = [
  { method: "app.Account/GetMe", preload: "inline" },
];

export const preloadRoutes: Array<{ path: string; rpcs: AppRpcDeclaration[] }> = [
  { path: "/posts/:slug", rpcs: [{ method: "app.Posts/GetPost", params: { slug: ":slug" } }] },
  { path: "/about", rpcs: [] },
];
const unrelated = { path: "/ignored", label: "Not a route" };
`
	_ = os.WriteFile(file, []byte(src), 0644)

	routes, globals, err := ParseRouteFileWithGlobals(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(globals) != 1 || globals[0].Method != "app.Account/GetMe" || !globals[0].Inline {
		t.Fatalf("unexpected globals: %+v", globals)
	}
	if len(routes) != 2 || routes[0].Path != "/posts/:slug" || len(routes[0].Rpcs) != 1 || routes[1].Path != "/about" {
		t.Fatalf("unexpected routes: %+v", routes)
	}

	// Typed const globalRpcs also passed shorthand to new Router must NOT duplicate
	file2 := filepath.Join(dir, "router.ts")
	src2 := `
const globalRpcs: AppRpcDeclaration[] = [{ method: "app.Account/GetMe", preload: "inline" }];
export const router = new Router([{ path: "/", factory: () => ({}) }], { globalRpcs });
`
	_ = os.WriteFile(file2, []byte(src2), 0644)
	_, globals2, err := ParseRouteFileWithGlobals(file2)
	if err != nil {
		t.Fatal(err)
	}
	if len(globals2) != 1 || globals2[0].Method != "app.Account/GetMe" {
		t.Fatalf("expected single globalRpcs without duplication, got: %+v", globals2)
	}
}

func TestScanRoutesSubdirsAndSpecificitySorting(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "users")
	_ = os.MkdirAll(sub, 0755)

	_ = os.WriteFile(filepath.Join(sub, "A_Dynamic.tsx"), []byte(`
export const userRoute = {
  path: "/users/:id",
  factory: () => ({ rpcs: [{ method: "GetUser" }] }),
};`), 0644)
	_ = os.WriteFile(filepath.Join(sub, "Z_Static.tsx"), []byte(`
export const aboutRoute = {
  path: "/users/about",
  factory: () => ({ rpcs: [{ method: "GetAbout" }] }),
};`), 0644)

	routes, err := ScanRoutes(dir)
	if err != nil {
		t.Fatalf("ScanRoutes failed: %v", err)
	}
	if len(routes) != 2 {
		t.Fatalf("len(routes) = %d, want 2", len(routes))
	}
	if routes[0].Path != "/users/about" || routes[1].Path != "/users/:id" {
		t.Errorf("order = [%s, %s], want [/users/about, /users/:id]", routes[0].Path, routes[1].Path)
	}
}

func TestGeneratePreloadGoAndEmpty(t *testing.T) {
	empty := GeneratePreloadGo(nil, "generated")
	if !strings.Contains(empty, "var RoutePreloads = []gapp.RouteSpec{\n}") {
		t.Errorf("unexpected empty preload Go:\n%s", empty)
	}

	code := GeneratePreloadGo([]RoutePreload{
		{Path: "/users/:id", Rpcs: []RpcSpec{{Method: "GetUser", Params: map[string]string{"id": ":id"}}}},
		{Path: "/users/about", Rpcs: []RpcSpec{{Method: "GetAbout"}}},
	}, "generated")

	aboutIdx := strings.Index(code, `Pattern: "/users/about"`)
	dynIdx := strings.Index(code, `Pattern: "/users/:id"`)
	if aboutIdx == -1 || dynIdx == -1 || aboutIdx > dynIdx {
		t.Errorf("expected static route before dynamic route:\n%s", code)
	}
	if strings.Contains(code, "PreloadMethods") {
		t.Errorf("should not emit unused PreloadMethods:\n%s", code)
	}
}

func TestGenerateServiceGoAndMultiProtoPreloadTS(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "items.proto"), []byte(`syntax = "proto3";
package demo;
service ItemService {
  rpc GetItems(GetItemsRequest) returns (GetItemsResponse);
}
message GetItemsRequest {}
message GetItemsResponse {}
`), 0644)
	_ = os.WriteFile(filepath.Join(dir, "users.proto"), []byte(`syntax = "proto3";
package demo;
service UserService {
  rpc GetUser(GetUserRequest) returns (GetUserResponse);
}
message GetUserRequest { string id = 1; }
message GetUserResponse { string name = 1; }
`), 0644)

	files, err := FindProtoFiles(dir)
	if err != nil || len(files) != 2 {
		t.Fatalf("FindProtoFiles = %v, %v", files, err)
	}

	req, err := CompileProtos(dir, files)
	if err != nil {
		t.Fatalf("CompileProtos failed: %v", err)
	}

	svcGo := GenerateServiceGo(req, "items.proto", "generated")
	for _, want := range []string{
		"type ItemServiceServer interface",
		"GetItems(ctx context.Context, req *GetItemsRequest) (*GetItemsResponse, error)",
		"func RegisterItemService(d *gapp.Dispatcher, srv ItemServiceServer)",
		`gapp.Handle(d, "demo.ItemService/GetItems", srv.GetItems)`,
	} {
		if !strings.Contains(svcGo, want) {
			t.Errorf("service_gapp.pb.go missing %q:\n%s", want, svcGo)
		}
	}

	ts := GeneratePreloadTS(req, files...)
	for _, want := range []string{
		`} from "./items.js";`,
		`} from "./users.js";`,
		`"demo.ItemService/GetItems"`,
		`"demo.UserService/GetUser"`,
		`export type AppRpcDeclaration = RpcDeclaration<RpcMethod>;`,
		`"demo.ItemService/GetItems": (bytes) => GetItemsResponse.decode(bytes),`,
		`"demo.UserService/GetUser": (bytes) => GetUserResponse.decode(bytes),`,
	} {
		if !strings.Contains(ts, want) {
			t.Errorf("preload.ts missing %q:\n%s", want, ts)
		}
	}

	swift, err := GenerateSwiftService(req, files)
	if err != nil {
		t.Fatalf("GenerateSwiftService failed: %v", err)
	}
	for _, want := range []string{
		"public struct ItemServiceClient: Sendable",
		"public func getItems(",
		"_ request: Demo_GetItemsRequest = .init(),",
		") async throws -> Demo_GetItemsResponse {",
		`return try await client.call("demo.ItemService/GetItems", request: request, options: options)`,
		"public struct UserServiceClient: Sendable",
		"public func getUser(",
	} {
		if !strings.Contains(swift, want) {
			t.Errorf("GappService.swift missing %q:\n%s", want, swift)
		}
	}
}
