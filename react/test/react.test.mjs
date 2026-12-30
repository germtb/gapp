import test from "node:test";
import assert from "node:assert/strict";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { Router, Store } from "@gapp/client";
import {
  useStore,
  shallowEqual,
  useCurrentRoute,
  useIsNavigating,
  RouterProvider,
  Link,
  RouteView,
  useParams,
  useSearchParams,
  useIsActive,
} from "../dist/index.js";

test("shallowEqual compares primitives, arrays, and plain objects", () => {
  assert.equal(shallowEqual({ a: 1, b: "x" }, { a: 1, b: "x" }), true);
  assert.equal(shallowEqual({ a: 1, b: "x" }, { a: 1, b: "y" }), false);
  assert.equal(shallowEqual({ a: 1 }, { a: 1, b: 2 }), false);
  assert.equal(shallowEqual([1, 2, 3], [1, 2, 3]), true);
  assert.equal(shallowEqual([1, 2], [1, 2, 3]), false);
  assert.equal(shallowEqual(NaN, NaN), true);
  assert.equal(shallowEqual(null, {}), false);
});

test("useStore reads store state and selector closures", () => {
  class ItemStore extends Store {
    reduceAction(state, items) {
      return { items };
    }
  }
  const store = new ItemStore({
    items: [
      { id: "1", title: "one" },
      { id: "2", title: "two" },
    ],
  });

  function View({ id }) {
    const title = useStore(
      store,
      (s) => s.items.find((i) => i.id === id)?.title ?? "none",
    );
    return React.createElement("span", null, title);
  }

  assert.equal(renderToStaticMarkup(React.createElement(View, { id: "1" })), "<span>one</span>");
  assert.equal(renderToStaticMarkup(React.createElement(View, { id: "2" })), "<span>two</span>");

  store.dispatch([{ id: "2", title: "updated" }]);
  assert.equal(renderToStaticMarkup(React.createElement(View, { id: "2" })), "<span>updated</span>");
});

test("useCurrentRoute and useIsNavigating reflect route and pending state", async () => {
  let resolveRpc;
  const router = new Router(
    [
      { path: "/", factory: () => ({ title: "Home" }) },
      {
        path: "/next",
        factory: () => ({ title: "Next", rpcs: [{ method: "App/Load" }] }),
      },
    ],
    {
      rpc: {
        App: {
          Load: () => new Promise((r) => { resolveRpc = r; }),
        },
      },
    },
  );

  function Page() {
    const route = useCurrentRoute(router);
    const pending = useIsNavigating(router);
    return React.createElement(
      "div",
      null,
      `${route ? route.title : "404"}:${pending ? "loading" : "idle"}`,
    );
  }

  assert.equal(renderToStaticMarkup(React.createElement(Page)), "<div>Home:idle</div>");

  const nav = router.navigate("/next");
  assert.equal(renderToStaticMarkup(React.createElement(Page)), "<div>Home:loading</div>");

  resolveRpc();
  await nav;
  assert.equal(renderToStaticMarkup(React.createElement(Page)), "<div>Next:idle</div>");

  await router.navigate("/missing");
  assert.equal(renderToStaticMarkup(React.createElement(Page)), "<div>404:idle</div>");
  router.cleanup();
});

test("RouterProvider, Link, RouteView, useParams, useSearchParams, useIsActive", async () => {
  function DeckView() {
    const params = useParams();
    const [sp] = useSearchParams();
    const active = useIsActive("/decks");
    return React.createElement(
      "section",
      null,
      `${params.id}:${sp.getAll("school").join("+")}:${active}`,
      React.createElement(Link, { to: "/decks/edit/9", activeClassName: "on" }, "Edit"),
    );
  }

  const router = new Router([
    { path: "/", factory: () => ({ component: () => React.createElement("p", null, "home") }) },
    { path: "/decks/edit/:id", factory: () => ({ component: DeckView }) },
  ]);

  await router.navigate("/decks/edit/9?school=clockwork&school=voltaic");
  const html = renderToStaticMarkup(
    React.createElement(
      RouterProvider,
      { router },
      React.createElement(RouteView, { notFound: React.createElement("p", null, "nf") }),
    ),
  );
  assert.ok(html.includes("9:clockwork+voltaic:true"), html);
  assert.ok(html.includes('href="/decks/edit/9"'), html);
  assert.ok(html.includes('aria-current="page"'), html);
  assert.ok(html.includes('class="on"'), html);

  await router.navigate("/unknown");
  const nf = renderToStaticMarkup(
    React.createElement(
      RouterProvider,
      { router },
      React.createElement(RouteView, { notFound: React.createElement("p", null, "nf") }),
    ),
  );
  assert.equal(nf, "<p>nf</p>");
  router.cleanup();
});
