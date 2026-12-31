---
slug: kotlin
title: Kotlin
section: Native
description: Minimal Kotlin client (OkHttp + Coroutines + Protobuf Lite) via JitPack for Android, Compose Desktop, and JVM.
---

# Kotlin

The `kotlin/` Gradle library (`com.github.germtb:gapp` via JitPack) targets **Android (API 26+)**, **Compose Desktop**, and **JVM 17+** using OkHttp 4, Kotlin Coroutines, and Google `protobuf-javalite`.

## Installation

```kotlin
repositories {
    mavenCentral()
    maven("https://jitpack.io")
}

dependencies {
    implementation("com.github.germtb:gapp:v0.11.0")
}
```

Add a `kotlin` entry under `clients` in [`gapp.json`](/docs/configuration) (or run `gapp add client kotlin`). Protobuf message classes compile from `proto/` via Google's `protobuf-gradle-plugin`, while `gapp codegen` emits `GappService.kt`.

## Platform notes

See [Clients](/docs/clients), [Stores](/docs/stores), and [WebSockets](/docs/websockets) for the shared API. Kotlin-specific behavior:

- **Compose and Coroutines**: `GappStore.state` and `GappClient.loading` expose thread-safe `StateFlow`s ready for `collectAsState()` on Android and Compose Desktop.
- **Lazy shared `OkHttpClient`**: `GappClient.defaultHttpClient` initializes lazily and is shared across clients by default, or inject your own `httpClient`.
- **Foreground reconnect**: Call `ws.probe()` on foreground resume or network switch to wake reconnect backoff immediately.
