import test from "node:test";
import assert from "node:assert/strict";
import {
  Router,
  Store,
  StoreRegistry,
  createRpcProxy,
  createRpcTransport,
  createRpcWebSocket,
  hydratePreloaded,
  readInlinePreloads,
  withPreload,
} from "../dist/index.js";

function encodeBinaryBatch(entries) {
  const enc = new TextEncoder();
  const parts = entries.map((e) => ({
    method: enc.encode(e.method),
    req: enc.encode(e.req ?? ""),
    resp: enc.encode(e.resp ?? ""),
  }));
  const total = parts.reduce(
    (sum, p) => sum + 12 + p.method.length + p.req.length + p.resp.length,
    0,
  );
  const buf = new ArrayBuffer(total);
  const view = new DataView(buf);
  const bytes = new Uint8Array(buf);
  let off = 0;
  for (const p of parts) {
    view.setUint32(off, p.method.length, false);
    off += 4;
    bytes.set(p.method, off);
    off += p.method.length;

    view.setUint32(off, p.req.length, false);
    off += 4;
    bytes.set(p.req, off);
    off += p.req.length;

    view.setUint32(off, p.resp.length, false);
    off += 4;
    bytes.set(p.resp, off);
    off += p.resp.length;
  }
  return buf;
}

test("Router: specificity, trailing slash, query, URI encoding, 404, single navigate notify", () => {
  const home = { path: "/", factory: () => ({ name: "home" }) };
  const user = {
    path: "/users/:id",
    factory: (p) => ({ name: "user", id: p.id }),
  };
  const about = { path: "/users/about", factory: () => ({ name: "about" }) };
  const opt = {
    path: "/docs/:slug?",
    factory: (p) => ({ name: "docs", slug: p.slug }),
  };

  const router = new Router([user, home, about, opt]);

  assert.deepEqual(router.find("/"), { name: "home" });
  assert.deepEqual(router.find("/users/about"), { name: "about" });
  assert.deepEqual(router.find("/users/about/"), { name: "about" });
  assert.deepEqual(router.find("/users/a%20b?tab=1"), {
    name: "user",
    id: "a b",
  });
  assert.deepEqual(router.find("/docs"), { name: "docs", slug: undefined });
  assert.deepEqual(router.find("/docs/intro"), { name: "docs", slug: "intro" });
  assert.equal(router.find("/missing"), null);

  assert.equal(router.url(home), "/");
  assert.equal(router.url(user, { id: "a/b" }, { q: 1 }), "/users/a%2Fb?q=1");
  assert.equal(router.url(opt), "/docs");

  const seen = [];
  const unsub = router.subscribe((meta) => seen.push(meta));
  assert.equal(seen.length, 0);

  router.navigate("/users/42");
  assert.deepEqual(seen, [{ name: "user", id: "42" }]);
  assert.equal(router.current(), router.current());

  router.navigate("/nope");
  assert.deepEqual(seen, [{ name: "user", id: "42" }, null]);

  unsub();
  router.cleanup();
});

test("Router: reactive query params, wait-before-transition, and race cancellation", async () => {
  const calls = [];
  const resolvers = new Map();
  const rpc = {
    GetUser(req) {
      calls.push(["GetUser", req]);
      return new Promise((resolve) => resolvers.set("GetUser:" + req.id, resolve));
    },
    Search(req) {
      calls.push(["Search", req]);
      return Promise.resolve();
    },
  };

  const home = {
    path: "/",
    factory: () => ({ name: "home" }),
  };
  const user = {
    path: "/users/:id",
    factory: (p) => ({
      name: "user",
      id: p.id,
      rpcs: [{ method: "GetUser", params: { id: ":id" } }],
    }),
  };
  const search = {
    path: "/search",
    factory: (_p, query) => ({
      name: "search",
      q: query.q,
      rpcs: [{ method: "Search", params: { q: "?q", page: "?page?" } }],
    }),
  };

  const router = new Router([home, user, search], { rpc });
  assert.equal(calls.length, 0);
  assert.equal(router.isNavigating(), false);

  // Wait-before-transition: stays on home while GetUser("1") is pending
  const nav1 = router.navigate("/users/1");
  assert.equal(router.isNavigating(), true);
  assert.equal(router.current().name, "home");

  // Race cancellation: navigate to /users/2 before /users/1 settles
  const nav2 = router.navigate("/users/2");
  resolvers.get("GetUser:1")();
  await nav1;
  assert.equal(router.isNavigating(), true);
  assert.equal(router.current().name, "home"); // stale nav1 did not commit

  resolvers.get("GetUser:2")();
  await nav2;
  assert.equal(router.isNavigating(), false);
  assert.deepEqual(
    { name: router.current().name, id: router.current().id },
    { name: "user", id: "2" },
  );

  // Reactive query params: /search?q=shoes -> /search?q=hats&page=2
  const seen = [];
  router.subscribe((m) => seen.push(m?.q));

  await router.navigate("/search?q=shoes");
  assert.equal(router.current().q, "shoes");
  assert.deepEqual(router.query(), { q: "shoes" });

  await router.navigate("/search?q=hats&page=2");
  assert.equal(router.current().q, "hats");
  assert.deepEqual(router.query(), { q: "hats", page: "2" });

  // Missing required ?q skips RPC and commits synchronously
  const before = calls.length;
  await router.navigate("/search");
  assert.equal(calls.length, before);
  assert.equal(router.current().q, undefined);

  assert.deepEqual(calls.slice(-2), [
    ["Search", { q: "shoes" }],
    ["Search", { q: "hats", page: "2" }],
  ]);

  router.cleanup();
});

test("Store, StoreRegistry, createRpcProxy: dispatch, hydrate, unregister, stable proxy methods", async () => {
  class CounterStore extends Store {
    reduceSendRpc(state, event) {
      return { ...state, pending: event.method };
    }
    reduceRpc(state, event) {
      if (event.method === "Inc" && event.result.ok) {
        return { count: event.result.value.n, pending: null, error: null };
      }
      if (event.method === "Inc" && !event.result.ok) {
        return { ...state, pending: null, error: event.result.error.message };
      }
      return state;
    }
  }

  const registry = new StoreRegistry();
  const store = registry.register(
    new CounterStore({ count: 0, pending: null, error: null }),
  );

  const states = [];
  store.subscribe((s) => states.push(s));
  assert.equal(states.length, 0);

  const baseClient = {
    async Inc(req) {
      if (req.fail) throw new Error("boom");
      return { n: req.n };
    },
  };
  const rpc = createRpcProxy(baseClient, { registry });

  assert.equal(rpc.Inc, rpc.Inc);

  await rpc.Inc({ n: 5 });
  assert.deepEqual(store.getState(), { count: 5, pending: null, error: null });

  await assert.rejects(() => rpc.Inc({ n: 6, fail: true }), /boom/);
  assert.equal(store.getState().error, "boom");

  registry.hydrate([
    { method: "Inc", request: {}, response: { n: 50 } },
    { method: "Inc", request: {}, response: { n: 75 } },
    { method: "Inc", request: {}, response: { n: 99 } },
  ]);
  assert.equal(store.getState().count, 99);
  // Batched hydrate notifies listeners once for all 3 entries (previous states.length was 4: send+ok, send+err)
  assert.equal(states.length, 5);

  registry.unregister(store);
  await rpc.Inc({ n: 100 });
  assert.equal(store.getState().count, 99);
});

test("createRpcTransport sends POST /rpc/<Service>/<Method>, supports headers, injectable fetch, onUnauthorized", async () => {
  const seen = [];
  let unauthCount = 0;
  const mockFetch = async (url, init) => {
    seen.push({ url, headers: init.headers, hasSignal: Boolean(init.signal) });
    if (String(url).includes("Protected")) {
      return new Response(
        JSON.stringify({ code: "UNAUTHENTICATED", message: "expired" }),
        { status: 401, headers: { "Content-Type": "application/json" } },
      );
    }
    return new Response(new Uint8Array([1, 2]));
  };

  const t1 = createRpcTransport({
    url: "/rpc",
    fetch: mockFetch,
    headers: async () => ({ Authorization: "Bearer tok-1" }),
    onUnauthorized: () => { unauthCount++; },
  });
  await t1.request("app.Svc", "GetItems", new Uint8Array());
  await assert.rejects(() => t1.request("app.Svc", "Protected", new Uint8Array()));

  await createRpcTransport({
    url: "/rpc",
    fetch: mockFetch,
    timeoutMs: 0,
  }).request("auth.Svc", "Login", new Uint8Array());

  assert.equal(seen[0].url, "/rpc/Svc/GetItems");
  assert.equal(seen[0].headers["Authorization"], "Bearer tok-1");
  assert.equal(seen[0].hasSignal, true);
  assert.equal(unauthCount, 1);
  assert.equal(seen[2].url, "/rpc/Svc/Login");
  assert.equal(seen[2].hasSignal, false);
});

