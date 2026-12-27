import { Store, type RpcResultFromService } from "@gapp/client";
import { client } from "../client";
import type { AppService, Item } from "../generated/service";

type ItemState = {
  items: Item[];
};

type ItemEvent = RpcResultFromService<AppService>;

class ItemStore extends Store<ItemState, ItemEvent> {
  reduceRpc(state: ItemState, event: ItemEvent): ItemState {
    if (event.method === "GetItems" && event.result.ok) {
      return { ...state, items: event.result.value.items };
    }
    if (event.method === "CreateItem" && event.result.ok && event.result.value.item) {
      return { ...state, items: [...state.items, event.result.value.item] };
    }
    return state;
  }
}

export const itemStore = client.register(new ItemStore({ items: [] }));
