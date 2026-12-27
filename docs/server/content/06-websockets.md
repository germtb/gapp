---
slug: websockets
title: Typed WebSockets
section: Core
description: Full-duplex binary protobuf WebSockets with header/subprotocol auth, handshake & heartbeat deadlines, and jittered reconnect.
---

# Typed WebSockets & Streaming RPCs

For real-time features (live feeds, AI token streams, chat, multiplayer matches), define streaming RPCs directly in `.proto` and let `gapp codegen` wire typed binary-protobuf WebSocket endpoints across your server and every client.

## Codegen'd streaming RPCs *(recommended)*

Both **bidirectional** (`stream In → stream Out`) and **server-streaming** (`In → stream Out`) RPCs compile automatically to canonical `GET /ws/<package>.<Service>/<Method>` WebSocket endpoints:

```protobuf
service Chat {
  rpc Connect(stream ClientEvent) returns (stream ServerEvent);
  rpc Watch(WatchRequest) returns (stream RoomEvent);
}
```

- **Go**: Implement `pb.ChatStreamServer` and call `pb.RegisterChatStreams(mux, wsCfg, srv)`.
- **Rust**: Implement `service::ChatStreamServer` and call `service::register_chat_streams(app, ws_cfg, srv)`.
- **TypeScript**: Call `client.streams.Chat.Connect({ onMessage })` or `client.streams.Chat.Watch({ roomId }, { onMessage })` on your `createClient()` instance — URL, binary `encode`/`decode`, and reconnect re-subscription are wired automatically.
- **Swift**: Call `chat.connect()` or `chat.watch(.with { $0.roomId = "lobby" })` on the generated `ChatClient` — inherits `GappClient`'s `baseURL`, auth token, and headers automatically.
- **Kotlin**: Call `chat.connect()` or `chat.watch(WatchRequest.newBuilder().setRoomId("lobby").build())` on the generated `ChatClient` — inherits `GappClient`'s `baseUrl`, `tokenProvider`, and headers automatically.

## Design principles

- **Binary frames only**: Each WebSocket frame carries one serialized protobuf message (commonly a `oneof` union for `ClientEvent` and `ServerEvent`).
- **No tokens in URLs**: Putting `?token=...` in WebSocket URLs leaks credentials into server access logs and proxies. Instead, native clients send `Authorization: Bearer <token>`, browsers send `HttpOnly` cookies or `Sec-WebSocket-Protocol: ["gapp", "gapp.auth.<token>"]`, and server helpers (`ws_bearer_token` / `WsBearerToken`) read both.
- **Pre-upgrade auth & CSWSH protection**: Auth runs asynchronously *before* HTTP 101 upgrade (`401`/`403`), paired with same-origin `Origin` validation and configurable frame size limits.
- **Framework owns transport; app owns recovery**: Clients manage handshake deadlines, heartbeat deadlines, jittered exponential backoff, terminal close codes (`1000`, `1008`, `4000..4099`, `4401`, `4403`), and generation isolation — and never blindly replay mutations after reconnect.

## Server examples

```rust
// Rust (Axum via GappApp::ws)
let ws_cfg = gapp::WsConfig::default().with_auth(move |headers| {
    let db = db.clone();
    async move {
        let Some(tok) = gapp::ws_bearer_token(&headers) else { return Ok(None) };
        db.authenticate(&tok).await.map_err(RpcError::internal)
    }
});

let router = gapp::GappApp::new(dispatcher)
    .ws("/v1/ws", ws_cfg, |conn: gapp::WsConn<ClientEvent, ServerEvent>| async move {
        let user = conn.auth::<User>().cloned().unwrap();
        let (tx, mut rx) = conn.split(); // Clone + Send for room broadcasts
        while let Some(Ok(msg)) = rx.recv().await {
            let _ = tx.send(&handle(user.id, msg)).await;
        }
    })
    .into_router();
```

```go
// Go (HandleWs)
mux.Handle("/v1/ws", gapp.HandleWs[pb.ClientEvent, *pb.ServerEvent](
	gapp.WsConfig{
		Auth: func(r *http.Request) (context.Context, error) {
			tok := gapp.WsBearerToken(r)
			if tok == "" {
				return nil, gapp.ErrUnauthenticated("missing token")
			}
			return gapp.WithAuthToken(r.Context(), tok), nil
		},
	},
	func(ctx context.Context, conn *gapp.WsConn[pb.ClientEvent, *pb.ServerEvent, *pb.ClientEvent]) {
		for {
			msg, err := conn.Recv(ctx)
			if err != nil {
				return
			}
			_ = conn.Send(ctx, handle(msg))
		}
	},
))
```

## Client examples

```ts
// TypeScript (@gapp/client)
const ws = createRpcWebSocket<ServerEvent, ClientEvent>({
  url: "wss://example.com/v1/ws",
  encode: (m) => ClientEvent.encode(m).finish(),
  decode: (b) => ServerEvent.decode(b),
  authToken: getToken,
  handshakeTimeoutMs: 10_000,
  maxReconnectAttempts: 10,
  onOpen: ({ reconnected }) => {
    if (reconnected) ws.send({ resync: {} });
  },
  onMessage: (event) => applyEvent(event),
});
ws.connect();
```

```swift
// Swift (Gapp — iOS 16+ / macOS 13+)
let ws = GappWebSocket<App_ServerEvent, App_ClientEvent>(
    url: URL(string: "wss://example.com/v1/ws")!,
    tokenProvider: { KeychainStore.loadToken() },
    handshakeTimeout: 10,
    pingInterval: 15,
    pingTimeout: 4
)
ws.connect(
    onMessage: { event in applyEvent(event) },
    onOpen: { reconnected in
        if reconnected { Task { try? await ws.send(.with { $0.resync = .init() }) } }
    }
)
// Probe immediately on app foreground resume or Wi-Fi <-> 5G switch:
ws.probe()
```

```kotlin
// Kotlin (Android / Compose Desktop / JVM)
val ws = chat.connect(pingIntervalMs = 15_000L)
ws.connect(
    onMessage = { event -> applyEvent(event) },
    onOpen = { reconnected -> if (reconnected) ws.send(resyncEvent) },
)
// Wake reconnect immediately on foreground resume or network switch:
ws.probe()
```