test("Router: history state, entry key, back/forward, repeated query params, selective revalidation & multi-service", async () => {
  const calls = [];
  const registry = new StoreRegistry();

  class EventStore extends Store {
    reduceRpc(state, ev) {
      if (ev.result.ok) {
        return { ...state, last: `${ev.fullMethod}:${ev.result.value}` };
      }
      return state;
    }
  }
  const store = registry.register(new EventStore({ last: "" }));

  const leagueClient = createRpcProxy(
    {
      service: "cards.League",
      async GetActive() {
        calls.push("cards.League/GetActive");
        return "league-1";
      },
    },
    { registry },
  );
  const sealedClient = createRpcProxy(
    {
      service: "cards.Sealed",
      async GetActive() {
        calls.push("cards.Sealed/GetActive");
        return "sealed-1";
      },
    },
    { registry },
  );
  const deckClient = createRpcProxy(
    {
      service: "cards.Decks",
      async GetDeck(req) {
        calls.push(`GetDeck:${req.id}`);
        return `deck-${req.id}`;
      },
    },
    { registry },
  );

  const home = { path: "/", factory: () => ({ name: "home" }) };
  const editDeck = {
    path: "/decks/edit/:id",
    factory: (p) => ({
      name: "edit",
      id: p.id,
      rpcs: [{ method: "cards.Decks/GetDeck", params: { id: ":id" } }],
    }),
  };
  const league = {
    path: "/league",
    factory: () => ({
      name: "league",
      rpcs: [{ method: "cards.League/GetActive" }],
    }),
  };
  const sealed = {
    path: "/sealed",
    factory: () => ({
      name: "sealed",
      rpcs: [{ method: "cards.Sealed/GetActive" }],
    }),
  };

  const router = new Router([home, editDeck, league, sealed], {
    rpc: {
      "cards.League": leagueClient,
      "cards.Sealed": sealedClient,
      "cards.Decks": deckClient,
    },
  });

  // Push with typed state
  const draftState = { draftTitle: "Clockwork Aggro" };
  await router.navigate("/decks/edit/123", { state: draftState });
  const editKey = router.location().key;
  assert.deepEqual(router.state(), draftState);
  assert.deepEqual(calls, ["GetDeck:123"]);

  // Query-only update with repeated params preserves history state, entry key, AND does NOT re-fetch GetDeck!
  await router.updateSearchParams({
    school: ["clockwork", "voltaic"],
    type: "unit",
  });
  assert.equal(router.location().key, editKey);
  assert.deepEqual(router.state(), draftState);
  assert.deepEqual(router.searchParams().getAll("school"), ["clockwork", "voltaic"]);
  assert.equal(router.searchParams().get("type"), "unit");
  assert.deepEqual(calls, ["GetDeck:123"]); // selective revalidation skipped unchanged RPC!

  // Update & delete individual query params preserving unrelated params
  await router.updateSearchParams({ type: null, rarity: "rare" });
  assert.deepEqual(router.searchParams().getAll("school"), ["clockwork", "voltaic"]);
  assert.equal(router.searchParams().get("type"), null);
  assert.equal(router.searchParams().get("rarity"), "rare");

  // Explicit revalidate forces re-fetch
  await router.revalidate();
  assert.deepEqual(calls, ["GetDeck:123", "GetDeck:123"]);

  // Multi-service same method name dispatches cleanly without collision
  await router.navigate("/league");
  assert.equal(store.getState().last, "League/GetActive:league-1");
  await router.navigate("/sealed");
  assert.equal(store.getState().last, "Sealed/GetActive:sealed-1");

  // History back() restores previous URL, key, and state
  router.go(-2);
  await new Promise((r) => setTimeout(r, 10));
  assert.equal(router.location().pathname, "/decks/edit/123");
  assert.equal(router.location().key, editKey);
  assert.deepEqual(router.state(), draftState);

  router.cleanup();
});

test("createRpcProxy latestOnly suppresses stale out-of-order responses from overwriting store", async () => {
  const resolvers = [];
  const registry = new StoreRegistry();
  class SearchStore extends Store {
    reduceRpc(state, ev) {
      if (ev.method === "Search" && ev.result.ok) {
        return { query: ev.result.value };
      }
      return state;
    }
  }
  const store = registry.register(new SearchStore({ query: "" }));
  const rpc = createRpcProxy(
    {
      service: "cards.Catalog",
      Search(req) {
        return new Promise((resolve) => resolvers.push(() => resolve(req.q)));
      },
    },
    { registry, latestOnly: true },
  );

  const p1 = rpc.Search({ q: "stale-first" });
  const p2 = rpc.Search({ q: "fresh-second" });

  // Second finishes before first
  resolvers[1]();
  await p2;
  assert.equal(store.getState().query, "fresh-second");

  // First finishes late -> must NOT overwrite fresh-second
  resolvers[0]();
  await p1;
  assert.equal(store.getState().query, "fresh-second");
});

test("Regression #1-#4: non-hydrated initial RPCs, surviving in-flight on query update, wire AbortSignal + TimeoutError to store, initial history key", async () => {
  // #1: Direct open without hydration vs hydrated
  {
    const fetched = [];
    const registry = new StoreRegistry();
    const rpc = createRpcProxy(
      {
        service: "cards.Decks",
        async GetDeck(req) {
          fetched.push(req.id);
          return { id: req.id };
        },
      },
      { registry },
    );

    const editRoute = {
      path: "/decks/:id",
      factory: () => ({
        rpcs: [{ method: "cards.Decks/GetDeck", params: { id: ":id" } }],
      }),
    };

    // Mock starting directly at /decks/123 (no hydration!)
    let curPath = "/decks/123";
    let curSearch = "";
    let curState = null;
    const win = {
      getPathname: () => curPath,
      getSearch: () => curSearch,
      getState: () => curState,
      navigate: (to, _replace, st) => {
        const [p, s] = to.split("?");
        curPath = p;
        curSearch = s ? "?" + s : "";
        curState = st;
      },
      addEventListener: () => {},
      removeEventListener: () => {},
    };

    const router = new Router([editRoute], { windowAPI: win, rpc });
    // Updating unrelated query param must fetch the unhydrated GetDeck(123)
    await router.updateSearchParams({ school: "clockwork" });
    assert.deepEqual(fetched, ["123"]);
    // Subsequent unrelated query update skips already-loaded GetDeck(123)
    await router.updateSearchParams({ school: "voltaic" });
    assert.deepEqual(fetched, ["123"]);
    router.cleanup();

    // Now test hydrated case: loadInitial() + query update make 0 duplicate RPC calls
    const fetched2 = [];
    const reg2 = new StoreRegistry();
    const rpc2 = createRpcProxy(
      {
        service: "cards.Decks",
        async GetDeck(req) {
          fetched2.push(req.id);
          return { id: req.id };
        },
      },
      { registry: reg2 },
    );
    reg2.hydrate([{ method: "cards.Decks/GetDeck", request: { id: "123" }, response: { id: "123" } }]);
    const router2 = new Router([editRoute], { windowAPI: win, rpc: rpc2 });
    await router2.loadInitial();
    await router2.updateSearchParams({ rarity: "rare" });
    assert.deepEqual(fetched2, []);
    router2.cleanup();
  }

  // #2: waitForRpcs: false + query-only update while GetDeck is still in-flight -> survives & delivers result to store
  {
    let resolveDeck;
    const registry = new StoreRegistry();
    class DeckStore extends Store {
      reduceSendRpc(state, ev) {
        return ev.method === "GetDeck" ? { ...state, loading: true } : state;
      }
      reduceRpc(state, ev) {
        if (ev.method === "GetDeck" && ev.result.ok) {
          return { loading: false, deck: ev.result.value };
        }
        return state;
      }
    }
    const store = registry.register(new DeckStore({ loading: false, deck: null }));
    const rpc = createRpcProxy(
      {
        service: "cards.Decks",
        GetDeck(req) {
          return new Promise((r) => {
            resolveDeck = () => r(`deck-${req.id}`);
          });
        },
      },
      { registry },
    );
    const router = new Router(
      [
        { path: "/", factory: () => ({ name: "home" }) },
        {
          path: "/decks/:id",
          factory: () => ({
            name: "edit",
            rpcs: [{ method: "cards.Decks/GetDeck", params: { id: ":id" } }],
          }),
        },
      ],
      { rpc, waitForRpcs: false },
    );

    await router.navigate("/decks/77");
    assert.equal(store.getState().loading, true);

    // Filter changes BEFORE GetDeck finishes
    await router.updateSearchParams({ school: "clockwork" });
    assert.equal(store.getState().loading, true);

    // Original in-flight GetDeck finishes and MUST reach the store
    resolveDeck();
    await new Promise((r) => setTimeout(r, 10));
    assert.deepEqual(store.getState(), { loading: false, deck: "deck-77" });
    router.cleanup();
  }

  // #3: Wire AbortSignal propagation through unmodified ts-proto client + TimeoutError dispatched to store
  {
    const capturedSignals = [];
    const transport = createRpcTransport({
      url: "/rpc",
      timeoutMs: 0,
      fetch: (_url, init) => {
        capturedSignals.push(init.signal);
        return new Promise((_resolve, reject) => {
          init.signal?.addEventListener("abort", () => {
            const err = new Error("aborted");
            err.name = "AbortError";
            reject(err);
          });
        });
      },
    });

    // Exact ts-proto ClientImpl shape with metadata?: RpcCallOptions
    class FakeTsProtoClient {
      constructor(rpc) {
        this.rpc = rpc;
        this.service = "cards.League";
      }
      GetActive(_req, metadata) {
        return this.rpc.request(this.service, "GetActive", new Uint8Array(), metadata);
      }
    }

    const registry = new StoreRegistry();
    const leagueRpc = createRpcProxy(new FakeTsProtoClient(transport), { registry });
    const router = new Router(
      [
        { path: "/", factory: () => ({ name: "home" }) },
        { path: "/league", factory: () => ({ name: "league", rpcs: [{ method: "cards.League/GetActive" }] }) },
        { path: "/other", factory: () => ({ name: "other" }) },
      ],
      { rpc: { "cards.League": leagueRpc } },
    );

    const nav1 = router.navigate("/league");
    assert.equal(capturedSignals.length, 1);
    assert.equal(capturedSignals[0].aborted, false);

    // Navigate away -> underlying fetch AbortSignal MUST be aborted on the wire!
    await router.navigate("/other");
    await nav1;
    assert.equal(capturedSignals[0].aborted, true);
    router.cleanup();

    // TimeoutError MUST dispatch { ok: false, error } to store so loading state clears
    const timeoutReg = new StoreRegistry();
    class TimeoutStore extends Store {
      reduceSendRpc(state) {
        return { loading: true, error: null };
      }
      reduceRpc(_state, ev) {
        return { loading: false, error: ev.result.ok ? null : ev.result.error.name };
      }
    }
    const tStore = timeoutReg.register(new TimeoutStore({ loading: false, error: null }));
    const tTransport = createRpcTransport({
      url: "/rpc",
      timeoutMs: 25,
      fetch: (_url, init) =>
        new Promise((_resolve, reject) => {
          // Node 22's AbortSignal.timeout() timer is unref'd; keep loop alive like a real socket would
          const keepAlive = setTimeout(() => {}, 1000);
          init.signal?.addEventListener("abort", () => {
            clearTimeout(keepAlive);
            reject(init.signal.reason);
          });
        }),
    });
    const tRpc = createRpcProxy(new FakeTsProtoClient(tTransport), { registry: timeoutReg });
    await assert.rejects(() => tRpc.GetActive({}));
    assert.equal(tStore.getState().loading, false);
    assert.equal(tStore.getState().error, "TimeoutError");
  }

  // #4: Initial history entry persists its key so navigate away + Back restores identical key
  {
    const router = new Router([
      { path: "/", factory: () => ({ name: "home" }) },
      { path: "/about", factory: () => ({ name: "about" }) },
    ]);
    const initialKey = router.location().key;
    await router.navigate("/about");
    assert.notEqual(router.location().key, initialKey);
    router.back();
    await new Promise((r) => setTimeout(r, 10));
    assert.equal(router.location().pathname, "/");
    assert.equal(router.location().key, initialKey);
    router.cleanup();
  }
});

