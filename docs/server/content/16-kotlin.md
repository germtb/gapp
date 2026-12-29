---
slug: kotlin
title: Kotlin
section: Native
description: Minimal Kotlin client (OkHttp + Coroutines + Protobuf Lite) via JitPack for Android, Compose Desktop, and JVM.
---

# Kotlin

The `kotlin/` Gradle library (`com.github.germtb:gapp` via JitPack) targets **Android (API 26+)**, **Compose Desktop**, and **JVM 17+** using OkHttp 4, Kotlin Coroutines, and Google `protobuf-javalite` — with zero extra JSON or reflection dependencies.

## Installation

Add JitPack to `repositories` and depend on `com.github.germtb:gapp:v0.9.0`:

```kotlin
repositories {
    mavenCentral()
    maven("https://jitpack.io")
}

dependencies {
    implementation("com.github.germtb:gapp:v0.9.0")
}
```

Or scaffold a Kotlin target alongside your server and other clients:

```bash
gapp init myapp --server go --clients react,ios,kotlin
# Or add to an existing project:
gapp add client kotlin
```

In [`gapp.json`](/docs/configuration):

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

`gapp codegen` emits `GappService.kt` (unary `suspend fun` methods, `<Service>RpcEvent` sealed interfaces, and typed `GappWebSocket` stream methods). Protobuf message classes compile automatically from `proto/` via Google's `protobuf-gradle-plugin`.

## RPCs, stores, and Compose

`GappClient` and `GappStore` follow the unified cross-platform API documented in [Clients](/docs/clients) and [Stores](/docs/stores):

- **Compose & Coroutines**: `GappStore` exposes a thread-safe `StateFlow<State>` ready for `collectAsState()` in Jetpack Compose and Compose Desktop.
- **Lazy shared `OkHttpClient`**: `GappClient.defaultHttpClient` is initialized lazily and shared across clients by default, or inject your own `httpClient`.
- **Foreground reconnect**: Generated streaming methods return a pre-wired `GappWebSocket` inheriting `GappClient`'s `baseUrl`, `tokenProvider`, and headers — call `ws.probe()` on Android foreground resume or network switch to wake backoff immediately.
