---
slug: vanilla-js
title: Vanilla JS
section: Clients
description: Zero-dependency @gapp/client for Vanilla TypeScript/JavaScript apps — transport, RpcCallOptions, stores, router, and hydrate().
---

# Vanilla JS / TypeScript Client

`@gapp/client` has **zero runtime dependencies** (~11.2 KB gzipped) and works without React or any UI framework — in browsers and Node 20+.

## Transport & per-call `RpcCallOptions`

Generated `ts-proto` service clients accept an optional second `RpcCallOptions` argument on every method:

```ts
import { createRpcTransport } from "@gapp/client";
import { AccountClientImpl } from "./generated/account";

const transport = createRpcTransport({
  url: "/rpc",
  timeoutMs: 15_000,
  authToken: () => getToken(),
  onUnauthorized: () => handleExpiredSession(),
});

const account = new AccountClientImpl(transport);

// Short timeout for startup fallback
await account.Bootstrap({ deviceLabel: "web" }, { timeoutMs: 4000 });

// Skip existing Authorization header and onUnauthorized hook on login
await account.Login({ username, password }, { skipAuth: true });

// Cancel when leaving a view, plus custom correlation header
const controller = new AbortController();
await account.Play(move, {
  signal: controller.signal,
  headers: { "X-Request-ID": requestId },
});
```

## Mounting routes & stores without React

Use `Router`, `Store.subscribe`, and `hydrate()` directly in `main.ts`:

```ts
import { Router } from "@gapp/client";
import { hydrate } from "./generated/preload";
import { registry, rpc } from "./rpc";
import { homeRoute } from "./routes/HomeRoute";

const router = new Router([homeRoute], { rpc });

hydrate(registry, router);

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