test("Regression P0/P1: hydrated Back re-fetches, targeted invalidate clears hydrated & in-flight, concurrent same-method params both deliver", async () => {
  // P0: Load /decks/A hydrated -> navigate /decks/B -> Back to /decks/A -> MUST re-fetch A and restore store to A!
  {
    const rpcCalls = [];
    const registry = new StoreRegistry();
    class DeckStore extends Store {
      reduceRpc(state, ev) {
        if (ev.method === "GetDeck" && ev.result.ok) {
          return { currentDeck: ev.result.value };
        }
        return state;
      }
    }
    const store = registry.register(new DeckStore({ currentDeck: null }));
    const rpc = createRpcProxy(
      {
        service: "cards.Decks",
        async GetDeck(req) {
          rpcCalls.push(req.id);
          return `deck-${req.id}`;
        },
      },
      { registry },
    );

    const entries = [{ pathname: "/decks/A", search: "", hash: "", state: null }];
    let idx = 0;
    const listeners = new Set();
    const win = {
      getPathname: () => entries[idx].pathname,
      getSearch: () => entries[idx].search,
      getHash: () => entries[idx].hash,
      getState: () => entries[idx].state,
      navigate: (to, replace, st) => {
        const [p, s] = to.split("?");
        const e = { pathname: p, search: s ? "?" + s : "", hash: "", state: st };
        if (replace) entries[idx] = e;
        else { entries.splice(idx + 1); entries.push(e); idx = entries.length - 1; }
      },
      go: (delta) => {
        idx += delta;
        for (const fn of listeners) fn();
      },
      addEventListener: (_t, fn) => listeners.add(fn),
      removeEventListener: (_t, fn) => listeners.delete(fn),
    };

    const deckRoute = {
      path: "/decks/:id",
      factory: () => ({
        rpcs: [{ method: "cards.Decks/GetDeck", params: { id: ":id" } }],
      }),
    };

    registry.hydrate([{ method: "cards.Decks/GetDeck", request: { id: "A" }, response: "deck-A" }]);
    const router = new Router([deckRoute], { windowAPI: win, rpc });
    await router.loadInitial();
    assert.equal(store.getState().currentDeck, "deck-A");
    assert.deepEqual(rpcCalls, []);

    await router.navigate("/decks/B");
    assert.equal(store.getState().currentDeck, "deck-B");
    assert.deepEqual(rpcCalls, ["B"]);

    // Browser Back to /decks/A -> MUST re-fetch A so store restores deck-A (not stale deck-B!)
    router.back();
    await new Promise((r) => setTimeout(r, 20));
    assert.equal(router.location().pathname, "/decks/A");
    assert.equal(store.getState().currentDeck, "deck-A");
    assert.deepEqual(rpcCalls, ["B", "A"]);
    router.cleanup();
  }

  // P1a: Targeted invalidation clears previously hydrated AND in-flight entries
  {
    let count = 0;
    let resolveSlow;
    const registry = new StoreRegistry();
    class StatsStore extends Store {
      reduceRpc(state, ev) {
        if (ev.method === "GetDeckStats" && ev.result.ok) {
          return { version: ev.result.value };
        }
        return state;
      }
    }
    const store = registry.register(new StatsStore({ version: 0 }));
    const rpc = createRpcProxy(
      {
        service: "cards.Decks",
        GetDeckStats() {
          count++;
          if (count === 2) {
            return new Promise((r) => {
              resolveSlow = () => r(2);
            });
          }
          return Promise.resolve(count);
        },
      },
      { registry },
    );

    const route = {
      path: "/",
      factory: () => ({ rpcs: [{ method: "cards.Decks/GetDeckStats" }] }),
    };

    registry.hydrate([{ method: "cards.Decks/GetDeckStats", request: {}, response: 0 }]);
    const router = new Router([route], { rpc, waitForRpcs: false });
    await router.loadInitial();
    assert.equal(count, 0);

    // Invalidate previously hydrated dependency -> query update MUST fetch fresh (#1)
    router.invalidate("cards.Decks/GetDeckStats");
    await router.updateSearchParams({ q: "brass" });
    await new Promise((r) => setTimeout(r, 10));
    assert.equal(count, 1);
    assert.equal(store.getState().version, 1);

    // Start slow in-flight #2, invalidate mid-flight, let #2 resolve -> must NOT mark completed or overwrite store!
    router.invalidate("cards.Decks/GetDeckStats");
    await router.updateSearchParams({ q: "gear" });
    assert.equal(count, 2);

    router.invalidate("cards.Decks/GetDeckStats"); // mutation invalidates in-flight #2
    resolveSlow();
    await new Promise((r) => setTimeout(r, 10));
    assert.equal(store.getState().version, 1); // obsolete #2 did NOT overwrite store

    // Next query update MUST fire fresh #3 (proves obsolete #2 did NOT re-populate completedRpcKeys!)
    await router.updateSearchParams({ q: "steam" });
    await new Promise((r) => setTimeout(r, 10));
    assert.equal(count, 3);
    assert.equal(store.getState().version, 3);
    router.cleanup();
  }

  // P1b: Concurrent route RPCs to the same method with different params deliver BOTH A and B
  {
    const delivered = [];
    const registry = new StoreRegistry();
    class CompareStore extends Store {
      reduceRpc(state, ev) {
        if (ev.method === "GetDeck" && ev.result.ok) {
          delivered.push(ev.result.value);
          return { decks: { ...state.decks, [ev.request.id]: ev.result.value } };
        }
        return state;
      }
    }
    const store = registry.register(new CompareStore({ decks: {} }));
    const rpc = createRpcProxy(
      {
        service: "cards.Decks",
        GetDeck(req) {
          // Make A slightly slower than B to guarantee out-of-order arrival
          return new Promise((r) =>
            setTimeout(() => r(`deck-${req.id}`), req.id === "A" ? 20 : 5),
          );
        },
      },
      { registry },
    );

    const router = new Router(
      [
        { path: "/", factory: () => ({ name: "home" }) },
        {
          path: "/compare",
          factory: () => ({
            name: "compare",
            rpcs: [
              { method: "cards.Decks/GetDeck", params: { id: "A" } },
              { method: "cards.Decks/GetDeck", params: { id: "B" } },
            ],
          }),
        },
      ],
      { rpc },
    );

    await router.navigate("/compare");
    assert.deepEqual(store.getState().decks, { A: "deck-A", B: "deck-B" });
    assert.deepEqual(delivered.sort(), ["deck-A", "deck-B"]);
    router.cleanup();
  }
});

test("canonical RPC keys prevent parameter delimiter collisions in Router and StoreRegistry", async () => {
  const registry = new StoreRegistry();
  const calls = [];
  const rpc = createRpcProxy(
    {
      service: "cards.Decks",
      Search(req) {
        calls.push(req);
        return Promise.resolve(req);
      },
    },
    { registry },
  );

  // Hydration key must distinguish delimiter-bearing values from separate params
  registry.hydrate([
    {
      method: "cards.Decks/Search",
      request: { q: "brass&school=frost", school: "" },
      response: { items: ["literal"] },
    },
  ]);
  assert.equal(
    registry.wasHydrated("cards.Decks/Search", { q: "brass&school=frost" }),
    true,
  );
  assert.equal(
    registry.wasHydrated("cards.Decks/Search", { q: "brass", school: "frost" }),
    false,
  );

  const router = new Router(
    [
      {
        path: "/",
        factory: () => ({
          rpcs: [
            {
              method: "cards.Decks/Search",
              params: { q: "?q", school: "?school?" },
            },
          ],
        }),
      },
    ],
    { rpc, waitForRpcs: true },
  );

  // First navigation matches hydrated literal value -> satisfied without network call
  await router.updateSearchParams({ q: "brass&school=frost" });
  assert.equal(calls.length, 0);

  // Second navigation has distinct params -> MUST execute RPC, not collide
  await router.updateSearchParams({ q: "brass", school: "frost" });
  assert.deepEqual(calls, [{ q: "brass", school: "frost" }]);

  // Navigating back to literal value after prior key was invalidated/replaced also executes cleanly
  await router.updateSearchParams({ q: "brass&school=frost", school: null });
  assert.deepEqual(calls, [
    { q: "brass", school: "frost" },
    { q: "brass&school=frost" },
  ]);

  router.cleanup();
});

