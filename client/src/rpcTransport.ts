import { parseRpcError, type RpcError } from "./rpcError";

export type RpcHeaders =
  | Record<string, string>
  | (() => Record<string, string> | Promise<Record<string, string>>);

export type RpcTransportConfig = {
  url: string | (() => string);
  credentials?: RequestCredentials; // default: "include"
  methodInPath?: boolean; // default: true -> POST <url>/<service>/<method>
  timeoutMs?: number; // default: 30000 (0 disables timeout)
  headers?: RpcHeaders;
  fetch?: typeof globalThis.fetch;
  onUnauthorized?: (error: RpcError) => void | Promise<void>;
  onError?: (error: RpcError, info: { service: string; method: string }) => void;
};

// Minimal unary Rpc interface expected by ts-proto generated clients (with optional AbortSignal).
export interface RpcTransport {
  request(
    service: string,
    method: string,
    data: Uint8Array,
    signal?: AbortSignal,
  ): Promise<Uint8Array>;
}

let scopedTransportSignal: AbortSignal | undefined;

/** @internal Binds an AbortSignal synchronously so unmodified ts-proto clients propagate cancellation to fetch(). */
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

function combineSignals(
  caller: AbortSignal | undefined,
  timeoutMs: number,
): AbortSignal | undefined {
  const timeoutSignal =
    timeoutMs > 0 ? AbortSignal.timeout(timeoutMs) : undefined;
  if (caller && timeoutSignal) {
    return typeof AbortSignal.any === "function"
      ? AbortSignal.any([caller, timeoutSignal])
      : caller;
  }
  return caller ?? timeoutSignal;
}

export function createRpcTransport(config: RpcTransportConfig): RpcTransport {
  const getUrl =
    typeof config.url === "function" ? config.url : () => config.url as string;
  const credentials = config.credentials ?? "include";
  const methodInPath = config.methodInPath ?? true;
  const timeoutMs = config.timeoutMs ?? 30_000;
  const fetchImpl =
    config.fetch ??
    ((input: RequestInfo | URL, init?: RequestInit) =>
      globalThis.fetch(input, init));

  return {
    request(service, method, data, signal) {
      // Capture scoped signal synchronously before any `await` yields the event loop
      const callerSignal = signal ?? scopedTransportSignal;

      return (async () => {
        const base = getUrl().replace(/\/+$/, "");
        let endpoint = base;
        if (methodInPath) {
          if (service && !method.includes("/")) {
            endpoint = `${base}/${service}/${method}`;
          } else {
            endpoint = `${base}/${method}`;
          }
        }

        const extra =
          typeof config.headers === "function"
            ? await config.headers()
            : config.headers;

        const headers: Record<string, string> = {
          ...(extra ?? {}),
          "Content-Type": "application/x-protobuf",
        };
        if (!methodInPath) {
          headers["X-Rpc-Method"] = method;
        }
        if (service) {
          headers["X-Rpc-Service"] = service;
        }

        const combinedSignal = combineSignals(callerSignal, timeoutMs);
        const res = await fetchImpl(endpoint, {
          method: "POST",
          headers,
          credentials,
          body: data as unknown as BodyInit,
          ...(combinedSignal ? { signal: combinedSignal } : {}),
        });

        if (!res.ok) {
          const rpcErr = await parseRpcError(res);
          if (rpcErr.httpStatus === 401 || rpcErr.code === "UNAUTHENTICATED") {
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
