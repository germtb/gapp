import { createCallbackSet } from "./callbackSet";
import type { RpcDeclaration } from "./preload";

type ExtractSegmentParams<S extends string> = S extends `:${infer Param}?`
  ? { [k in Param]?: string }
  : S extends `:${infer Param}`
    ? { [k in Param]: string }
    : {};

type ExtractParams<S extends string> = S extends `${infer Head}/${infer Rest}`
  ? ExtractSegmentParams<Head> & ExtractParams<Rest>
  : ExtractSegmentParams<S>;

type UrlArgs<Path extends string> = {} extends ExtractParams<Path>
  ? [
      params?: ExtractParams<Path>,
      queryParams?: Record<string, string | number | boolean>,
    ]
  : [
      params: ExtractParams<Path>,
      queryParams?: Record<string, string | number | boolean>,
    ];

export type Route<Path extends string, Metadata> = {
  factory: (
    props: ExtractParams<Path>,
    query: Record<string, string>,
  ) => Metadata;
  path: Path;
};

export type WindowAPI = {
  getPathname: () => string;
  getSearch?: () => string;
  navigate: (to: string, replace?: boolean) => void;
  addEventListener: (type: string, listener: () => void) => void;
  removeEventListener: (type: string, listener: () => void) => void;
};

export type NavigateOptions = {
  replace?: boolean;
};

export type RouterOptions = {
  windowAPI?: WindowAPI;
  rpc?: object;
  /** Keep the previous route rendered until the next route's RPCs settle (default: true when rpc is provided). */
  waitForRpcs?: boolean;
};

function defaultWindowAPI(): WindowAPI {
  if (typeof window !== "undefined") {
    return {
      getPathname: () => window.location.pathname,
      getSearch: () => window.location.search,
      navigate: (to: string, replace?: boolean) => {
        if (replace) {
          window.history.replaceState(null, "", to);
        } else {
          window.history.pushState(null, "", to);
        }
      },
      addEventListener: (type, listener) => window.addEventListener(type, listener),
      removeEventListener: (type, listener) =>
        window.removeEventListener(type, listener),
    };
  }
  let pathname = "/";
  let search = "";
  return {
    getPathname: () => pathname,
    getSearch: () => search,
    navigate: (to: string) => {
      const noHash = stripHash(to);
      const q = noHash.indexOf("?");
      if (q === -1) {
        pathname = noHash || "/";
        search = "";
      } else {
        pathname = noHash.slice(0, q) || "/";
        search = noHash.slice(q);
      }
    },
    addEventListener: () => {},
    removeEventListener: () => {},
  };
}

function stripHash(url: string): string {
  const h = url.indexOf("#");
  return h === -1 ? url : url.slice(0, h);
}

function splitUrl(url: string): { pathname: string; search: string } {
  const noHash = stripHash(url);
  const q = noHash.indexOf("?");
  if (q === -1) {
    return { pathname: noHash || "/", search: "" };
  }
  return { pathname: noHash.slice(0, q) || "/", search: noHash.slice(q) };
}

function parseQuery(search: string): Record<string, string> {
  const out: Record<string, string> = {};
  const raw = search.startsWith("?") ? search.slice(1) : search;
  if (!raw) return out;
  for (const part of raw.split("&")) {
    if (!part) continue;
    const eq = part.indexOf("=");
    if (eq === -1) continue;
    const k = safeDecode(part.slice(0, eq).replace(/\+/g, " "));
    const v = safeDecode(part.slice(eq + 1).replace(/\+/g, " "));
    out[k] = v;
  }
  return out;
}

function safeDecode(s: string): string {
  try {
    return decodeURIComponent(s);
  } catch {
    return s;
  }
}

function splitPattern(pattern: string): string[] {
  const trimmed = pattern.replace(/^\/+|\/+$/g, "");
  return trimmed === "" ? [] : trimmed.split("/");
}

function segmentRank(seg: string): number {
  if (!seg.startsWith(":")) return 3;
  return seg.endsWith("?") ? 1 : 2;
}

type CompiledRoute<Metadata> = {
  route: Route<any, Metadata>;
  parts: string[];
};

