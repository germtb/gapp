import type { DecodedRpc } from "./store";
import { canonicalRpcKey, matchesRpcMethod } from "./rpcKey";

type RegisteredStore = {
  applyRpc(event: any): void;
  applyRpcBatch(events: any[]): void;
  applySendRpc(event: any): void;
  applyCancelRpc?(event: any): void;
  applyDropRpc?(event: any): void;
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

  dispatchDropRpc(event: RpcReq): void {
    for (const store of this.stores) {
      store.applyDropRpc?.(event);
    }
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
