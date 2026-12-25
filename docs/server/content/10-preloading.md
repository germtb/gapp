---
slug: preloading
title: Preloading & Hydrate
section: Web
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
import { createRouter } from "../generated/preload";
import { registry, transport } from "../rpc";

export const router = createRouter(
  [
    { path: "/", factory: () => ({ screen: "home" }) },
    {
      path: "/tasks",
      factory: () => ({
        screen: "tasks",
        rpcs: [
          { method: "app.tasks.Tasks/ListTasks" },                    // parallel binary /__preload
          { method: "app.tasks.Tasks/ListActivity", preload: false }, // client-only
        ],
      }),
    },
  ],
  {
    transport,
    registry,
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

## Transport-level preloading (custom routers & stores)

You do **not** have to use gapp's `Store` or `Router` to benefit from binary preloading:

- Wrap your transport with `withPreload(transport)` — it reads `window.__PRELOAD_METHODS__` and intercepts matching calls one-shot from the in-flight `/__preload` binary batch with zero generated decoder maps, honoring your transport's default `timeoutMs` and per-call `RpcCallOptions`.
- Use `readInline()` from `./generated/preload` (or `readInlinePreloads(requestDecoders, responseDecoders)`) before mounting your UI to seed any client store synchronously on frame 0.
- Point `clients.<name>.routes` in `gapp.json` at a typed TypeScript file declaring `{ path, rpcs }` entries (using `AppRpcDeclaration` from `./generated/preload`) so `gapp codegen` generates your server's preload tables (`RoutePreloads`/`GlobalPreloads` in Go; `route_preloads()`/`global_preloads()`/`build_preload_request` in Rust) regardless of which router you use:

```ts
// web/src/routes/preloads.ts
import type { AppRpcDeclaration } from "../generated/preload";

export const globalRpcs: AppRpcDeclaration[] = [
  { method: "app.Account/GetMe", preload: "inline" },
];

export const preloadRoutes: Array<{ path: string; rpcs: AppRpcDeclaration[] }> = [
  { path: "/posts/:slug", rpcs: [{ method: "app.Posts/GetPost", params: { slug: ":slug" } }] },
];
```

## HTML templates, SEO, timeouts & multi-replica notes

- `PreloadEngine` reads your built Vite `index.html` (`HtmlPath` / `html_path`, defaulting to `<public_dir>/index.html`) and injects only preload tags before `</head>`.
- `HeadFunc` / `head_func` injects per-route `<title>`, `og:title`, `<meta name="description">`, `og:description`, `og:image`, and `<link rel="canonical">`.
- Configure `PreloadTimeout` / `preload_timeout` (defaults to `2s`) to bound preload RPC latency.
- On a single binary or behind sticky sessions, `GET /__preload?id=...` reuses the exact in-flight task started during `GET /`. Behind a non-sticky multi-replica load balancer, a miss safely falls back to `path=` and executes on the receiving replica.
- `Set-Cookie` headers written by preload handlers (such as sliding session renewal or clearing an expired cookie on `401`) are forwarded onto `GET /` (inline) and `GET /__preload` (parallel).

> **Note:** Keep preloaded RPCs read-only. Never create database records or mutate state on `GET /`, because bots, link previewers, and browser prefetchers issue `GET` requests automatically.
