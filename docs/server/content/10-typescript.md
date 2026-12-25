---
slug: typescript
title: TypeScript
section: Runtimes
description: Zero-dependency @gapp/client transport with per-call RpcCallOptions, end-to-end deadlines, and cancellation.
---

# TypeScript Client

`@gapp/client` has **zero runtime dependencies** (~11.2 KB gzipped) and works in browsers and Node 20+.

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

## Deadline guarantees

- Deadlines cover the **entire** call: async `headers()`, async `authToken()`, `fetch()`, and body reads.
- If a deadline expires or `signal` aborts while an async token provider is still pending, the caller settles immediately and `fetch()` is never invoked.
- Caller aborts (`AbortError`) and timeouts (`TimeoutError`) remain cleanly distinguishable, and mutations are never silently retried.
