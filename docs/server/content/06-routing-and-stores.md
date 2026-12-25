---
slug: routing-and-stores
title: Routing & Stores
section: Core Concepts
description: Flat typed routing, query param reactivity, reactive Store + StoreRegistry, stale-response suppression, and targeted invalidation.
---

# Routing & Stores

`@gapp/client` provides a flat, zero-dependency router and reactive store layer built around protobuf RPC events.

## Stores & `StoreRegistry`

Subclass `Store<State, RpcEvent>` and wrap generated clients with `createRpcProxy`:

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

- `latestOnly` drops out-of-order responses with bounded, ref-counted sequence tracking (`0` entries at rest).
- Intentional caller cancellation (`AbortController`) is suppressed from stores; `TimeoutError` reaches stores and `onError` so loading spinners always clear.

## Flat Router features

- **Route param & query templates**: `params: { id: ":deckId", q: "?q", page: "?page?" }` automatically map URL params and query parameters into RPC requests.
- **Selective revalidation**: Updating a query param via `router.updateSearchParams({ q: "brass" })` re-runs only RPCs whose parameters changed while preserving surviving in-flight requests and unsaved form state.
- **History identity**: Persists entry keys across push/replace/back/forward; supports repeated query parameters (`URLSearchParams`).
- **Global RPCs**: `globalRpcs` load once, survive route changes, and re-fetch on `router.invalidate("app.Account/GetMe")` or `router.revalidate()`.
- **Targeted invalidation**: `router.invalidate(method?)` clears completed, hydrated, and in-flight entries (aborting obsolete wire requests).
