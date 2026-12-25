---
slug: introduction
title: Introduction
section: Getting Started
description: Native UI on every platform, one protobuf core underneath — why gapp exists alongside web full-stack, cross-platform UI, and bare RPC tools.
---

# Introduction

**gapp** is a **unified application framework** built on one thesis: **native UI on every platform, one protobuf core underneath.**

Write each client in the UI toolkit that actually belongs on that platform — React or Vanilla JS on the web, SwiftUI on iOS & macOS, Compose on Android, or native desktop — while unifying your schema, transport, auth, WebSockets, and web preloading around a single `.proto` contract and a single Go or Rust server.

## Why gapp

Shipping one product across web, mobile, and desktop usually forces an awkward choice between three models:

- **Web full-stack frameworks** (Next.js, Remix, tRPC) assume the browser is your only client and pull a Node.js SSR server into production. The moment you ship an iOS or Android app, your architecture splits in two.
- **Cross-platform UI frameworks** (Flutter, React Native) unify code by replacing native widgets, trading away platform feel and shipping heavy web bundles.
- **Bare RPC libraries** (gRPC, ConnectRPC) stop at transport pipes, leaving every app to reinvent web cold-load preloading, reactive store updates, WebSocket reconnect lifecycles, and auth cookie plumbing.

gapp takes the middle path: **keep native UI on every platform, unify everything beneath it.**

## What gapp gives you

1. **One language-agnostic contract**: Define unary RPCs and binary WebSocket messages once in `.proto`. First-party runtimes ship for **Go** and **Rust** on the server and **Vanilla JS**, **React**, and **Swift** on clients — and any protobuf language (Kotlin, Python, Dart) speaks the plain HTTP + Protobuf [Wire Protocol](/docs/wire-protocol).
2. **Web without Node SSR**: On `GET /route`, your Go or Rust server immediately serves your built Vite `index.html`, kicks off route RPCs through the same `Dispatcher` and auth middleware, and streams binary length-framed protobufs over `GET /__preload` in parallel with JS download. Tiny RPCs like `GetMe` can use `preload: "inline"` to hydrate synchronously on frame 0 via `hydrate()` — or use `withPreload(transport)` with TanStack Query / SWR.
3. **Typed binary WebSockets**: Full-duplex protobuf frames with header, cookie, or subprotocol auth (never `?token=` in URLs), handshake and heartbeat deadlines, and jittered reconnects.
4. **Minimal, inspectable footprint**: Single static Go or Rust binary in production (~12–25 MB RSS), 13 KB gzipped web runtime with zero runtime dependencies, and `gapp call` for JSON CLI inspection of binary endpoints.

> **Note:** This documentation site itself runs on `gapp` + `aidos-ui` — using inline `ListDocs` preloading for the sidebar, parallel binary `/__preload` for each page, and live protobuf `SearchDocs` for `⌘K`.

## Footprint

| Metric | Value |
|---|---|
| Web runtime (`@gapp/client` + `@gapp/react`) | **13.0 KB gzipped** (0 runtime dependencies) |
| Server memory (idle static binary) | **~12–25 MB RSS** (Go or Rust) |
| Wire encoding | Binary `application/x-protobuf` |
| Production server requirement | Single binary (no Node.js runtime) |
