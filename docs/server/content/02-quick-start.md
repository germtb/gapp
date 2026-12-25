---
slug: quick-start
title: Quick Start
section: Getting Started
description: Install the gapp CLI, scaffold a project, and run local development with live codegen.
---

# Quick Start

## Prerequisites

- **Go 1.24+** (for the CLI and Go backend)
- **Node 20+** (for Vite and TypeScript)
- **Rust 1.88+** (only if using the Rust backend)
- No `protoc` installation is required — `gapp` embeds `protocompile`.

## Install the CLI

```bash
go install github.com/germtb/gapp/cmd/gapp@v0.6.1
```

## Scaffold a project

```bash
# Go server + React client
gapp init myapp --framework react -y

# Rust server + React client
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

## Adding more clients

Add additional clients (iOS/Swift, a second web app, etc.) under `"clients"` in [`gapp.json`](/docs/configuration) — `gapp codegen` generates typed bindings for your server and every configured client in one pass.

## Build for production

```bash
gapp build -o dist
```

This compiles your gapp server and builds your web assets into `dist/`, ready to run directly or package via the generated multi-stage `Dockerfile`.
