---
slug: clients
title: Clients
section: Core
description: Unified typed RPC clients across TypeScript, Swift, and Kotlin — client setup, unary calls, per-call options, deadlines, and error handling.
---

# Clients

Every gapp client — TypeScript (`createClient`), Swift (`GappClient`), and Kotlin (`GappClient`) — shares the same explicit, non-global connection model: one client owns your base URL, auth token provider, default headers, timeouts, and store registrations.

## Creating a client

### TypeScript

```ts
// client/src/client.ts
import { createClient } from "./generated/preload";

export const client = createClient({
  url: "/rpc",
  timeoutMs: 15_000,
  onUnauthorized: () => signOut(),
});
```

### Swift

```swift
import Gapp

let client = GappClient(
    baseURL: URL(string: "https://api.example.com")!,
    defaultTimeout: 15,
    tokenProvider: { KeychainStore.loadToken() },
    onUnauthorized: { await signOut() }
)
let tasks = TasksClient(client: client)
```

### Kotlin

```kotlin
import dev.gapp.GappClient

val client = GappClient(
    baseUrl = "https://api.example.com",
    defaultTimeoutMs = 15_000L,
    tokenProvider = { tokenStore.loadToken() },
    onUnauthorized = { signOut() },
)
val tasks = TasksClient(client)
```

## Per-call options

Every generated unary RPC accepts per-call overrides across all clients:

| Option | TypeScript (`RpcCallOptions`) | Swift (`GappCallOptions`) | Kotlin (`GappCallOptions`) |
|---|---|---|---|
| Timeout override | `timeoutMs` (`0` disables) | `timeout` (seconds, `0` disables) | `timeoutMs` (`0L` disables) |
| Skip auth & `onUnauthorized` | `skipAuth` | `skipAuth` | `skipAuth` |
| Extra headers | `headers` | `headers` | `headers` |
| Drop stale store updates | `latestOnly` | `latestOnly` | `latestOnly` |
| Cancellation | `signal: AbortSignal` | Swift `Task.cancel()` | Coroutine `Job.cancel()` |

### TypeScript

TypeScript also forwards standard `fetch` `RequestInit` options such as `keepalive`, `cache`, or `priority`:

```ts
await client.rpc.Account.Bootstrap({ deviceLabel: "web" }, { timeoutMs: 4_000 });
await client.rpc.Account.Login({ username, password }, { skipAuth: true });
await client.rpc.Account.Logout({}, { keepalive: true });
await client.rpc.Tasks.ListTasks(
  { completed: false },
  { signal: controller.signal, headers: { "X-Request-ID": requestId }, latestOnly: true },
);
```

### Swift

```swift
let boot = try await account.bootstrap(
    .with { $0.deviceLabel = "ios" },
    options: .init(timeout: 4)
)
let session = try await account.login(
    .with { $0.username = user; $0.password = pass },
    options: .init(skipAuth: true)
)
```

### Kotlin

```kotlin
val list = tasks.listTasks(options = GappCallOptions(timeoutMs = 4_000L, latestOnly = true))
val session = account.login(creds, options = GappCallOptions(skipAuth = true))
```

## Deadlines, cancellation, and errors

- **Single end-to-end deadline**: Timeouts cover async `tokenProvider` / `headers()`, network I/O, and response decoding — settling immediately on timeout or cancellation.
- **Server deadline propagation**: Clients with an active timeout send `Gapp-Timeout-Ms` so servers cancel slow work if the client's budget expires (without overriding explicit caller headers).
- **Cancellation vs timeouts**: Explicit caller cancellation (`AbortError`, `CancellationError`, `CancellationException`) is suppressed from [Stores](/docs/stores); timeouts (`TimeoutError`, `URLError.timedOut`, `TimeoutCancellationException`) and structured server errors (`RpcError`, `GappRpcError`, `GappRpcException`) propagate to stores so loading states recover cleanly.
- **Typed error codes**: All clients decode structured JSON error envelopes (`VALIDATION_ERROR`, `UNAUTHENTICATED`, `PERMISSION_DENIED`, `NOT_FOUND`, `ALREADY_EXISTS`, `RATE_LIMITED`, `UNAVAILABLE`, `INTERNAL`) with optional `details` maps. See [Wire Protocol](/docs/wire-protocol).
