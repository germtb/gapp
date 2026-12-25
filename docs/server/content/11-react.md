---
slug: react
title: React
section: Clients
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

`Link` uses `forwardRef`, making it straightforward to plug into component libraries like `aidos-ui`:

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

## Using with TanStack Query or SWR

You can skip `@gapp/react` and use generated `ts-proto` clients directly inside TanStack Query or SWR hooks — wrap `createRpcTransport(...)` with `withPreload(transport)` and call `readInline()` from `./generated/preload` before mounting React to seed initial query data on frame 0.
