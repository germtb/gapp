import { createCallbackSet } from "./callbackSet";
import type { RpcDeclaration } from "./preload";
import type { StoreRegistry } from "./registry";
import { canonicalRpcKey, matchesRpcMethod } from "./rpcKey";
import {
  GAPP_CALL_INTERNAL,
  GAPP_COMMIT_RESULT,
  GAPP_REGISTRY,
} from "./rpcProxy";

type ExtractSegmentParams<S extends string> = S extends `:${infer Param}?`
  ? { [k in Param]?: string }
  : S extends `:${infer Param}`
    ? { [k in Param]: string }
    : {};

type ExtractParams<S extends string> = S extends `${infer Head}/${infer Rest}`
  ? ExtractSegmentParams<Head> & ExtractParams<Rest>
  : ExtractSegmentParams<S>;

export type QueryParamValue = string | number | boolean | string[];

type UrlArgs<Path extends string> = {} extends ExtractParams<Path>
  ? [
      params?: ExtractParams<Path>,
      queryParams?: Record<string, QueryParamValue>,
    ]
  : [
      params: ExtractParams<Path>,
      queryParams?: Record<string, QueryParamValue>,
    ];

export type Route<Path extends string, Metadata> = {
  factory: (
    props: ExtractParams<Path>,
    query: Record<string, string>,
  ) => Metadata;
  path: Path;
};

export type LocationSnapshot = {
  readonly pathname: string;
  readonly search: string;
  readonly hash: string;
  readonly key: string;
  readonly state: unknown;
  readonly params: Record<string, string | undefined>;
  readonly query: URLSearchParams;
};

export type SearchParamPatch = Record<
  string,
  string | number | boolean | string[] | null | undefined
>;

export type SearchParamUpdater =
  | SearchParamPatch
  | ((params: URLSearchParams) => void);

export type UpdateSearchParamsOptions = {
  /** Replace current history entry instead of pushing (default: true). */
  replace?: boolean;
  /** Preserve current history entry state across query-only updates (default: true). */
  preserveState?: boolean;
};

export type WindowAPI = {
  getPathname: () => string;
  getSearch?: () => string;
  getHash?: () => string;
  getState?: () => unknown;
  navigate: (to: string, replace?: boolean, state?: unknown) => void;
  go?: (delta: number) => void;
  addEventListener: (type: string, listener: () => void) => void;
  removeEventListener: (type: string, listener: () => void) => void;
};

export type NavigateOptions = {
  replace?: boolean;
  state?: unknown;
};

export type RouterOptions = {
  windowAPI?: WindowAPI;
  /** Single RPC client or map of `{ [serviceName]: client }` for multi-service apps. */
  rpc?: object | Record<string, object>;
  /** App-wide RPCs loaded once and preserved across route navigations (e.g. inline `GetMe`). */
  globalRpcs?: RpcDeclaration[];
  /** Optional StoreRegistry for hydration deduplication (auto-detected from proxied `rpc` clients if omitted). */
  registry?: StoreRegistry;
  /** Keep the previous route rendered until the next route's RPCs settle (default: true when rpc is provided). */
  waitForRpcs?: boolean;
  /** Default client-side freshness window in ms for route RPCs across navigations (default: 0). */
  staleTimeMs?: number;
  /** Freshness window in ms for speculative `router.prefetch()` results (default: 15000). */
  prefetchTtlMs?: number;
  onRpcError?: (error: Error, decl: RpcDeclaration) => void;
};

type WrappedHistoryState = {
  __gapp: true;
  key: string;
  state: unknown;
};

let keyCounter = 0;
function nextHistoryKey(): string {
  keyCounter += 1;
  return `g${Date.now().toString(36)}_${keyCounter.toString(36)}`;
}

function isWrappedState(v: unknown): v is WrappedHistoryState {
  return (
    typeof v === "object" &&
    v !== null &&
    (v as WrappedHistoryState).__gapp === true &&
    typeof (v as WrappedHistoryState).key === "string"
  );
}

