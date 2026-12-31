import { createCallbackSet } from "./callbackSet";
import { RpcError } from "./rpcError";

export type WsState = "connecting" | "open" | "reconnecting" | "closed";

export type WsCloseInfo = {
  code: number;
  reason: string;
  wasClean: boolean;
};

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
  /** Handshake timeout covering token resolution + socket open (default: 10000ms, 0 disables). */
  handshakeTimeoutMs?: number;
  /** Automatically reconnect on retryable disconnects (default: true). */
  reconnect?: boolean;
  /** Maximum consecutive reconnect attempts before entering closed state (default: Infinity). */
  maxReconnectAttempts?: number;
  /** Base step in ms for Fibonacci reconnect backoff (default: 500). */
  backoffMs?: number;
  /** Maximum reconnect backoff cap in ms (default: 15000). */
  maxBackoffMs?: number;
  /** Randomization fraction in [0, 1] applied to backoff delay: `cap * (1 - jitter + rand * jitter)` (default: 0.5). */
  jitter?: number;
  /** Override whether a close event is retryable (defaults to non-terminal WebSocket close codes). */
  shouldReconnect?: (info: WsCloseInfo) => boolean;
  /** Invoked each time the socket opens (`reconnected: true` after recovering from a disconnect). */
  onOpen?: (info: { reconnected: boolean; ws: RpcWebSocket<In, Out> }) => void;
  onMessage?: (message: In, ws: RpcWebSocket<In, Out>) => void;
  onClose?: (info: WsCloseInfo & { ws: RpcWebSocket<In, Out> }) => void;
  onStateChange?: (state: WsState, ws: RpcWebSocket<In, Out>) => void;
  onError?: (error: Error, ws: RpcWebSocket<In, Out>) => void;
  /** Invoked when the server closes the socket with unauthorized code `4401`. */
  onUnauthorized?: (error: RpcError) => void | Promise<void>;
  /** Optional WebSocket constructor override (defaults to globalThis.WebSocket). */
  WebSocket?: typeof globalThis.WebSocket;
};

export interface RpcWebSocket<In, Out> {
  /** Starts a fresh logical connection (`reconnected` resets to `false`). */
  connect(): void;
  /** Immediately reconnects the current logical session while preserving `reconnected: true` on the next `onOpen`. */
  reconnect(): void;
  send(message: Out): void;
  close(code?: number, reason?: string): void;
  state(): WsState;
  subscribe(callback: (message: In) => void): () => void;
  subscribeState(callback: (state: WsState) => void): () => void;
}

const WS_SUBPROTOCOL = "gapp";
const WS_TOKEN_SAFE_RE = /^[A-Za-z0-9._~-]+$/;

function isDefaultRetryableClose(code: number): boolean {
  // Normal close (1000), policy/auth violation (1008), and app-defined terminal codes (4000..4099, 4400, 4401, 4403, 4404)
  if (code === 1000 || code === 1008 || code === 4400 || code === 4401 || code === 4403 || code === 4404) {
    return false;
  }
  if (code >= 4000 && code <= 4099) {
    return false;
  }
  return true;
}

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

function toError(err: unknown): Error {
  return err instanceof Error ? err : new Error(String(err));
}

function fibonacciBackoffMs(attempt: number, baseMs: number, maxMs: number): number {
  let a = 1;
  let b = 2;
  for (let i = 0; i < attempt && a * baseMs < maxMs; i++) {
    const next = a + b;
    a = b;
    b = next;
  }
  return Math.min(maxMs, a * baseMs);
}

