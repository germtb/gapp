---
slug: tutorial
title: Tutorial
section: Getting Started
description: End-to-end 10-minute walkthrough — add an RPC in .proto, implement it on your server, wire Web, Swift, and Kotlin clients, and ship.
---

# Build a Multi-Client Feature in 10 Minutes

This walkthrough starts from a freshly scaffolded app and adds a complete feature (`ToggleItem`) across **`.proto`**, **server**, **Web**, **Swift**, and **Kotlin** — ending with authentication and deployment.

## 1. Scaffold the project

```bash
gapp init tasks --server go --clients react,ios,kotlin
cd tasks
gapp run --port 8080
```

*(Pass `--server rust` if you prefer Rust — the `.proto` and client steps below are identical.)*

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
- `server/generated/` (Go) or `server/src/generated/` (Rust) — server interface/trait + registration
- `client/src/generated/` — `createClient()` with `client.rpc.AppService.ToggleItem(...)` + `AppServiceRpcEvent`
- `ios/Sources/App/Generated/` — `AppServiceClient.toggleItem(...)` + `AppServiceRpcEvent` + SwiftProtobuf models
- `kotlin/src/main/kotlin/generated/` — `AppServiceClient.toggleItem(...)` + `AppServiceRpcEvent` (messages compiled by Gradle)

## 3. Implement the handler on the server

Add `ToggleItem` to your server implementation (if the item isn't found, return a typed `NOT_FOUND` error):

### Go

```go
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

### Rust

```rust
async fn toggle_item(
    &self,
    _ctx: RpcContext,
    req: pb::ToggleItemRequest,
) -> Result<pb::ToggleItemResponse, RpcError> {
    let mut items = self.items.lock().unwrap();
    let Some(item) = items.iter_mut().find(|it| it.id == req.id) else {
        return Err(RpcError::not_found("item not found"));
    };
    item.completed = !item.completed;
    Ok(pb::ToggleItemResponse { item: Some(item.clone()) })
}
```

Test it immediately from the terminal without touching any UI:

```bash
gapp call http://localhost:8080 tasks.AppService/ToggleItem '{"id":"1"}'
```

## 4. Wire the clients

Handle `ToggleItem` in `ItemStore` and invoke the generated RPC from your UI — because every registered store observes all RPC responses automatically, clicking an item updates every view with zero extra plumbing:

### Web

```tsx
// client/src/stores/ItemStore.ts — inside reduceRpc
if (event.method === "ToggleItem" && event.result.ok && event.result.value.item) {
  const updated = event.result.value.item;
  return {
    ...state,
    items: state.items.map((it) => (it.id === updated.id ? updated : it)),
  };
}

// client/src/routes/HomeRoute.tsx
<li
  key={item.id}
  onClick={() => void client.rpc.AppService.ToggleItem({ id: item.id })}
  style={{ textDecoration: item.completed ? "line-through" : "none", cursor: "pointer" }}
>
  {item.title}
</li>
```

### Swift

```swift
// ios/Sources/App/AppModel.swift — inside ItemStore.reduceRpc
case .toggleItem(_, .success(let res)):
    if res.hasItem, let idx = next.items.firstIndex(where: { $0.id == res.item.id }) {
        next.items[idx] = res.item
    }

// ios/Sources/App/ContentView.swift
ForEach(model.itemStore.state.items) { item in
    Button {
        Task { _ = try? await model.api.toggleItem(.with { $0.id = item.id }) }
    } label: {
        Label(item.title, systemImage: item.completed ? "checkmark.circle.fill" : "circle")
    }
}
```

### Kotlin

```kotlin
// kotlin/src/main/kotlin/App.kt — inside ItemStore.reduceRpc
is AppServiceRpcEvent.ToggleItem -> event.result.fold(
    onSuccess = { res ->
        if (res.hasItem()) {
            state.copy(items = state.items.map { if (it.id == res.item.id) res.item else it })
        } else state
    },
    onFailure = { state },
)

// Trigger from any coroutine / Compose onClick:
api.toggleItem(ToggleItemRequest.newBuilder().setId(item.id).build())
```

All three clients now call the exact same binary protobuf `tasks.AppService/ToggleItem` endpoint with native UI on each platform.

## 5. Add auth and ship

- **Authentication**: Share one token-extraction helper across `Dispatcher` and `WsConfig` checking `Authorization: Bearer` (native) and `HttpOnly` cookies (web) — see [Authentication](/docs/authentication).
- **Deployment**: Run `gapp build -o dist` or build the generated `Dockerfile` and place Caddy in front for automatic HTTPS — see [Deployment](/docs/deployment).
