---
slug: routing
title: Routing
section: Web
description: Zero-dependency @gapp/client web router — flat typed routes, wait-before-transition, hover prefetching, staleTimeMs caching, and Vanilla JS mounting.
---

# Routing

`@gapp/client` (~9.5 KB min+gz, **zero runtime dependencies**) ships a flat URL router that coordinates browser history, route-level RPC loading, hover prefetching, and server [Preloading](/docs/preloading).

It takes your [Client](/docs/clients) once at construction (`createRouter(routes, { client })`), feeds RPC responses into your [Stores](/docs/stores), and works in Vanilla TypeScript/JavaScript or with [`@gapp/react`](/docs/react).

## Flat route definitions

Routes are declared as a flat, searchable array sorted automatically by specificity (static segments beat `:param`, which beats `:param?`). Each route maps URL params (`:id`) and query params (`?q`, optional `?page?`) straight into typed RPC declarations:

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
        method: "Tasks/ListTasks",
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
      { method: "Tasks/GetTask", params: { id: ":id" } },
      { method: "Tasks/ListActivity", params: { id: ":id" }, preload: false },
    ],
  }),
};

export const router = createRouter<AppRouteMeta>(
  [homeRoute, tasksRoute, taskDetailRoute],
  {
    client,
    globalRpcs: [{ method: "Account/GetMe", preload: "inline" }],
    staleTimeMs: 30_000,
  },
);
```

## Navigation, prefetching, and caching

- **Wait-before-transition**: `router.navigate("/tasks/42")` fetches the route's RPCs before committing the new screen (canceling superseded navigations automatically if the user clicks again).
- **Typed URL builder**: `router.url(taskDetailRoute, { id: "42", tab: "comments" })` → `"/tasks/42/comments"`.
- **Selective query revalidation**: `router.updateSearchParams({ completed: "true" })` re-runs only RPCs whose inputs changed; surviving in-flight requests and unsaved form state remain intact.
- **Buffered prefetching & caching**: `router.prefetch(path)` runs route RPCs quietly in the background without mutating stores or triggering error/auth hooks until navigation actually commits (wired automatically on hover dwell, press, and focus by `@gapp/react`'s `<Link>`). Set `staleTimeMs` on `createRouter` or per RPC for instant revisits and Back/Forward.
- **Targeted invalidation & logout**: `router.invalidate("Tasks/ListTasks")` clears cached, hydrated, and in-flight entries (aborting obsolete requests). On logout, close open streams (`ws.close()`), call `router.invalidate()`, and reset any user-scoped stores via `store.dispatch(...)`.

## Mounting without a UI framework (Vanilla JS)

Subscribe to `router` and your stores directly in `main.ts`:

```ts
import { client } from "./client";
import { hydrate } from "./generated/preload";
import { router, type AppRouteMeta } from "./routes";
import { taskStore } from "./stores/TaskStore";

hydrate(client, router);

const root = document.getElementById("root")!;
const render = (meta: AppRouteMeta | null = router.current()) => {
  root.replaceChildren(renderScreen(meta, taskStore.getState()));
};

render();
router.subscribe(render);
taskStore.subscribe(() => render());
```
