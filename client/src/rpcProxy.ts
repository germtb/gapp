import type { StoreRegistry } from "./registry";
import { withTransportSignal, type RpcCallOptions } from "./rpcTransport";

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

/** @internal Symbol exposing the StoreRegistry attached to a proxied RPC client. */
export const GAPP_REGISTRY = Symbol.for("gapp.registry");

type InternalCallOptions = {
  signal?: AbortSignal;
  suppressStale?: boolean;
  staleKey?: string;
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
  const detectedService =
    options.service ??
    (typeof (client as { service?: unknown }).service === "string"
      ? (client as { service: string }).service
      : undefined);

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
    const dropStale = shouldDropStale(prop, callOpts?.suppressStale);

    const effectiveSignal = mergeAbortSignals(
      callOpts?.signal,
      callOpts?.callOptions?.signal,
    );
    const mergedCallOptions: RpcCallOptions | undefined =
      callOpts?.callOptions || effectiveSignal
        ? {
            ...(callOpts?.callOptions ?? {}),
            ...(effectiveSignal ? { signal: effectiveSignal } : {}),
          }
        : undefined;

    registry.dispatchSendRpc({
      service: detectedService,
      method: prop,
      fullMethod,
      request,
    });

    try {
      const invokeOriginal = () =>
        mergedCallOptions !== undefined
          ? original.call(target, request, mergedCallOptions)
          : original.call(target, request);
      const response = await (effectiveSignal
        ? withTransportSignal(effectiveSignal, invokeOriginal)
        : invokeOriginal());

      if (effectiveSignal?.aborted) {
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
      // Only suppress errors from intentional caller cancellation — NEVER suppress TimeoutError!
      if (effectiveSignal?.aborted) {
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
        fn = (request: unknown, callOptions?: RpcCallOptions) =>
          invoke(
            target,
            prop,
            original as Function,
            request,
            callOptions ? { callOptions } : undefined,
          );
        wrapped.set(prop, fn);
      }
      return fn;
    },
  }) as T;
}
