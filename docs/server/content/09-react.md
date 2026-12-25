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

## Using without `@gapp/react`

You can skip `@gapp/react` and call generated `ts-proto` clients from any React state or data-fetching layer — wrap `createRpcTransport(...)` with `withPreload(transport)` and call `readInline()` from `./generated/preload` before mounting React to consume preloads on frame 0.
