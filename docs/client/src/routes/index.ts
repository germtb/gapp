import type { Route } from "@gapp/client";
import { client } from "../client";
import { createRouter, type AppRpcDeclaration } from "../generated/preload";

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
    rpcs: [{ method: "Docs/GetDoc", params: { slug: ":slug" } }],
  }),
};

export const router = createRouter<DocsRouteMeta>([homeRoute, docRoute], {
  client,
  // Docs content is embedded in the binary — cache fetched pages for instant revisits
  staleTimeMs: Infinity,
  // Tiny sidebar catalog embedded synchronously in <head> for frame-0 paint
  globalRpcs: [{ method: "Docs/ListDocs", preload: "inline" }],
});
