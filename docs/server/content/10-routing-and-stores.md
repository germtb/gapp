---
slug: routing-and-stores
title: Routing & Stores
section: Web
description: Zero-dependency @gapp/client — flat typed routing, reactive stores, per-call RpcCallOptions, prefetching, caching, and Vanilla JS mounting.
---

# Routing & Stores

`@gapp/client` (~11.2 KB gzipped, **zero runtime dependencies**) is gapp's web runtime built around two clear entities:

- **Client (`createClient`)** — your connection to a gapp server (URL, timeouts, auth hooks, typed `client.rpc`, `client.streams`, and `client.register(store)`). No hidden globals.
- **Router (`createRouter`)** — URL matching, history Back/Forward, hover prefetching, and declaring which RPCs load for each URL (takes `client` once at construction).

It works directly in Vanilla TypeScript/JavaScript or with [`@gapp/react`](/docs/react).

## Creating a client

Create your client once in a leaf module (`client/src/client.ts`):

```ts
// client/src/client.ts
import { createClient } from "./generated/preload";

export const client = createClient({
  url: "/rpc", // default
  timeoutMs: 15_000,
  onUnauthorized: () => signOut(),
});
```

## Flat route definitions

Routes are declared as a flat, searchable array sorted automatically by specificity (static segments beat `:param`, which beats `:param?`). Each route maps URL params (`:id`) and query params (`?q`, optional `?page?`) straight into typed RPC requests:

```ts
// client/src/routes/index.ts
import type { Route } from "@gapp/client";
import { client } from "../client";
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
    client,
    globalRpcs: [{ method: "app.Account/GetMe", preload: "inline" }],
    staleTimeMs: 30_000,
  },
);
```

- **Typed URL builder**: `router.url(taskDetailRoute, { id: "42", tab: "comments" })` → `"/tasks/42/comments"`.
- **Selective query revalidation**: `router.updateSearchParams({ completed: "true" })` re-runs only RPCs whose inputs changed; surviving in-flight requests and unsaved form state remain intact.
- **Prefetching & caching**: `router.prefetch(path)` buffers responses quietly until navigation commits (called automatically on hover dwell, press, and focus by `@gapp/react`'s `<Link>`). Set `staleTimeMs` on `createRouter` or per RPC for instant revisits and Back/Forward.
- **Targeted invalidation**: `router.invalidate("app.tasks.Tasks/ListTasks")` clears completed, cached, hydrated, and in-flight dependencies (aborting obsolete requests). Call `router.invalidate()` on logout.

## Reactive stores

Extend `Store<State, RpcEvent>` from `@gapp/client` and register it with `client.register(...)` — it receives every RPC response on that client (from route loads, preloads, or `client.rpc.<Service>.*` calls), with no coupling to routing:

```ts
import { Store, type RpcResultFromService } from "@gapp/client";
import { client } from "../client";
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

export const taskStore = client.register(new TaskStore());
```

## Calling RPCs & per-call `RpcCallOptions`

Every method on `client.rpc.<Service>` accepts an optional second `RpcCallOptions` argument (including any standard `fetch` `RequestInit` option such as `keepalive`, `cache`, or `priority`):

```ts
import { client } from "../client";

// Short timeout for startup fallback
await client.rpc.Account.Bootstrap({ deviceLabel: "web" }, { timeoutMs: 4000 });

// Suppress onUnauthorized hook on login
await client.rpc.Account.Login({ username, password }, { skipAuth: true });

// Keep request alive during page unload
await client.rpc.Account.Logout({}, { keepalive: true });

// Cancel previous search request on keystroke + custom header
const controller = new AbortController();
await client.rpc.Tasks.ListTasks(
  { completed: false },
  { signal: controller.signal, headers: { "X-Request-ID": requestId } },
);
```

- **End-to-end deadlines**: Deadlines cover async `headers()`, async `authToken()`, `fetch()`, and body reads — settling immediately on abort or timeout.
- **Cancellation vs timeouts**: Caller cancellation (`AbortError`) is quiet (never dispatches errors to stores); `TimeoutError` propagates to stores and `onError` so loading states recover cleanly.

## Mounting without a UI framework (Vanilla JS)

Subscribe to `router` and `store` directly in `main.ts`:

```ts
import { client } from "./client";
import { hydrate } from "./generated/preload";
import { router } from "./routes";
import "./stores/TaskStore";

hydrate(client, router);

const root = document.getElementById("root")!;
let cleanup: (() => void) | undefined;

const render = (meta: ReturnType<typeof router.current>) => {
  cleanup?.();
  root.innerHTML = "";
  cleanup = meta?.render(root);
};

render(router.current());
router.subscribe(render);
```
