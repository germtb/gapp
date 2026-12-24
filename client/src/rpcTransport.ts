import { parseRpcError } from "./rpcError";

export type RpcTransportConfig = {
  url: string | (() => string);
  credentials?: RequestCredentials; // default: "include"
  methodInPath?: boolean; // default: true -> POST <url>/<method>
  timeoutMs?: number; // default: 30000 (0 disables timeout)
  headers?: Record<string, string> | (() => Record<string, string>);
};

// Minimal unary Rpc interface expected by ts-proto generated clients.
export interface RpcTransport {
  request(service: string, method: string, data: Uint8Array): Promise<Uint8Array>;
}

export function createRpcTransport(config: RpcTransportConfig): RpcTransport {
  const getUrl =
    typeof config.url === "function" ? config.url : () => config.url as string;
  const credentials = config.credentials ?? "include";
  const methodInPath = config.methodInPath ?? true;
  const timeoutMs = config.timeoutMs ?? 30_000;
  const getExtraHeaders =
    typeof config.headers === "function"
      ? config.headers
      : config.headers
        ? () => config.headers as Record<string, string>
        : null;

  return {
    async request(service, method, data) {
      const base = getUrl().replace(/\/+$/, "");
      const endpoint = methodInPath ? `${base}/${method}` : base;

      const headers: Record<string, string> = {
        ...(getExtraHeaders ? getExtraHeaders() : {}),
        "Content-Type": "application/x-protobuf",
      };
      if (!methodInPath) {
        headers["X-Rpc-Method"] = method;
      }
      if (service) {
        headers["X-Rpc-Service"] = service;
      }

      const res = await fetch(endpoint, {
        method: "POST",
        headers,
        credentials,
        body: data as unknown as BodyInit,
        ...(timeoutMs > 0 ? { signal: AbortSignal.timeout(timeoutMs) } : {}),
      });

      if (!res.ok) {
        throw await parseRpcError(res);
      }

      return new Uint8Array(await res.arrayBuffer());
    },
  };
}