function compareRoutes<Metadata>(
  a: CompiledRoute<Metadata>,
  b: CompiledRoute<Metadata>,
): number {
  const n = Math.min(a.parts.length, b.parts.length);
  for (let i = 0; i < n; i++) {
    const diff = segmentRank(b.parts[i]!) - segmentRank(a.parts[i]!);
    if (diff !== 0) return diff;
  }
  if (a.parts.length !== b.parts.length) {
    return a.parts.length - b.parts.length;
  }
  return a.route.path < b.route.path ? -1 : a.route.path > b.route.path ? 1 : 0;
}

function matchPattern(
  patternParts: string[],
  pathParts: string[],
): Record<string, string | undefined> | null {
  const params: Record<string, string | undefined> = {};
  let pi = 0;

  for (const pp of patternParts) {
    if (pp.startsWith(":")) {
      const optional = pp.endsWith("?");
      const name = optional ? pp.slice(1, -1) : pp.slice(1);
      if (pi < pathParts.length) {
        params[name] = safeDecode(pathParts[pi]!);
        pi++;
      } else if (!optional) {
        return null;
      } else {
        params[name] = undefined;
      }
    } else {
      if (pi >= pathParts.length || pathParts[pi] !== pp) {
        return null;
      }
      pi++;
    }
  }

  return pi === pathParts.length ? params : null;
}

const PARAM_TOKEN_RE = /:([a-zA-Z_][a-zA-Z0-9_]*)/g;

function substituteRpcParams(
  rpcParams: Record<string, string> | undefined,
  routeParams: Record<string, string | undefined>,
  queryParams: Record<string, string>,
): Record<string, string> | null {
  if (!rpcParams) return {};
  const out: Record<string, string> = {};
  for (const [key, tmpl] of Object.entries(rpcParams)) {
    if (tmpl.startsWith("?")) {
      const optional = tmpl.endsWith("?");
      const qKey = optional ? tmpl.slice(1, -1) : tmpl.slice(1);
      const val = queryParams[qKey];
      if (val === undefined || val === "") {
        if (optional) continue;
        return null;
      }
      out[key] = val;
      continue;
    }

    let missing = false;
    const replaced = tmpl.replace(PARAM_TOKEN_RE, (tok, name: string) => {
      const val = routeParams[name];
      if (val === undefined) {
        missing = true;
        return tok;
      }
      return val;
    });
    if (missing) return null;
    out[key] = replaced;
  }
  return out;
}

function isWindowAPI(opt: RouterOptions | WindowAPI): opt is WindowAPI {
  return typeof (opt as WindowAPI).getPathname === "function";
}

export class Router<Metadata> {
  private windowAPI: WindowAPI;
  private rpc?: Record<string, (req: any) => unknown>;
  private waitForRpcs: boolean;
  private compiled: CompiledRoute<Metadata>[];
  private registered: Set<Route<any, Metadata>>;
  private subscribers = createCallbackSet<Metadata | null>();
  private currentUrl: string;
  private currentQuery: Record<string, string>;
  private currentSnapshot: Metadata | null;
  private pending = false;
  private navSeq = 0;

  constructor(
    routes: Route<any, Metadata>[],
    options?: RouterOptions | WindowAPI,
  ) {
    if (routes.length === 0) {
      throw new Error("At least one route is required.");
    }

    if (options && isWindowAPI(options)) {
      this.windowAPI = options;
      this.waitForRpcs = false;
    } else {
      this.windowAPI = options?.windowAPI ?? defaultWindowAPI();
      this.rpc = options?.rpc as
        | Record<string, (req: any) => unknown>
        | undefined;
      this.waitForRpcs = options?.waitForRpcs ?? Boolean(this.rpc);
    }

    this.registered = new Set(routes);
    this.compiled = routes
      .map((route) => ({ route, parts: splitPattern(route.path) }))
      .sort(compareRoutes);

    this.currentUrl = this.readWindowUrl();
    const initial = this.matchFull(this.currentUrl);
    this.currentQuery = initial.query;
    this.currentSnapshot = initial.metadata;
    this.windowAPI.addEventListener("popstate", this.onPopstate);
  }

  cleanup(): void {
    this.navSeq++;
    this.pending = false;
    this.windowAPI.removeEventListener("popstate", this.onPopstate);
    this.subscribers.clear();
  }

  private readWindowUrl(): string {
    const pathname = this.windowAPI.getPathname();
    const search = this.windowAPI.getSearch?.() ?? "";
    return pathname + search;
  }

  private onPopstate = (): void => {
    void this.transitionTo(this.readWindowUrl(), false, false);
  };