test("createRpcProxy stale tracking suppresses obsolete responses across settle cycles", async () => {
  const registry = new StoreRegistry();
  const seen = [];
  class LogStore extends Store {
    reduceRpc(_state, event) {
      if (event.result.ok) seen.push(event.result.value);
      return event.result.ok ? event.result.value : null;
    }
  }
  registry.register(new LogStore(null));

  const resolvers = [];
  const rpc = createRpcProxy(
    {
      service: "cards.Decks",
      Search() {
        return new Promise((resolve) => resolvers.push(resolve));
      },
    },
    { registry, latestOnly: true },
  );

  // Call 1 (obsolete), Call 2 (newer) resolves first, Call 3 starts before Call 1 settles
  const p1 = rpc.Search({ q: "a" });
  const p2 = rpc.Search({ q: "b" });
  resolvers[1]("second");
  await p2;

  const p3 = rpc.Search({ q: "c" });
  resolvers[2]("third");
  await p3;

  // Now Call 1 finally settles after both Call 2 & Call 3 — must STILL be dropped
  resolvers[0]("first-stale");
  await p1;

  // After all in-flight calls settled and tracking entry was released, Call 4 delivers normally
  const p4 = rpc.Search({ q: "d" });
  resolvers[3]("fourth");
  await p4;

  assert.deepEqual(seen, ["second", "third", "fourth"]);
});

test("per-call RpcCallOptions: timeoutMs, signal, skipAuth, headers, async isolation, and proxy behavior", async () => {
  const seenCalls = [];
  let unauthCalls = 0;
  let proxyErrors = 0;

  const mockFetch = (url, init) => {
    const reqId = init.headers["X-Request-ID"] ?? "";
    const delayMs = Number(init.headers["X-Mock-Delay"] ?? "0");
    const status = Number(init.headers["X-Mock-Status"] ?? "200");
    seenCalls.push({ url, headers: { ...init.headers }, credentials: init.credentials });

    if (init.signal?.aborted) {
      return Promise.reject(init.signal.reason ?? Object.assign(new Error("aborted"), { name: "AbortError" }));
    }
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        if (status !== 200) {
          resolve(new Response(JSON.stringify({ code: "UNAUTHENTICATED", message: "bad creds" }), {
            status,
            headers: { "Content-Type": "application/json" },
          }));
          return;
        }
        resolve(new Response(new TextEncoder().encode(reqId || "ok"), { status: 200 }));
      }, delayMs);
      init.signal?.addEventListener("abort", () => {
        clearTimeout(timer);
        reject(init.signal.reason ?? Object.assign(new Error("aborted"), { name: "AbortError" }));
      }, { once: true });
    });
  };

  let headerDelay = 0;
  const transport = createRpcTransport({
    url: "/rpc",
    timeoutMs: 500,
    headers: async (info) => {
      const d = headerDelay;
      if (d > 0) await new Promise((r) => setTimeout(r, d));
      return {
        Authorization: "Bearer default-hdr-token",
        "X-Skip-Seen": String(Boolean(info?.skipAuth)),
        "X-Shared": "from-transport",
      };
    },
    authToken: async () => "provider-token",
    fetch: mockFetch,
    onUnauthorized: () => { unauthCalls++; },
  });

  // Generated ts-proto ClientImpl shape with metadata?: RpcCallOptions
  class AccountClient {
    constructor(rpc) {
      this.rpc = rpc;
      this.service = "cards.Account";
    }
    Bootstrap(req, opts) {
      return this.rpc.request(this.service, "Bootstrap", new Uint8Array(), opts).then((b) => new TextDecoder().decode(b));
    }
    Login(req, opts) {
      return this.rpc.request(this.service, "Login", new Uint8Array(), opts).then((b) => new TextDecoder().decode(b));
    }
  }

  const registry = new StoreRegistry();
  const storeEvents = [];
  class CaptureStore extends Store {
    reduceRpc(state, ev) {
      storeEvents.push(ev);
      return state;
    }
  }
  registry.register(new CaptureStore(null));

  const rawClient = new AccountClient(transport);
  const proxied = createRpcProxy(rawClient, {
    registry,
    onError: () => { proxyErrors++; },
  });

  // 1. Existing 1-arg call keeps default authToken + headers
  assert.equal(await proxied.Bootstrap({}), "ok");
  assert.equal(seenCalls[0].headers["Authorization"], "Bearer provider-token");
  assert.equal(seenCalls[0].headers["X-Shared"], "from-transport");
  assert.equal(seenCalls[0].headers["X-Skip-Seen"], "false");

  // 2. skipAuth: true strips transport Authorization, skips authToken, and suppresses onUnauthorized on 401
  await assert.rejects(
    () => rawClient.Login({}, { skipAuth: true, headers: { "X-Mock-Status": "401" } }),
    (err) => err.code === "UNAUTHENTICATED",
  );
  assert.equal(seenCalls[1].headers["Authorization"], undefined);
  assert.equal(seenCalls[1].headers["X-Skip-Seen"], "true");
  assert.equal(unauthCalls, 0);

  // Without skipAuth, 401 DOES trigger onUnauthorized
  await assert.rejects(
    () => rawClient.Login({}, { headers: { "X-Mock-Status": "401" } }),
    (err) => err.code === "UNAUTHENTICATED",
  );
  assert.equal(unauthCalls, 1);

  // 3. Per-call short timeoutMs -> TimeoutError reaches store & proxy onError (NOT suppressed as cancel!)
  storeEvents.length = 0;
  proxyErrors = 0;
  await assert.rejects(
    () => proxied.Bootstrap({}, { timeoutMs: 25, headers: { "X-Mock-Delay": "300" } }),
    (err) => err.name === "TimeoutError",
  );
  assert.equal(proxyErrors, 1);
  assert.equal(storeEvents.length, 1);
  assert.equal(storeEvents[0].result.ok, false);
  assert.equal(storeEvents[0].result.error.name, "TimeoutError");

  // 4. Per-call caller signal cancellation -> suppressed from store & onError!
  storeEvents.length = 0;
  proxyErrors = 0;
  const ac = new AbortController();
  const cancelPromise = proxied.Bootstrap({}, { signal: ac.signal, timeoutMs: 500, headers: { "X-Mock-Delay": "300" } });
  setTimeout(() => ac.abort(), 15);
  await assert.rejects(() => cancelPromise, (err) => err.name === "AbortError");
  assert.equal(proxyErrors, 0);
  assert.equal(storeEvents.length, 0);

  // 5. Abort during async header resolution prevents fetch from even being invoked
  const callsBefore = seenCalls.length;
  headerDelay = 40;
  const acBeforeFetch = new AbortController();
  const abortedDuringHeaders = rawClient.Bootstrap({}, { signal: acBeforeFetch.signal });
  setTimeout(() => acBeforeFetch.abort(), 10);
  await assert.rejects(() => abortedDuringHeaders, (err) => err.name === "AbortError");
  assert.equal(seenCalls.length, callsBefore);

  // 6. Concurrent calls with different options & async headers never leak options into each other
  seenCalls.length = 0;
  headerDelay = 20;
  const pA = rawClient.Login({}, { skipAuth: true, headers: { "X-Request-ID": "A", "x-shared": "override-A" } });
  headerDelay = 5;
  const pB = rawClient.Bootstrap({}, { headers: { "X-Request-ID": "B" }, timeoutMs: 1000 });
  const [resA, resB] = await Promise.all([pA, pB]);
  assert.equal(resA, "A");
  assert.equal(resB, "B");
  const callA = seenCalls.find((c) => c.headers["X-Request-ID"] === "A");
  const callB = seenCalls.find((c) => c.headers["X-Request-ID"] === "B");
  assert.equal(callA.headers["Authorization"], undefined);
  assert.equal(callA.headers["x-shared"], "override-A");
  assert.equal(callA.headers["X-Shared"], undefined);
  assert.equal(callB.headers["Authorization"], "Bearer provider-token");
  assert.equal(callB.headers["X-Shared"], "from-transport");
});

