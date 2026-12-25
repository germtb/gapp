---
slug: protobuf-and-codegen
title: Protobuf & Codegen
section: Core
description: Schema authoring, canonical service-qualified RPC paths, proto2/proto3/oneof support, and structured RpcError handling.
---

# Protobuf & Codegen

All API contracts live in `proto/*.proto`. gapp compiles multi-file schemas, cross-package imports, nested packages, `proto2`, `proto3`, `oneof`, `map`, `optional`, and `repeated` fields.

## Defining a service

A service declares its RPC methods along with their typed request and response messages:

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

Run `gapp codegen` (or let `gapp run` trigger it automatically) to emit typed server interfaces and client stubs for every target in `gapp.json`. Files are only written when output bytes change, avoiding unnecessary rebuilds.

## Canonical RPC addressing

Every unary method has one canonical identity — `<package>.<Service>/<Method>` — called over:

```http
POST /rpc/app.tasks.Tasks/CreateTask
Content-Type: application/x-protobuf
```

- Services can freely share method names (e.g. `app.Tasks/List` and `app.Projects/List`) without collisions.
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
