---
slug: wire-protocol
title: Wire Protocol
section: Reference
description: Complete HTTP, Protobuf, Preload, and WebSocket wire specification (v1) for implementing gapp servers or clients in any language.
---

# Wire Protocol

gapp's runtime surface is intentionally small and built on standard HTTP/1.1+ and Protobuf 3, so **any language with a Protobuf compiler** (Python, Dart, C#, Ruby — alongside first-party Go, Rust, TypeScript, Swift, and Kotlin SDKs) can implement a compatible gapp server or client in ~80 lines of code.

This specification is the compatibility contract for gapp `1.x`.

## Unary RPCs

```http
POST /rpc/<package>.<Service>/<Method> HTTP/1.1
Content-Type: application/x-protobuf
Authorization: Bearer <token>   # or HttpOnly Cookie

<raw serialized protobuf request bytes>
```

- **Method**: `POST` only (other HTTP methods return `405 Method Not Allowed`). Avoid HTTP `301`/`302` redirects in front of `/rpc/` — standard HTTP clients rewrite `POST` to `GET` on `301`/`302` (returning `405`). Always configure clients with the canonical `https://` `baseURL` or use `307`/`308` redirects.
- **Request `Content-Type`**: Clients send `application/x-protobuf`. Servers accept both `application/x-protobuf` and IANA `application/protobuf` (case-insensitive, ignoring `;` parameters); other types return `415 Unsupported Media Type` with a JSON error envelope.
- **Deadline propagation**: Clients with a configured timeout send an optional `Gapp-Timeout-Ms: <integer-ms>` header. Servers apply it as a handler deadline (clamped to 1 hour) and respond `503 UNAVAILABLE` (`"request deadline exceeded"`) if it expires.
- **Body size**: Exceeding the server's configured max body size (default `4 MiB`) returns `413 Payload Too Large` with a JSON error envelope.
- **CSRF & CORS**: When CORS is not enabled, servers reject cross-site requests where `Sec-Fetch-Site` is present and neither `same-origin` nor `none` with `403 PERMISSION_DENIED`. When CORS is enabled, default allowed headers include `Content-Type, Authorization, X-Request-ID, Gapp-Timeout-Ms`, preflight responses include `Access-Control-Max-Age` (default `600`), and custom response headers can be exposed via `Access-Control-Expose-Headers`.
- **Empty requests**: A 0-byte body decodes as the default empty protobuf message.
- **Success (`200 OK`)**: `Content-Type: application/x-protobuf` with raw serialized protobuf response bytes (and any handler-added headers such as `Set-Cookie`).
- **Error (`4xx` / `5xx`)**: `Content-Type: application/json`:
  ```json
  {
    "code": "VALIDATION_ERROR",
    "message": "title is required",
    "details": { "field": "title" }
  }
  ```
  - `details` is optional and maps `string -> string`.
  - Clients must tolerate unknown `code` values and non-JSON proxy error bodies (e.g. `502`/`504` HTML pages).

| Error Code | HTTP Status |
|---|---|
| `VALIDATION_ERROR` | `400` |
| `UNAUTHENTICATED` | `401` |
| `PERMISSION_DENIED` | `403` |
| `NOT_FOUND` | `404` |
| `ALREADY_EXISTS` | `409` |
| `RATE_LIMITED` | `429` |
| `INTERNAL` | `500` |
| `UNAVAILABLE` | `503` |

## Binary Preload Framing

Servers expose preloaded batches via:
- `GET /__preload?path=<route-path>` (or `?id=<pending-id>&path=<route-path>` for HTML-linked speculative preloads) — responds `200 OK` with `Content-Type: application/x-protobuf`, `Cache-Control: no-store`, any forwarded `Set-Cookie` headers, and a raw binary body.
- Inline HTML bootstrap (`window.__PRELOAD_INLINE__`) — base64-encoded string of the exact same binary payload.

Each batch consists of zero or more back-to-back length-prefixed frames (big-endian `uint32` byte lengths):

```text
[uint32 BE: methodLen][UTF-8 method bytes]   # e.g. "app.tasks.Tasks/ListTasks"
[uint32 BE: reqLen   ][protobuf request bytes]
[uint32 BE: respLen  ][protobuf response bytes]
```

- Failed preload RPCs are omitted from the batch (never fail the whole batch); the client invokes any missing route RPCs normally after hydration.
- HTML pages carrying inline/linked preloads are served with `Cache-Control: no-cache, no-store, must-revalidate`.

## Typed WebSockets & Streaming RPCs

- **Canonical path**: Generated streaming RPCs (bidirectional and server-streaming) mount at `GET /ws/<package>.<Service>/<Method>`.
- **Server-streaming handshake**: For `rpc Watch(Req) returns (stream Out)`, the client sends one serialized `Req` binary frame immediately after HTTP `101` open (and again on reconnect; 0-byte binary frame for an empty message), then receives `Out` binary frames.
- **Framing**: Binary WebSocket frames (`opcode 0x2`), one serialized protobuf message per frame. Text frames are ignored.
- **Subprotocol**: Client offers `Sec-WebSocket-Protocol: gapp` (and optionally `gapp.auth.<token>` or `gapp.auth.b64.<base64url-token>` for browsers without cookies). Server negotiates `gapp` in the `101` response when offered.
- **Auth & Origin**: Servers validate `Origin` (same-origin unless CORS is configured, preventing cross-site WebSocket hijacking) and run auth before HTTP `101` upgrade, accepting `Authorization: Bearer <token>`, `Cookie`, or `Sec-WebSocket-Protocol: gapp.auth.*` — never `?token=` query strings.
- **Terminal close codes (non-retryable)**: `1000` (normal), `1008` (policy), `4000–4099` (app-defined terminal), `4400` (bad request), `4401` (unauthenticated), `4403` (forbidden), `4404` (not found), and pre-upgrade HTTP `401`/`403`. Rate limits (`4429`) and server/network failures (`1006`, `1011`, `45xx`) retry with jittered exponential backoff.
