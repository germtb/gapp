---
slug: routing-and-stores
title: Routing & Stores
section: Web
description: Flat typed routing, query parameter reactivity, reactive stores, stale-response suppression, and cache invalidation.
---

# Routing & Stores

`@gapp/client` ships a flat client router and a minimal reactive store built directly on protobuf RPC events — with zero external runtime dependencies.

## Reactive stores

Extend `Store<State, RpcEvent>` and wrap generated clients with `createRpcProxy`:

```ts
import { createRpcProxy, Store, StoreRegistry, type RpcResultFromService } from "@gapp/client";
import { DecksClientImpl, type Decks, type Deck } from "./generated/decks";

type State = { decks: Deck[]; loading: boolean };
type Event = RpcResultFromService<Decks>;

export class DeckStore extends Store<State, Event> {
  readonly registry = new StoreRegistry();
  readonly rpc = createRpcProxy(new DecksClientImpl(transport), {
    registry: this.registry,
    latestOnly: new Set(["ListDecks"]),
  });

  constructor() {
    super({ decks: [], loading: false });
    this.registry.register(this);
  }

  reduceSendRpc(state: State): State {
    return { ...state, loading: true };
  }

  reduceRpc(state: State, ev: Event): State {
    if (!ev.result.ok) return { ...state, loading: false };
    switch (ev.method) {
      case "ListDecks":
        return { decks: ev.result.value.decks, loading: false };
      case "SaveDeck": {
        const saved = ev.result.value;
        return {
          loading: false,
          decks: [saved, ...state.decks.filter((d) => d.id !== saved.id)],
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

## Flat routing & invalidation

Routes are declared as a flat, searchable list sorted automatically by specificity (static segments beat `:param`, which beats `:param?`).

- **Parameter binding**: `params: { id: ":deckId", q: "?q", page: "?page?" }` extracts path segments and query params into typed RPC requests.
- **Selective query revalidation**: `router.updateSearchParams({ q: "frost" })` re-runs only RPCs whose inputs changed; surviving in-flight requests and unsaved form state remain intact.
- **Global RPCs**: `globalRpcs` run once, persist across route transitions, and refresh when explicitly invalidated.
- **Prefetching & caching**: Call `router.prefetch(path)` (triggered automatically on hover/focus/press by `@gapp/react`'s `<Link>`) to start route RPCs before click commits, and set `staleTimeMs` on `Router` or individual RPC declarations to make revisits and Back/Forward instantaneous.
- **Targeted invalidation**: `router.invalidate("app.Decks/ListDecks")` clears completed, cached, hydrated, and in-flight dependencies (aborting obsolete network requests).

> **Note:** Both `Store` and `Router` are optional. If your web client uses another router or state layer, wrap your transport with `withPreload(transport)` and call `readInline()` — see [Preloading & Hydrate](/docs/preloading).
