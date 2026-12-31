import { useRef, useSyncExternalStore } from "react";
import {
  GAPP_REGISTRY,
  type LoadingRequestOf,
  type LoadingTarget,
  type Store,
  type StoreRegistry,
} from "@gapp/client";

// Shallow equality comparator for derived object/array selectors (prevents redundant re-renders).
export function shallowEqual<T>(a: T, b: T): boolean {
  if (Object.is(a, b)) return true;
  if (typeof a !== "object" || a === null || typeof b !== "object" || b === null) {
    return false;
  }
  if (Array.isArray(a) || Array.isArray(b)) {
    if (!Array.isArray(a) || !Array.isArray(b) || a.length !== b.length) {
      return false;
    }
    for (let i = 0; i < a.length; i++) {
      if (!Object.is(a[i], b[i])) return false;
    }
    return true;
  }
  const keysA = Object.keys(a);
  const keysB = Object.keys(b);
  if (keysA.length !== keysB.length) return false;
  for (let i = 0; i < keysA.length; i++) {
    const k = keysA[i]!;
    if (
      !Object.prototype.hasOwnProperty.call(b, k) ||
      !Object.is((a as Record<string, unknown>)[k], (b as Record<string, unknown>)[k])
    ) {
      return false;
    }
  }
  return true;
}

export function useStore<State>(store: Store<State, any, any, any>): State;
export function useStore<State, Selection>(
  store: Store<State, any, any, any>,
  selector: (state: State) => Selection,
  isEqual?: (a: Selection, b: Selection) => boolean,
): Selection;
export function useStore<State, Selection = State>(
  store: Store<State, any, any, any>,
  selector?: (state: State) => Selection,
  isEqual: (a: Selection, b: Selection) => boolean = Object.is,
): Selection {
  const cacheRef = useRef<{
    store: Store<State, any, any, any>;
    state: State;
    selector: ((state: State) => Selection) | undefined;
    selection: Selection;
  } | null>(null);

  const getSnapshot = (): Selection => {
    const state = store.getState();
    const cached = cacheRef.current;
    if (
      cached &&
      cached.store === store &&
      Object.is(cached.state, state) &&
      cached.selector === selector
    ) {
      return cached.selection;
    }
    const next = (selector ? selector(state) : state) as Selection;
    if (cached && cached.store === store && isEqual(cached.selection, next)) {
      cached.state = state;
      cached.selector = selector;
      return cached.selection;
    }
    cacheRef.current = { store, state, selector, selection: next };
    return next;
  };

  return useSyncExternalStore(store.subscribe, getSnapshot, getSnapshot);
}

type LoadingClient = {
  isLoading<T extends LoadingTarget>(
    target?: T,
    predicate?: (request: LoadingRequestOf<T>) => boolean,
  ): boolean;
  subscribeLoading(callback: () => void): () => void;
};

const noopSubscribe = () => () => {};

/**
 * Subscribes to whether a client, service, or RPC method (optionally filtered by request predicate) is in flight:
 * - `useIsLoading(client.rpc.Tasks.CreateTask)`
 * - `useIsLoading(client.rpc.Decks.SaveDeck, (req) => req.id === deck.id)`
 * - `useIsLoading(client.rpc.Tasks)`
 * - `useIsLoading(client)`
 */
export function useIsLoading<T extends LoadingClient | LoadingTarget>(
  target: T,
  predicate?: (request: LoadingRequestOf<T>) => boolean,
): boolean {
  const isClient =
    typeof target === "object" &&
    target !== null &&
    "subscribeLoading" in target &&
    typeof (target as LoadingClient).subscribeLoading === "function";

  let subscribe: (cb: () => void) => () => void = noopSubscribe;
  let getSnapshot = () => false;

  if (isClient) {
    const client = target as LoadingClient;
    subscribe = client.subscribeLoading;
    getSnapshot = () =>
      client.isLoading(undefined, predicate as ((req: unknown) => boolean) | undefined);
  } else {
    const registry = (target as Record<symbol, unknown> | null | undefined)?.[
      GAPP_REGISTRY
    ] as StoreRegistry | undefined;
    if (registry) {
      subscribe = registry.subscribeLoading;
      getSnapshot = () =>
        registry.isLoading(
          target as LoadingTarget,
          predicate as ((req: unknown) => boolean) | undefined,
        );
    }
  }

  return useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
}
