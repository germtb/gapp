---
slug: clients
title: Clients
section: Core
description: Unified typed RPC clients across TypeScript, Swift, and Kotlin — client setup, unary calls, per-call options, deadlines, and error handling.
---

# Clients

Every gapp client — Web (`createClient`), Swift (`GappClient`), and Kotlin (`GappClient`) — follows the same model: each client instance holds your base URL, auth token provider, default headers, timeouts, and store registrations.

## Creating a client

### Web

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
    timeoutMs: 15_000,
    authToken: { KeychainStore.loadToken() },
    onUnauthorized: { _ in await signOut() }
)
let tasks = TasksClient(client: client)
```

### Kotlin

```kotlin
import dev.gapp.GappClient

val client = GappClient(
    baseUrl = "https://api.example.com",
    timeoutMs = 15_000L,
    authToken = { tokenStore.loadToken() },
    onUnauthorized = { signOut() },
)
val tasks = TasksClient(client)
```

## Per-call options

Every generated unary RPC accepts the exact same per-call options across Web (`RpcCallOptions`), Swift (`GappCallOptions`), and Kotlin (`GappCallOptions`):

| Option | Default | Description |
|---|---|---|
| `timeoutMs` | Client `timeoutMs` (`30_000`) | Per-call deadline in milliseconds (`0` disables) |
| `skipAuth` | `false` | Skip `Authorization` headers and suppress `onUnauthorized` (on Web, pass `credentials: "omit"` to also omit cookies) |
| `headers` | `{}` | Extra request headers merged onto client defaults |
| `latestOnly` | `false` | Drop stale out-of-order responses for the same RPC method before dispatching to stores (direct caller promise still resolves) |

Cancellation uses each platform's native primitive: `signal: AbortSignal` (Web), `Task.cancel()` (Swift), or `Job.cancel()` (Kotlin).

### Web

Web also forwards standard `fetch` `RequestInit` options such as `keepalive`, `cache`, or `priority`:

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
    options: .init(timeoutMs: 4_000)
)
let session = try await account.login(
    .with {
        $0.username = user
        $0.password = pass
        $0.issueBearerToken = true
    },
    options: .init(skipAuth: true)
)
```

### Kotlin

```kotlin
val list = tasks.listTasks(options = GappCallOptions(timeoutMs = 4_000L, latestOnly = true))
val session = account.login(creds, options = GappCallOptions(skipAuth = true))
```

## Loading state

Every client tracks in-flight RPC counts automatically per method — handling concurrent calls, errors, timeouts, stale `latestOnly` drops, and manual cancellation without manual `loading` booleans. Check loading state with typed references rather than raw strings:

### Web

```tsx
import { useIsLoading } from "@gapp/react";
import { client } from "../client";

function SaveButton({ deckId }: { deckId: string }) {
  const savingThis = useIsLoading(client.rpc.Decks.SaveDeck, (req) => req.id === deckId);
  const savingAny = useIsLoading(client.rpc.Decks.SaveDeck);
  const anyDeckCall = useIsLoading(client.rpc.Decks);
  const anythingLoading = useIsLoading(client);

  return <button disabled={savingThis}>{savingThis ? "Saving..." : "Save"}</button>;
}

// Outside React (Vanilla JS):
// client.isLoading(client.rpc.Decks.SaveDeck, (req) => req.id === deckId)
// client.subscribeLoading(() => render())
```

### Swift

```swift
struct SaveButton: View {
    let decks: DecksClient
    let deckID: String

    var body: some View {
        let saving = decks.isLoading(.saveDeck) { $0.id == deckID }
        Button("Save") {
            Task { _ = try? await decks.saveDeck(.with { $0.id = deckID }) }
        }
        .disabled(saving)
    }
}

// Method-wide, service-wide, or client-wide checks (tracked by SwiftUI Observation):
// decks.isLoading(.saveDeck)
// decks.isLoading()
// client.isLoading()
```

### Kotlin

```kotlin
@Composable
fun SaveButton(client: GappClient, decks: DecksClient, deckId: String) {
    val loading by client.loading.collectAsState()
    val saving = loading.isLoading(DecksClient.Method.SaveDeck) { it.id == deckId }

    Button(onClick = { /* launch decks.saveDeck(...) */ }, enabled = !saving) {
        Text(if (saving) "Saving..." else "Save")
    }
}

// Imperative checks outside Compose:
// decks.isLoading(DecksClient.Method.SaveDeck) { it.id == deckId }
// decks.isLoading()
// client.isLoading()
```

## Deadlines, cancellation, and errors

- **Single end-to-end deadline**: Timeouts cover async `authToken` / `headers`, network I/O, and response decoding — settling immediately on timeout or cancellation.
- **Server deadline propagation**: Clients with an active timeout send `Gapp-Timeout-Ms` so servers cancel slow work if the client's budget expires (without overriding explicit caller headers).
- **Cancellation vs timeouts**: Explicit caller cancellation (`AbortError`, `CancellationError`, `CancellationException`) is suppressed from [Stores](/docs/stores); timeouts (`TimeoutError`, `URLError.timedOut`, `TimeoutCancellationException`) and structured server errors (`RpcError`, `GappRpcError`, `GappRpcException`) propagate to stores so loading states recover cleanly.
- **Typed error codes**: All clients decode structured JSON error envelopes (`VALIDATION_ERROR`, `UNAUTHENTICATED`, `PERMISSION_DENIED`, `NOT_FOUND`, `ALREADY_EXISTS`, `RATE_LIMITED`, `UNAVAILABLE`, `INTERNAL`) with optional field-keyed `details` maps. See [Wire Protocol](/docs/wire-protocol).

## Field validation errors

Return field-keyed `details` from your handler and render them directly on each client:

### Go

```go
if strings.TrimSpace(req.Title) == "" {
	return nil, gapp.ErrValidation("invalid task").WithDetails(map[string]string{
		"title": "Title is required",
	})
}
```

### Rust

```rust
if req.title.trim().is_empty() {
    return Err(
        RpcError::validation("invalid task").with_details([("title", "Title is required")]),
    );
}
```

### Web

```ts
try {
  await client.rpc.Tasks.CreateTask({ title });
} catch (err) {
  if (err instanceof RpcError && err.code === "VALIDATION_ERROR") {
    setFieldErrors(err.details ?? {});
  }
}
```

### Swift

```swift
do {
    _ = try await tasks.createTask(.with { $0.title = title })
} catch let err as GappRpcError where err.code == .validationError {
    titleError = err.details["title"] ?? err.message
}
```

### Kotlin

```kotlin
try {
    tasks.createTask(CreateTaskRequest.newBuilder().setTitle(title).build())
} catch (err: GappRpcException) {
    if (err.code == GappErrorCode.VALIDATION_ERROR) {
        titleError = err.details["title"] ?: err.message
    }
}
```

## Testing

Server handlers are plain typed Go methods or Rust `async fn`s that can be called directly in unit tests. On Web, pass a mock transport into `createClient(...)` for isolated store and router tests:

```ts
const testClient = createClient({
  request: async () => ListTasksResponse.encode({ tasks: [] }).finish(),
});
const store = testClient.register(new TaskStore({ tasks: [] }, testClient.rpc.Tasks));
const router = createRouter([tasksRoute], { client: testClient });
```
