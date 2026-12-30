import type { StoreRegistry } from "./registry";
import type { Result } from "./result";
import { RPC_SILENT, shortServiceName, type RpcCallOptions } from "./rpcTransport";

export type RpcProxyOptions = {
  registry: StoreRegistry;
  /** Optional proto service name (auto-detected from ts-proto client's `.service` field if omitted). */
  service?: string;
  /** Drop out-of-order responses for the same method (`true` = all methods, or a Set of method names). */
  latestOnly?: boolean | Set<string>;
  onError?: (
    error: Error,
    info: { service?: string; method: string; fullMethod: string },
  ) => void;
};

/** @internal Symbol used by Router to invoke proxied RPCs with AbortSignal & stale suppression. */
export const GAPP_CALL_INTERNAL = Symbol.for("gapp.callInternal");

/** @internal Symbol used by Router to replay a buffered prefetch/cached result into stores on commit. */
export const GAPP_COMMIT_RESULT = Symbol.for("gapp.commitResult");

/** @internal Symbol exposing the StoreRegistry attached to a proxied RPC client. */
export const GAPP_REGISTRY = Symbol.for("gapp.registry");

/** Symbol exposing the short service name on a proxied service object (e.g. `client.rpc.Tasks`). */
export const GAPP_SERVICE = Symbol.for("gapp.service");

/** Symbol exposing the `Service/Method` wire name on a proxied RPC function (e.g. `client.rpc.Tasks.CreateTask`). */
export const GAPP_METHOD = Symbol.for("gapp.method");

type InternalCallOptions = {
  signal?: AbortSignal;
  suppressStale?: boolean;
  staleKey?: string;
  /** Skip store/error dispatch and transport hooks (used for speculative route prefetching). */
  buffer?: boolean;
  callOptions?: RpcCallOptions;
};

function mergeAbortSignals(
  a?: AbortSignal,
  b?: AbortSignal,
): AbortSignal | undefined {
  if (!a) return b;
  if (!b || a === b) return a;
  if (typeof AbortSignal.any === "function") {
    return AbortSignal.any([a, b]);
  }
  return a;
}

