---
slug: quick-start
title: Quick Start
section: Getting Started
description: Install the gapp CLI, scaffold a Go or Rust full-stack project, and start local development in under a minute.
---

# Quick Start

## Install the CLI

Requires Go 1.24+ and Node 20+ (plus Rust 1.88+ for the Rust backend). No `protoc` installation is required.

```bash
go install github.com/germtb/gapp/cmd/gapp@v0.6.1
```

## Create a project

Scaffold a React or Vanilla TypeScript app with either Go or Rust on the server:

```bash
# Go backend + React
gapp init myapp --framework react -y

# Rust backend + React
gapp init myapp --backend rust --framework react -y
```

## Run in development

```bash
cd myapp
gapp run --port 8080
```

`gapp run` starts:
- Proto and route file watchers (auto-running `gapp codegen` on changes)
- Your Go or Rust API server with automatic rebuild/restart
- Vite dev server with HMR proxying `/rpc` and `/__preload`

## Build for production

```bash
gapp build -o dist
```

Produces a self-contained binary and built client assets in `dist/` (plus a multi-stage `Dockerfile` ready for Hetzner or Fly.io).
