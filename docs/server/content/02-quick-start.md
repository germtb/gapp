---
slug: quick-start
title: Quick Start
section: Getting Started
description: Install the gapp CLI, scaffold a Go or Rust app with web and native clients, and run local development with live codegen.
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
1. File watchers on `proto/` and `client/src/routes/` that automatically run `gapp codegen`.
2. Your Go or Rust backend server with automatic rebuilds on server changes.
3. Vite dev server with HMR, proxying `/rpc` and `/__preload` to your backend.

## Build for production

```bash
gapp build -o dist
```

This compiles your backend binary and builds your Vite client bundle into `dist/`, ready to run directly or package via the generated multi-stage `Dockerfile`.
