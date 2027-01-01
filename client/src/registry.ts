import { createCallbackSet } from "./callbackSet";
import type { DecodedRpc } from "./store";
import { canonicalRpcKey, matchesRpcMethod } from "./rpcKey";
import { GAPP_METHOD, GAPP_SERVICE } from "./rpcProxy";

export type LoadingTarget<Method extends string = string> =
  | Method
  | ((...args: any[]) => any)
  | Record<string, any>;

export type LoadingRequestOf<T> = T extends (req: infer R, ...rest: any[]) => any ? R : unknown;

type RegisteredStore = {
  applyRpc(event: any): void;
  applyRpcBatch(events: any[]): void;
  applySendRpc(event: any): void;
  applyCancelRpc?(event: any): void;
};

function splitQualifiedMethod(raw: string): {
  service?: string;
  method: string;
  fullMethod: string;
} {
  const slash = raw.lastIndexOf("/");
  if (slash !== -1) {
    return {
      service: raw.slice(0, slash),
      method: raw.slice(slash + 1),
      fullMethod: raw,
    };
  }
  return { method: raw, fullMethod: raw };
}

export class StoreRegistry<RpcEvent = any, RpcReq = any> {
  private stores = new Set<RegisteredStore>();
  private hydratedMethods = new Set<string>();
  private hydratedKeys = new Map<string, RpcEvent>();
  private dispatchedKeys = new Set<string>();
  private hydratedReplay: Array<{ fullMethod: string; event: RpcEvent }> = [];
  private pendingRequests = new Map<string, Map<number, unknown>>();
  private nextPendingId = 0;
  private loadingListeners = createCallbackSet<void>();

  register<S extends RegisteredStore>(store: S): S {
    this.stores.add(store);
    // Defer replay to a microtask so subclass class fields finish initializing before reduceRpc runs
    if (this.hydratedReplay.length > 0) {
      queueMicrotask(() => {
        if (this.stores.has(store) && this.hydratedReplay.length > 0) {
          store.applyRpcBatch(this.hydratedReplay.map((e) => e.event));
        }
      });
    }
    return store;
  }

  unregister(store: RegisteredStore): void {
    this.stores.delete(store);
  }

  dispatchRpc(event: RpcEvent): void {
    // Track live dispatched keys (so `once: true` declarations satisfied during `beforeInitialLoad` aren't re-fetched)
    // and drop superseded initial preload entries so late stores never replay stale data after a live RPC.
    if (event && typeof event === "object") {
      const ev = event as { fullMethod?: string; method?: string; request?: unknown; result?: { ok?: boolean } };
      const key = ev.fullMethod ?? ev.method;
      if (key) {
        if (ev.result?.ok) {
          this.dispatchedKeys.add(canonicalRpcKey(key, ev.request ?? {}));
        }
        if (this.hydratedReplay.length > 0) {
          this.hydratedReplay = this.hydratedReplay.filter(
            (e) => !matchesRpcMethod(e.fullMethod, key),
          );
        }
      }
    }
    for (const store of this.stores) {
      store.applyRpc(event);
    }
  }

  dispatchSendRpc(event: RpcReq): void {
    for (const store of this.stores) {
      store.applySendRpc(event);
    }
  }

  dispatchCancelRpc(event: RpcReq): void {
    for (const store of this.stores) {
      store.applyCancelRpc?.(event);
    }
  }

  /** @internal */
  startLoading(fullMethod: string, request?: unknown): number {
    const id = ++this.nextPendingId;
    let bucket = this.pendingRequests.get(fullMethod);
    if (!bucket) {
      bucket = new Map();
      this.pendingRequests.set(fullMethod, bucket);
    }
    bucket.set(id, request);
    this.loadingListeners.call();
    return id;
  }

  /** @internal */
  endLoading(fullMethod: string, id: number): void {
    const bucket = this.pendingRequests.get(fullMethod);
    if (!bucket || !bucket.delete(id)) return;
    if (bucket.size === 0) {
      this.pendingRequests.delete(fullMethod);
    }
    this.loadingListeners.call();
  }

