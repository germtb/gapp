import { createCallbackSet } from "./callbackSet";

export type WsState = "connecting" | "open" | "reconnecting" | "closed";

export type RpcWebSocketConfig<In, Out> = {
  /** WebSocket endpoint URL (`ws://...` or `wss://...`), or resolver function. */
  url: string | (() => string);
  /** Encodes outgoing protobuf messages into binary frames. */
  encode: (message: Out) => Uint8Array;
  /** Decodes incoming binary protobuf frames into typed messages. */
  decode: (bytes: Uint8Array) => In;
  /** Optional Bearer token provider sent via `Sec-WebSocket-Protocol` (`gapp.auth.*`), never in the URL. */
  authToken?: () =>
    | string
    | null
    | undefined
    | Promise<string | null | undefined>;
  /** Automatically reconnect on unexpected close (default: true). */
  reconnect?: boolean;
  initialReconnectDelayMs?: number; // default: 500
  maxReconnectDelayMs?: number; // default: 15000
  onMessage?: (message: In) => void;
  onStateChange?: (state: WsState) => void;
  onError?: (error: Error) => void;
  /** Optional WebSocket constructor override (defaults to globalThis.WebSocket). */
  WebSocket?: typeof globalThis.WebSocket;
};

export interface RpcWebSocket<In, Out> {
  connect(): void;
  send(message: Out): void;
  close(code?: number, reason?: string): void;
  state(): WsState;
  subscribe(callback: (message: In) => void): () => void;
  subscribeState(callback: (state: WsState) => void): () => void;
}

const WS_SUBPROTOCOL = "gapp";
const WS_TOKEN_SAFE_RE = /^[A-Za-z0-9._~-]+$/;

function encodeAuthSubprotocol(token: string): string {
  if (WS_TOKEN_SAFE_RE.test(token)) {
    return `gapp.auth.${token}`;
  }
  const bytes = new TextEncoder().encode(token);
  let bin = "";
  for (let i = 0; i < bytes.length; i++) {
    bin += String.fromCharCode(bytes[i]!);
  }
  const b64url = btoa(bin)
    .replace(/\+/g, "-")
    .replace(/\//g, "_")
    .replace(/=+$/, "");
  return `gapp.auth.b64.${b64url}`;
}

async function toUint8Array(data: unknown): Promise<Uint8Array | null> {
  if (data instanceof ArrayBuffer) return new Uint8Array(data);
  if (ArrayBuffer.isView(data)) {
    return new Uint8Array(data.buffer, data.byteOffset, data.byteLength);
  }
  if (typeof Blob !== "undefined" && data instanceof Blob) {
    return new Uint8Array(await data.arrayBuffer());
  }
  return null;
}

/** Creates a typed binary-protobuf WebSocket client with subprotocol auth and exponential backoff reconnect. */
export function createRpcWebSocket<In, Out>(
  config: RpcWebSocketConfig<In, Out>,
): RpcWebSocket<In, Out> {
  const getUrl =
    typeof config.url === "function" ? config.url : () => config.url as string;
  const shouldReconnect = config.reconnect ?? true;
  const initialDelay = config.initialReconnectDelayMs ?? 500;
  const maxDelay = config.maxReconnectDelayMs ?? 15_000;
  const WsCtor = config.WebSocket ?? globalThis.WebSocket;

  const messageSubs = createCallbackSet<In>();
  const stateSubs = createCallbackSet<WsState>();
  if (config.onMessage) messageSubs.add(config.onMessage);
  if (config.onStateChange) stateSubs.add(config.onStateChange);

  let currentState: WsState = "closed";
  let socket: WebSocket | null = null;
  let intentionalClose = false;
  let attempt = 0;
  let retryTimer: ReturnType<typeof setTimeout> | null = null;
  let connectSeq = 0;

  const setState = (next: WsState) => {
    if (currentState === next) return;
    currentState = next;
    stateSubs.call(next);
  };

  const clearRetry = () => {
    if (retryTimer !== null) {
      clearTimeout(retryTimer);
      retryTimer = null;
    }
  };

  const openSocket = async (seq: number) => {
    const token = config.authToken ? await config.authToken() : undefined;
    if (intentionalClose || seq !== connectSeq) return;

    const protocols =
      token && token.length > 0
        ? [WS_SUBPROTOCOL, encodeAuthSubprotocol(token)]
        : [WS_SUBPROTOCOL];

    const ws = new WsCtor(getUrl(), protocols);
    ws.binaryType = "arraybuffer";
    socket = ws;

    ws.addEventListener("open", () => {
      if (socket !== ws || intentionalClose) return;
      attempt = 0;
      setState("open");
    });

    ws.addEventListener("message", (event: MessageEvent) => {
      if (socket !== ws || intentionalClose) return;
      void toUint8Array(event.data).then((bytes) => {
        if (!bytes || socket !== ws || intentionalClose) return;
        try {
          const decoded = config.decode(bytes);
          messageSubs.call(decoded);
        } catch (err) {
          config.onError?.(
            err instanceof Error ? err : new Error(String(err)),
          );
        }
      });
    });

    ws.addEventListener("error", () => {
      if (socket !== ws || intentionalClose) return;
      config.onError?.(new Error("WebSocket connection error"));
    });

    ws.addEventListener("close", () => {
      if (socket !== ws) return;
      socket = null;
      if (intentionalClose || !shouldReconnect) {
        setState("closed");
        return;
      }
      setState("reconnecting");
      const delay = Math.min(maxDelay, initialDelay * Math.pow(2, attempt++));
      clearRetry();
      retryTimer = setTimeout(() => {
        retryTimer = null;
        if (!intentionalClose) {
          void openSocket(++connectSeq);
        }
      }, delay);
    });
  };

  return {
    connect() {
      intentionalClose = false;
      clearRetry();
      if (socket) {
        const old = socket;
        socket = null;
        try {
          old.close(1000, "reconnect");
        } catch {}
      }
      attempt = 0;
      setState("connecting");
      void openSocket(++connectSeq);
    },

    send(message: Out) {
      if (!socket || socket.readyState !== WsCtor.OPEN) {
        throw new Error("WebSocket is not open");
      }
      socket.send(config.encode(message));
    },

    close(code = 1000, reason = "") {
      intentionalClose = true;
      connectSeq++;
      clearRetry();
      const ws = socket;
      socket = null;
      setState("closed");
      if (ws) {
        try {
          ws.close(code, reason);
        } catch {}
      }
    },

    state: () => currentState,
    subscribe: (cb) => messageSubs.add(cb),
    subscribeState: (cb) => stateSubs.add(cb),
  };
}
