---
slug: stores
title: Stores
section: Core
description: Unified RPC-driven reactive stores across TypeScript, Swift, and Kotlin — client.register(store), typed RpcEvent unions, and local actions.
---

# Stores

gapp provides the same reactive, RPC-driven store model on every platform — TypeScript (`Store`), Swift (`GappStore` with `Observation.Observable`), and Kotlin (`GappStore` with `StateFlow`).

Register a store with `client.register(store)` and it automatically observes every RPC executed on that client — unary calls, route loads, preloads, and incoming [WebSocket](/docs/websockets) stream frames — keeping every screen in sync without manual callback plumbing.

## Lifecycle

Every store implements up to three pure reducers:

- **`reduceSendRpc(state, send)`** — runs immediately before a matching unary RPC starts (e.g. set `loading = true`).
- **`reduceRpc(state, event)`** — runs when a matching unary RPC settles or a streaming RPC receives a protobuf frame, with a generated `<Service>RpcEvent` union (explicit caller cancellations are filtered out; timeouts and server errors are delivered).
- **`reduceAction(state, action)`** — handles local UI state transitions triggered via `store.dispatch(action)`.

Call `client.unregister(store)` when tearing down screen-scoped stores. Pass `latestOnly: true` in per-call options on rapid queries (such as search-as-you-type) to drop stale out-of-order responses before they reach stores.

## Defining a store

### Web

`gapp codegen` emits a `<Service>RpcEvent` union in `generated/preload.ts` covering both unary and streaming RPCs on each service:

```ts
import { Store } from "@gapp/client";
import { client } from "../client";
import type { TasksRpcEvent } from "../generated/preload";
import type { Task } from "../generated/tasks";

type TaskState = { tasks: Task[]; loading: boolean };

class TaskStore extends Store<TaskState, TasksRpcEvent> {
  reduceSendRpc(state: TaskState): TaskState {
    return { ...state, loading: true };
  }

  reduceRpc(state: TaskState, event: TasksRpcEvent): TaskState {
    if (!event.result.ok) return { ...state, loading: false };
    switch (event.method) {
      case "ListTasks":
        return { tasks: event.result.value.tasks, loading: false };
      case "CreateTask": {
        const created = event.result.value.task;
        return {
          loading: false,
          tasks: created ? [created, ...state.tasks] : state.tasks,
        };
      }
      default:
        return { ...state, loading: false };
    }
  }
}

export const taskStore = client.register(
  new TaskStore({ tasks: [], loading: false }, "app.tasks.Tasks"),
);
// Passing the service name filters out unrelated services (omit it for a multi-service store).
// In React: const { tasks, loading } = useStore(taskStore);
```

### Swift

`gapp codegen` emits a typed `<Service>RpcEvent` enum per service. `GappStore` is `@MainActor` and conforms to `Observation.Observable`, so SwiftUI views track `taskStore.state` directly and unrelated service RPCs never trigger redraws:

```swift
import Gapp

struct TaskState {
    var tasks: [App_Tasks_Task] = []
    var loading = false
}

final class TaskStore: GappStore<TaskState, TasksRpcEvent, Never> {
    override func reduceSendRpc(_ state: TaskState, _ send: GappRpcSend) -> TaskState {
        var next = state
        next.loading = true
        return next
    }

    override func reduceRpc(_ state: TaskState, _ event: TasksRpcEvent) -> TaskState {
        var next = state
        next.loading = false
        switch event {
        case .listTasks(_, .success(let res)):
            next.tasks = res.tasks
        case .createTask(_, .success(let res)):
            if res.hasTask { next.tasks.insert(res.task, at: 0) }
        default:
            break
        }
        return next
    }
}

let taskStore = client.register(TaskStore(initialState: TaskState()))
// In SwiftUI: ForEach(taskStore.state.tasks) { ... }
```

### Kotlin