// Wraps an RPC client so every unary call auto-dispatches send and ok/err results to stores.
export function createRpcProxy<T extends object>(
  client: T,
  options: RpcProxyOptions,
): T {
  const { registry, latestOnly = false, onError } = options;
  const rawService =
    options.service ??
    (typeof (client as { service?: unknown }).service === "string"
      ? (client as { service: string }).service
      : undefined);
  const detectedService = rawService ? shortServiceName(rawService) : undefined;

  const wrapped = new Map<string, Function>();
  let nextSeq = 0;
  const activeCalls = new Map<string, { latest: number; count: number }>();

  const shouldDropStale = (method: string, override?: boolean): boolean => {
    if (override !== undefined) return override;
    if (typeof latestOnly === "boolean") return latestOnly;
    return latestOnly.has(method);
  };

  const invoke = async (
    target: T,
    prop: string,
    original: Function,
    request: unknown,
    callOpts?: InternalCallOptions,
  ) => {
    const fullMethod = detectedService ? `${detectedService}/${prop}` : prop;
    const seqKey = callOpts?.staleKey ?? fullMethod;
    const seq = ++nextSeq;
    const tracker = activeCalls.get(seqKey);
    if (tracker) {
      tracker.latest = seq;
      tracker.count += 1;
    } else {
      activeCalls.set(seqKey, { latest: seq, count: 1 });
    }
    const dropStale = shouldDropStale(
      prop,
      callOpts?.callOptions?.latestOnly ?? callOpts?.suppressStale,
    );

    const effectiveSignal = mergeAbortSignals(
      callOpts?.signal,
      callOpts?.callOptions?.signal,
    );
    const isBuffered = Boolean(callOpts?.buffer);
    const mergedCallOptions: (RpcCallOptions & { [RPC_SILENT]?: boolean }) | undefined =
      callOpts?.callOptions || effectiveSignal || isBuffered
        ? {
            ...(callOpts?.callOptions ?? {}),
            ...(effectiveSignal ? { signal: effectiveSignal } : {}),
            ...(isBuffered ? { [RPC_SILENT]: true } : {}),
          }
        : undefined;

    const sendEvent = {
      service: detectedService,
      method: prop,
      fullMethod,
      request,
    };
    if (!isBuffered) {
      registry.startLoading(fullMethod);
      registry.dispatchSendRpc(sendEvent);
    }

    try {
      const response = await (mergedCallOptions !== undefined
        ? original.call(target, request, mergedCallOptions)
        : original.call(target, request));

      if (isBuffered) {
        return response;
      }
      if (effectiveSignal?.aborted) {
        registry.dispatchCancelRpc(sendEvent);
        return response;
      }
      if (dropStale && activeCalls.get(seqKey)?.latest !== seq) {
        return response;
      }

      registry.dispatchRpc({
        service: detectedService,
        method: prop,
        fullMethod,
        request,
        result: { ok: true, value: response },
      });
      return response;
    } catch (rawError) {
      if (isBuffered) {
        throw rawError;
      }
      // Caller cancellation suppresses reduceRpc (no error banner) but notifies reduceCancelRpc
      if (effectiveSignal?.aborted) {
        registry.dispatchCancelRpc(sendEvent);
        throw rawError;
      }
      const error =
        rawError instanceof Error ? rawError : new Error(String(rawError));
      if (!dropStale || activeCalls.get(seqKey)?.latest === seq) {
        registry.dispatchRpc({
          service: detectedService,
          method: prop,
          fullMethod,
          request,
          result: { ok: false, error },
        });
      }
      onError?.(error, { service: detectedService, method: prop, fullMethod });
      throw error;
    } finally {
      if (!isBuffered) {
        registry.endLoading(fullMethod);
      }
      const current = activeCalls.get(seqKey);
      if (current) {
        current.count -= 1;
        if (current.count === 0) {
          activeCalls.delete(seqKey);
        }
      }
    }
  };

  return new Proxy(client, {
    get(target, prop, receiver) {
      if (prop === GAPP_REGISTRY) {
        return registry;
      }
      if (prop === GAPP_SERVICE) {
        return detectedService;
      }
      if (prop === GAPP_COMMIT_RESULT) {
        return (method: string, request: unknown, result: Result<unknown, Error>) => {
          const fullMethod = detectedService ? `${detectedService}/${method}` : method;
          registry.dispatchRpc({
            service: detectedService,
            method,
            fullMethod,
            request,
            result,
          });
        };
      }
      if (prop === GAPP_CALL_INTERNAL) {
        return (
          method: string,
          request: unknown,
          callOpts?: InternalCallOptions,
        ) => {
          const original = target[method as keyof T];
          if (typeof original !== "function") {
            return Promise.reject(new Error(`Unknown RPC method: ${method}`));
          }
          return invoke(
            target,
            method,
            original as Function,
            request,
            callOpts,
          );
        };
      }

      if (typeof prop !== "string") {
        return Reflect.get(target, prop, receiver);
      }

      const original = target[prop as keyof T];
      if (typeof original !== "function") {
        return original;
      }

      let fn = wrapped.get(prop);
      if (!fn) {
        const callFn = (request: unknown, callOptions?: RpcCallOptions) =>
          invoke(
            target,
            prop,
            original as Function,
            request,
            callOptions ? { callOptions } : undefined,
          );
        (callFn as unknown as Record<symbol, unknown>)[GAPP_METHOD] = detectedService
          ? `${detectedService}/${prop}`
          : prop;
        (callFn as unknown as Record<symbol, unknown>)[GAPP_REGISTRY] = registry;
        fn = callFn;
        wrapped.set(prop, fn);
      }
      return fn;
    },
  }) as T;
}
