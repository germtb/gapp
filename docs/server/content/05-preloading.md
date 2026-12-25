---
slug: preloading
title: Binary Preloading & Hydrate
section: Core Concepts
description: Eliminate client waterfalls with built Vite index.html templates, parallel binary /__preload, inline frame-0 RPCs, and hydrate().
---

# Binary Preloading & `hydrate()`

gapp eliminates initial page-load waterfalls without running JavaScript on the server (zero SSR/RSC complexity).

## Three preload modes

Declare RPC dependencies on routes or app-wide `globalRpcs`:

- **`preload: true`** *(default)* — Server starts the RPC in the background on `GET /`, flushes your built Vite `index.html` immediately, and streams binary length-framed protobufs over `GET /__preload?id=...` while JS downloads.
- **`preload: "inline"`** — Server executes the RPC through `Dispatcher` during `GET /` (reusing your cookie/auth middleware) and embeds the binary frame as `window.__PRELOAD_INLINE__`. Hydrates synchronously before React's first paint. Because inline RPCs block HTML TTFB and base64-encode into `<head>`, use `"inline"` only for tiny payloads (e.g. `GetMe` or sidebar nav). Failed inline RPCs (such as `UNAUTHENTICATED` for logged-out users) are silently omitted.
- **`preload: false`** — Client-only. Skipped during `GET /`, fetched automatically by the client router on `loadInitial()` and soft navigation.

```ts
// client/src/routes/index.ts
export const router = new Router(
  [
    { path: "/", factory: () => ({ screen: "home" }) },
    {
      path: "/league",
      factory: () => ({
        screen: "league",
        rpcs: [
          { method: "app.Events/HallOfFame" },                  // parallel /__preload
          { method: "app.Events/GetLeague", preload: false },   // client-only
        ],
      }),
    },
  ],
  {
    rpc: { "app.Account": accountRpc, "app.Events": eventsRpc },
    globalRpcs: [{ method: "app.Account/GetMe", preload: "inline" }],
  },
);
```

## Single-call client hydration

In `main.tsx`, call `hydrate(registry, router)` **before** rendering React:

```tsx
import { hydrate } from "./generated/preload";

hydrate(registry, router);
createRoot(document.getElementById("root")!).render(<App />);
```

`hydrate()` executes in two stages automatically:
1. **Synchronously** decodes & hydrates `window.__PRELOAD_INLINE__` before returning (frame-0 paint with zero flicker).
2. **Asynchronously** awaits parallel `window.__PRELOAD__`, hydrates it into `registry`, and runs `router.loadInitial()` for any remaining client-only RPCs.

## HTML templates, SEO & `Set-Cookie`

- `PreloadEngine` reads your built Vite `index.html` (`HtmlPath` / `html_path`, defaulting to `<public_dir>/index.html`) and injects only `<script>` preload tags before `</head>`.
- `HeadFunc` / `head_func` injects per-route `<title>`, `<meta name="description">`, `og:title`, `og:description`, `og:image`, and `<link rel="canonical">`.
- Unknown routes return a real HTTP `404` status while still serving the SPA shell.
- `Set-Cookie` headers written inside preload handlers (e.g. sliding session refresh or clearing an expired cookie on `401`) are forwarded onto `GET /` (inline) and `GET /__preload` (parallel).
