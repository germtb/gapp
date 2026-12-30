---
slug: websockets
title: WebSockets
section: Core
description: Codegen'd binary-protobuf streaming RPCs over WebSockets with automatic Store dispatch, cookie/Bearer auth, and built-in jittered reconnect.
---

# WebSockets

For real-time features (live feeds, AI token streams, chat, multiplayer matches), declare streaming RPCs directly in `.proto`. `gapp codegen` wires canonical `GET /ws/<package>.<Service>/<Method>` endpoints on your server and typed stream factories on every client — with binary protobuf encoding, auth, reconnect backoff, and [Store](/docs/stores) dispatch built in.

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

pb.RegisterChatStreams(mux, wsCfg, chatApp)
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
        let (tx, mut rx) = conn.split(); // Clone + Send for room broadcasts
        while let Some(Ok(msg)) = rx.recv().await {
            let _ = tx.send(&self.handle(msg)).await;
        }
    }
}

let app = service::register_chat_streams(
    gapp::GappApp::new(dispatcher),
    ws_cfg,
    Arc::clone(&chat_app),
);
```

## Client streams and Store dispatch

Generated stream methods hide URL derivation, protobuf `encode`/`decode`, auth inheritance, and server-streaming initial-message handshakes. Every incoming binary frame dispatches automatically into registered [Stores](/docs/stores) using the same generated `<Service>RpcEvent` union as unary RPCs — no `onMessage` callback required.

### Web

```ts
// Browsers send HttpOnly cookies automatically; Bearer authToken is inherited from createClient() if configured.
const sub = client.streams.Chat.Watch({ roomId: "lobby" });
sub.connect();

// Bidirectional stream with optional reconnect hook:
const ws = client.streams.Chat.Connect({
  onOpen: ({ reconnected }) => {
    if (reconnected) ws.send({ resync: {} });
  },
});
ws.connect();
```

### Swift

```swift
let chat = ChatClient(client: client)

let sub = chat.watch(.with { $0.roomID = "lobby" })
sub.connect()

// Bidirectional stream with optional reconnect hook:
let ws = chat.connect()
ws.connect(onOpen: { reconnected in
    if reconnected { Task { try? await ws.send(.with { $0.resync = .init() }) } }
})
// Wake backoff immediately on foreground resume or network switch:
ws.probe()
```

### Kotlin

```kotlin
val chat = ChatClient(client)

val sub = chat.watch(WatchRequest.newBuilder().setRoomId("lobby").build())
sub.connect()

// Bidirectional stream with optional reconnect hook:
val ws = chat.connect()
ws.connect(onOpen = { reconnected ->
    if (reconnected) ws.send(resyncEvent)
})
// Wake backoff immediately on foreground resume or network switch:
ws.probe()
```

`onMessage` remains available as an optional callback on all clients for imperative side effects (sounds, scroll-to-bottom, analytics).

## Reliability, auth, and tuning

Every client ships with built-in exponential backoff (`initial * 2^attempt`, capped at `max`) with equal jitter (`[0.5 * cap, cap]`) to prevent reconnect storms, plus handshake deadlines and keepalive pings. Pass overrides only when tuning a specific stream:

| Option | Default | Web (`StreamOptions`) | Swift | Kotlin |
|---|---|---|---|---|
| Handshake deadline | `10s` | `handshakeTimeoutMs` | `handshakeTimeout` | `handshakeTimeoutMs` |
| Auto-reconnect | `true` | `reconnect` | `reconnect` | `reconnect` |
| Max reconnect attempts | Unlimited | `maxReconnectAttempts` | `maxReconnectAttempts` | `maxReconnectAttempts` |
| Initial backoff delay | `500ms` | `initialReconnectDelayMs` | `initialReconnectDelay` | `initialReconnectDelayMs` |
| Max backoff delay | `15s` | `maxReconnectDelayMs` | `maxReconnectDelay` | `maxReconnectDelayMs` |
| Keepalive pings | `15s` client / `25s` server | Server pings | `pingInterval` / `pingTimeout` | `pingIntervalMs` |

- **Equal jitter is always on**: Each reconnect delay is randomized in `[0.5 * cap, cap]` (`cap = min(maxDelay, initialDelay * 2^attempt)`), avoiding thundering-herd reconnect spikes after a server restart.
- **Terminal close codes**: `1000`, `1008`, `4000–4099`, `4400`, `4401`, `4403`, `4404`, and pre-upgrade HTTP `401`/`403` never trigger reconnect.
- **No tokens in URLs**: Browsers send `HttpOnly` cookies automatically (or `Sec-WebSocket-Protocol: ["gapp", "gapp.auth.<token>"]` if `authToken` is configured); Swift and Kotlin send `Authorization: Bearer <token>`.
- **Pre-upgrade auth & CSWSH protection**: Auth runs before HTTP `101` upgrade, paired with same-origin `Origin` checks and configurable `MaxMessageBytes`.
- **Framework owns transport; app owns recovery**: Clients never blindly replay client-sent mutations after reconnect — send an explicit resync frame in `onOpen` when `reconnected` is `true`.