test("createRpcWebSocket authenticates via subprotocol, encodes binary frames, and reconnects cleanly", async () => {
  const instances = [];
  class FakeWebSocket {
    static OPEN = 1;
    constructor(url, protocols) {
      this.url = url;
      this.protocols = protocols;
      this.binaryType = "blob";
      this.readyState = 0;
      this.sent = [];
      this.listeners = new Map();
      instances.push(this);
    }
    addEventListener(type, fn) {
      const list = this.listeners.get(type) ?? [];
      list.push(fn);
      this.listeners.set(type, list);
    }
    emit(type, ev = {}) {
      for (const fn of this.listeners.get(type) ?? []) fn(ev);
    }
    open() {
      this.readyState = FakeWebSocket.OPEN;
      this.emit("open");
    }
    send(data) {
      this.sent.push(data);
    }
    close() {
      this.readyState = 3;
      this.emit("close");
    }
  }

  const states = [];
  const messages = [];
  const enc = new TextEncoder();
  const dec = new TextDecoder();

  const ws = createRpcWebSocket({
    url: "wss://example.com/v1/ws",
    encode: (msg) => enc.encode(msg),
    decode: (bytes) => dec.decode(bytes),
    authToken: async () => "jwt.abc_123",
    backoffMs: 15,
    maxBackoffMs: 40,
    WebSocket: FakeWebSocket,
    onStateChange: (s) => states.push(s),
    onMessage: (m) => messages.push(m),
  });

  ws.connect();
  await new Promise((r) => setTimeout(r, 5));
  assert.equal(instances.length, 1);
  assert.equal(instances[0].url, "wss://example.com/v1/ws");
  assert.deepEqual(instances[0].protocols, ["gapp", "gapp.auth.jwt.abc_123"]);
  assert.equal(instances[0].binaryType, "arraybuffer");

  instances[0].open();
  ws.send("hello-proto");
  assert.equal(dec.decode(instances[0].sent[0]), "hello-proto");

  instances[0].emit("message", { data: enc.encode("server-push").buffer });
  await new Promise((r) => setTimeout(r, 5));
  assert.deepEqual(messages, ["server-push"]);

  // Unexpected close triggers reconnect
  instances[0].close();
  assert.equal(ws.state(), "reconnecting");
  await new Promise((r) => setTimeout(r, 30));
  assert.equal(instances.length, 2);

  // Intentional close stops reconnecting cleanly
  ws.close();
  assert.equal(ws.state(), "closed");
  await new Promise((r) => setTimeout(r, 40));
  assert.equal(instances.length, 2);
});

test("end-to-end RPC deadlines cover async authToken/headers, settle immediately on cancel, and handle never-resolving providers", async () => {
  let fetches = 0;
  const tr = createRpcTransport({
    url: "/rpc",
    authToken: async () => {
      await new Promise((r) => setTimeout(r, 130));
      return "tok";
    },
    fetch: async () => {
      fetches++;
      return new Response(new Uint8Array());
    },
  });

  const t0 = performance.now();
  await assert.rejects(
    () => tr.request("cards.Decks", "ListDecks", new Uint8Array(), { timeoutMs: 15 }),
    (err) => err.name === "TimeoutError",
  );
  assert.ok(performance.now() - t0 < 80, "15ms deadline must not wait for 130ms authToken");
  assert.equal(fetches, 0, "fetch must never fire after deadline expiry");

  const ac = new AbortController();
  const t1 = performance.now();
  const cancelP = tr.request("cards.Decks", "ListDecks", new Uint8Array(), { signal: ac.signal });
  setTimeout(() => ac.abort(), 10);
  await assert.rejects(() => cancelP, (err) => err.name === "AbortError");
  assert.ok(performance.now() - t1 < 80, "caller abort must settle immediately during async auth");
  assert.equal(fetches, 0);

  // Provider that NEVER resolves still hits deadline cleanly
  const trHung = createRpcTransport({
    url: "/rpc",
    authToken: () => new Promise(() => {}),
    fetch: async () => {
      fetches++;
      return new Response(new Uint8Array());
    },
  });
  await assert.rejects(
    () => trHung.request("cards.Decks", "ListDecks", new Uint8Array(), { timeoutMs: 20 }),
    (err) => err.name === "TimeoutError",
  );
  assert.equal(fetches, 0);
});

test("createRpcWebSocket handles startup failures, generation replacement, handshake timeout, terminal close, and reconnect budget", async () => {
  // 1. Rejected authToken -> surfaces onError, transitions to closed (no unhandledRejection!)
  const rejections = [];
  const onUnhandled = (err) => rejections.push(err);
  process.on("unhandledRejection", onUnhandled);
  try {
    const errors = [];
    const ws = createRpcWebSocket({
      url: "ws://127.0.0.1:1",
      authToken: async () => {
        throw new Error("provider unavailable");
      },
      encode: (m) => m,
      decode: (b) => b,
      onError: (e) => errors.push(e.message),
      reconnect: false,
    });
    ws.connect();
    await new Promise((r) => setTimeout(r, 25));
    assert.equal(ws.state(), "closed");
    assert.deepEqual(errors, ["provider unavailable"]);
    assert.equal(rejections.length, 0);
    ws.close();
  } finally {
    process.off("unhandledRejection", onUnhandled);
  }

  // 2. Closing during token resolution & replacing an existing connection suppresses all stale callbacks
  const created = [];
  class MockWS {
    static OPEN = 1;
    constructor(url, protocols) {
      this.url = url;
      this.protocols = protocols;
      this.readyState = 0;
      this.listeners = new Map();
      this.closed = false;
      created.push(this);
    }
    addEventListener(type, fn) {
      const l = this.listeners.get(type) ?? [];
      l.push(fn);
      this.listeners.set(type, l);
    }
    emit(type, ev = {}) {
      for (const fn of this.listeners.get(type) ?? []) fn(ev);
    }
    open() {
      this.readyState = MockWS.OPEN;
      this.emit("open");
    }
    close(code = 1000, reason = "") {
      this.closed = true;
      this.readyState = 3;
      this.emit("close", { code, reason, wasClean: true });
    }
  }

  let resolveTok1;
  let tokCalls = 0;
  const openInfos = [];
  const closeInfos = [];
  const wsErrors = [];
  const ws2 = createRpcWebSocket({
    url: "wss://example.com/ws",
    authToken: () => {
      tokCalls++;
      if (tokCalls === 1) return new Promise((r) => { resolveTok1 = r; });
      if (tokCalls === 2) return Promise.resolve("tok-2");
      return Promise.reject(new Error("reconnect-tok-fail"));
    },
    encode: (m) => m,
    decode: (b) => b,
    WebSocket: MockWS,
    handshakeTimeoutMs: 500,
    backoffMs: 10,
    maxBackoffMs: 20,
    maxReconnectAttempts: 1,
    onOpen: (info) => openInfos.push(info),
    onClose: (info) => closeInfos.push(info),
    onError: (e) => wsErrors.push(e.message),
  });

  ws2.connect();
  // Replace connection #1 while its authToken is still pending
  ws2.connect();
  resolveTok1("stale-tok-1");
  await new Promise((r) => setTimeout(r, 15));
  assert.equal(created.length, 1, "stale generation must not open a WebSocket");
  assert.deepEqual(created[0].protocols, ["gapp", "gapp.auth.tok-2"]);

  created[0].open();
  assert.equal(openInfos.length, 1);
  assert.equal(openInfos[0].reconnected, false);
  assert.equal(openInfos[0].ws, ws2);

  // Abnormal drop (1006) triggers reconnect; provider rejects during reconnect -> budget exhausted -> closed!
  created[0].emit("close", { code: 1006, reason: "net drop", wasClean: false });
  assert.equal(closeInfos[0].code, 1006);
  await new Promise((r) => setTimeout(r, 40));
  assert.equal(ws2.state(), "closed");
  assert.ok(wsErrors.includes("reconnect-tok-fail"));

  // 3. Terminal close code (4401) stops reconnect immediately without retrying
  created.length = 0;
  const ws3 = createRpcWebSocket({
    url: "wss://example.com/ws",
    encode: (m) => m,
    decode: (b) => b,
    WebSocket: MockWS,
    backoffMs: 10,
    maxReconnectAttempts: 5,
  });
  ws3.connect();
  await new Promise((r) => setTimeout(r, 5));
  created[0].open();
  created[0].emit("close", { code: 4401, reason: "expired", wasClean: true });
  await new Promise((r) => setTimeout(r, 30));
  assert.equal(ws3.state(), "closed");
  assert.equal(created.length, 1);

  // 4. Handshake timeout aborts hung connection attempt
  created.length = 0;
  const timeoutErrs = [];
  const ws4 = createRpcWebSocket({
    url: "wss://example.com/ws",
    authToken: () => new Promise(() => {}),
    encode: (m) => m,
    decode: (b) => b,
    WebSocket: MockWS,
    handshakeTimeoutMs: 25,
    reconnect: false,
    onError: (e) => timeoutErrs.push(e.name),
  });
  ws4.connect();
  await new Promise((r) => setTimeout(r, 50));
  assert.equal(ws4.state(), "closed");
  assert.deepEqual(timeoutErrs, ["TimeoutError"]);
  assert.equal(created.length, 0);

  // 5. Stale provider rejection after BOTH manual reconnect AND automatic retry must NOT cancel newer handshake deadline
  {
    const pendingRejects = [];
    const errors = [];
    const states = [];
    const wsManual = createRpcWebSocket({
      url: "ws://127.0.0.1:1",
      authToken: () => new Promise((_, reject) => pendingRejects.push(reject)),
      encode: (m) => m,
      decode: (b) => b,
      WebSocket: MockWS,
      handshakeTimeoutMs: 30,
      reconnect: false,
      onError: (e) => errors.push(e.name),
      onStateChange: (s) => states.push(s),
    });
    wsManual.connect();
    wsManual.connect();
    pendingRejects[0](new Error("old request lost"));
    await new Promise((r) => setTimeout(r, 80));
    assert.equal(wsManual.state(), "closed");
    assert.deepEqual(errors, ["TimeoutError"]);
    assert.deepEqual(states, ["connecting", "closed"]);
    wsManual.close();
  }

  {
    const pendingRejects = [];
    const errors = [];
    const wsAuto = createRpcWebSocket({
      url: "ws://127.0.0.1:1",
      authToken: () => new Promise((_, reject) => pendingRejects.push(reject)),
      encode: (m) => m,
      decode: (b) => b,
      WebSocket: MockWS,
      handshakeTimeoutMs: 25,
      backoffMs: 10,
      maxBackoffMs: 10,
      jitter: 0,
      maxReconnectAttempts: 1,
      onError: (e) => errors.push(e.name),
    });
    wsAuto.connect();
    // Wait for attempt #1 to time out and automatic retry #2 to start
    await new Promise((r) => setTimeout(r, 45));
    assert.equal(pendingRejects.length, 2);
    // Reject attempt #1's stale provider while attempt #2's handshake deadline is armed
    pendingRejects[0](new Error("stale retry #1 reject"));
    await new Promise((r) => setTimeout(r, 50));
    assert.equal(wsAuto.state(), "closed");
    assert.deepEqual(errors, ["TimeoutError", "TimeoutError"]);
    wsAuto.close();
  }
});

