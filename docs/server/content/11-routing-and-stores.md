---
slug: routing-and-stores
title: Routing & Stores
section: Web
description: Flat typed routing, path and query parameter binding, prefetching, caching, reactive stores, and invalidation.
---

# Routing & Stores

`@gapp/client` ships a flat client router and a minimal reactive store built directly on protobuf RPC events — with zero external runtime dependencies.

## Flat route definitions

Routes are declared as a flat, searchable array sorted automatically by specificity (static segments beat `:param`, which beats `:param?`). Each route maps URL params (`:id`) and query params (`?q`, optional `?page?`) straight into typed RPC requests:

```ts
// client/src/routes/index.ts
import { Router, type Route } from "@gapp/client";
import type { AppRpcDeclaration } from "../generated/preload";
import { accountStore, taskStore } from "../rpc";

export type AppRouteMeta =
  | { screen: "home"; rpcs?: AppRpcDeclaration[] }
  | { screen: "tasks"; rpcs?: AppRpcDeclaration[] }
  | { screen: "task"; id: string; tab?: string; rpcs?: AppRpcDeclaration[] };

export const homeRoute: Route<"/", AppRouteMeta> = {
  path: "/",
  factory: () => ({ screen: "home" }),
};

export const tasksRoute: Route<"/tasks", AppRouteMeta> = {
  path: "/tasks",
  factory: () => ({
    screen: "tasks",
    rpcs: [
      {
        method: "app.tasks.Tasks/ListTasks",
        params: { completed: "?completed?", q: "?q?" },
      },
    ],
  }),
};

export const taskDetailRoute: Route<"/tasks/:id/:tab?", AppRouteMeta> = {
  path: "/tasks/:id/:tab?",
  factory: ({ id, tab }) => ({
    screen: "task",
    id,
    tab,
    rpcs: [
      { method: "app.tasks.Tasks/GetTask", params: { id: ":id" } },
      { method: "app.tasks.Tasks/ListActivity", params: { id: ":id" }, preload: false },
    ],
  }),
};

export const router = new Router<AppRouteMeta>(
  [homeRoute, tasksRoute, taskDetailRoute],
  {
    rpc: {
      "app.Account": accountStore.rpc,
      "app.tasks.Tasks": taskStore.rpc,
    },
    globalRpcs: [{ method: "app.Account/GetMe", preload: "inline" }],
    staleTimeMs: 30_000,
  },
);
```

- **Typed URL builder**: `router.url(taskDetailRoute, { id: "42", tab: "comments" })` → `"/tasks/42/comments"`.
- **Selective query revalidation**: `router.updateSearchParams({ completed: "true" })` re-runs only RPCs whose inputs changed; surviving in-flight requests and unsaved form state remain intact.
- **Prefetching & caching**: `@gapp/react`'s `<Link>` calls `router.prefetch(path)` after a 55 ms hover dwell (or immediately on press/focus), buffering responses quietly until navigation commits. Set `staleTimeMs` on `Router` or per RPC for instant revisits and Back/Forward.
- **Targeted invalidation**: `router.invalidate("app.tasks.Tasks/ListTasks")` clears completed, cached, hydrated, and in-flight dependencies (aborting obsolete requests). Call `router.invalidate()` on logout.

## Reactive stores

Extend `Store<State, RpcEvent>` and wrap generated clients with `createRpcProxy`:

```ts
import { createRpcProxy, Store, StoreRegistry, type RpcResultFromService } from "@gapp/client";
import { TasksClientImpl, type Tasks, type Task } from "./generated/tasks";

type State = { tasks: Task[]; loading: boolean };
type Event = RpcResultFromService<Tasks>;

export class TaskStore extends Store<State, Event> {
  readonly registry = new StoreRegistry();
  readonly rpc = createRpcProxy(new TasksClientImpl(transport), {
    registry: this.registry,
    latestOnly: new Set(["ListTasks"]),
  });

  constructor() {
    super({ tasks: [], loading: false });
    this.registry.register(this);
  }

  reduceSendRpc(state: State): State {
    return { ...state, loading: true };
  }

  reduceRpc(state: State, ev: Event): State {
    if (!ev.result.ok) return { ...state, loading: false };
    switch (ev.method) {
      case "ListTasks":
        return { tasks: ev.result.value.tasks, loading: false };
      case "CreateTask": {
        const created = ev.result.value.task;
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
```

- **`latestOnly`**: Ref-counted sequence tracking drops late out-of-order responses while keeping zero entries in memory at rest.
- **Cancellation vs timeouts**: Caller cancellation (`AbortController`) is intentionally quiet (does not dispatch errors to stores); `TimeoutError` propagates to stores and `onError` so UI loading states recover cleanly.

> **Note:** Both `Store` and `Router` are optional. If your web client uses another router or state layer, wrap your transport with `withPreload(transport)` and call `readInline()` — see [Preloading & Hydrate](/docs/preloading).