/** Creates a typed binary-protobuf WebSocket client with full lifecycle, generation isolation, and jittered Fibonacci reconnect. */
export function createRpcWebSocket<In, Out>(
  config: RpcWebSocketConfig<In, Out>,
): RpcWebSocket<In, Out> {
  const getUrl =
    typeof config.url === "function" ? config.url : () => config.url as string;
  const handshakeTimeoutMs = config.handshakeTimeoutMs ?? 10_000;
  const reconnectEnabled = config.reconnect ?? true;
  const maxAttempts = config.maxReconnectAttempts ?? Infinity;
  const backoffMs = config.backoffMs ?? 500;
  const maxBackoffMs = config.maxBackoffMs ?? 15_000;
  const jitter = Math.min(1, Math.max(0, config.jitter ?? 0.5));
  const WsCtor = config.WebSocket ?? globalThis.WebSocket;

  const messageSubs = createCallbackSet<In>();
  const stateSubs = createCallbackSet<WsState>();
  if (config.onMessage) messageSubs.add((msg) => config.onMessage!(msg, api));
  if (config.onStateChange) stateSubs.add((st) => config.onStateChange!(st, api));

  let currentState: WsState = "closed";
  let socket: WebSocket | null = null;
  let intentionalClose = false;
  let hasOpenedOnce = false;
  let attempt = 0;
  let connectSeq = 0;
  let retryTimer: ReturnType<typeof setTimeout> | null = null;
  let handshakeTimer: ReturnType<typeof setTimeout> | null = null;
  let onlineListenerBound = false;

  const setState = (next: WsState) => {
    if (currentState === next) return;
    currentState = next;
    stateSubs.call(next);
  };

  const clearTimers = () => {
    if (retryTimer !== null) {
      clearTimeout(retryTimer);
      retryTimer = null;
    }
    if (handshakeTimer !== null) {
      clearTimeout(handshakeTimer);
      handshakeTimer = null;
    }
  };

  const onBrowserOnline = () => {
    if (!intentionalClose && currentState === "reconnecting" && retryTimer !== null) {
      clearTimers();
      void openSocket(++connectSeq);
    }
  };

  const bindOnline = () => {
    if (!onlineListenerBound && typeof window !== "undefined" && typeof window.addEventListener === "function") {
      window.addEventListener("online", onBrowserOnline);
      onlineListenerBound = true;
    }
  };

  const unbindOnline = () => {
    if (onlineListenerBound && typeof window !== "undefined" && typeof window.removeEventListener === "function") {
      window.removeEventListener("online", onBrowserOnline);
      onlineListenerBound = false;
    }
  };

  const isCurrent = (seq: number) => seq === connectSeq && !intentionalClose;

  const scheduleReconnectOrClose = (seq: number, closeInfo?: WsCloseInfo) => {
    if (!isCurrent(seq)) return;
    clearTimers();
    const allow =
      reconnectEnabled &&
      attempt < maxAttempts &&
      (closeInfo
        ? (config.shouldReconnect?.(closeInfo) ?? isDefaultRetryableClose(closeInfo.code))
        : true);
    if (!allow) {
      unbindOnline();
      setState("closed");
      return;
    }
    setState("reconnecting");
    const cap = fibonacciBackoffMs(attempt++, backoffMs, maxBackoffMs);
    const delay = Math.max(1, Math.round(cap * (1 - jitter + Math.random() * jitter)));
    retryTimer = setTimeout(() => {
      retryTimer = null;
      if (isCurrent(seq)) {
        void openSocket(++connectSeq);
      }
    }, delay);
  };

  const openSocket = async (seq: number) => {
    let timedOut = false;
    let localHandshakeTimer: ReturnType<typeof setTimeout> | null = null;
    const clearLocalHandshake = () => {
      if (localHandshakeTimer !== null) {
        clearTimeout(localHandshakeTimer);
        if (handshakeTimer === localHandshakeTimer) {
          handshakeTimer = null;
        }
        localHandshakeTimer = null;
      }
    };

    if (handshakeTimeoutMs > 0) {
      localHandshakeTimer = setTimeout(() => {
        if (handshakeTimer === localHandshakeTimer) {
          handshakeTimer = null;
        }
        localHandshakeTimer = null;
        if (!isCurrent(seq)) return;
        timedOut = true;
        const staleWs = socket;
        socket = null;
        if (staleWs) {
          try {
            staleWs.close(1000, "handshake timeout");
          } catch {}
        }
        const err = new Error("WebSocket handshake timed out");
        err.name = "TimeoutError";
        config.onError?.(err, api);
        scheduleReconnectOrClose(seq);
      }, handshakeTimeoutMs);
      handshakeTimer = localHandshakeTimer;
    }

    let ws: WebSocket;
    try {
      const token = config.authToken ? await config.authToken() : undefined;
      if (!isCurrent(seq) || timedOut) {
        clearLocalHandshake();
        return;
      }

      const url = getUrl();
      if (!isCurrent(seq) || timedOut) {
        clearLocalHandshake();
        return;
      }

      const protocols =
        token && token.length > 0
          ? [WS_SUBPROTOCOL, encodeAuthSubprotocol(token)]
          : [WS_SUBPROTOCOL];

      ws = new WsCtor(url, protocols);
      ws.binaryType = "arraybuffer";
      socket = ws;
    } catch (rawErr) {
      clearLocalHandshake();
      if (!isCurrent(seq) || timedOut) return;
      config.onError?.(toError(rawErr), api);
      scheduleReconnectOrClose(seq);
      return;
    }

    ws.addEventListener("open", () => {
      clearLocalHandshake();
      if (!isCurrent(seq) || socket !== ws || timedOut) return;
      const reconnected = hasOpenedOnce;
      hasOpenedOnce = true;
      attempt = 0;
      setState("open");
      config.onOpen?.({ reconnected, ws: api });
    });

    ws.addEventListener("message", (event: MessageEvent) => {
      if (!isCurrent(seq) || socket !== ws) return;
      void toUint8Array(event.data).then((bytes) => {
        if (!bytes || !isCurrent(seq) || socket !== ws) return;
        try {
          const decoded = config.decode(bytes);
          messageSubs.call(decoded);
        } catch (err) {
          config.onError?.(toError(err), api);
        }
      });
    });

    ws.addEventListener("error", () => {
      if (!isCurrent(seq) || socket !== ws || timedOut) return;
      config.onError?.(new Error("WebSocket connection error"), api);
    });

    ws.addEventListener("close", (ev: CloseEvent) => {
      clearLocalHandshake();
      if (socket === ws) {
        socket = null;
      }
      if (!isCurrent(seq) || timedOut) return;
      const closeInfo: WsCloseInfo = {
        code: typeof ev?.code === "number" ? ev.code : 1006,
        reason: typeof ev?.reason === "string" ? ev.reason : "",
        wasClean: Boolean(ev?.wasClean),
      };
      config.onClose?.({ ...closeInfo, ws: api });
      if (closeInfo.code === 4401) {
        void config.onUnauthorized?.(
          new RpcError("UNAUTHENTICATED", closeInfo.reason || "WebSocket unauthorized", 401),
        );
      }
      scheduleReconnectOrClose(seq, closeInfo);
    });
  };

  const startConnection = (preserveSession: boolean) => {
    intentionalClose = false;
    hasOpenedOnce = preserveSession;
    attempt = 0;
    const seq = ++connectSeq;
    clearTimers();
    if (socket) {
      const old = socket;
      socket = null;
      try {
        old.close(1000, "reconnect");
      } catch {}
    }
    bindOnline();
    setState(preserveSession ? "reconnecting" : "connecting");
    void openSocket(seq);
  };

  const api: RpcWebSocket<In, Out> = {
    connect() {
      startConnection(false);
    },

    reconnect() {
      startConnection(true);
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
      clearTimers();
      unbindOnline();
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
  return api;
}