test("hydratePreloaded hydrates inline synchronously on frame 0, then parallel + router.loadInitial()", async () => {
  const decode = (bytes) => Buffer.from(bytes).toString("utf8");
  const inlineBuf = encodeBinaryBatch([
    { method: "cards.Account/GetMe", req: "", resp: "alice" },
  ]);
  const parallelBuf = encodeBinaryBatch([
    { method: "cards.Events/HallOfFame", req: "", resp: "hall-preloaded" },
  ]);
  let resolveParallel;
  globalThis.window = {
    __PRELOAD_INLINE__: Buffer.from(inlineBuf).toString("base64"),
    __PRELOAD__: new Promise((r) => { resolveParallel = () => r(parallelBuf); }),
  };

  const registry = new StoreRegistry();
  const seen = [];
  class AppStore extends Store {
    reduceRpc(state, ev) {
      if (ev.result.ok) seen.push(`${ev.fullMethod}:${ev.result.value}`);
      return { ...state, [ev.method]: ev.result.ok ? ev.result.value : state[ev.method] };
    }
  }
  const store = registry.register(new AppStore({}));

  let getMeCalls = 0;
  let hallCalls = 0;
  let leagueCalls = 0;
  const accountRpc = createRpcProxy({ service: "cards.Account", GetMe: async () => `alice-${++getMeCalls}` }, { registry });
  const eventsRpc = createRpcProxy(
    {
      service: "cards.Events",
      HallOfFame: async () => `hall-${++hallCalls}`,
      GetLeague: async () => `league-${++leagueCalls}`,
    },
    { registry },
  );

  let currentPath = "/league";
  let currentState = null;
  const win = {
    getPathname: () => currentPath,
    getSearch: () => "",
    getHash: () => "",
    getState: () => currentState,
    navigate: (to, _replace, state) => { currentPath = to; currentState = state; },
    addEventListener: () => {},
    removeEventListener: () => {},
  };

  const router = new Router(
    [
      { path: "/", factory: () => ({ screen: "home" }) },
      {
        path: "/league",
        factory: () => ({
          screen: "league",
          rpcs: [
            { method: "cards.Events/HallOfFame" },
            { method: "cards.Events/GetLeague", preload: false },
          ],
        }),
      },
      { path: "/decks", factory: () => ({ screen: "decks" }) },
    ],
    {
      windowAPI: win,
      rpc: { "cards.Account": accountRpc, "cards.Events": eventsRpc },
      globalRpcs: [{ method: "cards.Account/GetMe", preload: "inline" }],
    },
  );

  const decoders = {
    "cards.Account/GetMe": decode,
    "cards.Events/HallOfFame": decode,
    "cards.Events/GetLeague": decode,
  };

  try {
    const done = hydratePreloaded(registry, decoders, decoders, { router });

    // SYNCHRONOUSLY hydrated before first paint (before parallel resolves!)
    assert.equal(store.getState().GetMe, "alice");
    assert.equal(store.getState().HallOfFame, undefined);
    assert.equal(globalThis.window.__PRELOAD_INLINE__, undefined);

    resolveParallel();
    await done;

    // Parallel HallOfFame hydrated from /__preload (0 network calls), client-only GetLeague fetched via loadInitial!
    assert.equal(store.getState().HallOfFame, "hall-preloaded");
    assert.equal(store.getState().GetLeague, "league-1");
    assert.equal(getMeCalls, 0);
    assert.equal(hallCalls, 0);
    assert.equal(leagueCalls, 1);

    // Navigating across routes preserves global GetMe without re-fetching
    await router.navigate("/decks");
    assert.equal(getMeCalls, 0);

    // Explicit invalidation re-fetches global GetMe on next navigation
    router.invalidate("cards.Account/GetMe");
    await router.navigate("/");
    assert.equal(getMeCalls, 1);
  } finally {
    router.cleanup();
    delete globalThis.window;
  }
});

test("withPreload wraps RpcTransport one-shot for custom clients", async () => {
  const enc = new TextEncoder();
  const dec = new TextDecoder();
  const batchBuf = encodeBinaryBatch([
    { method: "Posts/GetPost", req: "slug=42", resp: "preloaded-post-42" },
  ]);

  let resolvePreload;
  globalThis.window = {
    __PRELOAD_METHODS__: ["Posts/GetPost"],
    __PRELOAD__: new Promise((r) => {
      resolvePreload = () => r(batchBuf);
    }),
  };

  const networkCalls = [];
  const baseTransport = {
    async request(service, method, data) {
      networkCalls.push(`${service}/${method}:${dec.decode(data)}`);
      return enc.encode(`net:${method}:${dec.decode(data)}`);
    },
  };

  try {
    const transport = withPreload(baseTransport);

    // Non-preloaded RPC / mutation bypasses pending /__preload immediately!
    const mutRes = await transport.request("app.Posts", "CreatePost", enc.encode("new"));
    assert.equal(dec.decode(mutRes), "net:CreatePost:new");
    assert.equal(networkCalls.length, 1);

    // Preloaded RPC awaits in-flight /__preload and returns binary bytes one-shot with ZERO network call
    const p1 = transport.request("app.Posts", "GetPost", enc.encode("slug=42"));
    resolvePreload();
    assert.equal(dec.decode(await p1), "preloaded-post-42");
    assert.equal(networkCalls.length, 1);

    // Second call for same method hits real transport (one-shot consumed!)
    const p2 = await transport.request("app.Posts", "GetPost", enc.encode("slug=42"));
    assert.equal(dec.decode(p2), "net:GetPost:slug=42");
    assert.equal(networkCalls.length, 2);

    // readInlinePreloads works synchronously without StoreRegistry
    const inlineBuf = encodeBinaryBatch([{ method: "app.Account/GetMe", req: "", resp: "alice" }]);
    globalThis.window.__PRELOAD_INLINE__ = Buffer.from(inlineBuf).toString("base64");
    const inline = readInlinePreloads(
      { "app.Account/GetMe": (b) => dec.decode(b) },
      { "app.Account/GetMe": (b) => dec.decode(b) },
    );
    assert.deepEqual(inline, [{ method: "app.Account/GetMe", request: {}, response: "alice" }]);
  } finally {
    delete globalThis.window;
  }
});

test("withPreload works in Vite dev mode (without __PRELOAD_METHODS__), preserves unmatched frames, and wakes on abort/timeout", async () => {
  const enc = new TextEncoder();
  const dec = new TextDecoder();

  // 1. Vite dev mode: __PRELOAD__ present, __PRELOAD_METHODS__ undefined
  const devBuf = encodeBinaryBatch([
    { method: "Posts/GetPost", req: "slug=42", resp: "preloaded-42" },
  ]);
  globalThis.window = { __PRELOAD__: Promise.resolve(devBuf) };
  try {
    const netCalls = [];
    const transport = withPreload({
      async request(service, method, data, options) {
        netCalls.push({ service, method, req: dec.decode(data), timeoutMs: options?.timeoutMs });
        return enc.encode(`net:${method}:${dec.decode(data)}`);
      },
    });

    // Param mismatch first must NOT discard preloaded slug=42 frame
    const pinned = await transport.request("app.Posts", "GetPost", enc.encode("slug=pinned"));
    assert.equal(dec.decode(pinned), "net:GetPost:slug=pinned");
    assert.equal(netCalls.length, 1);

    // Preloaded slug=42 still hits!
    const post42 = await transport.request("app.Posts", "GetPost", enc.encode("slug=42"));
    assert.equal(dec.decode(post42), "preloaded-42");
    assert.equal(netCalls.length, 1);

    // Unrelated method after batch settles goes straight to network
    const other = await transport.request("app.Users", "GetMe", enc.encode(""));
    assert.equal(dec.decode(other), "net:GetMe:");
    assert.equal(netCalls.length, 2);
  } finally {
    delete globalThis.window;
  }

  // 2. Caller abort & timeoutMs wake immediately while __PRELOAD__ is still pending
  let releaseBatch;
  const neverSettles = new Promise((resolve) => {
    releaseBatch = resolve;
  });
  globalThis.window = {
    __PRELOAD_METHODS__: ["Posts/Slow"],
    __PRELOAD__: neverSettles,
  };
  try {
    const transport = withPreload({
      async request() {
        return enc.encode("net");
      },
    });

    // Caller AbortSignal wakes immediately
    const ac = new AbortController();
    const t0 = Date.now();
    setTimeout(() => ac.abort(new Error("user-cancelled")), 15);
    await assert.rejects(
      () => transport.request("app.Posts", "Slow", enc.encode(""), { signal: ac.signal }),
      /user-cancelled/,
    );
    assert.ok(Date.now() - t0 < 150, "abort should wake immediately without waiting on __PRELOAD__");

    // Caller timeoutMs wakes immediately
    const t1 = Date.now();
    await assert.rejects(
      () => transport.request("app.Posts", "Slow", enc.encode(""), { timeoutMs: 25 }),
      (err) => err?.name === "TimeoutError",
    );
    assert.ok(Date.now() - t1 < 150, "timeoutMs should wake immediately without waiting on __PRELOAD__");

    // Inherited default timeoutMs from createRpcTransport wakes immediately when per-call timeoutMs is omitted
    globalThis.window.__PRELOAD_METHODS__ = ["Posts/Slow"];
    globalThis.window.__PRELOAD__ = neverSettles;
    const rpcT = withPreload(
      createRpcTransport({
        url: "/rpc",
        timeoutMs: 25,
        fetch: async () => new Response(enc.encode("net"), { status: 200 }),
      }),
    );
    const t2 = Date.now();
    await assert.rejects(
      () => rpcT.request("app.Posts", "Slow", enc.encode("")),
      (err) => err?.name === "TimeoutError",
    );
    assert.ok(Date.now() - t2 < 150, "transport default timeoutMs should wake while __PRELOAD__ is pending");

    releaseBatch(null);
  } finally {
    delete globalThis.window;
  }
});

