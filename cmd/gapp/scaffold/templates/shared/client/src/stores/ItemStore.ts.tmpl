import { Store } from "@gapp/client";
import { registry } from "../rpc";
import type { RpcResult } from "../rpcTypes";
import type { Item } from "../generated/service";

type ItemState = {
  items: Item[];
};

class ItemStore extends Store<ItemState, RpcResult> {
  reduceRpc(state: ItemState, event: RpcResult): ItemState {
    if (event.method === "GetItems" && event.result.ok) {
      return { ...state, items: event.result.value.items };
    }
    if (event.method === "CreateItem" && event.result.ok && event.result.value.item) {
      return { ...state, items: [...state.items, event.result.value.item] };
    }
    return state;
  }
}

export const itemStore = registry.register(new ItemStore({ items: [] }));
