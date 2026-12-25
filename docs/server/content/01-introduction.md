---
slug: introduction
title: Introduction
section: Getting Started
description: What gapp is, why it avoids SSR/RSC bloat, and how Go, Rust, TypeScript, and Swift share one protobuf contract.
---

# Introduction

**gapp** is a minimalistic, full-stack protobuf RPC framework for building web and native applications from a single `.proto` schema.

- **Servers**: Go (`github.com/germtb/gapp`) and Rust (`gapp` crate over Axum + Prost), wire-identical and verified by differential fuzzing.
- **Web clients**: `@gapp/client` (0 runtime deps, ~11 KB gz) and `@gapp/react` (~1.8 KB gz).
- **Native clients**: `Gapp` SwiftPM package for iOS 16+, macOS 13+, and Linux.
- **Tooling**: Single `gapp` CLI with embedded `protocompile` (no `protoc` required).

## Why gapp

Modern full-stack JS frameworks pay a steep tax in bundle size, memory, and SSR/RSC attack surface just to load data without waterfalls.

gapp takes a simpler path:

1. **One schema**: Define services and messages once in `.proto`. Generate Go/Rust service traits, TypeScript clients, Swift clients, and route preloaders.
2. **Binary RPCs**: Every unary call is `POST /rpc/<pkg>.<Service>/<Method>` with `application/x-protobuf`, structured JSON `RpcError` responses, and built-in CSRF protection.
3. **No SSR, no waterfalls**: The server serves your built Vite `index.html`, kicks off route RPCs in parallel during `GET /`, and streams length-framed binary protobufs over `/__preload` while JS downloads — plus optional `preload: "inline"` for tiny frame-0 payloads like `GetMe`.
4. **Full-duplex WebSockets**: Binary protobuf frames with header/subprotocol auth (never `?token=` in URLs), handshake + heartbeat deadlines, and jittered reconnect.

## Architecture

```text
proto/*.proto
   │
   ├── gapp codegen ──► Go interfaces / Rust traits + preload_routes
   ├── gapp codegen ──► TypeScript clients (RpcCallOptions) + preload hydrate()
   └── gapp codegen ──► Swift messages (Identifiable) + typed Sendable clients

Browser GET /league
   ├── HTML shell flushed immediately (built Vite index.html)
   ├── Optional window.__PRELOAD_INLINE__ (tiny sync RPCs, frame-0 paint)
   └── Parallel window.__PRELOAD__ = fetch("/__preload?id=...") (binary protobuf)
```