test("hydratePreloaded decodes binary batch zero-copy and clears global", async () => {
  const decode = (bytes) => Buffer.from(bytes).toString("utf8");
  const buf = encodeBinaryBatch([
    { method: "Echo", req: "req", resp: "res" },
    { method: "Unknown", req: "", resp: "" },
  ]);

  globalThis.window = { __PRELOAD__: Promise.resolve(buf) };

  try {
    const out = await hydratePreloaded(new StoreRegistry(), { Echo: decode }, { Echo: decode });
    assert.deepEqual(out, [{ method: "Echo", request: "req", response: "res" }]);
    assert.equal(globalThis.window.__PRELOAD__, undefined);
  } finally {
    delete globalThis.window;
  }
});

test("hydratePreloaded fuzz: malformed/truncated binary batches never crash or OOM", async () => {
  let seed = 1337;
  const nextByte = () => ((seed = (seed * 1664525 + 1013904223) >>> 0) >>> 24) & 0xff;
  const decode = (bytes) => bytes.length;

  const edgeCases = [
    new ArrayBuffer(0),
    new Uint8Array([0xff, 0xff, 0xff, 0xff]).buffer,
    new Uint8Array([0, 0, 0, 4, 65, 66]).buffer,
    new Uint8Array([0, 0, 0, 1, 65, 0xff, 0xff, 0xff, 0xff]).buffer,
  ];
  for (let i = 0; i < 200; i++) {
    const len = nextByte() % 64;
    const arr = new Uint8Array(len);
    for (let j = 0; j < len; j++) arr[j] = nextByte();
    edgeCases.push(arr.buffer);
  }

  const origWarn = console.warn;
  console.warn = () => {};
  try {
    for (const buf of edgeCases) {
      globalThis.window = { __PRELOAD__: Promise.resolve(buf) };
      const res = await hydratePreloaded(new StoreRegistry(), { A: decode }, { A: decode });
      assert.ok(Array.isArray(res));
    }
  } finally {
    console.warn = origWarn;
    delete globalThis.window;
  }
});

test("Router: prefetch joins in-flight RPCs, caches fresh results, respects staleTimeMs, and clears on invalidate", async () => {
  const calls = [];
  let releaseSecond;
  const rpc = {
    GetDoc: async ({ slug }) => {
      calls.push(slug);
      if (slug === "slow") {
        await new Promise((r) => {
          releaseSecond = r;
        });
      }
      return { slug };
    },
  };

  let curPath = "/docs/a";
  let curSearch = "";
  let curState = null;
  const w = {
    getPathname: () => curPath,
    getSearch: () => curSearch,
    getState: () => curState,
    navigate: (to, _replace, st) => {
      const [p, s] = to.split("?");
      curPath = p;
      curSearch = s ? "?" + s : "";
      curState = st;
    },
    addEventListener: () => {},
    removeEventListener: () => {},
  };
  const router = new Router(
    [
      { path: "/", factory: () => ({ kind: "home" }) },
      {
        path: "/docs/:slug",
        factory: ({ slug }) => ({
          kind: "doc",
          slug,
          rpcs: [{ method: "GetDoc", params: { slug: ":slug" } }],
        }),
      },
    ],
    { windowAPI: w, rpc, staleTimeMs: 5000 },
  );

  await router.loadInitial();
  assert.deepEqual(calls, ["a"]);

  // 1. Completed prefetch makes subsequent navigate synchronous (0 extra RPCs)
  await router.prefetch("/docs/b");
  assert.deepEqual(calls, ["a", "b"]);
  await router.navigate("/docs/b");
  assert.equal(router.current().slug, "b");
  assert.deepEqual(calls, ["a", "b"]);

  // 2. Revisit to /docs/a within staleTimeMs hits cache (0 extra RPCs)
  await router.navigate("/docs/a");
  assert.equal(router.current().slug, "a");
  assert.deepEqual(calls, ["a", "b"]);

  // 3. Navigating while a prefetch is still in-flight joins the exact same request (no duplicate call!)
  const pf = router.prefetch("/docs/slow");
  const nav = router.navigate("/docs/slow");
  assert.deepEqual(calls, ["a", "b", "slow"]);
  releaseSecond();
  await Promise.all([pf, nav]);
  assert.equal(router.current().slug, "slow");

  // 4. invalidate() clears cachedRpcs so revisit re-fetches
  router.invalidate("GetDoc");
  await router.navigate("/docs/a");
  assert.deepEqual(calls, ["a", "b", "slow", "a"]);

  router.cleanup();
});

