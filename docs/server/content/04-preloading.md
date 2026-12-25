---
slug: preloading
title: Preloading & Hydrate
section: Core Guides
description: Overlap route data fetching with JS download using binary /__preload, synchronous inline preloads, and hydrate().
---

# Preloading & `hydrate()`

Traditional SPAs suffer from a cold-load waterfall: download HTML → download & parse JS → boot app → fetch auth → fetch page data. gapp eliminates that waterfall without running JavaScript on the server.

## Three preload modes

Every RPC declaration on a route or in `globalRpcs` chooses how it runs on initial `GET /...`:

- **`preload: true`** *(default)* — Runs in the background during `GET /...` while your Vite `index.html` flushes immediately. Results stream over `GET /__preload?id=...` as raw length-framed binary protobufs in parallel with JS download.
- **`preload: "inline"`** — Executes through `Dispatcher` before flushing HTML and embeds the binary frame as `window.__PRELOAD_INLINE__`. Hydrates **synchronously** before React's first paint (zero login flicker). Because inline RPCs delay HTML TTFB and base64-encode into `<head>`, reserve `"inline"` for tiny payloads such as user identity (`GetMe`) or a compact nav catalog. Failed inline RPCs (e.g. `UNAUTHENTICATED` for logged-out visitors) are omitted silently.
- **`preload: false`** — Client-only. Skipped during `GET /...` and fetched by the client router on `loadInitial()` and soft navigation. Use for slow secondary queries or RPCs requiring client-only state.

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
          { method: "app.Events/HallOfFame" },                  // parallel binary /__preload
          { method: "app.Events/GetHistory", preload: false },  // client-only
        ],
      }),
    },
  ],
  {
    rpc: { "app.Account": accountRpc, "app.Events": eventsRpc },
    // App-wide RPC loaded once, hydrated synchronously on frame 0
    globalRpcs: [{ method: "app.Account/GetMe", preload: "inline" }],
  },
);
```

## Hydrating on the client

Call the generated `hydrate(registry, router)` once in `main.tsx`, right before mounting React:

```tsx
import { hydrate } from "./generated/preload";

hydrate(registry, router);
createRoot(document.getElementById("root")!).render(<App />);
```

`hydrate()` executes in two steps automatically:
1. **Synchronously** decodes `window.__PRELOAD_INLINE__` into `registry` before returning — so `createRoot().render()` already has frame-0 data on its very first render.
2. **Asynchronously** awaits parallel `window.__PRELOAD__`, hydrates it into `registry`, and calls `router.loadInitial()` for any remaining unhydrated or `preload: false` route RPCs.

## HTML templates, SEO, and `Set-Cookie`

- `PreloadEngine` reads your built Vite `index.html` (`HtmlPath` / `html_path`, defaulting to `<public_dir>/index.html`) and injects only preload tags before `</head>`.
- `HeadFunc` / `head_func` injects per-route `<title>`, `<meta name="description">`, Open Graph tags, and `<link rel="canonical">`.
- Unmatched routes return a real HTTP `404` status alongside the SPA shell.
- `Set-Cookie` headers written by preload handlers (such as sliding session renewal or clearing an expired cookie on `401`) are forwarded onto `GET /` (inline) and `GET /__preload` (parallel).

> **Note:** Keep preloaded RPCs read-only. Never create database records or mutate state on `GET /`, because bots, link previewers, and browser prefetchers issue `GET` requests automatically.
