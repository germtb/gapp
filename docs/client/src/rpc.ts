import { Store, type RpcResultFromService } from "@gapp/client";
import { client } from "./client";
import type { DocPage, Docs, DocSummary, SearchHit } from "./generated/docs";

export type DocsState = {
  docs: DocSummary[];
  pages: Record<string, DocPage>;
  notFoundSlug: string | null;
  searchHits: SearchHit[];
  searching: boolean;
};

type DocsEvent = RpcResultFromService<Docs>;

export class DocsStore extends Store<DocsState, DocsEvent> {
  private searchAbort: AbortController | null = null;

  constructor() {
    super({
      docs: [],
      pages: {},
      notFoundSlug: null,
      searchHits: [],
      searching: false,
    });
  }

  search(query: string): void {
    this.searchAbort?.abort();
    const ac = new AbortController();
    this.searchAbort = ac;
    void client.rpc.Docs.SearchDocs({ query }, { signal: ac.signal }).catch(() => {});
  }

  reduceSendRpc(state: DocsState, event: { method: string }): DocsState {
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

export const docsStore = client.register(new DocsStore());
