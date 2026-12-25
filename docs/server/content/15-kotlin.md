---
slug: kotlin
title: Kotlin / Android
section: Native
description: Minimal Kotlin client (OkHttp + Coroutines + Protobuf Lite) for Android and JVM with GappClient, GappWebSocket, and generated service stubs.
---

# Kotlin / Android Client

The `kotlin/` Gradle library (`dev.gapp:gapp`) targets **Android (API 26+)** and **JVM 17+** using standard OkHttp 4, Kotlin Coroutines, and Google `protobuf-javalite` — with zero extra JSON or reflection dependencies.

## Scaffolding & codegen

Scaffold a Kotlin/Android client alongside your server and web/iOS clients, or add it later:

```bash
gapp init myapp --server go --clients react,ios,android

# Or add to an existing project:
gapp add client android
```

In `gapp.json`:

```json
{
  "clients": {
    "android": {
      "lang": "kotlin",
      "dir": "android",
      "out": "android/src/main/kotlin/generated",
      "package": "com.example.myapp"
    }
  }
}
```

`gapp codegen` emits typed `GappService.kt` service clients (both unary `suspend fun` methods and typed `GappWebSocket` stream methods). Message classes are compiled automatically from `../proto` by Google's `protobuf-gradle-plugin` during Gradle builds.

## Typed unary RPCs

```kotlin
import dev.gapp.GappCallOptions
import dev.gapp.GappClient
import dev.gapp.GappRpcException

val client = GappClient(
    baseUrl = "https://api.example.com",
    tokenProvider = { tokenStore.loadToken() },
    onUnauthorized = { signOut() },
)

val tasks = TasksClient(client)

// End-to-end coroutine deadline + cancellation
val list = tasks.listTasks(options = GappCallOptions(timeoutMs = 4_000L))
val created = tasks.createTask(
    CreateTaskRequest.newBuilder().setTitle("Ship Android").build(),
)
```

## Streaming RPCs & WebSockets

Generated bidirectional and server-streaming methods return a pre-wired `GappWebSocket` inheriting `GappClient`'s `baseUrl`, `tokenProvider`, and headers:

```kotlin
val chat = ChatClient(client)

val ws = chat.connect()
ws.connect(
    onMessage = { event -> applyEvent(event) },
    onOpen = { reconnected -> if (reconnected) ws.send(resyncEvent) },
)
```

- Authenticates via `Authorization: Bearer <token>` on the upgrade request (never `?token=` in URLs).
- Enforces handshake deadlines, jittered exponential reconnect backoff, terminal close codes (`1000`, `1008`, `4000..4099`, `4401`, `4403`, HTTP `401`/`403`), and generation isolation.
