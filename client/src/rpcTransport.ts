import { parseRpcError, type RpcError } from "./rpcError";

type FetchInitPassthrough = Omit<
  RequestInit,
  "method" | "body" | "headers" | "signal"
>;

export type RpcCallOptions = FetchInitPassthrough & {
  /** Override transport timeout in milliseconds (`0` disables timeout for this call). */
  timeoutMs?: number;
  /** Caller cancellation signal (distinct from timeout). */
  signal?: AbortSignal;
  /** Skip transport-level auth (`authToken` and default `Authorization` header) and suppress `onUnauthorized`. */
  skipAuth?: boolean;
  /** Drop stale out-of-order responses for the same method before dispatching to stores. */
  latestOnly?: boolean;
  /** Additional per-call HTTP headers merged on top of transport-level headers. */
  headers?: Record<string, string>;
};

export type RpcHeaders =
  | Record<string, string>
  | ((info?: { skipAuth: boolean }) =>
      | Record<string, string>
      | Promise<Record<string, string>>);

export type RpcTransportConfig = FetchInitPassthrough & {
  url: string | (() => string);
  timeoutMs?: number; // default: 30000 (0 disables timeout)
  headers?: RpcHeaders;
  /** Optional dynamic Bearer token provider (skipped when `options.skipAuth` is true). */
  authToken?: () =>
    | string
    | null
    | undefined
    | Promise<string | null | undefined>;
  fetch?: typeof globalThis.fetch;
  onUnauthorized?: (error: RpcError) => void | Promise<void>;
  onError?: (error: RpcError, info: { service: string; method: string }) => void;
};

// Minimal unary Rpc interface expected by ts-proto generated clients.
export interface RpcTransport {
  request(
    service: string,
    method: string,
    data: Uint8Array,
    options?: RpcCallOptions,
  ): Promise<Uint8Array>;
}

/** Internal symbol exposing a transport's default timeoutMs to wrappers like `withPreload`. */
export const TRANSPORT_DEFAULT_TIMEOUT_MS = Symbol("gapp.defaultTimeoutMs");

/** Internal symbol suppressing `onUnauthorized`/`onError` callbacks for speculative prefetches. */
export const RPC_SILENT = Symbol.for("gapp.rpcSilent");

export function makeAbortError(name: "AbortError" | "TimeoutError", message: string): Error {
  if (typeof DOMException !== "undefined") {
    return new DOMException(message, name);
  }
  const err = new Error(message);
  err.name = name;
  return err;
}

function abortReason(signal: AbortSignal): unknown {
  if (signal.reason !== undefined) return signal.reason;
  return makeAbortError("AbortError", "The operation was aborted.");
}

function setHeader(
  target: Record<string, string>,
  key: string,
  value: string,
): void {
  const lower = key.toLowerCase();
  for (const existing of Object.keys(target)) {
    if (existing.toLowerCase() === lower) {
      delete target[existing];
    }
  }
  target[key] = value;
}

function hasHeader(target: Record<string, string>, key: string): boolean {
  const lower = key.toLowerCase();
  return Object.keys(target).some((k) => k.toLowerCase() === lower);
}

const SERVER_TIMEOUT_GRACE_MS = 50;

/** Strips any protobuf package prefix (`app.tasks.Tasks` -> `Tasks`). */
export function shortServiceName(service: string): string {
  const dot = service.lastIndexOf(".");
  return dot !== -1 ? service.slice(dot + 1) : service;
}

export function createDeadlineSignal(
  caller: AbortSignal | undefined,
  timeoutMs: number,
): { signal: AbortSignal | undefined; cleanup: () => void } {
  if (timeoutMs <= 0) {
    return { signal: caller, cleanup: () => {} };
  }
  const ac = new AbortController();
  const onCallerAbort = () => ac.abort(abortReason(caller!));
  if (caller) {
    if (caller.aborted) {
      ac.abort(abortReason(caller));
      return { signal: ac.signal, cleanup: () => {} };
    }
    caller.addEventListener("abort", onCallerAbort, { once: true });
  }
  const timer = setTimeout(() => {
    ac.abort(makeAbortError("TimeoutError", "The operation timed out."));
  }, timeoutMs);

  return {
    signal: ac.signal,
    cleanup: () => {
      clearTimeout(timer);
      caller?.removeEventListener("abort", onCallerAbort);
    },
  };
}

export function raceWithSignal<T>(
  value: T | Promise<T>,
  signal: AbortSignal | undefined,
): Promise<T> {
  if (!signal) return Promise.resolve(value);
  if (signal.aborted) return Promise.reject(abortReason(signal));
  return new Promise<T>((resolve, reject) => {
    const onAbort = () => reject(abortReason(signal));
    signal.addEventListener("abort", onAbort, { once: true });
    Promise.resolve(value).then(
      (res) => {
        signal.removeEventListener("abort", onAbort);
        resolve(res);
      },
      (err) => {
        signal.removeEventListener("abort", onAbort);
        reject(err);
      },
    );
  });
}

