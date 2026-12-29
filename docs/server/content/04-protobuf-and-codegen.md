---
slug: protobuf-and-codegen
title: Protobuf & Codegen
section: Core
description: Author .proto services and run gapp codegen to generate typed server interfaces and client stubs across every platform.
---

# Protobuf & Codegen

All API contracts live in `proto/*.proto`. gapp embeds `protocompile` (no `protoc` install needed) and supports multi-file schemas, cross-package imports, nested packages, `proto2`, `proto3`, `oneof`, `map`, `optional`, and `repeated` fields.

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

- **No BFF sprawl**: On the web, gapp batches multiple domain RPCs for a route into a single parallel `/__preload` binary stream — so you don't need screen-shaped mega-endpoints to eliminate cold-load waterfalls.
- **Native UI freedom**: Web apps compose those RPCs inside URL routes and stores; iOS and Android apps compose the exact same RPCs with `async let` inside `TabView`, `NavigationStack`, and `.sheet` — while your server stays small, clean, and equally useful to every client (and `gapp call`).

## Generating code

Run `gapp codegen` (or let `gapp run` trigger it automatically on save). For every target in [`gapp.json`](/docs/configuration), codegen emits:

- **Server**: Typed service interfaces/traits, registration helpers, and (when web clients exist) server preload route tables.
- **TypeScript clients**: Binary-only `ts-proto` service clients with per-call `RpcCallOptions`, plus typed `hydrate()` and `readInline()` helpers.
- **Swift clients**: SwiftProtobuf message types, typed async `*Client` structs, streaming helpers, and automatic SwiftUI `Identifiable` conformance for messages with scalar `id` fields.
- **Kotlin clients**: Typed `suspend` `*Client` classes and `GappWebSocket` stream methods backed by `protobuf-javalite`.

Files are only written when output bytes change, so compilers and dev servers never rebuild unnecessarily.

## Method identity & errors

- **Service-qualified names**: Every method is identified as `<package>.<Service>/<Method>` (e.g. `app.tasks.Tasks/CreateTask`), so separate services can safely reuse method names like `List` or `Get`. Generated clients handle transport addressing automatically; you only reference this string in logs, `gapp call`, or web preload declarations.
- **Typed `RpcError`**: Handlers return structured `RpcError` values (validation errors with optional field-level `details`, auth/permission errors, not-found, conflicts, rate limits) that decode into typed errors on every client. See [Wire Protocol](/docs/wire-protocol) for the exact HTTP status and JSON error mapping.
- **Safe defaults**: Request bodies are bounded (default 4 MiB, configurable per dispatcher) and same-origin CSRF checks are enforced automatically.
- **64-bit integers in TypeScript**: `ts-proto` decodes `int64`/`uint64` as JS `number` by default, which loses precision above `2^53 - 1` (`9,007,199,254,740,991` — e.g. Snowflake IDs or nanosecond timestamps). Add `"options": ["forceLong=bigint"]` (or `"forceLong=string"`) to your TypeScript client in `gapp.json` when using full 64-bit values.
- **Streaming support**: `gapp codegen` supports unary, server-streaming (`In -> stream Out`), and bidirectional (`stream In -> stream Out`) RPCs. Client-only streaming (`stream In -> Out`) is rejected at codegen time — use a bidirectional stream or a plain HTTP upload endpoint instead.
