---
slug: react
title: React
section: Web
description: Lightweight @gapp/react bindings built on useSyncExternalStore for React 18 and 19.
---

# React Client

`@gapp/react` (~1.8 KB gzipped, React 18 & 19) binds `Router` and `Store` to React via `useSyncExternalStore`.

## Available hooks & components

```tsx
import {
  RouterProvider,
  RouteView,
  Link,
  Redirect,
  useRouter,
  useLocation,
  useParams,
  useSearchParams,
  useNavigate,
  useIsActive,
  useCurrentRoute,
  useIsNavigating,
  useStore,
} from "@gapp/react";
```

## Reading store slices

Pass a selector to `useStore` — slices are compared with `shallowEqual` to prevent unnecessary re-renders:

```tsx
function DeckCount() {
  const count = useStore(deckStore, (s) => s.decks.length);
  return <span>{count} decks</span>;
}
```

## Composing `Link` with UI libraries

`Link` uses `forwardRef` and prefetches target route RPCs on pointer hover, press, and focus by default (pass `prefetch="none"` to disable), making it straightforward to plug into component libraries like `aidos-ui`:

```tsx
const RouterLink = React.forwardRef<HTMLAnchorElement, { href?: string }>(
  ({ href = "/", ...rest }, ref) => <Link ref={ref} to={href} {...rest} />,
);

<RouterProvider router={router}>
  <BaseLinkComponentOverrideContext.Provider value={RouterLink}>
    <App />
  </BaseLinkComponentOverrideContext.Provider>
</RouterProvider>
```

## Code splitting (for larger apps)

Small applications rarely need code splitting. When a route pulls in heavy UI dependencies (charts, editors, admin views), wrap it with `React.lazy` and `<Suspense>` — `StoreRegistry` automatically replays active `/__preload` and inline data into any `Store` loaded lazily inside the chunk:

```tsx
import { lazy, Suspense } from "react";
import { useCurrentRoute } from "@gapp/react";
import { router } from "./routes";

const AdminPage = lazy(() => import("./pages/AdminPage"));

export function App() {
  const route = useCurrentRoute(router);
  if (route?.screen === "admin") {
    return (
      <Suspense fallback={null}>
        <AdminPage />
      </Suspense>
    );
  }
  return <HomePage />;
}
```

In multi-client repos with large schemas, you can also scope each client's generated code to a subset of `.proto` files via `clients.<name>.protos` in [`gapp.json`](/docs/configuration) (transitive imports are included automatically).

## Using without `@gapp/react`

You can skip `@gapp/react` and call generated `ts-proto` clients from any React state or data-fetching layer — wrap `createRpcTransport(...)` with `withPreload(transport)` and call `readInline()` from `./generated/preload` before mounting React to consume preloads on frame 0.
