import type { StoreRegistry } from "./registry";

// Wraps an RPC client so every unary call auto-dispatches send and ok/err results to stores.
export function createRpcProxy<T extends object>(
  client: T,
  options: { registry: StoreRegistry },
): T {
  const { registry } = options;
  const wrapped = new Map<string, Function>();

  return new Proxy(client, {
    get(target, prop, receiver) {
      if (typeof prop !== "string") {
        return Reflect.get(target, prop, receiver);
      }

      const original = target[prop as keyof T];
      if (typeof original !== "function") {
        return original;
      }

      let fn = wrapped.get(prop);
      if (!fn) {
        fn = async (request: unknown) => {
          registry.dispatchSendRpc({ method: prop, request });
          try {
            const response = await (original as Function).call(target, request);
            registry.dispatchRpc({
              method: prop,
              request,
              result: { ok: true, value: response },
            });
            return response;
          } catch (rawError) {
            const error =
              rawError instanceof Error ? rawError : new Error(String(rawError));
            registry.dispatchRpc({
              method: prop,
              request,
              result: { ok: false, error },
            });
            throw error;
          }
        };
        wrapped.set(prop, fn);
      }
      return fn;
    },
  }) as T;
}