function wrapState(key: string, state: unknown): WrappedHistoryState {
  return { __gapp: true, key, state };
}

function unwrapState(
  raw: unknown,
  fallbackKey: string,
): { key: string; state: unknown } {
  if (isWrappedState(raw)) {
    return { key: raw.key, state: raw.state };
  }
  return { key: fallbackKey, state: raw ?? undefined };
}

function splitUrl(url: string): {
  pathname: string;
  search: string;
  hash: string;
} {
  let rest = url;
  let hash = "";
  const h = rest.indexOf("#");
  if (h !== -1) {
    hash = rest.slice(h);
    rest = rest.slice(0, h);
  }
  let search = "";
  const q = rest.indexOf("?");
  if (q !== -1) {
    search = rest.slice(q);
    rest = rest.slice(0, q);
  }
  return { pathname: rest || "/", search, hash };
}

function defaultWindowAPI(): WindowAPI {
  if (typeof window !== "undefined") {
    return {
      getPathname: () => window.location.pathname,
      getSearch: () => window.location.search,
      getHash: () => window.location.hash,
      getState: () => window.history.state,
      navigate: (to: string, replace?: boolean, state?: unknown) => {
        if (replace) {
          window.history.replaceState(state ?? null, "", to);
        } else {
          window.history.pushState(state ?? null, "", to);
        }
      },
      go: (delta: number) => window.history.go(delta),
      addEventListener: (type, listener) => window.addEventListener(type, listener),
      removeEventListener: (type, listener) =>
        window.removeEventListener(type, listener),
    };
  }

  // Complete in-memory history stack for Node tests / SSR
  type Entry = { pathname: string; search: string; hash: string; state: unknown };
  const entries: Entry[] = [
    { pathname: "/", search: "", hash: "", state: null },
  ];
  let idx = 0;
  const listeners = new Set<() => void>();

  return {
    getPathname: () => entries[idx]!.pathname,
    getSearch: () => entries[idx]!.search,
    getHash: () => entries[idx]!.hash,
    getState: () => entries[idx]!.state,
    navigate: (to: string, replace?: boolean, state?: unknown) => {
      const parsed = splitUrl(to);
      const entry: Entry = { ...parsed, state: state ?? null };
      if (replace) {
        entries[idx] = entry;
      } else {
        entries.splice(idx + 1);
        entries.push(entry);
        idx = entries.length - 1;
      }
    },
    go: (delta: number) => {
      const next = idx + delta;
      if (next < 0 || next >= entries.length) return;
      idx = next;
      for (const fn of Array.from(listeners)) fn();
    },
    addEventListener: (type, listener) => {
      if (type === "popstate") listeners.add(listener);
    },
    removeEventListener: (type, listener) => {
      if (type === "popstate") listeners.delete(listener);
    },
  };
}

