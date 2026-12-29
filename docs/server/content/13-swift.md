---
slug: swift
title: Swift
section: Native
description: Native SwiftPM Gapp client for iOS 17+ and macOS 14+ with GappStore, GappCallOptions, GappWebSocket, and SwiftUI Identifiable models.
---

# Swift Client

The `Gapp` SwiftPM package targets **iOS 17+**, **macOS 14+**, and **Linux** (HTTP RPC).

## Installation

Add `https://github.com/germtb/gapp` (`v0.9.0`) in SwiftPM or XcodeGen, and add a Swift client under `clients` in `gapp.json` (e.g. `"ios": { "lang": "swift", "out": "ios/App/Generated" }`) when running `gapp codegen`.

## Typed unary RPCs

```swift
import Gapp

let client = GappClient(
    baseURL: URL(string: "https://api.example.com")!,
    tokenProvider: { KeychainStore.loadToken() },
    onUnauthorized: { await signOut() }
)

let account = AccountClient(client: client)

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

## Reactive stores (`GappStore`)

The same RPC-driven store model as Web works directly with SwiftUI via `Observation.Observable`. `gapp codegen` emits a typed `<Service>RpcEvent` enum for every service:

```swift
struct TaskState {
    var tasks: [App_Tasks_Task] = []
    var loading = false
}

final class TaskStore: GappStore<TaskState, TasksRpcEvent, Never> {
    override func reduceSendRpc(_ state: TaskState, _ send: GappRpcSend) -> TaskState {
        var next = state; next.loading = true; return next
    }

    override func reduceRpc(_ state: TaskState, _ event: TasksRpcEvent) -> TaskState {
        var next = state; next.loading = false
        switch event {
        case .listTasks(_, .success(let res)):
            next.tasks = res.tasks
        case .createTask(_, .success(let res)):
            if res.hasTask { next.tasks.insert(res.task, at: 0) }
        default: break
        }
        return next
    }
}

let taskStore = client.register(TaskStore(initialState: TaskState()))
// Any SwiftUI View reading `taskStore.state.tasks` updates automatically
// whenever any screen calls `tasks.createTask(...)`.
```

Use `options: .init(latestOnly: true)` on rapid calls (like search-as-you-type) to suppress stale out-of-order responses from overwriting store state, and `client.unregister(store)` for screen-scoped stores.

## Reliability & SwiftUI ergonomics

- **Non-cooperative deadlines**: Both `GappClient` and `GappWebSocket` enforce hard wall-clock deadlines even when `tokenProvider` or `defaultHeaders` awaits a non-cooperative `DispatchQueue` / callback continuation.
- **Server-first WebSocket frames**: `GappWebSocket` uses a per-task `URLSessionWebSocketDelegate` for handshake completion so unsolicited binary frames pushed immediately after HTTP 101 never deadlock `URLSessionWebSocketTask`.
- **Visibility & `Identifiable`**: Generated `GappService.swift` matches `protoc-gen-swift`'s `Visibility=Public|Internal|Package`, respects `option swift_prefix`, automatically conforms messages with scalar `id` fields to `Identifiable`, and supports validated custom `identityFields` on your Swift client entry in `gapp.json`.
