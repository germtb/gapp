---
slug: kotlin
title: Kotlin
section: Native
description: Minimal Kotlin client (OkHttp + Coroutines + Protobuf Lite) for Android, Compose Desktop, and JVM with GappClient, GappWebSocket, and generated service stubs.
---

# Kotlin Client

The `kotlin/` Gradle library (`com.github.germtb:gapp` via JitPack) targets **Android (API 26+)**, **Compose Desktop**, and **JVM 17+** using standard OkHttp 4, Kotlin Coroutines, and Google `protobuf-javalite` — with zero extra JSON or reflection dependencies.

## Installation

Add JitPack to `repositories` and depend on `com.github.germtb:gapp:v0.8.0`:

```kotlin
repositories {
    mavenCentral()
    maven("https://jitpack.io")
}

dependencies {
    implementation("com.github.germtb:gapp:v0.8.0")
}
```

Or scaffold it automatically alongside your server and other clients:

```bash
gapp init myapp --server go --clients react,ios,kotlin

# Or add to an existing project:
gapp add client kotlin
```

In `gapp.json`:

```json
{
  "clients": {
    "kotlin": {
      "lang": "kotlin",
      "dir": "kotlin",
      "out": "kotlin/src/main/kotlin/generated",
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

// Single end-to-end coroutine deadline covering auth, headers, and HTTP I/O
val list = tasks.listTasks(options = GappCallOptions(timeoutMs = 4_000L))
val created = tasks.createTask(
    CreateTaskRequest.newBuilder().setTitle("Ship Kotlin").build(),
)
```

## Streaming RPCs & WebSockets

Generated bidirectional and server-streaming methods return a pre-wired `GappWebSocket` inheriting `GappClient`'s `baseUrl`, `tokenProvider`, and headers:

```kotlin
val chat = ChatClient(client)

val ws = chat.connect(pingIntervalMs = 15_000L)
ws.connect(
    onMessage = { event -> applyEvent(event) },
    onOpen = { reconnected -> if (reconnected) ws.send(resyncEvent) },
)

// Wake reconnect immediately on foreground resume or network switch:
ws.probe()
```

- Authenticates via `Authorization: Bearer <token>` on the upgrade request (never `?token=` in URLs).
- Enforces a single end-to-end handshake deadline, RFC 6455 keepalive pings (`pingIntervalMs`), jittered exponential reconnect backoff, terminal close codes (`1000`, `1008`, `4000..4099`, `4401`, `4403`, HTTP `401`/`403`), and generation isolation.