function queryToRecord(params: URLSearchParams): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [k, v] of params.entries()) {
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
  searchParams: URLSearchParams,
): Record<string, string> | null {
  if (!rpcParams) return {};
  const out: Record<string, string> = {};
  for (const [key, tmpl] of Object.entries(rpcParams)) {
    if (tmpl.startsWith("?")) {
      const optional = tmpl.endsWith("?");
      const qKey = optional ? tmpl.slice(1, -1) : tmpl.slice(1);
      const val = searchParams.get(qKey);
      if (val === null || val === "") {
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

function detectRegistry(rpc?: Record<string, any>): StoreRegistry | undefined {
  if (!rpc) return undefined;
  const direct = (rpc as Record<PropertyKey, any>)[GAPP_REGISTRY];
  if (direct) return direct as StoreRegistry;
  for (const val of Object.values(rpc)) {
    if (val && typeof val === "object") {
      const reg = (val as Record<PropertyKey, any>)[GAPP_REGISTRY];
      if (reg) return reg as StoreRegistry;
    }
  }
  return undefined;
}

const MAX_CACHED_RPC_KEYS = 256;

type CachedRpc = {
  expiresAt: number;
  /** Replays the buffered response into StoreRegistry when navigation commits. */
  commit?: () => void;
};

type InFlightRpc = {
  abort: AbortController;
  promise: Promise<unknown>;
  invalidated: boolean;
  global: boolean;
  prefetch: boolean;
};

export class Router<Metadata> {
  private windowAPI: WindowAPI;
  private rpc?: Record<string, any>;
  private globalRpcs: RpcDeclaration[];
  private registry?: StoreRegistry;
  private waitForRpcs: boolean;
  private staleTimeMs: number;
  private prefetchTtlMs: number;
  private onRpcError?: (error: Error, decl: RpcDeclaration) => void;
  private compiled: CompiledRoute<Metadata>[];
  private registered: Set<Route<any, Metadata>>;
  private subscribers = createCallbackSet<Metadata | null>();

  private currentUrl: string;
  private currentLocation: LocationSnapshot;
  private currentSnapshot: Metadata | null;
  private activeRoutePattern: string | null;
  private completedGlobalKeys = new Set<string>();
  private completedRpcKeys = new Set<string>();
  private completedOnceKeys = new Set<string>();
  private cachedRpcs = new Map<string, CachedRpc>();
  private inFlightRpcs = new Map<string, InFlightRpc>();
  private pending = false;
  private navSeq = 0;

  constructor(
    routes: Route<any, Metadata>[],
    options?: RouterOptions,
  ) {
    if (routes.length === 0) {
      throw new Error("At least one route is required.");
    }

    this.windowAPI = options?.windowAPI ?? defaultWindowAPI();
    this.rpc = options?.rpc as Record<string, any> | undefined;
    this.globalRpcs = options?.globalRpcs ?? [];
    this.registry = options?.registry ?? detectRegistry(this.rpc);
    this.waitForRpcs = options?.waitForRpcs ?? Boolean(this.rpc);
    this.staleTimeMs = options?.staleTimeMs ?? 0;
    this.prefetchTtlMs = options?.prefetchTtlMs ?? 15_000;
    this.onRpcError = options?.onRpcError;

    this.registered = new Set(routes);
    this.compiled = routes
      .map((route) => ({ route, parts: splitPattern(route.path) }))
      .sort(compareRoutes);

    const { pathname, search, hash } = this.readWindowParts();
    this.currentUrl = pathname + search + hash;
    const rawState = this.windowAPI.getState?.();
    const { key, state } = unwrapState(rawState, nextHistoryKey());
    if (!isWrappedState(rawState)) {
      // Persist initial history entry identity so Back restores the exact same key
      this.windowAPI.navigate(this.currentUrl, true, wrapState(key, state));
    }

    const initial = this.matchFull(this.currentUrl);
    this.currentSnapshot = initial.metadata;
    this.activeRoutePattern = initial.pattern;
    this.currentLocation = {
      pathname,
      search,
      hash,
      key,
      state,
      params: initial.params,
      query: initial.searchParams,
    };

    this.windowAPI.addEventListener("popstate", this.onPopstate);
  }

  cleanup(): void {
    this.navSeq++;
    for (const entry of this.inFlightRpcs.values()) {
      entry.abort.abort();
    }
    this.inFlightRpcs.clear();
    this.pending = false;
    this.windowAPI.removeEventListener("popstate", this.onPopstate);
    this.subscribers.clear();
  }

  private readWindowParts(): {
    pathname: string;
    search: string;
    hash: string;
  } {
    return {
      pathname: this.windowAPI.getPathname(),
      search: this.windowAPI.getSearch?.() ?? "",
      hash: this.windowAPI.getHash?.() ?? "",
    };
  }

  private onPopstate = (): void => {
    const { pathname, search, hash } = this.readWindowParts();
    const { key, state } = unwrapState(
      this.windowAPI.getState?.(),
      nextHistoryKey(),
    );
    void this.transitionTo(pathname + search + hash, false, false, state, key, false);
  };

  private computeKeys(
    rpcs: RpcDeclaration[] | undefined,
    routeParams: Record<string, string | undefined>,
    searchParams: URLSearchParams,
  ): Set<string> {
    const keys = new Set<string>();
    if (!Array.isArray(rpcs)) return keys;
    for (const decl of rpcs) {
      const req = substituteRpcParams(decl.params, routeParams, searchParams);
      if (req !== null) {
        keys.add(canonicalRpcKey(decl.method, req));
      }
    }
    return keys;
  }

  private transitionTo(
    to: string,
    pushHistory: boolean,
    replace: boolean,
    nextState: unknown,
    explicitKey: string | null,
    forceRevalidate: boolean,
  ): Promise<void> {
    const seq = ++this.navSeq;

    const targetParts = splitUrl(to);
    const targetUrl =
      targetParts.pathname + targetParts.search + targetParts.hash;
    const match = this.matchFull(targetUrl);

    const sameRoute =
      !forceRevalidate &&
      match.pattern !== null &&
      match.pattern === this.activeRoutePattern;

    const routeRpcs =
      match.metadata && typeof match.metadata === "object"
        ? (match.metadata as { rpcs?: RpcDeclaration[] }).rpcs
        : undefined;
    const nextGlobalKeys = this.computeKeys(
      this.globalRpcs,
      match.params,
      match.searchParams,
    );
    const nextRouteKeys = this.computeKeys(
      routeRpcs,
      match.params,
      match.searchParams,
    );

    // Abort obsolete in-flight RPCs; preserve surviving global RPCs and matching prefetches!
    for (const [key, entry] of Array.from(this.inFlightRpcs.entries())) {
      const keep = entry.global
        ? !forceRevalidate && nextGlobalKeys.has(key)
        : !forceRevalidate &&
          nextRouteKeys.has(key) &&
          (sameRoute || entry.prefetch);
      if (!keep) {
        entry.invalidated = true;
        entry.abort.abort();
        this.inFlightRpcs.delete(key);
      }
    }

    if (forceRevalidate) {
      this.completedGlobalKeys.clear();
    } else {
      for (const k of Array.from(this.completedGlobalKeys)) {
        if (!nextGlobalKeys.has(k)) this.completedGlobalKeys.delete(k);
      }
      // Promote any frame-0 hydrated global RPCs before route change clears hydrated set
      for (const decl of this.globalRpcs) {
        const req = substituteRpcParams(decl.params, match.params, match.searchParams);
        if (req !== null && this.registry?.consumeHydrated(decl.method, req)) {
          this.completedGlobalKeys.add(canonicalRpcKey(decl.method, req));
        }
      }
    }

    if (!sameRoute || forceRevalidate) {
      this.completedRpcKeys.clear();
      this.registry?.clearHydrated();
    } else {
      for (const k of Array.from(this.completedRpcKeys)) {
        if (!nextRouteKeys.has(k)) this.completedRpcKeys.delete(k);
      }
    }

    const deferredCommits: Array<() => void> = [];
    const promises =
      match.metadata !== null || this.globalRpcs.length > 0
        ? this.startRouteRpcs(
            routeRpcs,
            match.params,
            match.searchParams,
            sameRoute,
            forceRevalidate,
            deferredCommits,
          )
        : [];

    const entryKey =
      explicitKey ?? (replace ? this.currentLocation.key : nextHistoryKey());

    const commit = () => {
      for (const fn of deferredCommits) {
        fn();
      }
      if (pushHistory) {
        this.windowAPI.navigate(to, replace, wrapState(entryKey, nextState));
        // Initial server-preload hydration phase ends once any navigation commits;
        // surviving dependencies were already promoted into completedRpcKeys.
        this.registry?.clearHydrated();
      }
      const parts = pushHistory ? this.readWindowParts() : targetParts;
      this.currentUrl = parts.pathname + parts.search + parts.hash;
      this.currentSnapshot = match.metadata;
      this.activeRoutePattern = match.pattern;
      this.currentLocation = {
        pathname: parts.pathname,
        search: parts.search,
        hash: parts.hash,
        key: entryKey,
        state: nextState,
        params: match.params,
        query: match.searchParams,
      };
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

  private resolveRpcTarget(
    fullMethod: string,
  ): { target: Record<string, any>; methodName: string } | null {
    if (!this.rpc) return null;
    const slash = fullMethod.lastIndexOf("/");
    if (slash === -1) return null;
    const svc = fullMethod.slice(0, slash);
    const methodName = fullMethod.slice(slash + 1);
    const svcClient = this.rpc[svc];
    if (svcClient && typeof svcClient[methodName] === "function") {
      return { target: svcClient, methodName };
    }
    return null;
  }

  private recordCache(key: string, ttlMs: number, commit?: () => void): void {
    if (ttlMs <= 0) return;
    const expiresAt = ttlMs === Infinity ? Infinity : Date.now() + ttlMs;
    this.cachedRpcs.delete(key);
    this.cachedRpcs.set(key, { expiresAt, commit });
    if (this.cachedRpcs.size > MAX_CACHED_RPC_KEYS) {
      const oldest = this.cachedRpcs.keys().next().value;
      if (oldest !== undefined) this.cachedRpcs.delete(oldest);
    }
  }

  private getFreshCache(key: string): CachedRpc | null {
    const entry = this.cachedRpcs.get(key);
    if (!entry) return null;
    if (entry.expiresAt !== Infinity && Date.now() >= entry.expiresAt) {
      this.cachedRpcs.delete(key);
      return null;
    }
    return entry;
  }

  private isDependencySatisfied(
    decl: RpcDeclaration,
    req: Record<string, string>,
    key: string,
    isGlobal: boolean,
  ): boolean {
    if (decl.once && this.completedOnceKeys.has(key)) return true;
    const bucket = isGlobal ? this.completedGlobalKeys : this.completedRpcKeys;
    if (bucket.has(key)) return true;
    const hydrated = this.registry?.consumeHydratedEvent(decl.method, req);
    if (hydrated !== undefined) {
      bucket.add(key);
      if (decl.once) this.completedOnceKeys.add(key);
      const ttl = decl.staleTimeMs ?? this.staleTimeMs;
      if (!isGlobal && ttl > 0) {
        this.recordCache(key, ttl, () => this.registry?.dispatchRpc(hydrated));
      }
      return true;
    }
    if (decl.once && this.registry?.wasDispatched(decl.method, req)) {
      bucket.add(key);
      this.completedOnceKeys.add(key);
      return true;
    }
    return false;
  }

  private invokeRouteRpc(
    decl: RpcDeclaration,
    req: Record<string, string>,
    key: string,
    isGlobal: boolean,
    isPrefetch: boolean,
  ): Promise<unknown> | null {
    const resolved = this.resolveRpcTarget(decl.method);
    if (!resolved) return null;

    const abort = new AbortController();
    const entry: InFlightRpc = {
      abort,
      promise: Promise.resolve(),
      invalidated: false,
      global: isGlobal,
      prefetch: isPrefetch,
    };
    const internalCall = (resolved.target as Record<PropertyKey, any>)[
      GAPP_CALL_INTERNAL
    ];
    const commitResult = (resolved.target as Record<PropertyKey, any>)[
      GAPP_COMMIT_RESULT
    ] as
      | ((method: string, request: unknown, result: { ok: true; value: unknown } | { ok: false; error: Error }) => void)
      | undefined;

    const rawPromise =
      typeof internalCall === "function"
        ? internalCall(resolved.methodName, req, {
            signal: abort.signal,
            suppressStale: true,
            staleKey: key,
            buffer: isPrefetch,
          })
        : Promise.resolve(resolved.target[resolved.methodName](req));

    const tracked = Promise.resolve(rawPromise)
      .then((val) => {
        if (!entry.invalidated && !abort.signal.aborted) {
          const ttl = decl.staleTimeMs ?? this.staleTimeMs;
          const replay = commitResult
            ? () => commitResult(resolved.methodName, req, { ok: true, value: val })
            : undefined;
          if (entry.prefetch) {
            // Keep buffered — do NOT dispatch to stores until the user actually navigates!
            this.recordCache(key, Math.max(ttl, this.prefetchTtlMs), replay);
          } else {
            // If this started as a buffered prefetch and got promoted on click, dispatch now!
            if (isPrefetch) {
              replay?.();
            }
            (isGlobal ? this.completedGlobalKeys : this.completedRpcKeys).add(key);
            if (decl.once) {
              this.completedOnceKeys.add(key);
            }
            if (!isGlobal && ttl > 0) {
              this.recordCache(key, ttl, replay);
            }
          }
        }
        return val;
      })
      .catch((err) => {
        if (!entry.prefetch && !entry.invalidated && !abort.signal.aborted) {
          const error = err instanceof Error ? err : new Error(String(err));
          if (isPrefetch) {
            commitResult?.(resolved.methodName, req, { ok: false, error });
          }
          this.onRpcError?.(error, decl);
        }
      })
      .finally(() => {
        if (this.inFlightRpcs.get(key) === entry) {
          this.inFlightRpcs.delete(key);
        }
      });

    entry.promise = tracked;
    this.inFlightRpcs.set(key, entry);
    return tracked;
  }

  private startRouteRpcs(
    routeRpcs: RpcDeclaration[] | undefined,
    routeParams: Record<string, string | undefined>,
    searchParams: URLSearchParams,
    sameRoute: boolean,
    forceRevalidate: boolean,
    deferredCommits: Array<() => void>,
  ): Promise<unknown>[] {
    if (!this.rpc) return [];
    const items: Array<{ decl: RpcDeclaration; global: boolean }> = [];
    for (const decl of this.globalRpcs) items.push({ decl, global: true });
    if (Array.isArray(routeRpcs)) {
      for (const decl of routeRpcs) items.push({ decl, global: false });
    }
    if (items.length === 0) return [];

    const promises: Promise<unknown>[] = [];
    for (const { decl, global: isGlobal } of items) {
      const req = substituteRpcParams(decl.params, routeParams, searchParams);
      if (req === null) continue;
      const key = canonicalRpcKey(decl.method, req);

      if (decl.once && this.isDependencySatisfied(decl, req, key, isGlobal)) {
        continue;
      }

      if (!forceRevalidate) {
        const existing = this.inFlightRpcs.get(key);
        if (
          existing &&
          !existing.invalidated &&
          (isGlobal || sameRoute || existing.prefetch)
        ) {
          existing.prefetch = false;
          promises.push(existing.promise);
          continue;
        }
        if (!isGlobal) {
          const cached = this.getFreshCache(key);
          if (cached) {
            const ttl = decl.staleTimeMs ?? this.staleTimeMs;
            // Defer replay until commit() so cancelled navigations never mutate the active store
            deferredCommits.push(() => {
              cached.commit?.();
              this.completedRpcKeys.add(key);
              if (ttl <= 0) {
                this.cachedRpcs.delete(key);
              }
            });
            continue;
          }
        }
        if ((isGlobal || sameRoute) && this.isDependencySatisfied(decl, req, key, isGlobal)) {
          continue;
        }
      }

      const p = this.invokeRouteRpc(decl, req, key, isGlobal, false);
      if (p) promises.push(p);
    }
    return promises;
  }

  /** Speculatively prefetches route RPCs for `to` into a quiet buffer (dispatched only when navigation commits). */
  prefetch(to: string): Promise<void> {
    if (!this.rpc) return Promise.resolve();
    const parts = splitUrl(to);
    const targetUrl = parts.pathname + parts.search + parts.hash;
    if (targetUrl === this.currentUrl) return Promise.resolve();

    const match = this.matchFull(targetUrl);
    const routeRpcs =
      match.metadata && typeof match.metadata === "object"
        ? (match.metadata as { rpcs?: RpcDeclaration[] }).rpcs
        : undefined;
    if (!Array.isArray(routeRpcs) || routeRpcs.length === 0) {
      return Promise.resolve();
    }

    const promises: Promise<unknown>[] = [];
    for (const decl of routeRpcs) {
      const req = substituteRpcParams(decl.params, match.params, match.searchParams);
      if (req === null) continue;
      const key = canonicalRpcKey(decl.method, req);
      if (
        this.completedRpcKeys.has(key) ||
        this.getFreshCache(key) !== null ||
        this.inFlightRpcs.has(key)
      ) {
        continue;
      }
      const p = this.invokeRouteRpc(decl, req, key, false, true);
      if (p) promises.push(p);
    }
    return promises.length > 0 ? Promise.allSettled(promises).then(() => {}) : Promise.resolve();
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
      const sp = new URLSearchParams();
      for (const [k, v] of Object.entries(queryParams)) {
        if (Array.isArray(v)) {
          for (const item of v) sp.append(k, String(item));
        } else {
          sp.set(k, String(v));
        }
      }
      const qs = sp.toString();
      return qs ? `${baseUrl}?${qs}` : baseUrl;
    }
    return baseUrl;
  }

  subscribe = (callback: (metadata: Metadata | null) => void): (() => void) => {
    return this.subscribers.add(callback);
  };

  isNavigating = (): boolean => this.pending;

  private syncExternalUrlIfIdle(): void {
    if (this.pending) return;
    const parts = this.readWindowParts();
    const fullUrl = parts.pathname + parts.search + parts.hash;
    if (fullUrl !== this.currentUrl) {
      this.currentUrl = fullUrl;
      const m = this.matchFull(fullUrl);
      const { key, state } = unwrapState(
        this.windowAPI.getState?.(),
        this.currentLocation.key,
      );
      this.currentSnapshot = m.metadata;
      this.activeRoutePattern = m.pattern;
      this.currentLocation = {
        pathname: parts.pathname,
        search: parts.search,
        hash: parts.hash,
        key,
        state,
        params: m.params,
        query: m.searchParams,
      };
    }
  }

  current = (): Metadata | null => {
    this.syncExternalUrlIfIdle();
    return this.currentSnapshot;
  };

  location = (): LocationSnapshot => {
    this.syncExternalUrlIfIdle();
    return this.currentLocation;
  };

  state<T = unknown>(): T | undefined {
    return this.location().state as T | undefined;
  }

  searchParams = (): URLSearchParams => {
    return new URLSearchParams(this.location().search);
  };

  query = (): Record<string, string> => {
    return queryToRecord(this.location().query);
  };

  path(): string {
    return this.location().pathname;
  }

  isActive(targetPath: string, exact = false): boolean {
    const cur = this.location().pathname.replace(/\/+$/, "") || "/";
    const target = splitUrl(targetPath).pathname.replace(/\/+$/, "") || "/";
    if (exact || target === "/") {
      return cur === target;
    }
    return cur === target || cur.startsWith(target + "/");
  }

  navigate(to: string, options?: NavigateOptions): Promise<void> {
    return this.transitionTo(
      to,
      true,
      options?.replace ?? false,
      options?.state,
      null,
      false,
    );
  }

  updateSearchParams(
    updater: SearchParamUpdater,
    options?: UpdateSearchParamsOptions,
  ): Promise<void> {
    const loc = this.location();
    const next = new URLSearchParams(loc.search);

    if (typeof updater === "function") {
      updater(next);
    } else {
      for (const [key, val] of Object.entries(updater)) {
        if (val === null || val === undefined) {
          next.delete(key);
        } else if (Array.isArray(val)) {
          next.delete(key);
          for (const item of val) next.append(key, String(item));
        } else {
          next.set(key, String(val));
        }
      }
    }

    const qs = next.toString();
    const nextUrl = loc.pathname + (qs ? `?${qs}` : "") + loc.hash;
    const replace = options?.replace ?? true;
    const preserveState = options?.preserveState ?? true;

    return this.navigate(nextUrl, {
      replace,
      state: preserveState ? loc.state : undefined,
    });
  }

  back(): void {
    this.windowAPI.go?.(-1);
  }

  forward(): void {
    this.windowAPI.go?.(1);
  }

  go(delta: number): void {
    this.windowAPI.go?.(delta);
  }

  /** Loads any initial route RPCs that were not already hydrated from server preload. */
  loadInitial(): Promise<void> {
    const loc = this.location();
    return this.transitionTo(
      this.currentUrl,
      false,
      false,
      loc.state,
      loc.key,
      false,
    );
  }

  /** Forces re-execution of all RPCs declared on the current route. */
  revalidate(): Promise<void> {
    const loc = this.location();
    return this.transitionTo(
      this.currentUrl,
      false,
      false,
      loc.state,
      loc.key,
      true,
    );
  }

  /** Invalidates completed (route + global), cached/buffered, hydrated, AND in-flight dependencies (all or matching `method`). */
  invalidate(method?: string): void {
    if (!method) {
      this.completedRpcKeys.clear();
      this.completedGlobalKeys.clear();
      this.completedOnceKeys.clear();
      this.cachedRpcs.clear();
      this.registry?.clearHydrated();
      for (const entry of this.inFlightRpcs.values()) {
        entry.invalidated = true;
        entry.abort.abort();
      }
      this.inFlightRpcs.clear();
      return;
    }

    this.registry?.clearHydrated(method);
    for (const k of Array.from(this.completedRpcKeys)) {
      if (matchesRpcMethod(k, method)) {
        this.completedRpcKeys.delete(k);
      }
    }
    for (const k of Array.from(this.completedGlobalKeys)) {
      if (matchesRpcMethod(k, method)) {
        this.completedGlobalKeys.delete(k);
      }
    }
    for (const k of Array.from(this.completedOnceKeys)) {
      if (matchesRpcMethod(k, method)) {
        this.completedOnceKeys.delete(k);
      }
    }
    for (const k of Array.from(this.cachedRpcs.keys())) {
      if (matchesRpcMethod(k, method)) {
        this.cachedRpcs.delete(k);
      }
    }
    for (const [k, entry] of Array.from(this.inFlightRpcs.entries())) {
      if (matchesRpcMethod(k, method)) {
        entry.invalidated = true;
        entry.abort.abort();
        this.inFlightRpcs.delete(k);
      }
    }
  }

  find(url: string): Metadata | null {
    return this.matchFull(url).metadata;
  }

  private matchFull(url: string): {
    pattern: string | null;
    metadata: Metadata | null;
    params: Record<string, string | undefined>;
    searchParams: URLSearchParams;
  } {
    const { pathname, search } = splitUrl(url);
    const searchParams = new URLSearchParams(search);
    const queryRec = queryToRecord(searchParams);
    const pathParts = splitPattern(pathname);
    for (const entry of this.compiled) {
      const params = matchPattern(entry.parts, pathParts);
      if (params !== null) {
        return {
          pattern: entry.route.path,
          metadata: entry.route.factory(params, queryRec),
          params,
          searchParams,
        };
      }
    }
    return { pattern: null, metadata: null, params: {}, searchParams };
  }
}
