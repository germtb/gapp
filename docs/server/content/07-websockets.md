---
slug: websockets
title: Typed WebSockets
section: Core Concepts
description: Full-duplex binary-protobuf WebSockets across Go, Rust, TypeScript, and Swift with zero URL token leakage.
---

# Typed WebSockets

gapp includes a minimal, full-duplex binary-protobuf WebSocket primitive across Go, Rust, TypeScript, and Swift.

## Wire protocol

- **Binary frames only**: One serialized protobuf message per WebSocket frame (typically a `oneof` envelope for `ClientMessage` / `ServerMessage`).
- **No `?token=` in URLs**:
  - Native clients (Swift) send `Authorization: Bearer <token>` on the HTTP upgrade request.
  - Browsers send `Sec-WebSocket-Protocol: ["gapp", "gapp.auth.<token>"]` (or automatic `HttpOnly` cookies).
- **Server hardening**: Async auth runs *before* upgrading (`401`/`403`), same-origin CSWSH origin validation, `max_message_bytes` (default 128 KiB), and periodic RFC 6455 Ping keepalives.

## Rust server

```rust
let ws_cfg = gapp::WsConfig::default().with_auth(move |headers| {
    let db = db.clone();
    async move {
        let Some(tok) = gapp::ws_bearer_token(&headers) else { return Ok(None) };
        db.authenticate(&tok).await.map_err(RpcError::internal)
    }
});

let app = gapp::GappApp::new(dispatcher)
    .ws("/v1/ws", ws_cfg, |mut conn: gapp::WsConn<ClientMsg, ServerMsg>| async move {
        let user = conn.auth::<User>().cloned().unwrap();
        let (tx, mut rx) = conn.split(); // Clone + Send sender for room broadcasts
        while let Some(Ok(msg)) = rx.recv().await {
            let _ = tx.send(&reply).await;
        }
    })
    .into_router();
```

## Go server

```go
mux.Handle("/v1/ws", gapp.HandleWs[pb.ClientMsg, *pb.ServerMsg](
    gapp.WsConfig{
        Auth: func(r *http.Request) (context.Context, error) {
            tok := gapp.WsBearerToken(r)
            if tok == "" {
                return nil, gapp.ErrUnauthenticated("missing token")
            }
            return gapp.WithAuthToken(r.Context(), tok), nil
        },
    },
    func(ctx context.Context, conn *gapp.WsConn[pb.ClientMsg, *pb.ServerMsg, *pb.ClientMsg]) {
        for {
            msg, err := conn.Recv(ctx)
            if err != nil {
                return
            }
            _ = conn.Send(ctx, &pb.ServerMsg{...})
        }
    },
))
```

## TypeScript & Swift clients

```ts
// TypeScript (@gapp/client)
const ws = createRpcWebSocket<ServerMsg, ClientMsg>({
  url: "wss://example.com/v1/ws",
  encode: (m) => ClientMsg.encode(m).finish(),
  decode: (b) => ServerMsg.decode(b),
  authToken: getToken,
  handshakeTimeoutMs: 10_000,
  maxReconnectAttempts: 10,
  onOpen: ({ reconnected }) => {
    if (reconnected) ws.send({ reconnectMatch: { id: matchId } });
  },
  onMessage: (msg) => handleServerEvent(msg),
});
ws.connect();
```

```swift
// Swift (Gapp — iOS 16+ / macOS 13+)
let ws = GappWebSocket<App_ServerMsg, App_ClientMsg>(
    url: URL(string: "wss://example.com/v1/ws")!,
    tokenProvider: { KeychainStore.loadToken() },
    handshakeTimeout: 10,
    pingInterval: 15,
    pingTimeout: 4
)
ws.connect(
    onMessage: { msg in handle(msg) },
    onOpen: { reconnected in
        if reconnected { Task { try? await ws.send(...) } }
    }
)
// On foreground resume or NWPathMonitor network switch:
ws.probe()
```

gapp owns connection management (handshake deadlines, heartbeat deadlines, jittered backoff, terminal close codes `1000`/`1008`/`4000..4099`/`4401`/`4403`, and generation isolation) and **never** silently replays application mutations after reconnect.
