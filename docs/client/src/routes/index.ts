import { Router, type Route } from "@gapp/client";
import type { AppRpcDeclaration } from "../generated/preload";
import { docsStore } from "../rpc";

export type DocsRouteMeta =
  | { kind: "home"; rpcs?: AppRpcDeclaration[] }
  | { kind: "doc"; slug: string; rpcs?: AppRpcDeclaration[] };

export const homeRoute: Route<"/", DocsRouteMeta> = {
  path: "/",
  factory: () => ({ kind: "home" }),
};

export const docRoute: Route<"/docs/:slug", DocsRouteMeta> = {
  path: "/docs/:slug",
  factory: ({ slug }) => ({
    kind: "doc",
    slug,
    rpcs: [{ method: "docs.Docs/GetDoc", params: { slug: ":slug" } }],
  }),
};

export const router = new Router<DocsRouteMeta>([homeRoute, docRoute], {
  rpc: { "docs.Docs": docsStore.rpc },
  // Docs content is embedded in the binary — cache fetched pages for instant revisits
  staleTimeMs: Infinity,
  // Tiny sidebar catalog embedded synchronously in <head> for frame-0 paint
  globalRpcs: [{ method: "docs.Docs/ListDocs", preload: "inline" }],
});
