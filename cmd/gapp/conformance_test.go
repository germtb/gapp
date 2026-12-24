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
