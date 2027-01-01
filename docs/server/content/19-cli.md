---
slug: cli
title: CLI
section: Reference
description: Command reference for the protoc-free gapp CLI — init, add client, codegen, run, build, call, and doctor.
---

# CLI

Install the single-binary `gapp` CLI (zero `protoc` dependency):

```bash
go install github.com/germtb/gapp/cmd/gapp@v0.11.0
```

## Commands

| Command | Description |
|---|---|
| `gapp init <name>` | Create a new project (`--server go\|rust`, `--clients react\|vanilla\|ios\|kotlin[,...]`, `--module`, `-y`) |
| `gapp add client <kind>` | Add a `react`, `vanilla`, `ios`, or `kotlin` client to an existing project (`--name`, `--dir`, `--project`) |
| `gapp codegen` | Compile `proto/` for server and all configured clients (`--project`, `--client`, `--proto`, `--preload-only`) |
| `gapp run [path]` | Run server + web client dev server + file watchers (`-p`/`--port`, `--client`) |
| `gapp build [path]` | Build production server binary + web assets (`-o`, `--client`) |
| `gapp call <url> <Service/Method> [json]` | Invoke any binary protobuf RPC with JSON input/output (`--project`, `--proto`, `-H`) |
| `gapp doctor` | Validate `gapp.json`, toolchains, preload methods, generated file staleness, and runtime version alignment (`--project`) |

## Examples

```bash
# Scaffold a project with a server, React web client, and Swift iOS client
gapp init myapp --server go --clients react,ios

# Add a Kotlin client later
gapp add client kotlin

# Run codegen for one client only
gapp codegen --client ios

# Test a live binary protobuf RPC directly from the terminal
gapp call http://localhost:8080 Tasks/CreateTask '{"title":"Ship it"}' \
  -H "Authorization: Bearer $TOKEN"
```

See [`gapp.json`](/docs/configuration) for all project configuration options.
