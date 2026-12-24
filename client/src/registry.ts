import type { DecodedRpc } from "./store";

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

function stableHydratedKey(method: string, request: unknown): string {
  if (!request || typeof request !== "object") return method;
  const rec = request as Record<string, unknown>;
  const keys = Object.keys(rec)
    .filter(
      (k) =>
        rec[k] !== undefined &&
        rec[k] !== "" &&
        rec[k] !== 0 &&
        rec[k] !== false,
    )
    .sort();
  if (keys.length === 0) return method;
  return `${method}?${keys.map((k) => `${k}=${String(rec[k])}`).join("&")}`;
}

function matchesMethodName(keyOrMethod: string, target: string): boolean {
  const base = keyOrMethod.split("?")[0]!;
  if (base === target) return true;
  const targetShort = target.includes("/") ? target.slice(target.lastIndexOf("/") + 1) : target;
  const baseShort = base.includes("/") ? base.slice(base.lastIndexOf("/") + 1) : base;
  return base === targetShort || (!target.includes("/") && baseShort === target);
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
      this.hydratedKeys.add(stableHydratedKey(fullMethod, event.request));
      this.hydratedKeys.add(stableHydratedKey(method, event.request));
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
    return this.hydratedKeys.has(stableHydratedKey(method, request));
  }

  /** One-shot hydration check: consumes eligibility so Back navigation fetches fresh data instead of serving stale store state. */
  consumeHydrated(method: string, request?: unknown): boolean {
    if (!this.wasHydrated(method, request)) {
      return false;
    }
    if (request !== undefined) {
      const { method: short, fullMethod } = splitQualifiedMethod(method);
      this.hydratedKeys.delete(stableHydratedKey(fullMethod, request));
      this.hydratedKeys.delete(stableHydratedKey(short, request));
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
      if (matchesMethodName(m, method)) this.hydratedMethods.delete(m);
    }
    for (const k of Array.from(this.hydratedKeys)) {
      if (matchesMethodName(k, method)) this.hydratedKeys.delete(k);
    }
  }
}
