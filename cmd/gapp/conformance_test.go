package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/germtb/gapp/cmd/gapp/cmd"
	"github.com/germtb/gapp/cmd/gapp/internal/codegen"
)

// TestCodegenConformanceMultiServiceOneofAndWorkspace verifies the full codegen pipeline
// for all confirmed P0 bugs:
//   1. Two services sharing the same short RPC name (`League.GetActive` & `Sealed.GetActive`)
//   2. Complex proto shapes: `oneof`, `map`, `enum`, `optional`, `repeated`, nested message, Rust keywords (`type`, `match`)
//   3. Missing `routesDir` + custom `--rust-out` inside a Cargo workspace (`gapp.json` + `crates/server`)
//   4. Both `cargo check --all-targets` (zero warnings) and `go build` succeed on generated code.
func TestCodegenConformanceMultiServiceOneofAndWorkspace(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	rustCratePath := filepath.Join(repoRoot, "rust")

	work := t.TempDir()
	protoDir := filepath.Join(work, "proto")
	serverDir := filepath.Join(work, "crates", "server")
	rustGenDir := filepath.Join(serverDir, "src", "generated")
	goDir := filepath.Join(work, "go-check")
	goGenDir := filepath.Join(goDir, "generated")
	webDir := filepath.Join(work, "web")
	tsGenDir := filepath.Join(webDir, "src", "generated")

	for _, d := range []string{protoDir, filepath.Join(serverDir, "src"), goGenDir, tsGenDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}

	// Fixture 1: Duplicate short RPC names across two services (exact Aether & Brass repro)
	eventsProto := `syntax = "proto3";
package cards;
option go_package = "./generated";

service League {
  rpc GetActive(Empty) returns (LeagueRun);
}

service Sealed {
  rpc GetActive(Empty) returns (SealedRun);
}

message Empty {}
message LeagueRun { string name = 1; }
message SealedRun { uint32 pool_count = 1; }
`
	// Fixture 2: oneof + map + enum + proto3 optional + repeated + nested message + Rust reserved keywords (type, match)
	craftProto := `syntax = "proto3";
package cards;
option go_package = "./generated";

service Collection {
  rpc Craft(CraftRequest) returns (CraftResult);
  rpc Match(FilterRequest) returns (FilterResponse);
}

enum Rarity {
  RARITY_UNSPECIFIED = 0;
  RARITY_COMMON = 1;
  RARITY_RARE = 2;
}

message CraftRequest {
  oneof order {
    string card_id = 1;
    string deck_id = 2;
  }
  Rarity rarity = 3;
  optional string note = 4;
  repeated string tags = 5;
  map<string, int32> costs = 6;
  string type = 7;
  string match = 8;
  message Meta {
    string source = 1;
  }
  Meta meta = 9;
}

message CraftResult {
  uint32 scrap = 1;
}

message FilterRequest {
  string type = 1;
  Rarity rarity = 2;
}

message FilterResponse {
  repeated string ids = 1;
}
`
	_ = os.WriteFile(filepath.Join(protoDir, "events.proto"), []byte(eventsProto), 0644)
	_ = os.WriteFile(filepath.Join(protoDir, "craft.proto"), []byte(craftProto), 0644)

	// Compile protos and verify Go + Rust + TS generated outputs directly
	files, err := codegen.FindProtoFiles(protoDir)
	if err != nil {
		t.Fatal(err)
	}
	req, err := codegen.CompileProtos(protoDir, files)
	if err != nil {
		t.Fatalf("CompileProtos: %v", err)
	}

	// Verify TS preload.ts has NO duplicate short key `GetActive` (would cause TS1117!)
	preloadTS := codegen.GeneratePreloadTS(req, files...)
	if !strings.Contains(preloadTS, `"cards.League/GetActive":`) || !strings.Contains(preloadTS, `"cards.Sealed/GetActive":`) {
		t.Fatalf("preload.ts missing qualified keys:\n%s", preloadTS)
	}
	if strings.Contains(preloadTS, `"GetActive":`) {
		t.Fatalf("preload.ts emitted ambiguous short key GetActive (TS1117):\n%s", preloadTS)
	}
	// Unambiguous method `Craft` gets both qualified and short keys
	if !strings.Contains(preloadTS, `"cards.Collection/Craft":`) || !strings.Contains(preloadTS, `"Craft":`) {
		t.Fatalf("preload.ts missing Craft keys:\n%s", preloadTS)
	}

	// Verify Go server codegen compiles cleanly
	goResp, err := codegen.RunGoPlugin(req, "paths=source_relative")
	if err != nil {
		t.Fatalf("RunGoPlugin: %v", err)
	}
	if _, err := codegen.WriteResponse(goResp, goGenDir); err != nil {
		t.Fatal(err)
	}
	for _, pf := range files {
		if svc := codegen.GenerateServiceGo(req, pf, "generated"); svc != "" {
			base := strings.TrimSuffix(pf, ".proto")
			_ = os.WriteFile(filepath.Join(goGenDir, base+"_gapp.pb.go"), []byte(svc), 0644)
		}
	}
	_ = os.WriteFile(filepath.Join(goGenDir, "preload_routes.go"), []byte(codegen.GeneratePreloadGo(nil, "generated")), 0644)
	_ = os.WriteFile(filepath.Join(goDir, "go.mod"), []byte("module confcheck\ngo 1.24.0\nrequire (\n\tgithub.com/germtb/gapp v0.3.3\n\tgoogle.golang.org/protobuf v1.36.5\n)\nreplace github.com/germtb/gapp => "+repoRoot+"\n"), 0644)
	_ = os.WriteFile(filepath.Join(goDir, "main.go"), []byte("package main\nimport _ \"confcheck/generated\"\nfunc main() {}\n"), 0644)

	tidy := exec.Command("go", "mod", "tidy")
	tidy.Dir = goDir
	if out, err := tidy.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy failed: %v\n%s", err, out)
	}
	goBuild := exec.Command("go", "build", "./...")
	goBuild.Dir = goDir
	if out, err := goBuild.CombinedOutput(); err != nil {
		t.Fatalf("go build failed on multi-service + oneof protos: %v\n%s", err, out)
	}

	// Verify Rust Cargo workspace + gapp.json + missing routesDir compiles with ZERO errors/warnings
	if _, err := exec.LookPath("cargo"); err != nil {
		t.Skip("cargo not in PATH")
	}

	// Workspace root Cargo.toml + gapp.json (exact Aether & Brass layout!)
	_ = os.WriteFile(filepath.Join(work, "Cargo.toml"), []byte("[workspace]\nresolver = \"2\"\nmembers = [\"crates/server\"]\n"), 0644)
	_ = os.WriteFile(filepath.Join(work, "gapp.json"), []byte(`{
  "backend": "rust",
  "proto": "proto",
  "server": "crates/server",
  "client": "web",
  "routesDir": "web/src/nonexistent-routes",
  "cargoPackage": "conf-server"
}`), 0644)

	_ = os.WriteFile(filepath.Join(serverDir, "Cargo.toml"), []byte(`[package]
name = "conf-server"
version = "0.1.0"
edition = "2024"

[dependencies]
bytes = "1"
gapp = { path = "`+rustCratePath+`" }
prost = "0.13"
tokio = { version = "1", features = ["rt-multi-thread", "macros"] }

[build-dependencies]
prost-build = "0.13"
protox = "0.8"
`), 0644)

	_ = os.WriteFile(filepath.Join(serverDir, "build.rs"), []byte(`use std::fs;
use std::path::PathBuf;
fn main() {
    let proto_dir = PathBuf::from("../../proto");
    let mut protos: Vec<PathBuf> = fs::read_dir(&proto_dir).unwrap()
        .filter_map(|e| e.ok().map(|e| e.path()))
        .filter(|p| p.extension().and_then(|s| s.to_str()) == Some("proto"))
        .collect();
    protos.sort();
    let fds = protox::compile(&protos, [&proto_dir]).unwrap();
    prost_build::Config::new().compile_fds(fds).unwrap();
}
`), 0644)

	_ = os.WriteFile(filepath.Join(serverDir, "src", "main.rs"), []byte(`mod generated;

use std::sync::Arc;
use gapp::{Dispatcher, RpcContext, RpcError};
use generated as pb;
use generated::service::{
    CollectionServer, LeagueServer, SealedServer,
    register_collection, register_league, register_sealed,
};

struct Svc;

impl LeagueServer for Svc {
    async fn get_active(&self, _ctx: RpcContext, _req: pb::Empty) -> Result<pb::LeagueRun, RpcError> {
        Ok(pb::LeagueRun { name: "season1".into() })
    }
}

impl SealedServer for Svc {
    async fn get_active(&self, _ctx: RpcContext, _req: pb::Empty) -> Result<pb::SealedRun, RpcError> {
        Ok(pb::SealedRun { pool_count: 6 })
    }
}

impl CollectionServer for Svc {
    async fn craft(&self, _ctx: RpcContext, _req: pb::CraftRequest) -> Result<pb::CraftResult, RpcError> {
        Ok(pb::CraftResult { scrap: 42 })
    }
    async fn r#match(&self, _ctx: RpcContext, _req: pb::FilterRequest) -> Result<pb::FilterResponse, RpcError> {
        Ok(pb::FilterResponse { ids: vec![] })
    }
}

fn main() {
    let svc = Arc::new(Svc);
    let mut d = Dispatcher::new();
    register_league(&mut d, Arc::clone(&svc));
    register_sealed(&mut d, Arc::clone(&svc));
    register_collection(&mut d, svc);
    let _ = pb::preload_routes::route_preloads();
}
`), 0644)

	// Write generated Rust files via codegen + verify empty preload_routes.rs is emitted when routesDir is missing!
	_ = os.MkdirAll(rustGenDir, 0755)
	if _, err := codegen.WriteFileIfChanged(filepath.Join(rustGenDir, "mod.rs"), []byte(codegen.GenerateRustMod(req, files))); err != nil {
		t.Fatal(err)
	}
	if _, err := codegen.WriteFileIfChanged(filepath.Join(rustGenDir, "service.rs"), []byte(codegen.GenerateRustService(req, files))); err != nil {
		t.Fatal(err)
	}
	// Run `gapp codegen --preload-only --project <work>` to verify #3 (missing routesDir still generates preload_routes.rs in custom rustOut!)
	if err := cmd.RunCodegen([]string{"--project", work, "--preload-only"}); err != nil {
		t.Fatalf("RunCodegen --preload-only failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rustGenDir, "preload_routes.rs")); err != nil {
		t.Fatalf("preload_routes.rs not created when routesDir missing: %v", err)
	}

	// Compile the Cargo workspace treating ALL warnings as errors!
	cargoCheck := exec.Command("cargo", "check", "-p", "conf-server")
	cargoCheck.Dir = work
	cargoCheck.Env = append(os.Environ(), "RUSTFLAGS=-D warnings")
	if out, err := cargoCheck.CombinedOutput(); err != nil {
		t.Fatalf("Rust Cargo workspace conformance build failed:\n%s", out)
	}
}

