---
slug: introduction
title: Introduction
section: Getting Started
description: Architecture overview of gapp — one protobuf schema, one server, native UI and unified RPC stores on every platform.
---

# Introduction

**gapp** keeps native UI and navigation on every platform (React or Vanilla JS on the web, SwiftUI on Apple platforms, Compose on Android and Desktop) while unifying your schema, transport, stores, auth, WebSockets, and web preloading around one `.proto` contract and a gapp server.

## How the pieces fit together

1. **[Protobuf](/docs/protobuf)**: Define unary and streaming RPCs once in `proto/*.proto`. `gapp codegen` compiles typed server interfaces and client stubs with no `protoc` install.
2. **Server ([Go](/docs/go), [Rust](/docs/rust), or any language)**: Implements your handlers over `POST /rpc/<Service>/<Method>` and `GET /ws/<Service>/<Method>`, serves static Vite assets, and runs route preloads on `GET /`.
3. **[Clients](/docs/clients) and [Stores](/docs/stores)**: Every client (`createClient` on Web, `GappClient` on Swift and Kotlin) shares the same per-call options, automatic `isLoading` tracking, and reactive `Store` / `GappStore` dispatch.
4. **[WebSockets](/docs/websockets)**: Streaming RPCs (`In -> stream Out` and `stream In -> stream Out`) compile to binary-protobuf WebSockets whose incoming frames flow into the same stores.
5. **[Preloading](/docs/preloading) and [Routing](/docs/routing)** *(Web)*: On initial page load, your server batches route RPCs into a parallel `/__preload` binary stream (or synchronous inline `<head>` bootstrap) while the browser downloads JS.

> This documentation site runs on a gapp server + `aidos-ui` — using inline `Docs/ListDocs` for the sidebar, parallel binary `/__preload` for each page, and live protobuf `Docs/SearchDocs` for `⌘K`.
