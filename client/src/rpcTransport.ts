import { parseRpcError, type RpcError } from "./rpcError";

export type RpcCallOptions = {
  /** Override transport timeout in milliseconds (`0` disables timeout for this call). */
  timeoutMs?: number;
  /** Caller cancellation signal (distinct from timeout). */
  signal?: AbortSignal;
  /** Skip transport-level auth (`authToken` and default `Authorization` header) and suppress `onUnauthorized`. */
  skipAuth?: boolean;
  /** Additional per-call HTTP headers merged on top of transport-level headers. */
  headers?: Record<string, string>;
  /** Override `fetch` credentials mode for this call. */
  credentials?: RequestCredentials;
};

export type RpcHeaders =
  | Record<string, string>
  | ((info?: { skipAuth: boolean }) =>
      | Record<string, string>
      | Promise<Record<string, string>>);

export type RpcTransportConfig = {
  url: string | (() => string);
  credentials?: RequestCredentials; // default: "include"
  methodInPath?: boolean; // default: true -> POST <url>/<service>/<method>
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

// Minimal unary Rpc interface expected by ts-proto generated clients (accepts RpcCallOptions or legacy AbortSignal).
export interface RpcTransport {
  request(
    service: string,
    method: string,
    data: Uint8Array,
    options?: RpcCallOptions | AbortSignal,
  ): Promise<Uint8Array>;
}

let scopedTransportSignal: AbortSignal | undefined;

/** @internal Binds an AbortSignal synchronously as fallback for legacy 1-arg ts-proto clients. */
export function withTransportSignal<T>(
  signal: AbortSignal | undefined,
  fn: () => T,
): T {
  const prev = scopedTransportSignal;
  scopedTransportSignal = signal;
  try {
    return fn();
  } finally {
    scopedTransportSignal = prev;
  }
}

function isAbortSignal(value: unknown): value is AbortSignal {
  return (
    typeof value === "object" &&
    value !== null &&
    typeof (value as AbortSignal).aborted === "boolean" &&
    typeof (value as AbortSignal).addEventListener === "function"
  );
}

function abortReason(signal: AbortSignal): unknown {
  if (signal.reason !== undefined) return signal.reason;
  const err = new Error("The operation was aborted.");
  err.name = "AbortError";
  return err;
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

function combineSignals(
  caller: AbortSignal | undefined,
  timeoutMs: number,
): { signal: AbortSignal | undefined; cleanup?: () => void } {
  if (timeoutMs <= 0) {
    return { signal: caller };
  }
  if (caller) {
    if (typeof AbortSignal.any === "function") {
      return { signal: AbortSignal.any([caller, AbortSignal.timeout(timeoutMs)]) };
    }
    const ac = new AbortController();
    const onAbort = () => ac.abort(abortReason(caller));
    caller.addEventListener("abort", onAbort, { once: true });
    const timer = setTimeout(() => {
      const err = new Error("The operation timed out.");
      err.name = "TimeoutError";
      ac.abort(err);
    }, timeoutMs);
    return {
      signal: ac.signal,
      cleanup: () => {
        clearTimeout(timer);
        caller.removeEventListener("abort", onAbort);
      },
    };
  }
  return { signal: AbortSignal.timeout(timeoutMs) };
}

export function createRpcTransport(config: RpcTransportConfig): RpcTransport {
  const getUrl =
    typeof config.url === "function" ? config.url : () => config.url as string;
  const defaultCredentials = config.credentials ?? "include";
  const methodInPath = config.methodInPath ?? true;
  const defaultTimeoutMs = config.timeoutMs ?? 30_000;
  const fetchImpl =
    config.fetch ??
    ((input: RequestInfo | URL, init?: RequestInit) =>
      globalThis.fetch(input, init));

  return {
    request(service, method, data, optionsOrSignal) {
      const callOpts: RpcCallOptions = isAbortSignal(optionsOrSignal)
        ? { signal: optionsOrSignal }
        : (optionsOrSignal ?? {});
      // Capture legacy scoped signal synchronously before any `await` yields the event loop
      const callerSignal = callOpts.signal ?? scopedTransportSignal;
      const skipAuth = callOpts.skipAuth === true;
      const effectiveTimeoutMs = callOpts.timeoutMs ?? defaultTimeoutMs;
      const effectiveCredentials = callOpts.credentials ?? defaultCredentials;

      return (async () => {
        if (callerSignal?.aborted) {
          throw abortReason(callerSignal);
        }

        const base = getUrl().replace(/\/+$/, "");
        let endpoint = base;
        if (methodInPath) {
          if (service && !method.includes("/")) {
            endpoint = `${base}/${service}/${method}`;
          } else {
            endpoint = `${base}/${method}`;
          }
        }

        const headers: Record<string, string> = {};
        const extra =
          typeof config.headers === "function"
            ? await config.headers({ skipAuth })
            : config.headers;
        if (callerSignal?.aborted) {
          throw abortReason(callerSignal);
        }
        if (extra) {
          for (const [k, v] of Object.entries(extra)) {
            if (skipAuth && k.toLowerCase() === "authorization") continue;
            setHeader(headers, k, v);
          }
        }

        if (!skipAuth && config.authToken) {
          const token = await config.authToken();
          if (callerSignal?.aborted) {
            throw abortReason(callerSignal);
          }
          if (token) {
            setHeader(headers, "Authorization", `Bearer ${token}`);
          }
        }

        if (callOpts.headers) {
          for (const [k, v] of Object.entries(callOpts.headers)) {
            setHeader(headers, k, v);
          }
        }

        setHeader(headers, "Content-Type", "application/x-protobuf");
        if (!methodInPath) {
          setHeader(headers, "X-Rpc-Method", method);
        }
        if (service) {
          setHeader(headers, "X-Rpc-Service", service);
        }

        const { signal: combinedSignal, cleanup } = combineSignals(
          callerSignal,
          effectiveTimeoutMs,
        );
        let res: Response;
        try {
          res = await fetchImpl(endpoint, {
            method: "POST",
            headers,
            credentials: effectiveCredentials,
            body: data as unknown as BodyInit,
            ...(combinedSignal ? { signal: combinedSignal } : {}),
          });
        } finally {
          cleanup?.();
        }

        if (!res.ok) {
          const rpcErr = await parseRpcError(res);
          if (
            !skipAuth &&
            (rpcErr.httpStatus === 401 || rpcErr.code === "UNAUTHENTICATED")
          ) {
            await config.onUnauthorized?.(rpcErr);
          }
          config.onError?.(rpcErr, { service, method });
          throw rpcErr;
        }

        return new Uint8Array(await res.arrayBuffer());
      })();
    },
  };
}
