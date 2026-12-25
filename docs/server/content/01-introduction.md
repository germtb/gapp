---
slug: introduction
title: Introduction
section: Getting Started
description: Native UI on every platform, one protobuf core underneath — why gapp exists alongside web full-stack, cross-platform UI, and bare RPC tools.
---

# Introduction

**gapp** is a **unified application framework** built on one thesis: **native UI on every platform, one protobuf core underneath.**

Write each client in the UI toolkit that actually belongs on that platform — React or Vanilla JS on the web, SwiftUI on iOS & macOS, Compose on Android, or native desktop — while unifying your schema, transport, auth, WebSockets, and web preloading around a single `.proto` contract and a gapp server.

## Why gapp

Shipping one product across web, mobile, and desktop usually forces an awkward choice between three models:

- **Web full-stack frameworks** (Next.js, Remix, tRPC) assume the browser is your only client and pull a Node.js SSR server into production. The moment you ship an iOS or Android app, your architecture splits in two.
- **Cross-platform UI frameworks** (Flutter, React Native) unify code by replacing native widgets, trading away platform feel and shipping heavy web bundles.
- **Bare RPC libraries** (gRPC, ConnectRPC) stop at transport pipes, leaving every app to reinvent web cold-load preloading, reactive store updates, WebSocket reconnect lifecycles, and auth cookie plumbing.

gapp takes the middle path: **keep native UI and navigation on every platform, unify the domain RPC core beneath it.**

Design small, composable domain RPCs once in `.proto`. Web clients compose and batch them into one parallel `/__preload` round-trip (no screen-specific BFF endpoints needed), while native clients compose the exact same RPCs directly inside idiomatic SwiftUI `@Observable` / `NavigationStack` or Android ViewModels.

## What gapp gives you

1. **One language-agnostic contract**: Define unary RPCs and binary WebSocket messages once in `.proto`. Any language with a Protobuf compiler can implement a gapp server or client via the plain HTTP + Protobuf [Wire Protocol](/docs/wire-protocol), alongside first-party SDKs under **Backends**, **Web**, and **Native**.
2. **Typed binary WebSockets**: Full-duplex protobuf frames across server, browser, and native apps with header, cookie, or subprotocol auth (never `?token=` in URLs), handshake and heartbeat deadlines, and jittered reconnects.
3. **Fast web cold loads**: For web clients, your gapp server serves built Vite assets directly and overlaps binary route preloading (`/__preload`) with JS download — with optional frame-0 inline hydration (`preload: "inline"`) and transport-level `withPreload(transport)`.
4. **Minimal, inspectable footprint**: One server handles RPCs, WebSockets, and static assets directly (~12–25 MB RSS on compiled backends), 13 KB gzipped web runtime with zero runtime dependencies, and `gapp call` for JSON CLI inspection of binary endpoints.

> **Note:** This documentation site itself runs on a gapp server + `aidos-ui` — using inline `ListDocs` preloading for the sidebar, parallel binary `/__preload` for each page, and live protobuf `SearchDocs` for `⌘K`.

## Footprint

| Metric | Value |
|---|---|
| Shared contract | 1 `.proto` schema across server, web, and native |
| Web runtime (`@gapp/client` + `@gapp/react`) | **13.0 KB gzipped** (0 runtime dependencies) |
| Server memory (idle compiled binary) | **~12–25 MB RSS** |
| Wire encoding | Binary `application/x-protobuf` |
