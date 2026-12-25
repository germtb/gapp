---
slug: configuration
title: Configuration
section: Reference
description: Full gapp.json reference for custom directories, Cargo workspaces, shared models, and TypeScript/Swift/Rust codegen options.
---

# Configuration (`gapp.json`)

Place an optional `gapp.json` at your repository root to customize directory layout, Cargo workspace targets, or per-language code generation.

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

## Schema fields

| Field | Default | Description |
|---|---|---|
| `backend` | auto-detected | `"go"` or `"rust"` |
| `proto` | `"proto"` | Directory containing `.proto` files |
| `server` | `"server"` | Backend source directory |
| `client` | `"client"` | Frontend Vite directory |
| `goOut`, `rustOut`, `tsOut`, `swiftOut` | derived | Generated code output directories |
| `routesDir`, `preloadOut` | derived | Route scanner directory & generated preload file |
| `cargoPackage`, `cargoBin` | auto-detected | Cargo workspace package (`-p`) and binary (`--bin`) |
| `codegen.ts.options` | `[]` | Extra/override `ts-proto` plugin options |
| `codegen.swift.options` | `["Visibility=Public"]` | Extra/override `protoc-gen-swift` options |
| `codegen.swift.identityFields` | `{}` | Validated message → scalar field map for SwiftUI `Identifiable` |
| `codegen.rust` | `{}` | Shared Prost config consumed by both `gapp codegen` and `gapp-build` |
