---
slug: recipes
title: Recipes
section: Core
description: Practical day-2 patterns for file uploads, field-level validation errors, optimistic UI, split-origin CORS, and testing.
---

# Recipes

Practical patterns for common day-2 requirements without adding framework bloat.

## File uploads & downloads

Unary protobuf RPCs are intentionally bounded (default 4 MiB in memory) for fast, DoS-safe RPCs. For avatars, media, or large binaries, use one of two clean patterns:

### Presigned object-storage URLs *(recommended)*

Return a short-lived S3 / R2 / GCS presigned upload URL from a typed RPC, then upload directly from Web, Swift, or Kotlin:

```protobuf
rpc CreateUploadUrl(CreateUploadRequest) returns (CreateUploadResponse);
```

```ts
const { uploadUrl, assetKey } = await client.rpc.Media.CreateUploadUrl({
  filename: file.name,
  contentType: file.type,
});
await fetch(uploadUrl, { method: "PUT", headers: { "Content-Type": file.type }, body: file });
```

### Direct multipart route alongside `Dispatcher`

Because gapp servers are standard `net/http` (Go) or `axum::Router` (Rust), mount a dedicated streaming upload handler right beside `/rpc/`:

```go
mux.Handle("/rpc/", d)
mux.HandleFunc("POST /upload", handleMultipartUpload) // streams io.Reader straight to disk/S3
```

## Form validation with `RpcError.details`

Return field-keyed error messages from your server handler:

```go
if strings.TrimSpace(req.Title) == "" {
	return nil, gapp.ErrValidation("invalid task").WithDetails(map[string]string{
		"title": "Title is required",
	})
}
```

Render field errors directly on Web (`RpcError.details`), Swift (`GappRpcError.details`), and Kotlin (`GappRpcException.details`):

```ts
try {
  await client.rpc.Tasks.CreateTask({ title });
} catch (err) {
  if (err instanceof RpcError && err.code === "VALIDATION_ERROR") {
    setFieldErrors(err.details ?? {}); // { title: "Title is required" }
  }
}
```

```swift
do {
    _ = try await tasks.createTask(.with { $0.title = title })
} catch let err as GappRpcError where err.code == .validationError {
    titleError = err.details["title"] ?? err.message
}
```

```kotlin
try {
    tasks.createTask(CreateTaskRequest.newBuilder().setTitle(title).build())
} catch (err: GappRpcException) {
    if (err.code == GappErrorCode.VALIDATION_ERROR) {
        titleError = err.details["title"] ?: err.message
    }
}
```

## Optimistic UI updates

For instant feel on toggles or likes, apply the change locally and reconcile or roll back when the RPC settles:

- **Web (`Store`)**: Dispatch a local action (`taskStore.dispatch({ type: "toggleOptimistic", id })`) before calling `rpc.Tasks.ToggleItem({ id })`; in `reduceRpc`, replace with the server's item on `ok` or revert on `!ok`.
- **SwiftUI (`@Observable`) & Kotlin (`StateFlow` / Compose)**: Flip `completed` locally on the UI thread, await `toggleItem(...)`, and revert in `catch` if the RPC throws.

## CORS for split origins

When your web app and gapp server live on different origins (e.g. `app.example.com` → `api.example.com`), wrap `/rpc/` with CORS middleware allowing your origin, `Content-Type`, `Authorization`, and `Access-Control-Allow-Credentials: true`, and pass `transport: { url: "https://api.example.com/rpc" }` to `createRouter`.

## Testing handlers & stores

- **Server handlers**: Handlers are plain typed Go methods or Rust `async fn`s — call them directly in unit tests with a synthetic context (`gapp.WithAuthToken(ctx, user)` in Go; `RpcContext` in Rust) or through `Dispatcher` with `httptest` / `tower::ServiceExt::oneshot`.
- **Web stores & router**: Call `createClient(mockTransport)` in each test — every client instance owns a fresh, isolated store registry and transport with zero shared globals:

```ts
const testClient = createClient({
  request: async () => TaskList.encode({ tasks: [] }).finish(),
});
const store = testClient.register(new TaskStore({ tasks: [] }));
const router = createRouter([tasksRoute], { client: testClient });
```
