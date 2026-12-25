---
slug: introduction
title: Introduction
section: Getting Started
description: Why gapp exists, how protobuf replaces REST/tRPC/OpenAPI glue, and how binary preloading eliminates waterfalls without SSR.
---

# Introduction

**gapp** is a minimalistic full-stack RPC framework built around a single `.proto` contract.

Instead of coupling your API to JavaScript on the server or maintaining separate REST schemas for web and mobile clients, gapp generates typed server interfaces, a 13 KB web client with binary preloading, and native mobile clients from the same protobuf definitions.

## Motivation

Building a modern web and native application usually forces uncomfortable trade-offs:

- **Why run a JavaScript SSR server just to avoid client fetch waterfalls?** Rendering React on the server adds memory overhead, hydration bugs, and a larger security surface — when all you actually wanted was data ready before the first paint.
- **Why define your API twice?** TypeScript-only RPC layers like tRPC break down the moment you add a Go/Rust backend or a native iOS/Android app. OpenAPI codegen drifts and ships verbose JSON.
- **Why hand-wire loading states, request cancellation, and WebSocket reconnects in every app?** Transport deadlines, stale-response suppression, route preloading, and auth cookies are generic infrastructure that belong in the framework.

## How gapp works

1. **One language-agnostic schema**: Define unary RPCs and binary WebSocket messages in `.proto`. First-party runtimes ship for **Go**, **Rust**, **TypeScript/React**, and **Swift** — and because the wire protocol is plain HTTP + Protobuf, any language (such as Kotlin for Android, Python, or Dart) can speak it directly.
2. **Preloading without SSR**: On `GET /route`, the server immediately serves your built Vite `index.html`, kicks off route RPCs in the background, and streams binary length-framed protobufs over `GET /__preload` while JS downloads. Tiny RPCs like `GetMe` can be marked `preload: "inline"` to hydrate synchronously before frame 0.
3. **One reactive store pipeline**: Generated clients integrate with `StoreRegistry` and `Router`, handling cancellation, deadlines, stale-response suppression, and targeted cache invalidation.
4. **Single-binary production deployment**: No Node server in production. Ship one static Go or Rust binary alongside your Vite static assets.

> **Note:** This documentation site itself runs on `gapp` + `aidos-ui` — using inline `ListDocs` preloading for the sidebar, parallel binary `/__preload` for each page, and live protobuf `SearchDocs` for `⌘K`.

## Footprint

| Metric | Value |
|---|---|
| Client runtime (`@gapp/client` + `@gapp/react`) | **13.0 KB gzipped** (0 runtime dependencies) |
| Server runtime memory (idle static binary) | **~12–25 MB RSS** (Go or Rust) |
| Wire encoding | Binary `application/x-protobuf` |
| Production server requirement | Single binary (no Node.js runtime) |