  private transitionTo(
    to: string,
    pushHistory: boolean,
    replace: boolean,
  ): Promise<void> {
    const seq = ++this.navSeq;
    const targetUrl = stripHash(to) || "/";
    const match = this.matchFull(targetUrl);
    const promises = match.metadata
      ? this.startRouteRpcs(match.metadata, match.params, match.query)
      : [];

    const commit = () => {
      if (pushHistory) {
        this.windowAPI.navigate(to, replace);
      }
      this.currentUrl = this.readWindowUrl();
      this.currentQuery = match.query;
      this.currentSnapshot = match.metadata;
      this.pending = false;
      this.subscribers.call(this.currentSnapshot);
    };

    if (!this.waitForRpcs || promises.length === 0) {
      commit();
      return Promise.resolve();
    }

    this.pending = true;
    this.subscribers.call(this.currentSnapshot);

    return Promise.allSettled(promises).then(() => {
      if (seq !== this.navSeq) return;
      commit();
    });
  }

  private startRouteRpcs(
    metadata: Metadata,
    routeParams: Record<string, string | undefined>,
    queryParams: Record<string, string>,
  ): Promise<unknown>[] {
    if (!this.rpc || !metadata || typeof metadata !== "object") return [];
    const rpcs = (metadata as { rpcs?: RpcDeclaration[] }).rpcs;
    if (!Array.isArray(rpcs) || rpcs.length === 0) return [];

    const promises: Promise<unknown>[] = [];
    for (const decl of rpcs) {
      const fn = this.rpc[decl.method];
      if (typeof fn !== "function") continue;
      const req = substituteRpcParams(decl.params, routeParams, queryParams);
      if (req === null) continue;
      promises.push(Promise.resolve(fn(req)).catch(() => {}));
    }
    return promises;
  }

  url<Path extends string>(
    route: Route<Path, any>,
    ...args: UrlArgs<Path>
  ): string {
    if (!this.registered.has(route)) {
      throw new Error("Route not registered in the router");
    }

    const [params, queryParams] = args;
    const parts = splitPattern(route.path);
    const urlParts: string[] = [];

    for (const part of parts) {
      if (part.startsWith(":")) {
        const optional = part.endsWith("?");
        const name = optional ? part.slice(1, -1) : part.slice(1);
        const value = params?.[name as keyof typeof params];
        if (value === undefined || value === "") {
          if (optional) break;
          throw new Error(
            `Missing required parameter '${name}' for route '${route.path}'`,
          );
        }
        urlParts.push(encodeURIComponent(String(value)));
      } else {
        urlParts.push(part);
      }
    }

    const baseUrl = "/" + urlParts.join("/");
    if (queryParams && Object.keys(queryParams).length > 0) {
      const qs = Object.entries(queryParams)
        .map(
          ([k, v]) => `${encodeURIComponent(k)}=${encodeURIComponent(String(v))}`,
        )
        .join("&");
      return `${baseUrl}?${qs}`;
    }
    return baseUrl;
  }

  subscribe = (callback: (metadata: Metadata | null) => void): (() => void) => {
    return this.subscribers.add(callback);
  };

  isNavigating = (): boolean => this.pending;

  current = (): Metadata | null => {
    if (!this.pending) {
      const fullUrl = this.readWindowUrl();
      if (fullUrl !== this.currentUrl) {
        this.currentUrl = fullUrl;
        const m = this.matchFull(fullUrl);
        this.currentQuery = m.query;
        this.currentSnapshot = m.metadata;
      }
    }
    return this.currentSnapshot;
  };

  query = (): Record<string, string> => {
    this.current();
    return this.currentQuery;
  };

  path(): string {
    return this.windowAPI.getPathname();
  }

  navigate(to: string, options?: NavigateOptions): Promise<void> {
    return this.transitionTo(to, true, options?.replace ?? false);
  }

  find(url: string): Metadata | null {
    return this.matchFull(url).metadata;
  }

  private matchFull(url: string): {
    metadata: Metadata | null;
    params: Record<string, string | undefined>;
    query: Record<string, string>;
  } {
    const { pathname, search } = splitUrl(url);
    const query = parseQuery(search);
    const pathParts = splitPattern(pathname);
    for (const entry of this.compiled) {
      const params = matchPattern(entry.parts, pathParts);
      if (params !== null) {
        return {
          metadata: entry.route.factory(params, query),
          params,
          query,
        };
      }
    }
    return { metadata: null, params: {}, query };
  }
}
