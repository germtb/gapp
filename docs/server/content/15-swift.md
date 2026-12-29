---
slug: swift
title: Swift
section: Native
description: Native SwiftPM Gapp client for iOS 17+, macOS 14+, and Linux with SwiftUI Observation, Identifiable models, and GappWebSocket.
---

# Swift

The `Gapp` SwiftPM package targets **iOS 17+**, **macOS 14+**, and **Linux** (HTTP RPC).

## Installation

Add `https://github.com/germtb/gapp` (`v0.9.0`) in SwiftPM or XcodeGen, and configure a Swift client in [`gapp.json`](/docs/configuration):

```json
{
  "clients": {
    "ios": {
      "lang": "swift",
      "dir": "ios",
      "out": "ios/Sources/App/Generated"
    }
  }
}
```

Or scaffold a SwiftUI target directly:

```bash
gapp init myapp --server go --clients react,ios
# Or add to an existing project:
gapp add client ios
```

## RPCs, stores, and SwiftUI

`GappClient` and `GappStore` follow the unified cross-platform API documented in [Clients](/docs/clients) and [Stores](/docs/stores):

- **SwiftUI Observation**: `GappStore` is `@MainActor` and conforms to `Observation.Observable`, so views read `taskStore.state` directly without `@ObservedObject` or `@StateObject`, and unrelated service RPCs never trigger redraws.
- **Automatic `Identifiable`**: Generated `GappService.swift` conforms messages with scalar `id` fields to `Identifiable` (custom fields configurable via `identityFields` in `gapp.json`), respects `option swift_prefix`, and matches `protoc-gen-swift`'s `Visibility=Public|Internal|Package`.
- **Non-cooperative deadlines**: Both `GappClient` and `GappWebSocket` enforce hard wall-clock deadlines even when `tokenProvider` or `defaultHeaders` awaits a non-cooperative `DispatchQueue` or callback continuation.
- **Server-first WebSocket frames**: `GappWebSocket` uses a per-task `URLSessionWebSocketDelegate` for handshake completion so unsolicited binary frames pushed immediately after HTTP `101` never deadlock `URLSessionWebSocketTask`.
