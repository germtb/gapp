---
slug: tutorial
title: Tutorial
section: Getting Started
description: End-to-end 10-minute walkthrough — add an RPC in .proto, implement it on your server, wire Web (React), Swift, and Kotlin clients, and add auth.
---

# Build a Multi-Client Feature in 10 Minutes

This walkthrough starts from a freshly scaffolded app and adds a complete feature (`ToggleItem`) across **`.proto`**, **server**, **React**, **Swift**, and **Kotlin** — ending with auth and deployment.

## 1. Scaffold the project

```bash
gapp init tasks --server go --clients react,ios,kotlin
cd tasks
gapp run --port 8080
```

*(Pass `--server rust` if you prefer Rust — the `.proto`, web, and iOS steps below are identical.)*

`gapp run` watches `proto/`, `client/src/routes/`, and `gapp.json`, running `gapp codegen` automatically on every save.

## 2. Add `ToggleItem` to `proto/service.proto`

Open `proto/service.proto` and add one unary RPC plus its request/response messages:

```protobuf
service AppService {
  rpc GetItems(GetItemsRequest) returns (GetItemsResponse);
  rpc CreateItem(CreateItemRequest) returns (CreateItemResponse);
  rpc ToggleItem(ToggleItemRequest) returns (ToggleItemResponse);
}

message ToggleItemRequest {
  string id = 1;
}

message ToggleItemResponse {
  Item item = 1;
}
```

Save the file. `gapp run` compiles `service.proto` and updates:
- `server/generated/` — Go `AppServiceServer` interface (or `server/src/generated/` Rust trait)
- `client/src/generated/` — `createClient()` with `client.rpc.AppService.ToggleItem(...)` + typed `Store` events
- `ios/Sources/App/Generated/` — `AppServiceClient.toggleItem(...)` + SwiftProtobuf messages
- `kotlin/src/main/kotlin/generated/` — `AppServiceClient.toggleItem(...)` (messages compiled by Gradle's protobuf plugin)

## 3. Implement the handler on the server

Add `ToggleItem` to your server implementation (if the item isn't found, return a typed `NOT_FOUND` error):

```go
// server/main.go
func (s *App) ToggleItem(ctx context.Context, req *pb.ToggleItemRequest) (*pb.ToggleItemResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, item := range s.items {
		if item.Id == req.Id {
			item.Completed = !item.Completed
			return &pb.ToggleItemResponse{Item: item}, nil
		}
	}
	return nil, gapp.ErrNotFound("item not found")
}
```

Test it immediately from the terminal without touching any UI:

```bash
gapp call http://localhost:8080 tasks.AppService/ToggleItem '{"id":"1"}'
```

## 4. Wire the React web client

Update `client/src/stores/ItemStore.ts` to handle `"ToggleItem"` responses:

```ts
if (event.method === "ToggleItem" && event.result.ok && event.result.value.item) {
  const updated = event.result.value.item;
  return {
    ...state,
    items: state.items.map((it) => (it.id === updated.id ? updated : it)),
  };
}
```

Call `client.rpc.AppService.ToggleItem` from `client/src/routes/HomeRoute.tsx`:

```tsx
<li
  key={item.id}
  onClick={() => void client.rpc.AppService.ToggleItem({ id: item.id })}
  style={{ textDecoration: item.completed ? "line-through" : "none", cursor: "pointer" }}
>
  {item.title}
</li>
```

Because `ItemStore` listens to all RPC responses automatically, clicking an item updates the list with zero extra state plumbing.

## 5. Wire the Swift & Kotlin clients

### Swift (iOS / macOS)

Open `ios/Package.swift` in Xcode and add `toggleItem` to `ios/Sources/App/AppModel.swift`:

```swift
func toggleItem(id: String) async {
    do {
        let res = try await api.toggleItem(.with { $0.id = id })
        if res.hasItem, let idx = items.firstIndex(where: { $0.id == res.item.id }) {
            items[idx] = res.item
        }
    } catch {
        errorMessage = error.localizedDescription
    }
}
```

And tap any row in `ios/Sources/App/ContentView.swift`:

```swift
ForEach(model.items) { item in
    Button {
        Task { await model.toggleItem(id: item.id) }
    } label: {
        Label(item.title, systemImage: item.completed ? "checkmark.circle.fill" : "circle")
    }
}
```

### Kotlin (Android / Compose Desktop / JVM)

Call the exact same generated `toggleItem` suspend method from your ViewModel or coroutine scope:

```kotlin
suspend fun toggleItem(id: String) {
    val res = api.toggleItem(ToggleItemRequest.newBuilder().setId(id).build())
    if (res.hasItem()) {
        items = items.map { if (it.id == res.item.id) res.item else it }
    }
}
```

All three clients now call the exact same binary protobuf `tasks.AppService/ToggleItem` endpoint with native UI on each platform.

## 6. Add auth & ship

- **Auth**: Attach `AuthMiddleware` on `Dispatcher` checking `Authorization: Bearer` (iOS Keychain) and `Cookie` (web `HttpOnly` cookie), and call `gapp.SetCookie` from your `Login` RPC — see [Auth & Sessions](/docs/auth-and-sessions).
- **Deploy**: Run `gapp build -o dist` or build the generated `Dockerfile` and place Caddy in front for automatic HTTPS — see [CLI & Deployment](/docs/deployment).
