---
slug: quick-start
title: Quick Start
section: Getting Started
description: Install the gapp CLI, scaffold a server and web client, add an iOS/macOS Swift client from the same schema, and run local development.
---

# Quick Start

## Prerequisites

- **Go 1.24+** (for the CLI and Go backend)
- **Node 20+** (for Vite and TypeScript clients)
- **Rust 1.88+** (only if using the Rust backend)
- **SwiftProtobuf** (`brew install swift-protobuf`, only if generating a Swift client)
- No `protoc` installation is required — `gapp` embeds `protocompile`.

## Install the CLI

```bash
go install github.com/germtb/gapp/cmd/gapp@v0.6.1
```

## Scaffold a project

```bash
# Go server + React web client
gapp init myapp --framework react -y

# Rust server + React web client
gapp init myapp --backend rust --framework react -y
```

## Start development

```bash
cd myapp
gapp run --port 8080
```

`gapp run` launches three coordinated loops:
1. File watchers on `proto/`, web client route directories, and `gapp.json` that automatically run `gapp codegen`.
2. Your gapp server with automatic rebuilds on server changes.
3. Vite dev server with HMR, proxying `/rpc` and `/__preload` to your gapp server.

## Add an iOS / macOS client

Add a Swift client next to `"web"` in `gapp.json` at the repo root:

```json
{
  "proto": "proto",
  "server": { "dir": "server" },
  "clients": {
    "web": { "lang": "ts", "dir": "client" },
    "ios": { "lang": "swift", "out": "ios/MyApp/Generated" }
  }
}
```

Run `gapp codegen` (or save `gapp.json` while `gapp run` is running) — it emits `*.pb.swift` messages and `GappService.swift` into `ios/MyApp/Generated/` alongside your server and web bindings.

In Xcode or `Package.swift`, add `https://github.com/germtb/gapp` (`v0.6.1`), include `ios/MyApp/Generated/`, and call the exact same `AppService` RPCs from SwiftUI:

```swift
import Gapp
import SwiftUI

let rpc = GappClient(baseURL: URL(string: "http://localhost:8080")!)
let api = AppServiceClient(client: rpc)

// Item auto-conforms to SwiftUI Identifiable via its `string id` field
let resp = try await api.getItems(.init())
let created = try await api.createItem(.with { $0.title = "Ship iOS" })
```

See [Swift](/docs/swift) for `Keychain` auth tokens, per-call deadlines, and `GappWebSocket`, or [`gapp.json`](/docs/configuration) for adding more clients.

## Build for production

```bash
gapp build -o dist
```

This compiles your gapp server and builds your web assets into `dist/`, ready to run directly or package via the generated multi-stage `Dockerfile`.
