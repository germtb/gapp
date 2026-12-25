---
slug: configuration
title: gapp.json
section: Reference
description: Multi-client gapp.json reference for proto, server, and named client targets.
---

# `gapp.json`

Place an optional `gapp.json` at your repository root to configure your `proto` directory, your `server` target, and any number of named `clients` (web, admin, iOS, macOS, etc.). Omit `gapp.json` entirely if you use the default `proto/`, `server/`, `client/` layout.

```json
{
  "proto": "proto",
  "server": {
    "lang": "rust",
    "dir": "crates/server",
    "assets": "web/dist",
    "cargoPackage": "server",
    "cargoBin": "server",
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
  },
  "clients": {
    "web": {
      "lang": "ts",
      "dir": "web",
      "routes": "web/src/routes",
      "options": ["snakeToCamel=false"]
    },
    "ios": {
      "lang": "swift",
      "out": "ios/App/Generated",
      "options": ["Visibility=Internal"],
      "identityFields": {
        "app.MatchSummary": "match_id",
        "app.LeaderboardEntry": "username"
      }
    }
  }
}
```

## Top-level fields

| Field | Default | Description |
|---|---|---|
| `proto` | `"proto"` | Directory containing `.proto` files |
| `server` | `{ "dir": "server" }` | Server layout, build targets, and server codegen config |
| `clients` | `{ "web": { "lang": "ts", "dir": "client" } }` | Map of named client targets (each owns its `lang`, `dir`, `out`, and generator options) |

## `server` fields

| Field | Default | Description |
|---|---|---|
| `lang` | auto-detected | Server language (`"go"` or `"rust"`) |
| `dir` | `"server"` | Server source directory |
| `out` | `<dir>/generated` or `<dir>/src/generated` | Generated server code directory |
| `preloadOut` | `<out>/preload_routes.{go,rs}` | Generated server preload routes file |
| `assets` | `<dir>/public` | Built web assets directory bundled by `gapp build` |
| `buildOut` | `"build"` | Production output directory for `gapp build` |
| `cargoPackage`, `cargoBin` | auto-detected | Cargo workspace package (`-p`) and binary (`--bin`) |
| `sharedModels`, `externPaths`, `typeAttributes`, `fieldAttributes`, `btreeMap` | empty | Shared Prost config consumed by both `gapp codegen` and `gapp-build` |

## `clients.<name>` fields

| Field | Default | Description |
|---|---|---|
| `lang` | *(required)* | Client target language (`"ts"` or `"swift"`) |
| `dir` | `""` | Client root directory (used by `gapp run --client <name>` and `gapp build --client <name>`) |
| `out` | `<dir>/src/generated` (ts) / `<dir>/Generated` (swift) | Generated client code directory |
| `routes` | `<dir>/src/routes` (ts) | TypeScript routes directory scanned for web HTML preloads |
| `options` | `[]` (ts) / `["Visibility=Public"]` (swift) | Extra/override protoc plugin options |
| `identityFields` | `{}` | Swift: validated proto message → scalar field map for SwiftUI `Identifiable` |

> **Note:** Unknown keys in `gapp.json` are rejected strictly at parse time so typos and outdated fields fail loudly.
