import type { DecodedRpc } from "./store";

type RegisteredStore = {
  applyRpc(event: any): void;
  applyRpcBatch(events: any[]): void;
  applySendRpc(event: any): void;
};

export class StoreRegistry<RpcEvent = any, RpcReq = any> {
  private stores = new Set<RegisteredStore>();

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
    const events = decoded.map((event) => ({
      method: event.method,
      request: event.request,
      result: { ok: true, value: event.response },
    }));
    for (const store of this.stores) {
      store.applyRpcBatch(events);
    }
  }
}
