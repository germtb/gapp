---
slug: wire-protocol
title: Wire Protocol
section: Reference
description: Exact HTTP, Protobuf, Preload, and WebSocket wire specification for implementing clients or servers in any language (Kotlin, Python, Dart, etc.).
---

# Wire Protocol

gapp's runtime surface is intentionally tiny and standard HTTP + Protobuf, so **any language with a Protobuf compiler** (Python, Dart, C#, Ruby — alongside first-party Go, Rust, TypeScript, Swift, and Kotlin SDKs) can implement a gapp server or client in ~80 lines of code.

## Unary RPCs

```http
POST /rpc/<package>.<Service>/<Method> HTTP/1.1
Content-Type: application/x-protobuf
Authorization: Bearer <token>   # or HttpOnly Cookie

<raw serialized protobuf request bytes>
```

- **Success (`200 OK`)**: `Content-Type: application/x-protobuf` with raw serialized protobuf response bytes.
- **Error (`4xx` / `5xx`)**: `Content-Type: application/json`:
  ```json
  {
    "code": "VALIDATION_ERROR",
    "message": "title is required",
    "details": { "field": "title" }
  }
  ```

| Error Code | HTTP Status |
|---|---|
| `VALIDATION_ERROR` | `400` |
| `UNAUTHENTICATED` | `401` |
| `PERMISSION_DENIED` | `403` |
| `NOT_FOUND` | `404` |
| `ALREADY_EXISTS` | `409` |
| `RATE_LIMITED` | `429` |
| `INTERNAL` | `500` |

## Binary Preload Framing

Both `GET /__preload` (raw binary body) and `window.__PRELOAD_INLINE__` (base64-encoded string) use the exact same length-prefixed framing repeated back-to-back:

```text
[uint32 BE: methodLen][UTF-8 method bytes]
[uint32 BE: reqLen   ][protobuf request bytes]
[uint32 BE: respLen  ][protobuf response bytes]
```

## Typed WebSockets & Streaming RPCs

- **Canonical path**: Generated streaming RPCs (bidirectional and server-streaming) mount at `GET /ws/<package>.<Service>/<Method>`.
- **Server-streaming handshake**: For `rpc Watch(Req) returns (stream Out)`, the client sends one serialized `Req` binary frame immediately after HTTP 101 open (and on reconnect), then receives `Out` binary frames.
- **Framing**: Binary WebSocket frames (`opcode 0x2`), one serialized protobuf message per frame. Text frames are ignored.
- **Subprotocol**: Client offers `Sec-WebSocket-Protocol: gapp` (and optionally `gapp.auth.<token>` for browsers without cookies). Server negotiates `gapp` in the 101 response.
- **Auth**: Servers accept `Authorization: Bearer <token>` (native clients like Swift/Kotlin), `Cookie` headers (browsers), or `Sec-WebSocket-Protocol: gapp.auth.<token>` — never `?token=` query strings.
- **Terminal close codes**: `1000`, `1008`, `4000–4099`, `4401`, `4403`, and pre-upgrade HTTP `401`/`403` indicate non-retryable disconnects.
