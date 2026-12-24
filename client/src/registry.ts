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

export class StoreRegistry<RpcEvent = any, RpcReq = any> {
  private stores = new Set<RegisteredStore>();
  private hydratedMethods = new Set<string>();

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

  wasHydrated(method: string): boolean {
    return this.hydratedMethods.has(method);
  }

  clearHydrated(): void {
    this.hydratedMethods.clear();
  }
}
