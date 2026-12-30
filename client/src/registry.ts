import { createCallbackSet } from "./callbackSet";
import type { DecodedRpc } from "./store";
import { canonicalRpcKey, matchesRpcMethod } from "./rpcKey";
import { GAPP_METHOD, GAPP_SERVICE } from "./rpcProxy";

export type LoadingTarget<Method extends string = string> =
  | Method
  | ((...args: any[]) => any)
  | Record<string, any>;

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
  private hydratedReplay: Array<{ fullMethod: string; event: RpcEvent }> = [];
  private pendingCounts = new Map<string, number>();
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
    // Drop superseded initial preload entries so late stores never replay stale data after a live RPC
    if (this.hydratedReplay.length > 0 && event && typeof event === "object") {
      const ev = event as { fullMethod?: string; method?: string };
      const key = ev.fullMethod ?? ev.method;
      if (key) {
        this.hydratedReplay = this.hydratedReplay.filter(
          (e) => !matchesRpcMethod(e.fullMethod, key),
        );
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
  startLoading(fullMethod: string): void {
    const prev = this.pendingCounts.get(fullMethod) ?? 0;
    this.pendingCounts.set(fullMethod, prev + 1);
    if (prev === 0) {
      this.loadingListeners.call();
    }
  }

  /** @internal */
  endLoading(fullMethod: string): void {
    const prev = this.pendingCounts.get(fullMethod) ?? 0;
    if (prev <= 1) {
      if (this.pendingCounts.delete(fullMethod)) {
        this.loadingListeners.call();
      }
    } else {
      this.pendingCounts.set(fullMethod, prev - 1);
    }
  }

  isLoading(target?: LoadingTarget): boolean {
    if (target === undefined) return this.pendingCounts.size > 0;
    if (typeof target === "function") {
      const m = (target as unknown as Record<symbol, unknown>)[GAPP_METHOD];
      return typeof m === "string" && (this.pendingCounts.get(m) ?? 0) > 0;
    }
    if (typeof target === "object" && target !== null) {
      const svc = (target as unknown as Record<symbol, unknown>)[GAPP_SERVICE];
      if (typeof svc === "string") {
        const prefix = svc + "/";
        for (const k of this.pendingCounts.keys()) {
          if (k.startsWith(prefix)) return true;
        }
      }
      return false;
    }
    if (typeof target === "string") {
      if (target.includes("/")) return (this.pendingCounts.get(target) ?? 0) > 0;
      const prefix = target + "/";
      for (const k of this.pendingCounts.keys()) {
        if (k === target || k.startsWith(prefix)) return true;
      }
    }
    return false;
  }

  subscribeLoading = (callback: () => void): (() => void) => {
    return this.loadingListeners.add(callback);
  };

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

  wasHydrated(method: string, request?: unknown): boolean {
    if (request === undefined) {
      return this.hydratedMethods.has(method);
    }
    return this.hydratedKeys.has(canonicalRpcKey(method, request));
  }

  /** One-shot hydration check: consumes eligibility so Back navigation fetches fresh data instead of serving stale store state. */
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

  /** One-shot hydration check returning the hydrated event for replay caching. */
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
      this.hydratedReplay.length = 0;
      return;
    }
    for (const m of Array.from(this.hydratedMethods)) {
      if (matchesRpcMethod(m, method)) this.hydratedMethods.delete(m);
    }
    for (const k of Array.from(this.hydratedKeys.keys())) {
      if (matchesRpcMethod(k, method)) this.hydratedKeys.delete(k);
    }
    this.hydratedReplay = this.hydratedReplay.filter(
      (e) => !matchesRpcMethod(e.fullMethod, method),
    );
  }
}
