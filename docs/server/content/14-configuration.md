---
slug: configuration
title: gapp.json
section: Reference
description: Full gapp.json reference for project layout, explicit preload routes, Cargo workspaces, shared models, and per-language codegen options.
---

# `gapp.json`

Place an optional `gapp.json` at your repository root to customize directory layout, explicit preload routes, Cargo workspace targets, or per-language code generation.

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
  "preloads": {
    "global": [{ "method": "app.Account/GetMe", "inline": true }],
    "routes": [
      {
        "path": "/posts/:slug",
        "rpcs": [{ "method": "app.Posts/GetPost", "params": { "slug": ":slug" } }]
      }
    ]
  },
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
      },
      "fieldAttributes": {
        ".app.models.Deck.elo": "#[serde(skip_serializing_if = \"Option::is_none\")]"
      }
    }
  }
}
```

## Schema fields

| Field | Default | Description |
|---|---|---|
| `backend` | auto-detected | Server language (`"go"` or `"rust"`) |
| `proto` | `"proto"` | Directory containing `.proto` files |
| `server` | `"server"` | Server source directory |
| `client` | `"client"` | Web frontend Vite directory |
| `goOut`, `rustOut`, `tsOut`, `swiftOut` | derived | Generated code output directories |
| `routesDir`, `preloadOut` | derived | Route scanner directory & generated preload file |
| `assetsDir`, `buildOut` | `<server>/public`, `"build"` | Built web assets directory & `gapp build` output directory |
| `cargoPackage`, `cargoBin` | auto-detected | Cargo workspace package (`-p`) and binary (`--bin`) |
| `preloads` | `null` | Explicit `global` and `routes` preload config (overrides route scanner; watched by `gapp run`) |
| `codegen.ts.options` | `[]` | Extra/override `ts-proto` plugin options |
| `codegen.swift.options` | `["Visibility=Public"]` | Extra/override `protoc-gen-swift` options |
| `codegen.swift.identityFields` | `{}` | Validated message → scalar field map for SwiftUI `Identifiable` |
| `codegen.rust` | `{}` | Shared Prost config (`sharedModels`, `externPaths`, `typeAttributes`, `fieldAttributes`, `btreeMap`) consumed by `gapp codegen` and `gapp-build` |
