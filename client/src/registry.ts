import type { DecodedRpc } from "./store";
import { canonicalRpcKey, matchesRpcMethod } from "./rpcKey";

type RegisteredStore = {
  applyRpc(event: any): void;
  applyRpcBatch(events: any[]): void;
  applySendRpc(event: any): void;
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
  private hydratedKeys = new Set<string>();

  register<S extends RegisteredStore>(store: S): S {
    this.stores.add(store);
    return store;
  }

  unregister(store: RegisteredStore): void {
    this.stores.delete(store);
  }

  dispatchRpc(event: RpcEvent): void {
    for (const store of this.stores) {
      store.applyRpc(event);
    }
  }

  dispatchSendRpc(event: RpcReq): void {
    for (const store of this.stores) {
      store.applySendRpc(event);
    }
  }

  hydrate(decoded: DecodedRpc[]): void {
    if (decoded.length === 0) return;
    const events = decoded.map((event) => {
      const { service, method, fullMethod } = splitQualifiedMethod(event.method);
      this.hydratedMethods.add(fullMethod);
      this.hydratedMethods.add(method);
      this.hydratedKeys.add(canonicalRpcKey(fullMethod, event.request));
      this.hydratedKeys.add(canonicalRpcKey(method, event.request));
      return {
        service,
        method,
        fullMethod,
        request: event.request,
        result: { ok: true, value: event.response },
      };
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
      const { method: short, fullMethod } = splitQualifiedMethod(method);
      this.hydratedKeys.delete(canonicalRpcKey(fullMethod, request));
      this.hydratedKeys.delete(canonicalRpcKey(short, request));
    } else {
      this.clearHydrated(method);
    }
    return true;
  }

  clearHydrated(method?: string): void {
    if (!method) {
      this.hydratedMethods.clear();
      this.hydratedKeys.clear();
      return;
    }
    for (const m of Array.from(this.hydratedMethods)) {
      if (matchesRpcMethod(m, method)) this.hydratedMethods.delete(m);
    }
    for (const k of Array.from(this.hydratedKeys)) {
      if (matchesRpcMethod(k, method)) this.hydratedKeys.delete(k);
    }
  }
}
