---
slug: vanilla-js
title: Vanilla JS
section: Web
description: Zero-dependency @gapp/client for Vanilla TypeScript/JavaScript apps — transport, RpcCallOptions, stores, router, and hydrate().
---

# Vanilla JS / TypeScript Client

`@gapp/client` has **zero runtime dependencies** (~11.2 KB gzipped) and works without React or any UI framework — in browsers and Node 20+.

## Config & per-call `RpcCallOptions`

`gapp codegen` exports `configure()` and ready-to-use `rpc.<Service>` clients from `./generated/preload` — every generated method accepts an optional second `RpcCallOptions` argument:

```ts
import { configure, rpc } from "./generated/preload";

// Optional — defaults to { url: "/rpc", credentials: "include", timeoutMs: 30_000 }
// Web apps use HttpOnly cookies automatically; pass `authToken` only for Node or cross-origin Bearer setups.
configure({
  timeoutMs: 15_000,
  onUnauthorized: () => handleExpiredSession(),
});

// Short timeout for startup fallback
await rpc.Account.Bootstrap({ deviceLabel: "web" }, { timeoutMs: 4000 });

// Suppress onUnauthorized hook (and any Bearer header) on login
await rpc.Account.Login({ username, password }, { skipAuth: true });

// Cancel when leaving a view, plus custom correlation header
const controller = new AbortController();
await rpc.Tasks.CreateTask(
  { title: "Ship web" },
  { signal: controller.signal, headers: { "X-Request-ID": requestId } },
);
```

## Mounting routes & stores without React

Use `createRouter`, `Store.subscribe`, and `hydrate()` directly in `main.ts`:

```ts
import { createRouter, hydrate } from "./generated/preload";
import { homeRoute } from "./routes/HomeRoute";
import "./stores/TaskStore";

const router = createRouter([homeRoute]);

hydrate(router);

const root = document.getElementById("root")!;
let cleanup: (() => void) | undefined;

const render = (meta: ReturnType<typeof router.current>) => {
  cleanup?.();
  root.innerHTML = "";
  cleanup = meta?.render(root);
};

render(router.current());
router.subscribe(render);
```

## Deadline guarantees

- Deadlines cover the **entire** call: async `headers()`, async `authToken()`, `fetch()`, and body reads.
- If a deadline expires or `signal` aborts while an async token provider is pending, the caller settles immediately and `fetch()` is never invoked.
- Caller aborts (`AbortError`) and timeouts (`TimeoutError`) remain cleanly distinguishable, and mutations are never silently retried.

## Using with custom state or routers

If you don't use `@gapp/client`'s `Store` or `Router`, wrap your transport with `withPreload(transport)` to consume parallel `/__preload` binary frames automatically, and call `readInline()` from `./generated/preload` to decode frame-0 inline preloads synchronously.
