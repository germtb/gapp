import test from "node:test";
import assert from "node:assert/strict";
import {
  Router,
  Store,
  StoreRegistry,
  createRpcProxy,
  createRpcTransport,
  decodeAllPreloaded,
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

test("createRpcTransport sends POST /rpc/<Method>, supports methodInPath: false and timeoutMs", async () => {
  const seen = [];
  const origFetch = globalThis.fetch;
  globalThis.fetch = async (url, init) => {
    seen.push({ url, headers: init.headers, hasSignal: Boolean(init.signal) });
    return new Response(new Uint8Array([1, 2]));
  };
  try {
    await createRpcTransport({
      url: "/rpc",
      headers: () => ({ Authorization: "Bearer tok-1" }),
    }).request("app.Svc", "GetItems", new Uint8Array());
    await createRpcTransport({ url: "/rpc/auth", methodInPath: false, timeoutMs: 0 }).request("auth.Svc", "Login", new Uint8Array());

    assert.equal(seen[0].url, "/rpc/GetItems");
    assert.equal(seen[0].headers["X-Rpc-Method"], undefined);
    assert.equal(seen[0].headers["Authorization"], "Bearer tok-1");
    assert.equal(seen[0].hasSignal, true);
    assert.equal(seen[1].url, "/rpc/auth");
    assert.equal(seen[1].headers["X-Rpc-Method"], "Login");
    assert.equal(seen[1].hasSignal, false);
  } finally {
    globalThis.fetch = origFetch;
  }
});

test("decodeAllPreloaded decodes binary batch zero-copy and clears global", async () => {
  const decode = (bytes) => Buffer.from(bytes).toString("utf8");
  const buf = encodeBinaryBatch([
    { method: "Echo", req: "req", resp: "res" },
    { method: "Unknown", req: "", resp: "" },
  ]);

  globalThis.window = { __PRELOAD__: Promise.resolve(buf) };

  try {
    const out = await decodeAllPreloaded({ Echo: decode }, { Echo: decode });
    assert.deepEqual(out, [{ method: "Echo", request: "req", response: "res" }]);
    assert.equal(globalThis.window.__PRELOAD__, undefined);
  } finally {
    delete globalThis.window;
  }
});

test("decodeAllPreloaded fuzz: malformed/truncated binary batches never crash or OOM", async () => {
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
      const res = await decodeAllPreloaded({ A: decode }, { A: decode });
      assert.ok(Array.isArray(res));
    }
  } finally {
    console.warn = origWarn;
    delete globalThis.window;
  }
});
