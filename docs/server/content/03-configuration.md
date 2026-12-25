---
slug: configuration
title: Project Layout & gapp.json
section: Getting Started
description: Customize paths, Cargo workspaces, shared model crates, and per-language codegen options with gapp.json.
---

# Project Layout & `gapp.json`

By default, gapp expects `proto/`, `server/`, and `client/`. For custom layouts or multi-crate Cargo workspaces, place a `gapp.json` at your repository root.

## Example `gapp.json`

```json
{
  "backend": "rust",
  "proto": "proto",
  "server": "crates/server",
  "client": "web",
  "swiftOut": "ios/App/Generated",
  "assetsDir": "web/dist",
  "cargoPackage": "server",
  "cargoBin": "server",
  "codegen": {
    "ts": {
      "options": ["snakeToCamel=false"]
    },
    "swift": {
      "options": ["Visibility=Internal"],
      "identityFields": {
        "app.MatchSummary": "match_id",
        "app.LeaderboardEntry": "username"
      }
    },
    "rust": {
      "sharedModels": ["models.proto"],
      "externPaths": {
        ".app.models": "::protocol::models"
      },
      "btreeMap": ["."],
      "typeAttributes": {
        ".app.models.Deck": "#[derive(Eq, serde::Serialize, serde::Deserialize)]"
      }
    }
  }
}
```

## Key fields

| Field | Purpose |
|---|---|
| `backend` | `"go"` or `"rust"` (auto-detected from `Cargo.toml` / `main.go` if omitted) |
| `proto`, `server`, `client` | Source directories relative to project root |
| `goOut`, `rustOut`, `tsOut`, `swiftOut` | Generated code output directories |
| `routesDir`, `preloadOut` | Route scanner input & generated preload table output |
| `cargoPackage`, `cargoBin` | Workspace member (`-p`) and binary target (`--bin`) for Rust workspaces |
| `codegen.ts.options` | Extra/override `protoc-gen-ts_proto` options |
| `codegen.swift.options` | Extra/override `protoc-gen-swift` options (`Visibility=Public\|Internal\|Package`) |
| `codegen.swift.identityFields` | Map proto messages to non-`id` scalar fields for SwiftUI `Identifiable` (validated at codegen time) |
| `codegen.rust` | Single-source Prost config shared between `gapp codegen` and `gapp-build` |