`gapp codegen` emits a `sealed interface <Service>RpcEvent` with a `GappRpcEventParser` companion. `GappStore` exposes a thread-safe `StateFlow<State>` ready for Jetpack Compose, Compose Desktop, or plain coroutines:

```kotlin
import dev.gapp.GappRpcSend
import dev.gapp.GappStore

data class TaskState(val tasks: List<Task> = emptyList(), val loading: Boolean = false)

class TaskStore : GappStore<TaskState, TasksRpcEvent, Nothing>(
    initialState = TaskState(),
    parser = TasksRpcEvent,
) {
    override fun reduceSendRpc(state: TaskState, send: GappRpcSend) =
        state.copy(loading = true)

    override fun reduceRpc(state: TaskState, event: TasksRpcEvent): TaskState = when (event) {
        is TasksRpcEvent.ListTasks -> event.result.fold(
            onSuccess = { state.copy(tasks = it.tasksList, loading = false) },
            onFailure = { state.copy(loading = false) },
        )
        is TasksRpcEvent.CreateTask -> event.result.fold(
            onSuccess = {
                val tasks = if (it.hasTask()) listOf(it.task) + state.tasks else state.tasks
                state.copy(tasks = tasks, loading = false)
            },
            onFailure = { state.copy(loading = false) },
        )
    }
}

val taskStore = client.register(TaskStore())
// In Compose: val state by taskStore.state.collectAsState()
```

For multi-service stores on Swift or Kotlin, pass raw `GappRpcEvent` as the `Event` type (`RawGappRpcEventParser` in Kotlin).

## Streaming events

Streaming RPCs arrive in the same `reduceRpc` hook as unary RPCs. Match the streaming RPC method first, then switch on the message's `oneof` event variant:

```protobuf
message RoomEvent {
  oneof payload {
    ChatMessage posted = 1;
    string deleted_id = 2;
  }
}
```

### Web

```ts
class ChatStore extends Store<ChatState, ChatRpcEvent> {
  reduceRpc(state: ChatState, event: ChatRpcEvent): ChatState {
    if (!event.result.ok) return state;
    switch (event.method) {
      case "ListMessages":
        return { ...state, messages: event.result.value.messages };
      case "Watch": {
        const msg = event.result.value;
        if (msg.posted) {
          return { ...state, messages: [...state.messages, msg.posted] };
        } else if (msg.deletedId) {
          return { ...state, messages: state.messages.filter((m) => m.id !== msg.deletedId) };
        }
        return state;
      }
      default:
        return state;
    }
  }
}
```

### Swift

```swift
final class ChatStore: GappStore<ChatState, ChatRpcEvent, Never> {
    override func reduceRpc(_ state: ChatState, _ event: ChatRpcEvent) -> ChatState {
        var next = state
        switch event {
        case .listMessages(_, .success(let res)):
            next.messages = res.messages
        case .watch(let ev):
            switch ev.payload {
            case .posted(let msg):
                next.messages.append(msg)
            case .deletedID(let id):
                next.messages.removeAll { $0.id == id }
            case nil:
                break
            }
        default:
            break
        }
        return next
    }
}
```

### Kotlin

```kotlin
class ChatStore : GappStore<ChatState, ChatRpcEvent, Nothing>(ChatState(), ChatRpcEvent) {
    override fun reduceRpc(state: ChatState, event: ChatRpcEvent): ChatState = when (event) {
        is ChatRpcEvent.ListMessages -> event.result.fold(
            onSuccess = { state.copy(messages = it.messagesList) },
            onFailure = { state },
        )
        is ChatRpcEvent.Watch -> when (event.message.payloadCase) {
            RoomEvent.PayloadCase.POSTED ->
                state.copy(messages = state.messages + event.message.posted)
            RoomEvent.PayloadCase.DELETED_ID ->
                state.copy(messages = state.messages.filterNot { it.id == event.message.deletedId })
            else -> state
        }
        else -> state
    }
}
```
