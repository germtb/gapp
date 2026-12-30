---
slug: recipes
title: Recipes
section: Core
description: Practical day-2 patterns for file uploads, field-level validation errors, optimistic UI, split-origin CORS, and testing.
---

# Recipes

Practical patterns for common production requirements.

## File uploads

Unary protobuf RPCs have a 4 MiB default body limit. For avatars, media, or large binaries, use one of two patterns:

### Presigned object-storage URLs *(recommended)*

Return a short-lived S3 / R2 / GCS presigned upload URL from a typed RPC, then upload directly from Web, Swift, or Kotlin:

```protobuf
rpc CreateUploadUrl(CreateUploadRequest) returns (CreateUploadResponse);
```

### Web

```ts
const { uploadUrl } = await client.rpc.Media.CreateUploadUrl({
  filename: file.name,
  contentType: file.type,
});
await fetch(uploadUrl, { method: "PUT", headers: { "Content-Type": file.type }, body: file });
```

### Swift

```swift
let res = try await media.createUploadURL(.with {
    $0.filename = filename
    $0.contentType = contentType
})
var req = URLRequest(url: URL(string: res.uploadURL)!)
req.httpMethod = "PUT"
req.setValue(contentType, forHTTPHeaderField: "Content-Type")
_ = try await URLSession.shared.upload(for: req, from: fileData)
```

### Kotlin

```kotlin
val res = media.createUploadUrl(
    CreateUploadRequest.newBuilder().setFilename(filename).setContentType(contentType).build(),
)
val req = Request.Builder()
    .url(res.uploadUrl)
    .put(fileBytes.toRequestBody(contentType.toMediaType()))
    .build()
client.httpClient.newCall(req).execute().use { /* check it.isSuccessful */ }
```

### Direct multipart route alongside `Dispatcher`

Because gapp servers compose with standard `net/http` (Go) or `axum::Router` (Rust), mount a dedicated streaming upload handler right beside `/rpc/`:

### Go

```go
mux.Handle("/rpc/", d)
mux.HandleFunc("POST /upload", handleMultipartUpload) // streams io.Reader straight to disk/S3
```

### Rust

```rust
let upload_routes = Router::new().route("/upload", post(handle_multipart_upload));
let router = GappApp::new(dispatcher).merge(upload_routes).into_router();
```

## Form validation with `RpcError.details`

Return field-keyed error messages from your server handler:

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

Render field errors directly on every client:

### Web

```ts
try {
  await client.rpc.Tasks.CreateTask({ title });
} catch (err) {
  if (err instanceof RpcError && err.code === "VALIDATION_ERROR") {
    setFieldErrors(err.details ?? {}); // { title: "Title is required" }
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

## Optimistic UI updates

For instant feel on toggles or likes, dispatch a local store action before calling the RPC, then reconcile or roll back when the RPC settles:

- Call `taskStore.dispatch(toggleOptimistic(id))` on Web (`Store`), Swift (`GappStore`), or Kotlin (`GappStore`) before invoking `ToggleItem`.
- In `reduceRpc`, replace the item with the server response on success, or revert on failure.

## CORS for split origins

When your web app and gapp server live on different origins (e.g. `app.example.com` → `api.example.com`), configure `CORSConfig` on both `Dispatcher` and `WsConfig` (defaults allow `Content-Type, Authorization, X-Request-ID, Gapp-Timeout-Ms` with `Access-Control-Max-Age: 600`), and pass `url: "https://api.example.com/rpc"` (plus `credentials: "include"` when using cross-origin cookies) to `createClient()`:

### Go

```go
cors := gapp.CORSConfig{
	AllowedOrigins: []string{"https://app.example.com"},
	ExposedHeaders: []string{"X-Request-ID"},
}
d := gapp.NewDispatcher(gapp.WithCORS(cors))
wsCfg := gapp.WsConfig{CORS: &cors, Auth: verifyWs}
```

### Rust

```rust
let cors = gapp::CorsConfig {
    allowed_origins: vec!["https://app.example.com".into()],
    exposed_headers: vec!["X-Request-ID".into()],
    ..Default::default()
};
let mut d = Dispatcher::new().with_cors(cors.clone());
let ws_cfg = gapp::WsConfig::default().with_cors(cors).with_auth(verify_ws);
```

## Testing

- **Server handlers**: Handlers are plain typed Go methods or Rust `async fn`s — call them directly in unit tests with a synthetic context (`gapp.WithAuthToken(ctx, user)` in Go; `RpcContext` in Rust) or through `Dispatcher` with `httptest` / `tower::ServiceExt::oneshot`.
- **Web stores & router**: Call `createClient(mockTransport)` in each test — each client instance is isolated with its own store registry and transport:

```ts
const testClient = createClient({
  request: async () => TaskList.encode({ tasks: [] }).finish(),
});
const store = testClient.register(new TaskStore({ tasks: [] }, testClient.rpc.Tasks));
const router = createRouter([tasksRoute], { client: testClient });
```
