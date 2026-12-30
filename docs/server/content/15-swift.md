---
slug: swift
title: Swift
section: Native
description: Native SwiftPM Gapp client for iOS 17+, macOS 14+, and Linux with SwiftUI Observation, Identifiable models, and GappWebSocket.
---

# Swift

The `Gapp` SwiftPM package targets **iOS 17+**, **macOS 14+**, and **Linux** (HTTP RPC).

## Installation

Add `https://github.com/germtb/gapp` (`v0.10.0`) in SwiftPM or XcodeGen (or scaffold with `gapp add client ios` — see [`gapp.json`](/docs/configuration)).

## Platform notes

See [Clients](/docs/clients), [Stores](/docs/stores), and [WebSockets](/docs/websockets) for the shared API. Swift-specific behavior:

- **SwiftUI Observation**: `GappClient` and `GappStore` conform to `Observation.Observable`, so views track `taskStore.state` and `tasks.isLoading(.createTask)` directly and ignore unrelated services.
- **Automatic `Identifiable`**: Generated `GappService.swift` conforms messages with scalar `id` fields to `Identifiable` (custom fields via `identityFields` in `gapp.json`), respects `option swift_prefix`, and matches `protoc-gen-swift`'s `Visibility=Public|Internal|Package`.
- **Wall-clock deadlines**: Both `GappClient` and `GappWebSocket` enforce end-to-end deadlines across async `authToken` / `headers` callbacks and network I/O.
- **Server-first WebSocket frames**: `GappWebSocket` handles unsolicited binary frames sent immediately after HTTP `101` open.
