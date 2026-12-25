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
import type { Route } from "@gapp/client";
import { createRouter, type AppRpcDeclaration } from "../generated/preload";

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

export const router = createRouter<AppRouteMeta>(
  [homeRoute, tasksRoute, taskDetailRoute],
  {
    transport: {
      url: "/rpc", // default; HttpOnly cookies are sent automatically
      timeoutMs: 15_000,
      onUnauthorized: () => signOut(),
    },
    globalRpcs: [{ method: "app.Account/GetMe", preload: "inline" }],
    staleTimeMs: 30_000,
  },
);
```

- **Shared transport config**: Passing `transport` to `createRouter` configures both route loads and all `rpc.<Service>.*` calls in one place (omit `transport` if same-origin `"/rpc"` defaults are enough).
- **Typed URL builder**: `router.url(taskDetailRoute, { id: "42", tab: "comments" })` → `"/tasks/42/comments"`.
- **Selective query revalidation**: `router.updateSearchParams({ completed: "true" })` re-runs only RPCs whose inputs changed; surviving in-flight requests and unsaved form state remain intact.
- **Prefetching & caching**: `@gapp/react`'s `<Link>` calls `router.prefetch(path)` after a 55 ms hover dwell (or immediately on press/focus), buffering responses quietly until navigation commits. Set `staleTimeMs` on `Router` or per RPC for instant revisits and Back/Forward.
- **Targeted invalidation**: `router.invalidate("app.tasks.Tasks/ListTasks")` clears completed, cached, hydrated, and in-flight dependencies (aborting obsolete requests). Call `router.invalidate()` on logout.

## Reactive stores

Extend the generated `Store<State, RpcEvent>` — it automatically listens to every RPC response across your app (from route loads, preloads, or `rpc.<Service>.*` calls), with no coupling to routing:

```ts
import type { RpcResultFromService } from "@gapp/client";
import { Store, rpc } from "../generated/preload";
import type { Task, Tasks } from "../generated/tasks";

type State = { tasks: Task[]; loading: boolean };
type Event = RpcResultFromService<Tasks>;

class TaskStore extends Store<State, Event> {
  constructor() {
    super({ tasks: [], loading: false });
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

export const taskStore = new TaskStore();

// Call RPCs anywhere — responses flow straight into TaskStore:
// await rpc.Tasks.CreateTask({ title: "Ship web" });
```

- **Non-router apps**: If you call `rpc.<Service>.*` without `createRouter`, call `configure({ url, timeoutMs, onUnauthorized })` directly (and pass `authToken` only for non-cookie / Node / cross-origin Bearer setups).
- **Cancellation vs timeouts**: Caller cancellation (`AbortController`) is intentionally quiet (does not dispatch errors to stores); `TimeoutError` propagates to stores and `onError` so UI loading states recover cleanly.

> **Note:** Both `Store` and `Router` are optional. If your web client uses another router or state layer, wrap your transport with `withPreload(transport)` and call `readInline()` — see [Preloading & Hydrate](/docs/preloading).
