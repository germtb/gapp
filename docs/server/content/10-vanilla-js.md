---
slug: vanilla-js
title: Vanilla JS
section: Web
description: Zero-dependency @gapp/client for Vanilla TypeScript/JavaScript apps — router, stores, RpcCallOptions, and hydrate().
---

# Vanilla JS / TypeScript Client

`@gapp/client` has **zero runtime dependencies** (~11.2 KB gzipped) and works without React or any UI framework — in browsers and Node 20+.

## Mounting routes & stores without React

Use `createRouter`, `Store.subscribe`, and `hydrate()` directly in `main.ts`. Passing `transport` to `createRouter` configures both route loads and all `rpc.<Service>.*` calls in one place (omit `transport` if same-origin `"/rpc"` defaults are enough):

```ts
import { createRouter, hydrate } from "./generated/preload";
import { homeRoute } from "./routes/HomeRoute";
import "./stores/TaskStore";

const router = createRouter([homeRoute], {
  transport: {
    timeoutMs: 15_000,
    onUnauthorized: () => handleExpiredSession(),
  },
});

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

## Per-call `RpcCallOptions`

Every method on `rpc.<Service>` accepts an optional second `RpcCallOptions` argument (including any standard `fetch` `RequestInit` option such as `keepalive`, `cache`, or `priority`):

```ts
import { rpc } from "./generated/preload";

// Short timeout for startup fallback
await rpc.Account.Bootstrap({ deviceLabel: "web" }, { timeoutMs: 4000 });

// Suppress onUnauthorized hook on login
await rpc.Account.Login({ username, password }, { skipAuth: true });

// Keep request alive during page unload
await rpc.Account.Logout({}, { keepalive: true });

// Cancel when leaving a view, plus custom correlation header
const controller = new AbortController();
await rpc.Tasks.CreateTask(
  { title: "Ship web" },
  { signal: controller.signal, headers: { "X-Request-ID": requestId } },
);
```

## Deadline guarantees

- Deadlines cover the **entire** call: async `headers()`, async `authToken()`, `fetch()`, and body reads.
- If a deadline expires or `signal` aborts while an async token provider is pending, the caller settles immediately and `fetch()` is never invoked.
- Caller aborts (`AbortError`) and timeouts (`TimeoutError`) remain cleanly distinguishable, and mutations are never silently retried.

## Using without `createRouter`

If you skip gapp's `Router` or `Store` (e.g. a Node script or custom router), call `configure({ url, timeoutMs, onUnauthorized })` directly — or wrap a `createRpcTransport(...)` with `withPreload(transport)` and call `readInline()` from `./generated/preload` to consume preloads at the transport layer.
