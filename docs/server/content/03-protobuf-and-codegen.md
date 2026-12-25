---
slug: protobuf-and-codegen
title: Protobuf & Codegen
section: Core Guides
description: Schema authoring, canonical service-qualified RPC paths, proto2/proto3/oneof support, and structured RpcError handling.
---

# Protobuf & Codegen

All API contracts live in `proto/*.proto`. gapp compiles multi-file schemas, cross-package imports, nested packages, `proto2`, `proto3`, `oneof`, `map`, `optional`, and `repeated` fields.

## Defining a service

```protobuf
syntax = "proto3";
package app.decks;
option go_package = "./generated";

message Empty {}

message Deck {
  string id = 1;
  string name = 2;
  optional string theme = 3;
}

message DeckList {
  repeated Deck decks = 1;
}

service Decks {
  rpc ListDecks(Empty) returns (DeckList);
  rpc SaveDeck(Deck) returns (Deck);
}
```

Run `gapp codegen` (or let `gapp run` trigger it automatically). Files are only written to disk when output bytes change, so compilers and dev servers never trigger unnecessary rebuilds.

## Canonical RPC addressing

Every unary method has one canonical identity — `<package>.<Service>/<Method>` — called over:

```http
POST /rpc/app.decks.Decks/SaveDeck
Content-Type: application/x-protobuf
```

- Services can freely share method names (e.g. `app.League/GetActive` and `app.Sealed/GetActive`) without collisions.
- Same-origin CSRF protection is enforced by default (`Sec-Fetch-Site` check + strict `application/x-protobuf` content type).
- Request bodies are bounded (default 4 MiB, configurable per dispatcher).

## Structured errors

Handlers return typed `RpcError` values serialized as JSON with consistent HTTP status codes across all runtimes:

| Error Code | HTTP Status | Typical Use |
|---|---|---|
| `VALIDATION_ERROR` | `400` | Invalid input (supports field-level `details` map) |
| `UNAUTHENTICATED` | `401` | Missing or expired credentials |
| `PERMISSION_DENIED` | `403` | Authenticated user lacks access |
| `NOT_FOUND` | `404` | Resource or method does not exist |
| `ALREADY_EXISTS` | `409` | Unique constraint conflict |
| `RATE_LIMITED` | `429` | Request throttled |
| `INTERNAL` | `500` | Unexpected server failure (or recovered panic) |
