---
slug: clients
title: TypeScript, React & Swift Clients
section: Clients
description: Per-call RpcCallOptions with end-to-end deadlines, React router bindings, and native SwiftPM GappClient & Identifiable models.
---

# TypeScript, React & Swift Clients

## TypeScript (`@gapp/client`)

Zero runtime dependencies (~11.2 KB gzipped). Generated service clients accept per-call `RpcCallOptions`:

```ts
import { createRpcTransport } from "@gapp/client";
import { AccountClientImpl } from "./generated/account";

const transport = createRpcTransport({
  url: "/rpc",
  timeoutMs: 15_000,
  authToken: () => getToken(), // optional; skipped when skipAuth: true
  onUnauthorized: () => redirectToLogin(),
});

const account = new AccountClientImpl(transport);

// Per-call timeout, cancellation, skipAuth, and custom headers
await account.Bootstrap({ deviceLabel: "web" }, { timeoutMs: 4000 });
await account.Login(creds, { skipAuth: true });
await account.Play(req, { signal: controller.signal, headers: { "X-Request-ID": id } });
```

Deadlines cover the **entire** call — async `headers`, `authToken`, `fetch`, and body reads — settling immediately on expiry or abort without ever issuing a late network request.

## React (`@gapp/react`)

Thin bindings (~1.8 KB gzipped) built on `useSyncExternalStore` (React 18 & 19):

```tsx
import {
  RouterProvider,
  RouteView,
  Link,
  useStore,
  useParams,
  useSearchParams,
  useNavigate,
  useIsActive,
  useIsNavigating,
} from "@gapp/react";
```

- `Link` uses `forwardRef` and composes cleanly with UI libraries like `aidos-ui` via `BaseLinkComponentOverrideContext`.
- `useStore(store, selector, shallowEqual)` avoids redundant re-renders.

## Swift (`Gapp` SwiftPM — iOS 16+ / macOS 13+)

Add `https://github.com/germtb/gapp` (tag `v0.6.1`) in SwiftPM / XcodeGen, and pass `--swift-out` (or `"swiftOut"` in `gapp.json`) to `gapp codegen`.

```swift
import Gapp

let rpc = GappClient(
    baseURL: URL(string: "https://api.example.com")!,
    tokenProvider: { KeychainStore.loadToken() },
    onUnauthorized: { await signOut() }
)
let account = AccountClient(client: rpc)

let boot = try await account.bootstrap(
    .with { $0.deviceLabel = "ios" },
    options: .init(timeout: 4)
)
let session = try await account.login(creds, options: .init(skipAuth: true))
```

- End-to-end deadlines work even with non-cooperative callback/continuation providers (`DispatchQueue`).
- Generated `GappService.swift` matches `protoc-gen-swift` visibility (`Public` / `Internal` / `Package`), respects `option swift_prefix`, emits `Identifiable` for scalar `id` fields automatically, and supports validated custom `codegen.swift.identityFields`.