// TestCodegenProto2AndMixedSyntaxRust compiles and executes generated Rust code covering:
// proto2 optional/required/oneof/enum/nested/bytes/repeated/map, proto3 optional/implicit/oneof,
// and mixed proto2/proto3 cross-package imports under `RUSTFLAGS=-D warnings`.
func TestCodegenProto2AndMixedSyntaxRust(t *testing.T) {
	if _, err := exec.LookPath("cargo"); err != nil {
		t.Skip("cargo not in PATH")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	rustCratePath := filepath.Join(repoRoot, "rust")

	work := t.TempDir()
	protoDir := filepath.Join(work, "proto")
	serverDir := filepath.Join(work, "server")
	rustGenDir := filepath.Join(serverDir, "src", "generated")
	for _, d := range []string{protoDir, rustGenDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}

	proto2File := `syntax = "proto2";
package legacy;

enum Mode {
  MODE_CLASSIC = 1;
  MODE_RANKED = 2;
}

message Nested {
  optional string note = 1;
  required int32 version = 2;
}

message Title {
  optional string title = 1;
  optional int32 rank = 2;
  optional int64 seed = 3;
  optional uint32 level = 4;
  optional uint64 xp = 5;
  optional bool featured = 6;
  optional float ratio = 7;
  optional double score = 8;
  optional Mode mode = 9 [default = MODE_RANKED];
  required string user_id = 10;
  required bool active = 11;
  required int32 tier = 12;
  required Nested required_meta = 13;
  optional Nested optional_meta = 14;
  optional bytes raw = 15;
  repeated string tags = 16;
  map<string, int32> counts = 17;
  oneof target {
    string card_id = 18;
    int32 pack_id = 19;
  }
}

message Result {
  required bool success = 1;
}

service Progression {
  rpc SetTitle(Title) returns (Result);
}
`

	proto3File := `syntax = "proto3";
package modern;

import "legacy.proto";

enum Rarity {
  RARITY_UNSPECIFIED = 0;
  RARITY_GOLD = 1;
}

message SearchQuery {
  string q = 1;
  int32 limit = 2;
  bool verified = 3;
  optional string school = 4;
  optional int32 min_cost = 5;
  optional bool foil_only = 6;
  optional Rarity rarity = 7;
  oneof filter {
    string author = 8;
    int32 season = 9;
  }
  repeated string tags = 10;
  map<string, string> attrs = 11;
}

message SearchResult {
  repeated string ids = 1;
}

service MixedBridge {
  rpc SetLegacyTitle(legacy.Title) returns (legacy.Result);
  rpc SearchModern(SearchQuery) returns (SearchResult);
}
`

	_ = os.WriteFile(filepath.Join(protoDir, "legacy.proto"), []byte(proto2File), 0644)
	_ = os.WriteFile(filepath.Join(protoDir, "modern.proto"), []byte(proto3File), 0644)

	files, err := codegen.FindProtoFiles(protoDir)
	if err != nil {
		t.Fatal(err)
	}
	req, err := codegen.CompileProtos(protoDir, files)
	if err != nil {
		t.Fatalf("CompileProtos: %v", err)
	}

	_ = os.WriteFile(filepath.Join(rustGenDir, "mod.rs"), []byte(codegen.GenerateRustMod(req, files)), 0644)
	_ = os.WriteFile(filepath.Join(rustGenDir, "service.rs"), []byte(codegen.GenerateRustService(req, files)), 0644)
	_ = os.WriteFile(filepath.Join(rustGenDir, "preload_routes.rs"), []byte(codegen.GeneratePreloadRust(nil)), 0644)

	_ = os.WriteFile(filepath.Join(serverDir, "Cargo.toml"), []byte(`[package]
name = "proto2-check"
version = "0.1.0"
edition = "2024"

[dependencies]
bytes = "1"
gapp = { path = "`+rustCratePath+`" }
prost = "0.13"
tokio = { version = "1", features = ["rt-multi-thread", "macros"] }

[build-dependencies]
prost-build = "0.13"
protox = "0.8"
`), 0644)

	_ = os.WriteFile(filepath.Join(serverDir, "build.rs"), []byte(`use std::fs;
use std::path::PathBuf;
fn main() {
    let proto_dir = PathBuf::from("../proto");
    let mut protos: Vec<PathBuf> = fs::read_dir(&proto_dir).unwrap()
        .filter_map(|e| e.ok().map(|e| e.path()))
        .filter(|p| p.extension().and_then(|s| s.to_str()) == Some("proto"))
        .collect();
    protos.sort();
    let fds = protox::compile(&protos, [&proto_dir]).unwrap();
    prost_build::Config::new().compile_fds(fds).unwrap();
}
`), 0644)

	_ = os.WriteFile(filepath.Join(serverDir, "src", "main.rs"), []byte(`mod generated;

use std::collections::HashMap;
use std::sync::Arc;
use gapp::{Dispatcher, RpcContext, RpcError};
use generated::{legacy, modern, service};
use prost::Message;

struct Impl;

impl service::ProgressionServer for Impl {
    async fn set_title(&self, _ctx: RpcContext, req: legacy::Title) -> Result<legacy::Result, RpcError> {
        Ok(legacy::Result { success: req.active && req.title.is_some() })
    }
}

impl service::MixedBridgeServer for Impl {
    async fn set_legacy_title(&self, _ctx: RpcContext, req: legacy::Title) -> Result<legacy::Result, RpcError> {
        Ok(legacy::Result { success: !req.user_id.is_empty() })
    }
    async fn search_modern(&self, _ctx: RpcContext, req: modern::SearchQuery) -> Result<modern::SearchResult, RpcError> {
        Ok(modern::SearchResult { ids: vec![req.q] })
    }
}

fn main() {
    let svc = Arc::new(Impl);
    let mut d = Dispatcher::new();
    service::register_progression(&mut d, Arc::clone(&svc));
    service::register_mixed_bridge(&mut d, svc);
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn proto2_optional_and_required_preload_builder() {
        let params = HashMap::from([
            ("title".to_string(), "Archmage".to_string()),
            ("rank".to_string(), "7".to_string()),
            ("featured".to_string(), "true".to_string()),
            ("mode".to_string(), "2".to_string()),
            ("user_id".to_string(), "u-42".to_string()),
            ("active".to_string(), "true".to_string()),
            ("tier".to_string(), "3".to_string()),
        ]);
        let bytes = service::build_preload_request("legacy.Progression/SetTitle", &params).unwrap();
        let decoded = legacy::Title::decode(bytes).unwrap();
        assert_eq!(decoded.title.as_deref(), Some("Archmage"));
        assert_eq!(decoded.rank, Some(7));
        assert_eq!(decoded.seed, None);
        assert_eq!(decoded.featured, Some(true));
        assert_eq!(decoded.mode, Some(2));
        assert_eq!(decoded.user_id, "u-42");
        assert!(decoded.active);
        assert_eq!(decoded.tier, 3);

        // Mixed proto3 service taking proto2 message must also decode proto2 optional/required properly
        let bytes2 = service::build_preload_request("modern.MixedBridge/SetLegacyTitle", &params).unwrap();
        let decoded2 = legacy::Title::decode(bytes2).unwrap();
        assert_eq!(decoded2.title.as_deref(), Some("Archmage"));
        assert_eq!(decoded2.user_id, "u-42");
    }

    #[test]
    fn proto3_implicit_and_optional_preload_builder() {
        let params = HashMap::from([
            ("q".to_string(), "brass".to_string()),
            ("limit".to_string(), "20".to_string()),
            ("verified".to_string(), "true".to_string()),
            ("school".to_string(), "frost".to_string()),
            ("foil_only".to_string(), "true".to_string()),
        ]);
        let bytes = service::build_preload_request("modern.MixedBridge/SearchModern", &params).unwrap();
        let decoded = modern::SearchQuery::decode(bytes).unwrap();
        assert_eq!(decoded.q, "brass");
        assert_eq!(decoded.limit, 20);
        assert!(decoded.verified);
        assert_eq!(decoded.school.as_deref(), Some("frost"));
        assert_eq!(decoded.min_cost, None);
        assert_eq!(decoded.foil_only, Some(true));
    }
}
`), 0644)

	cargoTest := exec.Command("cargo", "test")
	cargoTest.Dir = serverDir
	cargoTest.Env = append(os.Environ(), "RUSTFLAGS=-D warnings")
	if out, err := cargoTest.CombinedOutput(); err != nil {
		t.Fatalf("Rust proto2 + mixed syntax conformance test failed:\n%s", out)
	}
}

func TestCodegenExternPathsSwiftPrefixAndIdentifiable(t *testing.T) {
	work := t.TempDir()
	protoSrc := `syntax = "proto3";
package cards;
option swift_prefix = "";

message Deck {
  string id = 1;
  string name = 2;
}
message Empty {}
service Decks {
  rpc SaveDeck(Deck) returns (Deck);
  rpc Ping(Empty) returns (Empty);
}
`
	if err := os.WriteFile(filepath.Join(work, "decks.proto"), []byte(protoSrc), 0644); err != nil {
		t.Fatal(err)
	}
	req, err := codegen.CompileProtos(work, []string{"decks.proto"})
	if err != nil {
		t.Fatal(err)
	}

	rustSvc := codegen.GenerateRustService(req, []string{"decks.proto"}, codegen.RustOptions{
		ExternPaths: map[string]string{".cards.Deck": "::protocol::models::Deck"},
	})
	if !strings.Contains(rustSvc, "req: ::protocol::models::Deck") || !strings.Contains(rustSvc, "Result<::protocol::models::Deck, RpcError>") {
		t.Fatalf("Rust extern_path not applied:\n%s", rustSvc)
	}

	swiftSvc := codegen.GenerateSwiftService(req, []string{"decks.proto"}, codegen.SwiftOptions{Identifiable: true})
	if strings.Contains(swiftSvc, "Cards_Deck") {
		t.Fatalf("Swift codegen ignored option swift_prefix = \"\":\n%s", swiftSvc)
	}
	if !strings.Contains(swiftSvc, "_ request: Deck = .init()") || !strings.Contains(swiftSvc, "extension Deck: Identifiable {}") {
		t.Fatalf("Swift codegen missing Deck signature or Identifiable conformance:\n%s", swiftSvc)
	}
	if strings.Contains(swiftSvc, "extension Empty: Identifiable") {
		t.Fatalf("Swift codegen emitted Identifiable for message without id field:\n%s", swiftSvc)
	}
}