test("Router: buffered prefetch never clobbers single-slot Store or triggers onUnauthorized/onError on hover", async () => {
  const registry = new StoreRegistry();
  let sendCount = 0;
  let unauthorizedCount = 0;
  let errorCount = 0;

  class SingleSlotStore extends Store {
    constructor() {
      super({ active: null, loading: false });
      registry.register(this);
    }
    reduceSendRpc(state) {
      sendCount++;
      return { ...state, loading: true };
    }
    reduceRpc(state, ev) {
      if (!ev.result.ok) return { ...state, loading: false };
      return { active: ev.result.value.slug, loading: false };
    }
  }
  const store = new SingleSlotStore();

  const transport = createRpcTransport({
    url: "/rpc",
    onUnauthorized: () => {
      unauthorizedCount++;
    },
    onError: () => {
      errorCount++;
    },
    fetch: async (_url, init) => {
      const slug = new TextDecoder().decode(init.body);
      if (slug === "secret") {
        return new Response(JSON.stringify({ code: "UNAUTHENTICATED", message: "no" }), {
          status: 401,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(new TextEncoder().encode(slug), { status: 200 });
    },
  });

  const rawClient = {
    service: "docs.Docs",
    GetDoc: async (req, opts) => {
      const bytes = await transport.request("docs.Docs", "GetDoc", new TextEncoder().encode(req.slug), opts);
      return { slug: new TextDecoder().decode(bytes) };
    },
  };
  const proxied = createRpcProxy(rawClient, { registry });

  let curPath = "/docs/a";
  const win = {
    getPathname: () => curPath,
    getSearch: () => "",
    getState: () => null,
    navigate: (to) => {
      curPath = to;
    },
    addEventListener: () => {},
    removeEventListener: () => {},
  };

  const router = new Router(
    [
      {
        path: "/docs/:slug",
        factory: ({ slug }) => ({
          slug,
          rpcs: [{ method: "docs.Docs/GetDoc", params: { slug: ":slug" } }],
        }),
      },
    ],
    { windowAPI: win, rpc: { "docs.Docs": proxied }, staleTimeMs: 5000 },
  );

  await router.loadInitial();
  assert.deepEqual(store.getState(), { active: "a", loading: false });
  assert.equal(sendCount, 1);

  // Hovering /docs/b buffers silently: ZERO sendRpc flicker, ZERO overwrite of active="a"!
  await router.prefetch("/docs/b");
  assert.deepEqual(store.getState(), { active: "a", loading: false });
  assert.equal(sendCount, 1);

  // Hovering a 401 route triggers ZERO onUnauthorized or onError callbacks!
  await router.prefetch("/docs/secret");
  assert.equal(unauthorizedCount, 0);
  assert.equal(errorCount, 0);
  assert.deepEqual(store.getState(), { active: "a", loading: false });

  // Clicking /docs/b commits buffered "b" directly into the single-slot store!
  await router.navigate("/docs/b");
  assert.deepEqual(store.getState(), { active: "b", loading: false });
  assert.equal(sendCount, 1);

  // Navigating back to /docs/a replays cached "a" into the single-slot store with 0 network calls!
  await router.navigate("/docs/a");
  assert.deepEqual(store.getState(), { active: "a", loading: false });
  assert.equal(sendCount, 1);

  router.cleanup();
});

test("Router: hydrated entries replay on Back with staleTimeMs > 0, and cached commits wait until navigation commits", async () => {
  const registry = new StoreRegistry();
  class PostStore extends Store {
    constructor() {
      super({ post: null, extra: null });
      registry.register(this);
    }
    reduceRpc(state, ev) {
      if (!ev.result.ok) return state;
      if (ev.method === "GetPost") return { ...state, post: ev.result.value.slug };
      if (ev.method === "GetExtra") return { ...state, extra: ev.result.value.slug };
      return state;
    }
  }
  const store = new PostStore();

  let releaseSlowExtra;
  const netCalls = [];
  const raw = {
    service: "app.Posts",
    GetPost: async ({ slug }) => {
      netCalls.push(`GetPost:${slug}`);
      return { slug };
    },
    GetExtra: async ({ slug }) => {
      netCalls.push(`GetExtra:${slug}`);
      if (slug === "slow") {
        await new Promise((r) => {
          releaseSlowExtra = r;
        });
      }
      return { slug };
    },
  };
  const proxied = createRpcProxy(raw, { registry });

  let curPath = "/posts/1";
  const win = {
    getPathname: () => curPath,
    getSearch: () => "",
    getState: () => null,
    navigate: (to) => {
      curPath = to;
    },
    addEventListener: () => {},
    removeEventListener: () => {},
  };

  // 1. Server-hydrate /posts/1 before loadInitial()
  registry.hydrate([
    { method: "app.Posts/GetPost", request: { slug: "1" }, response: { slug: "1" } },
  ]);
  const router = new Router(
    [
      {
        path: "/posts/:slug",
        factory: ({ slug }) => ({
          slug,
          rpcs: [{ method: "app.Posts/GetPost", params: { slug: ":slug" } }],
        }),
      },
      {
        path: "/mixed/:slug",
        factory: ({ slug }) => ({
          slug,
          rpcs: [
            { method: "app.Posts/GetPost", params: { slug: ":slug" } },
            { method: "app.Posts/GetExtra", params: { slug: ":slug" } },
          ],
        }),
      },
    ],
    { windowAPI: win, rpc: { "app.Posts": proxied }, staleTimeMs: 10_000 },
  );

  await router.loadInitial();
  assert.equal(store.getState().post, "1");
  assert.deepEqual(netCalls, []);

  // Navigate to /posts/2 (overwrites single-slot store), then back to hydrated /posts/1
  await router.navigate("/posts/2");
  assert.equal(store.getState().post, "2");
  await router.navigate("/posts/1");
  assert.equal(store.getState().post, "1", "revisiting hydrated /posts/1 must replay into single-slot store");
  assert.deepEqual(netCalls, ["GetPost:2"]);

  // 2. Cached GetPost("slow") + slow uncached GetExtra("slow"): if cancelled before commit, active store stays "1"!
  await router.prefetch("/posts/slow");
  assert.equal(store.getState().post, "1");
  const pendingMixed = router.navigate("/mixed/slow");
  // While GetExtra("slow") is still pending, cached GetPost("slow") must NOT have overwritten store.post!
  assert.equal(store.getState().post, "1");
  // Supersede with /posts/2 before GetExtra("slow") resolves
  await router.navigate("/posts/2");
  assert.equal(store.getState().post, "2");
  releaseSlowExtra();
  await pendingMixed;
  assert.equal(store.getState().post, "2");

  router.cleanup();
});

test("StoreRegistry defers replay to microtask (safe for class fields), evicts superseded live RPCs, and stops after clearHydrated", async () => {
  const registry = new StoreRegistry();
  registry.hydrate([
    { method: "app.Account/GetMe", request: {}, response: { user: "alice" } },
    { method: "app.Admin/Stats", request: {}, response: { count: 42 } },
  ]);

  // Simulate generated Store calling registry.register(this) inside super() BEFORE subclass field initializers run
  class AutoRegisterStore extends Store {
    constructor(init) {
      super(init);
      registry.register(this);
    }
  }
  class LateStoreWithFields extends AutoRegisterStore {
    seen = new Set(); // initialized AFTER super() returns!
    reduceRpc(state, ev) {
      if (!ev.result.ok) return state;
      this.seen.add(ev.method);
      if (ev.method === "GetMe") return { ...state, user: ev.result.value.user };
      if (ev.method === "Stats") return { ...state, count: ev.result.value.count };
      return state;
    }
  }

  const late = new LateStoreWithFields({ user: null, count: 0 });
  await Promise.resolve(); // flush microtask
  assert.deepEqual(late.getState(), { user: "alice", count: 42 });
  assert.deepEqual([...late.seen], ["GetMe", "Stats"]);

  // A live GetMe RPC supersedes the initial hydrated GetMe entry so later stores do NOT replay stale alice!
  registry.dispatchRpc({
    service: "app.Account",
    method: "GetMe",
    fullMethod: "app.Account/GetMe",
    request: {},
    result: { ok: true, value: { user: "bob" } },
  });
  const afterLive = new LateStoreWithFields({ user: null, count: 0 });
  await Promise.resolve();
  assert.deepEqual(afterLive.getState(), { user: null, count: 42 });

  // After clearHydrated() (e.g. on soft navigation), newly registered stores receive no initial preloads
  registry.clearHydrated();
  const afterNav = new LateStoreWithFields({ user: null, count: 0 });
  await Promise.resolve();
  assert.deepEqual(afterNav.getState(), { user: null, count: 0 });
});

test("createRpcTransport forwards RequestInit options (keepalive, cache, mode) without leaking internal symbols", async () => {
  let seenInit;
  const transport = createRpcTransport({
    url: "/rpc",
    cache: "no-store",
    referrerPolicy: "no-referrer",
    fetch: async (_url, init) => {
      seenInit = init;
      return new Response(new Uint8Array([1, 2]), { status: 200 });
    },
  });

  await transport.request("app.Account", "Logout", new Uint8Array(), {
    keepalive: true,
    cache: "reload",
  });
  assert.equal(seenInit.keepalive, true);
  assert.equal(seenInit.cache, "reload");
  assert.equal(seenInit.referrerPolicy, "no-referrer");
  assert.equal(seenInit.method, "POST");
  assert.equal(Object.getOwnPropertySymbols(seenInit).length, 0);
});

test("per-call latestOnly, service-scoped Store filtering, and WS 4401 onUnauthorized", async () => {
  const registry = new StoreRegistry();
  const seen = [];
  class ScopedStore extends Store {
    reduceSendRpc(state, ev) {
      seen.push("send:" + ev.fullMethod);
      return state;
    }
    reduceRpc(state, ev) {
      if (ev.result.ok) {
        seen.push("ok:" + ev.fullMethod + ":" + ev.result.value);
        return { last: ev.result.value };
      }
      return state;
    }
  }
  // Unrelated service live + hydrated RPCs are ignored by service-scoped Store (passing proxied service object!)
  let resolveSlow;
  const tasksRpc = createRpcProxy(
    {
      service: "app.Tasks",
      Search: (req) =>
        req.q === "slow"
          ? new Promise((r) => {
              resolveSlow = () => r("slow");
            })
          : Promise.resolve(req.q),
    },
    { registry },
  );
  const accountRpc = createRpcProxy(
    { service: "app.Account", GetMe: async () => "alice" },
    { registry },
  );
  const store = registry.register(new ScopedStore({ last: "" }, tasksRpc));

  registry.hydrate([
    { method: "Account/GetMe", request: {}, response: "alice" },
    { method: "Tasks/Search", request: { q: "init" }, response: "init" },
  ]);
  await accountRpc.GetMe({});
  assert.equal(store.getState().last, "init");
  assert.deepEqual(seen, ["ok:Tasks/Search:init"]);

  // Per-call latestOnly drops stale slow response AND client/registry tracks loading via typed method/service refs!
  const pSlow = tasksRpc.Search({ q: "slow" }, { latestOnly: true });
  assert.equal(registry.isLoading(), true);
  assert.equal(registry.isLoading(tasksRpc), true);
  assert.equal(registry.isLoading(tasksRpc.Search), true);
  assert.equal(registry.isLoading(accountRpc), false);
  await tasksRpc.Search({ q: "fast" }, { latestOnly: true });
  assert.equal(registry.isLoading(tasksRpc.Search), true, "slow call still in flight");
  resolveSlow();
  await pSlow;
  assert.equal(store.getState().last, "fast");
  assert.equal(registry.isLoading(), false, "stale drop must decrement in-flight counter");

  // Manual caller cancellation clears loading and fires reduceCancelRpc
  let cancels = 0;
  class CancelStore extends Store {
    reduceCancelRpc(state) {
      cancels++;
      return state;
    }
  }
  const cStore = registry.register(new CancelStore({}, tasksRpc));
  const ac = new AbortController();
  const slowCancelRpc = createRpcProxy(
    {
      service: "app.Tasks",
      Wait: (_req, opts) =>
        new Promise((_res, rej) => {
          opts?.signal?.addEventListener("abort", () => rej(new Error("aborted")));
        }),
    },
    { registry },
  );
  const pCancel = slowCancelRpc.Wait({}, { signal: ac.signal });
  assert.equal(registry.isLoading(slowCancelRpc.Wait), true);
  ac.abort();
  await assert.rejects(() => pCancel);
  assert.equal(registry.isLoading(), false);
  assert.equal(cancels, 1);
  void cStore;

  // WebSocket 4401 close triggers onUnauthorized
  let unauthErr = null;
  class Close4401Ws {
    constructor() {
      this.listeners = new Map();
      queueMicrotask(() => {
        this.emit("open", {});
        this.emit("close", { code: 4401, reason: "expired", wasClean: true });
      });
    }
    addEventListener(type, fn) {
      this.listeners.set(type, fn);
    }
    emit(type, ev) {
      this.listeners.get(type)?.(ev);
    }
    send() {}
    close() {}
  }
  const ws = createRpcWebSocket({
    url: "ws://example/ws/test",
    encode: (x) => x,
    decode: (b) => b,
    WebSocket: Close4401Ws,
    onUnauthorized: (err) => {
      unauthErr = err;
    },
  });
  ws.connect();
  await new Promise((r) => setTimeout(r, 10));
  assert.equal(unauthErr?.code, "UNAUTHENTICATED");
  assert.equal(unauthErr?.message, "expired");
  assert.equal(ws.state(), "closed");
});
