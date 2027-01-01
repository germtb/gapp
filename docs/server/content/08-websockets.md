---
slug: websockets
title: WebSockets
section: Core
description: Codegen'd binary-protobuf streaming RPCs over WebSockets with automatic Store dispatch, cookie/Bearer auth, and built-in jittered reconnect.
---

# WebSockets

For real-time features (live feeds, AI token streams, chat, multiplayer matches), declare streaming RPCs directly in `.proto`. `gapp codegen` wires canonical `GET /ws/<Service>/<Method>` endpoints on your server and typed stream factories on every client — with binary protobuf encoding, auth, reconnect backoff, and [Store](/docs/stores) dispatch built in.

## Defining streaming RPCs

Both **bidirectional** (`stream In -> stream Out`) and **server-streaming** (`In -> stream Out`) RPCs are supported:

```protobuf
syntax = "proto3";
package app.chat;

service Chat {
  rpc ListMessages(WatchRequest) returns (MessageList);
  rpc Watch(WatchRequest) returns (stream RoomEvent);
  rpc Connect(stream ClientEvent) returns (stream ServerEvent);
}
```

## Server handlers

### Go

```go
func (s *ChatApp) Watch(
	ctx context.Context,
	req *pb.WatchRequest,
	conn *gapp.WsConn[pb.WatchRequest, *pb.RoomEvent, *pb.WatchRequest],
) {
	sub := s.rooms.Subscribe(req.RoomId)
	defer sub.Close()
	for ev := range sub.Events(ctx) {
		if err := conn.Send(ctx, ev); err != nil {
			return
		}
	}
}

func (s *ChatApp) Connect(
	ctx context.Context,
	conn *gapp.WsConn[pb.ClientEvent, *pb.ServerEvent, *pb.ClientEvent],
) {
	for {
		msg, err := conn.Recv(ctx)
		if err != nil {
			return
		}
		_ = conn.Send(ctx, s.handle(ctx, msg))
	}
}

mux.Handle("/ws/Chat/", limitMW(metricsMW(pb.ChatStreams(wsCfg, chatApp))))
```

### Rust

```rust
impl service::ChatStreamServer for ChatApp {
    async fn watch(
        &self,
        req: pb::WatchRequest,
        conn: gapp::WsConn<pb::WatchRequest, pb::RoomEvent>,
    ) {
        let mut rx = self.rooms.subscribe(&req.room_id);
        while let Ok(ev) = rx.recv().await {
            if conn.send(&ev).await.is_err() {
                break;
            }
        }
    }

    async fn connect(&self, conn: gapp::WsConn<pb::ClientEvent, pb::ServerEvent>) {
        let user = conn.auth::<User>().cloned().expect("authenticated by WsConfig");
        let (tx, mut rx) = conn.split(); // Clone + Send for room broadcasts
        while let Some(Ok(msg)) = rx.recv().await {
            let _ = tx.send(&self.handle(&user, msg)).await;
        }
    }
}

let streams = service::chat_streams(ws_cfg, Arc::clone(&chat_app))
    .route_layer(connection_limits)
    .route_layer(metrics);
let app = gapp::GappApp::new(dispatcher).merge(streams);
```

## Client streams and Store dispatch

Generated stream methods hide URL derivation, protobuf `encode`/`decode`, auth inheritance, and server-streaming initial-message handshakes. Every incoming binary frame dispatches automatically into registered [Stores](/docs/stores) using the same generated `<Service>RpcEvent` union as unary RPCs — no `onMessage` callback required.

### Web

```ts
const sub = client.streams.Chat.Watch({ roomId: "lobby" });
sub.connect();

const ws = client.streams.Chat.Connect({
  onOpen: ({ ws, reconnected }) => {
    if (reconnected) ws.send({ resync: {} });
  },
});
ws.connect();

// On unmount / logout:
ws.close();
sub.close();
```

### Swift

```swift
let chat = ChatClient(client: client)

let sub = chat.watch(.with { $0.roomID = "lobby" })
sub.connect()

let ws = chat.connect(onOpen: { ws, reconnected in
    if reconnected { Task { try? await ws.send(.with { $0.resync = .init() }) } }
})
ws.connect()
ws.probe() // ping active connection on foreground resume or network switch

// On teardown / logout:
ws.close()
sub.close()
```

### Kotlin

```kotlin
val chat = ChatClient(client)

val sub = chat.watch(WatchRequest.newBuilder().setRoomId("lobby").build())
sub.connect()

val ws = chat.connect(onOpen = { ws, reconnected ->
    if (reconnected) ws.send(resyncEvent)
})
ws.connect()
ws.probe() // wake reconnect immediately on foreground resume or network switch

// On teardown / logout:
ws.close()
sub.close()
```

`onMessage`, `onClose`, `onStateChange`, and `onError` are available as optional factory options across all clients — every callback receives the originating socket instance (`ws`) so replacing a connection never requires external generation IDs (`guard ws === self?.socket else { return }`). Decoded protobuf frames dispatch to registered stores (`reduceRpc`), while transport and decode errors are delivered to `onError`.

- **`ws.connect()` vs `ws.reconnect()`**: `connect()` starts a fresh logical session (`reconnected` resets to `false`); `reconnect()` immediately tears down and reconnects the current logical session while preserving `reconnected == true` on the next `onOpen`.

## Reliability, auth, and tuning

Every client uses the exact same option names and millisecond units for handshake deadlines, keepalive pings, Fibonacci reconnect backoff (`1, 2, 3, 5, 8, 13, 21 × backoffMs`), and jitter:

| Option | Default | Description |
|---|---|---|
| `handshakeTimeoutMs` | `10_000` | End-to-end deadline covering async auth + HTTP `101` upgrade |
| `reconnect` | `true` | Automatically reconnect on retryable disconnects |
| `maxReconnectAttempts` | Unlimited | Max consecutive reconnect attempts before closing |
| `backoffMs` | `500` | Base step in milliseconds for Fibonacci backoff (`500, 1000, 1500, 2500, 4000, 6500...`) |
| `maxBackoffMs` | `15_000` | Maximum reconnect delay cap in milliseconds |
| `jitter` | `0.5` | Randomization fraction in `[0, 1]`: `cap * (1 - jitter + rand * jitter)` (`0` = none, `0.5` = equal, `1` = full) |
| `pingIntervalMs` | `15_000` | Client keepalive ping interval on Swift & Kotlin (servers also ping every `25s`) |

- **Terminal close codes**: `1000`, `1008`, `4000–4099`, `4400`, `4401`, `4403`, `4404`, and pre-upgrade HTTP `401`/`403` (native clients) stop reconnecting.
- **Authentication**: Runs before HTTP `101` upgrade alongside same-origin `Origin` checks and `MaxMessageBytes`. Uses cookies or `Sec-WebSocket-Protocol: gapp.auth.<token>` in browsers, and `Authorization: Bearer <token>` on native clients. Pre-upgrade HTTP `401` rejections (Swift and Kotlin) and `4401` close frames (Web, Swift, and Kotlin) invoke your client's `onUnauthorized` hook automatically. Because browser `WebSocket` APIs hide failed-upgrade HTTP status codes behind close code `1006`, close active browser sockets on logout (or set `maxReconnectAttempts`) and use close code `4401` when revoking an active session.
- **Reconnecting**: Server-streaming methods automatically resend their initial request on reconnect. For bidirectional streams, send any resync message in `onOpen` when `reconnected` is `true`.