export function createRpcTransport(config: RpcTransportConfig): RpcTransport {
  const {
    url,
    timeoutMs: configTimeoutMs,
    headers: configHeaders,
    authToken: configAuthToken,
    fetch: configFetch,
    onUnauthorized,
    onError,
    credentials: configCredentials,
    ...defaultFetchInit
  } = config;
  const getUrl = typeof url === "function" ? url : () => url;
  const defaultCredentials = configCredentials ?? "include";
  const defaultTimeoutMs = configTimeoutMs ?? 30_000;
  const fetchImpl =
    configFetch ??
    ((input: RequestInfo | URL, init?: RequestInit) =>
      globalThis.fetch(input, init));

  const transport: RpcTransport & { [TRANSPORT_DEFAULT_TIMEOUT_MS]?: number } = {
    [TRANSPORT_DEFAULT_TIMEOUT_MS]: defaultTimeoutMs,
    async request(service, method, data, options) {
      const {
        timeoutMs: callTimeoutMs,
        signal: callerSignal,
        skipAuth: callSkipAuth,
        latestOnly: _latestOnly,
        headers: callHeaders,
        credentials: callCredentials,
        [RPC_SILENT]: silentFlag,
        ...callFetchInit
      } = (options ?? {}) as RpcCallOptions & { [RPC_SILENT]?: boolean };
      const skipAuth = callSkipAuth === true;
      const effectiveTimeoutMs = callTimeoutMs ?? defaultTimeoutMs;
      const effectiveCredentials = callCredentials ?? defaultCredentials;

      // Start deadline immediately so async headers, authToken, fetch, and body read share one budget
      const startedAt = effectiveTimeoutMs > 0 ? Date.now() : 0;
      const { signal: deadlineSignal, cleanup } = createDeadlineSignal(
        callerSignal,
        effectiveTimeoutMs,
      );

      try {
        if (deadlineSignal?.aborted) {
          throw abortReason(deadlineSignal);
        }

        const base = getUrl().replace(/\/+$/, "");
        const shortSvc = service ? shortServiceName(service) : "";
        const endpoint =
          shortSvc && !method.includes("/")
            ? `${base}/${shortSvc}/${method}`
            : `${base}/${method}`;

        const headers: Record<string, string> = {};
        if (configHeaders) {
          const extra =
            typeof configHeaders === "function"
              ? await raceWithSignal(
                  configHeaders({ skipAuth }),
                  deadlineSignal,
                )
              : configHeaders;
          if (extra) {
            for (const [k, v] of Object.entries(extra)) {
              if (skipAuth && k.toLowerCase() === "authorization") continue;
              setHeader(headers, k, v);
            }
          }
        }

        if (!skipAuth && configAuthToken) {
          const token = await raceWithSignal(configAuthToken(), deadlineSignal);
          if (token) {
            setHeader(headers, "Authorization", `Bearer ${token}`);
          }
        }

        if (callHeaders) {
          for (const [k, v] of Object.entries(callHeaders)) {
            setHeader(headers, k, v);
          }
        }

        setHeader(headers, "Content-Type", "application/x-protobuf");
        if (effectiveTimeoutMs > 0 && !hasHeader(headers, "Gapp-Timeout-Ms")) {
          const remaining = Math.max(1, effectiveTimeoutMs - (Date.now() - startedAt));
          setHeader(headers, "Gapp-Timeout-Ms", String(remaining + SERVER_TIMEOUT_GRACE_MS));
        }

        if (deadlineSignal?.aborted) {
          throw abortReason(deadlineSignal);
        }

        const res = await raceWithSignal(
          fetchImpl(endpoint, {
            ...defaultFetchInit,
            ...callFetchInit,
            method: "POST",
            headers,
            credentials: effectiveCredentials,
            body: data as unknown as BodyInit,
            ...(deadlineSignal ? { signal: deadlineSignal } : {}),
          }),
          deadlineSignal,
        );

        if (!res.ok) {
          const rpcErr = await raceWithSignal(parseRpcError(res), deadlineSignal);
          if (!silentFlag) {
            if (
              !skipAuth &&
              (rpcErr.httpStatus === 401 || rpcErr.code === "UNAUTHENTICATED")
            ) {
              await onUnauthorized?.(rpcErr);
            }
            onError?.(rpcErr, { service, method });
          }
          throw rpcErr;
        }

        return new Uint8Array(
          await raceWithSignal(res.arrayBuffer(), deadlineSignal),
        );
      } finally {
        cleanup();
      }
    },
  };
  return transport;
}
