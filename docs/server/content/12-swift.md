---
slug: swift
title: Swift
section: Clients
description: Native SwiftPM Gapp client for iOS 16+ and macOS 13+ with GappCallOptions, GappWebSocket, and SwiftUI Identifiable models.
---

# Swift Client

The `Gapp` SwiftPM package targets **iOS 16+**, **macOS 13+**, and **Linux** (HTTP RPC).

## Installation

Add `https://github.com/germtb/gapp` (`v0.6.1`) in SwiftPM or XcodeGen, and add a Swift client under `clients` in `gapp.json` (e.g. `"ios": { "lang": "swift", "out": "ios/App/Generated" }`) when running `gapp codegen`.

## Typed unary RPCs

```swift
import Gapp

let rpc = GappClient(
    baseURL: URL(string: "https://api.example.com")!,
    tokenProvider: { KeychainStore.loadToken() },
    onUnauthorized: { await signOut() }
)

let account = AccountClient(client: rpc)

// Per-call timeout and skipAuth overrides
let boot = try await account.bootstrap(
    .with { $0.deviceLabel = "ios" },
    options: .init(timeout: 4)
)
let session = try await account.login(
    .with { $0.username = user; $0.password = pass },
    options: .init(skipAuth: true)
)
```

## Reliability & SwiftUI ergonomics

- **Non-cooperative deadlines**: Both `GappClient` and `GappWebSocket` enforce hard wall-clock deadlines even when `tokenProvider` or `defaultHeaders` awaits a non-cooperative `DispatchQueue` / callback continuation.
- **Server-first WebSocket frames**: `GappWebSocket` uses a per-task `URLSessionWebSocketDelegate` for handshake completion so unsolicited binary frames pushed immediately after HTTP 101 never deadlock `URLSessionWebSocketTask`.
- **Visibility & `Identifiable`**: Generated `GappService.swift` matches `protoc-gen-swift`'s `Visibility=Public|Internal|Package`, respects `option swift_prefix`, automatically conforms messages with scalar `id` fields to `Identifiable`, and supports validated custom `identityFields` on your Swift client entry in `gapp.json`.
