---
slug: rpc-and-codegen
title: Protobuf RPCs & Codegen
section: Core Concepts
description: Canonical service-qualified RPC addressing, proto2/proto3/oneof support, and structured RpcError codes.
---

# Protobuf RPCs & Codegen

Define your application API in `proto/*.proto` (multi-file, cross-package imports, `proto2`, `proto3`, `oneof`, `map`, `optional`, `repeated`, and nested messages are all supported).

```protobuf
syntax = "proto3";
package app.decks;
option go_package = "./generated";

message Empty {}
message Deck {
  string id = 1;
  string name = 2;
  optional string secondary_color = 3;
}
message DeckList { repeated Deck decks = 1; }

service Decks {
  rpc ListDecks(Empty) returns (DeckList);
  rpc SaveDeck(Deck) returns (Deck);
}
```

Run `gapp codegen` (writes only changed files so watchers never trigger spurious rebuilds).

## Canonical wire protocol

Every unary RPC has one canonical identity — `<pkg>.<Service>/<Method>` — addressed at:

```http
POST /rpc/app.decks.Decks/SaveDeck
Content-Type: application/x-protobuf
```

- Multiple services can share method names (e.g. `app.League/GetActive` and `app.Sealed/GetActive`) with zero ambiguity.
- Cross-site requests without CORS are blocked (`Sec-Fetch-Site` + strict `application/x-protobuf` check).
- Bodies are capped (default 4 MiB, configurable).

## Structured errors (`RpcError`)

Handlers return typed errors serialized as JSON with consistent HTTP status codes across Go, Rust, TypeScript, and Swift:

| Code | HTTP Status |
|---|---|
| `VALIDATION_ERROR` | `400 Bad Request` |
| `UNAUTHENTICATED` | `401 Unauthorized` |
| `PERMISSION_DENIED` | `403 Forbidden` |
| `NOT_FOUND` | `404 Not Found` |
| `ALREADY_EXISTS` | `409 Conflict` |
| `RATE_LIMITED` | `429 Too Many Requests` |
| `INTERNAL` | `500 Internal Server Error` |

Errors also support optional key/value `details` (e.g. `{ "field": "name" }`) for field-level validation feedback.
