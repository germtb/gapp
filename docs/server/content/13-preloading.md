---
slug: preloading
title: Preloading
section: Web
description: Overlap route data fetching with JS download using binary /__preload, synchronous inline preloads, and hydrate().
---

# Preloading

Traditional SPAs suffer from a cold-load waterfall: download HTML → download & parse JS → boot app → fetch auth → fetch page data. gapp eliminates that waterfall by running route RPCs during `GET /` and streaming binary protobuf responses alongside your JS bundle.

## Three preload modes

Every RPC declaration on a route or in `globalRpcs` chooses how it runs on initial `GET /...`:

- **`preload: true`** *(default)* — Runs in the background during `GET /...` while your Vite `index.html` flushes immediately. Results stream over `GET /__preload?id=...` as raw length-framed binary protobufs in parallel with JS download.
- **`preload: "inline"`** — Executes through `Dispatcher` before flushing HTML and embeds the binary frame as `window.__PRELOAD_INLINE__`. Hydrates **synchronously** before your UI mounts (avoiding post-mount login flash). Because inline RPCs delay HTML TTFB and base64-encode into `<head>`, reserve `"inline"` for tiny payloads such as user identity (`GetMe`) or a compact nav catalog. For session checks in `globalRpcs`, return an anonymous `200` response (e.g. `optional User user`) rather than `401` so logged-out visitors hydrate without triggering a follow-up request.
- **`preload: false`** — Client-only. Skipped during `GET /...` and fetched by the client router on `loadInitial()` and soft navigation. Use for slow secondary queries or RPCs requiring client-only state.

```ts
// client/src/routes/index.ts
import { client } from "../client";
import { createRouter } from "../generated/preload";

export const router = createRouter(
  [
    { path: "/", factory: () => ({ screen: "home" }) },
    {
      path: "/tasks",
      factory: () => ({
        screen: "tasks",
        rpcs: [
          { method: "Tasks/ListTasks" },                    // parallel binary /__preload
          { method: "Tasks/ListActivity", preload: false }, // client-only
        ],
      }),
    },
  ],
  {
    client,
    // App-wide RPC loaded once, hydrated synchronously before mount (never re-run on revalidate)
    globalRpcs: [{ method: "Account/GetMe", preload: "inline", once: true }],
  },
);
```

## Hydrating on the client

Call `hydrate(client, router)` once in `main.tsx`, right before mounting your UI. Use `beforeInitialLoad` when startup needs a one-time bootstrap step (such as creating a guest session via `POST`) between preload hydration and `router.loadInitial()`:

```tsx
import { client } from "./client";
import { hydrate } from "./generated/preload";
import { router } from "./routes";

hydrate(client, router, {
  beforeInitialLoad: async () => {
    if (!accountStore.getState().user) {
      await client.rpc.Account.Bootstrap({});
    }
  },
});
createRoot(document.getElementById("root")!).render(<App />);
```

`hydrate()` runs in three ordered steps:
1. **Synchronously** decodes `window.__PRELOAD_INLINE__` into your stores before returning.
2. **Asynchronously** awaits parallel `window.__PRELOAD__` and hydrates it into your stores.
3. Awaits optional `beforeInitialLoad()`, then calls `router.loadInitial()` for any remaining route RPCs (`once: true` declarations already satisfied by preload or `beforeInitialLoad` are skipped on initial load and `router.revalidate()` until `router.invalidate()`).

On the server, handlers can inspect `gapp.IsPreload(ctx)` (Go) or `ctx.source == RpcSource::Preload` (Rust) to guarantee read-only behavior during speculative `GET /` preloads.

## Configuration and production notes

- `PreloadEngine` reads your built Vite `index.html` (`HtmlPath` / `html_path`, defaulting to `<public_dir>/index.html`) and injects only preload tags before `</head>`.
- `HeadFunc` / `head_func` injects per-route `<title>`, `og:title`, `<meta name="description">`, `og:description`, `og:image`, and `<link rel="canonical">`.
- Configure `PreloadTimeout` / `preload_timeout` (defaults to `2s`) to bound preload RPC latency.
- On a single binary or behind sticky sessions, `GET /__preload?id=...` consumes the exact in-flight task started during `GET /` (`id` is a 128-bit random one-shot token with a 10s TTL embedded in the `no-store` HTML response). Behind a non-sticky multi-replica load balancer, a miss safely falls back to `path=` and executes on the receiving replica.
- `Set-Cookie` headers written by preload handlers (such as sliding session renewal or clearing an expired cookie on `401`) are forwarded onto `GET /` (inline) and `GET /__preload` (parallel).

> **Note:** Keep preloaded RPCs read-only. Never create database records or mutate state on `GET /`, because bots, link previewers, and browser prefetchers issue `GET` requests automatically.
