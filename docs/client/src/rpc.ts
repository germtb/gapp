import {
  createRpcProxy,
  createRpcTransport,
  Store,
  StoreRegistry,
  type RpcResultFromService,
} from "@gapp/client";
import {
  DocsClientImpl,
  type DocPage,
  type Docs,
  type DocSummary,
  type SearchHit,
} from "./generated/docs";

export type DocsState = {
  docs: DocSummary[];
  pages: Record<string, DocPage>;
  notFoundSlug: string | null;
  searchHits: SearchHit[];
  searching: boolean;
};

type DocsEvent = RpcResultFromService<Docs>;

const transport = createRpcTransport({ url: "/rpc" });

export class DocsStore extends Store<DocsState, DocsEvent> {
  readonly registry = new StoreRegistry();
  readonly rpc: Docs;

  constructor() {
    super({
      docs: [],
      pages: {},
      notFoundSlug: null,
      searchHits: [],
      searching: false,
    });
    this.registry.register(this);
    this.rpc = createRpcProxy(new DocsClientImpl(transport), {
      registry: this.registry,
      latestOnly: new Set(["GetDoc", "SearchDocs"]),
    });
  }

  reduceSendRpc(
    state: DocsState,
    event: { method: string },
  ): DocsState {
    if (event.method === "SearchDocs") {
      return { ...state, searching: true };
    }
    return state;
  }

  reduceRpc(state: DocsState, event: DocsEvent): DocsState {
    if (!event.result.ok) {
      if (event.method === "GetDoc") {
        return { ...state, notFoundSlug: event.request.slug };
      }
      if (event.method === "SearchDocs") {
        return { ...state, searching: false };
      }
      return state;
    }

    switch (event.method) {
      case "ListDocs":
        return { ...state, docs: event.result.value.docs };
      case "GetDoc": {
        const page = event.result.value;
        return {
          ...state,
          notFoundSlug: null,
          pages: { ...state.pages, [page.slug]: page },
        };
      }
      case "SearchDocs":
        return {
          ...state,
          searching: false,
          searchHits: event.result.value.hits,
        };
      default:
        return state;
    }
  }
}

export const docsStore = new DocsStore();