  isLoading<T extends LoadingTarget>(
    target?: T,
    predicate?: (request: LoadingRequestOf<T>) => boolean,
  ): boolean {
    const matchesBucket = (bucket: Map<number, unknown> | undefined): boolean => {
      if (!bucket || bucket.size === 0) return false;
      if (!predicate) return true;
      for (const req of bucket.values()) {
        if (predicate(req as LoadingRequestOf<T>)) return true;
      }
      return false;
    };

    if (target === undefined) {
      if (!predicate) return this.pendingRequests.size > 0;
      for (const bucket of this.pendingRequests.values()) {
        if (matchesBucket(bucket)) return true;
      }
      return false;
    }
    if (typeof target === "function") {
      const m = (target as unknown as Record<symbol, unknown>)[GAPP_METHOD];
      return typeof m === "string" && matchesBucket(this.pendingRequests.get(m));
    }
    if (typeof target === "object" && target !== null) {
      const svc = (target as unknown as Record<symbol, unknown>)[GAPP_SERVICE];
      if (typeof svc === "string") {
        const prefix = svc + "/";
        for (const [k, bucket] of this.pendingRequests) {
          if (k.startsWith(prefix) && matchesBucket(bucket)) return true;
        }
      }
      return false;
    }
    if (typeof target === "string") {
      if (target.includes("/")) return matchesBucket(this.pendingRequests.get(target));
      const prefix = target + "/";
      for (const [k, bucket] of this.pendingRequests) {
        if ((k === target || k.startsWith(prefix)) && matchesBucket(bucket)) return true;
      }
    }
    return false;
  }

  subscribeLoading = (callback: () => void): (() => void) => {
    return this.loadingListeners.add(callback);
  };

  /** @internal */
  wasDispatched(method: string, request?: unknown): boolean {
    return this.dispatchedKeys.has(canonicalRpcKey(method, request ?? {}));
  }

  hydrate(decoded: DecodedRpc[]): void {
    if (decoded.length === 0) return;
    const events = decoded.map((event) => {
      const { service, method, fullMethod } = splitQualifiedMethod(event.method);
      const rpcEvent = {
        service,
        method,
        fullMethod,
        request: event.request,
        result: { ok: true, value: event.response },
      } as RpcEvent;
      this.hydratedMethods.add(fullMethod);
      this.hydratedKeys.set(canonicalRpcKey(fullMethod, event.request), rpcEvent);
      this.hydratedReplay.push({ fullMethod, event: rpcEvent });
      return rpcEvent;
    });
    for (const store of this.stores) {
      store.applyRpcBatch(events);
    }
  }

  /** @internal */
  wasHydrated(method: string, request?: unknown): boolean {
    if (request === undefined) {
      return this.hydratedMethods.has(method);
    }
    return this.hydratedKeys.has(canonicalRpcKey(method, request));
  }

  /** @internal One-shot hydration check: consumes eligibility so Back navigation fetches fresh data instead of serving stale store state. */
  consumeHydrated(method: string, request?: unknown): boolean {
    if (!this.wasHydrated(method, request)) {
      return false;
    }
    if (request !== undefined) {
      this.hydratedKeys.delete(canonicalRpcKey(method, request));
    } else {
      this.clearHydrated(method);
    }
    return true;
  }

  /** @internal One-shot hydration check returning the hydrated event for replay caching. */
  consumeHydratedEvent(method: string, request: unknown): RpcEvent | undefined {
    const key = canonicalRpcKey(method, request);
    const event = this.hydratedKeys.get(key);
    if (event === undefined) return undefined;
    this.hydratedKeys.delete(key);
    return event;
  }

  clearHydrated(method?: string): void {
    if (!method) {
      this.hydratedMethods.clear();
      this.hydratedKeys.clear();
      this.dispatchedKeys.clear();
      this.hydratedReplay.length = 0;
      return;
    }
    for (const m of Array.from(this.hydratedMethods)) {
      if (matchesRpcMethod(m, method)) this.hydratedMethods.delete(m);
    }
    for (const k of Array.from(this.hydratedKeys.keys())) {
      if (matchesRpcMethod(k, method)) this.hydratedKeys.delete(k);
    }
    for (const k of Array.from(this.dispatchedKeys)) {
      if (matchesRpcMethod(k, method)) this.dispatchedKeys.delete(k);
    }
    this.hydratedReplay = this.hydratedReplay.filter(
      (e) => !matchesRpcMethod(e.fullMethod, method),
    );
  }
}
