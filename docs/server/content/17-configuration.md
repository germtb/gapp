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
  "$schema": "https://raw.githubusercontent.com/germtb/gapp/main/gapp.schema.json",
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
    },
    "kotlin": {
      "lang": "kotlin",
      "dir": "kotlin",
      "out": "kotlin/src/main/kotlin/generated",
      "package": "com.example.app"
    }
  }
}
```

## Top-level fields

| Field | Default | Description |
|---|---|---|
| `$schema` | *(optional)* | JSON Schema URL (`gapp.schema.json`) for VS Code / Cursor autocomplete |
| `proto` | `proto` | Directory containing `.proto` files |
| `server` | `server/` | Server layout, build targets, and server codegen config |
| `clients` | `web` (`client/`) | Map of named client targets (each owns its `lang`, `dir`, `out`, and options) |

## `server` fields

| Field | Default | Description |
|---|---|---|
| `lang` | auto | Server language (`go` or `rust`) |
| `dir` | `server` | Server source directory |
| `out` | `<dir>/generated` | Generated server code (`<dir>/src/generated` for Rust) |
| `preloadOut` | `<out>/preload_routes.*` | Generated server preload routes file |
| `assets` | `<dir>/public` | Built web assets directory bundled by `gapp build` |
| `buildOut` | `build` | Production output directory for `gapp build` |
| `cargoPackage`, `cargoBin` | auto | Cargo workspace package (`-p`) and binary (`--bin`) |
| `sharedModels`, `externPaths`, `typeAttributes`, `fieldAttributes`, `btreeMap` | empty | Shared Prost config consumed by both `gapp codegen` and `gapp-build` |

## `clients.<name>` fields

| Field | Default | Description |
|---|---|---|
| `lang` | required | Client target language (`ts`, `swift`, or `kotlin`) |
| `dir` | none | Client root directory (used by `gapp run --client` and `gapp build --client`) |
| `out` | derived | `<dir>/src/generated` (ts), `<dir>/Generated` (swift), or `<dir>/src/main/kotlin/generated` (kotlin) |
| `package` | proto pkg | Kotlin: package name for generated `GappService.kt` |
| `routes` | `<dir>/src/routes` | TypeScript routes directory scanned for web HTML preloads (set `""` to opt out) |
| `protos` | all | Optional subset of `.proto` files for this client (transitive imports included automatically) |
| `options` | defaults | Extra/override protoc plugin options (`Visibility=Public` default for Swift) |
| `identityFields` | `{}` | Swift: validated proto message → scalar field map for SwiftUI `Identifiable` |

> **Note:** `gapp.json` is strictly project layout & codegen config (web preload routes stay typed in TypeScript under `clients.<name>.routes`). Unknown keys are rejected strictly at parse time.
