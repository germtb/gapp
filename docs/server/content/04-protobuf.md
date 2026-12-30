---
slug: protobuf
title: Protobuf
section: Core
description: Author .proto services and run gapp codegen to generate typed server interfaces and client stubs across every platform.
---

# Protobuf

All API contracts live in `proto/*.proto`. gapp embeds `protocompile` (no `protoc` install needed) and supports multi-file schemas, cross-package message imports, `proto2`, `proto3`, `oneof`, `map`, `optional`, and `repeated` fields (service names must be unique across your `.proto` files).

## Defining a service

A service declares its unary RPC methods along with their typed request and response messages:

```protobuf
syntax = "proto3";
package app.tasks;
option go_package = "./generated"; // only needed for Go servers

service Tasks {
  rpc ListTasks(ListTasksRequest) returns (ListTasksResponse);
  rpc CreateTask(CreateTaskRequest) returns (CreateTaskResponse);
}

message Task {
  string id = 1;
  string title = 2;
  bool completed = 3;
}

message ListTasksRequest {
  optional bool completed = 1; // omit to return all tasks
}

message ListTasksResponse {
  repeated Task tasks = 1;
}

message CreateTaskRequest {
  string title = 1;
}

message CreateTaskResponse {
  Task task = 1;
}
```

## Designing domain RPCs

Keep RPCs shaped around **domain capabilities** (`ListTasks`, `CreateTask`, `GetMe`), not individual screens (`GetWebHomePageWithSidebar`).

- **Shared across platforms**: On the web, gapp batches multiple domain RPCs for a route into a single parallel `/__preload` binary stream. On Swift and Kotlin, screens call the exact same RPCs directly through `GappStore` (and `gapp call` works from the terminal).

## Generating code

Run `gapp codegen` (or let `gapp run` trigger it automatically on save). For every target in [`gapp.json`](/docs/configuration), codegen emits:

- **Server**: Typed service interfaces/traits, unary and streaming registration helpers, and server preload route tables.
- **TypeScript clients**: Binary `ts-proto` message and service bindings, `createClient()`, `createRouter()`, `hydrate()`, and typed `<Service>RpcEvent` unions.
- **Swift clients**: SwiftProtobuf message types, typed async `*Client` structs, `<Service>RpcEvent` enums, streaming helpers, and SwiftUI `Identifiable` conformance for messages with scalar `id` fields.
- **Kotlin clients**: Typed `suspend` `*Client` classes, `<Service>RpcEvent` sealed interfaces, and `GappWebSocket` stream methods backed by `protobuf-javalite`.

Files are only written when output bytes change, avoiding unnecessary rebuilds.

## Method names and errors

- **Method names**: Every RPC is addressed as `<Service>/<Method>` (e.g. `Tasks/CreateTask`). Service names must be unique across your `.proto` files (validated at `gapp codegen` time), so separate services can safely share method names like `List` or `Get`. Generated clients handle addressing automatically; you only see `Service/Method` in logs, `gapp call`, or web preload routes.
- **Typed `RpcError`**: Handlers return structured `RpcError` values (validation errors with optional field-level `details`, auth/permission errors, not-found, conflicts, rate limits) that decode into typed errors on every client. See [Wire Protocol](/docs/wire-protocol) for the exact HTTP status and JSON error mapping.
- **Request size & file uploads**: Unary RPCs have a 4 MiB default body limit (configurable per dispatcher). For large files or media, either return a presigned S3/R2/GCS URL from a typed RPC and `PUT` directly, or mount a streaming multipart handler beside `/rpc/` on your `net/http` mux or Axum `Router`.
- **64-bit integers in TypeScript**: `ts-proto` decodes `int64`/`uint64` as JS `number` by default, which loses precision above `2^53 - 1` (`9,007,199,254,740,991` — e.g. Snowflake IDs or nanosecond timestamps). Add `"options": ["forceLong=bigint"]` (or `"forceLong=string"`) to your TypeScript client in `gapp.json` when using full 64-bit values.
- **Streaming support**: `gapp codegen` supports unary, server-streaming (`In -> stream Out`), and bidirectional (`stream In -> stream Out`) RPCs. Client-only streaming (`stream In -> Out`) is rejected at codegen time — use a bidirectional stream or a plain HTTP upload endpoint instead.
