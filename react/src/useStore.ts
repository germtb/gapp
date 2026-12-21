import { useRef, useSyncExternalStore } from "react";
import type { Store } from "@gapp/client";

export function useStore<State>(store: Store<State, any, any, any>): State;
export function useStore<State, Selection>(
  store: Store<State, any, any, any>,
  selector: (state: State) => Selection,
): Selection;
export function useStore<State, Selection = State>(
  store: Store<State, any, any, any>,
  selector?: (state: State) => Selection,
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
    const selection = (selector ? selector(state) : state) as Selection;
    cacheRef.current = { store, state, selector, selection };
    return selection;
  };

  return useSyncExternalStore(store.subscribe, getSnapshot, getSnapshot);
}
