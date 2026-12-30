---
slug: quick-start
title: Quick Start
section: Getting Started
description: Install the gapp CLI, scaffold a server with web and iOS clients, add clients later, and run local development.
---

# Quick Start

## Prerequisites

- **Go 1.24+** (for the CLI and Go servers)
- **Node 20+** (only if using TypeScript web clients)
- **Rust 1.88+** (only if using a Rust server)
- **SwiftProtobuf** (`brew install swift-protobuf`, only if using a Swift client)
- **JDK 17+ & Gradle** (only if using a Kotlin client)
- No `protoc` installation is required — `gapp` embeds `protocompile`.

## Install the CLI

```bash
go install github.com/germtb/gapp/cmd/gapp@v0.10.0
```

## Scaffold a project

```bash
# Go server + React web client
gapp init myapp --server go --clients react

# Rust server + React web + Swift & Kotlin clients
gapp init myapp --server rust --clients react,ios,kotlin

# Server + native mobile/desktop clients only (no web)
gapp init myapp --server go --clients ios,kotlin
```

## Add clients later

You can add a new client to any existing project at any time — `gapp add client` scaffolds the directory, updates [`gapp.json`](/docs/configuration), and runs codegen:

```bash
gapp add client ios
gapp add client kotlin
gapp add client react --name admin --dir admin
```

## Start development

```bash
cd myapp
gapp run --port 8080
```

`gapp run` launches coordinated dev loops:
1. File watchers on `proto/`, web client route directories, and `gapp.json` that automatically run `gapp codegen`.
2. Your gapp server with automatic rebuilds on server changes.
3. Vite dev server with HMR (when a web client is present), proxying `/rpc`, `/ws`, and `/__preload` to your gapp server.

If you scaffolded native clients, open `ios/Package.swift` in Xcode (or `swift build` in `ios/`) or open `kotlin/` in IntelliJ / Android Studio — both connect straight to `http://localhost:8080`.

## Build for production

```bash
gapp build -o dist
```

This compiles your gapp server and builds your web assets into `dist/`, ready to run directly or package via the generated multi-stage `Dockerfile`.
