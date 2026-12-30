import type { StoreRegistry } from "./registry";
import {
  TRANSPORT_DEFAULT_TIMEOUT_MS,
  createDeadlineSignal,
  makeAbortError,
  raceWithSignal,
  shortServiceName,
  type RpcCallOptions,
  type RpcTransport,
} from "./rpcTransport";
import type { DecodedRpc } from "./store";

declare global {
  interface Window {
    __PRELOAD_INLINE__?: string;
    __PRELOAD_METHODS__?: string[];
    __PRELOAD__?: Promise<ArrayBuffer | null>;
  }
}

export type RpcDeclaration<Method extends string = string> = {
  method: Method;
  params?: Record<string, string>;
  /**
   * Controls server-side HTML preloading on initial page load:
   * - `true` (default): parallel binary fetch (`/__preload?id=...`), non-blocking HTML flush.
   * - `"inline"`: embedded synchronously in HTML `<head>` (`window.__PRELOAD_INLINE__`) for frame-0 paint;
   *   blocks HTML TTFB and base64-encodes into HTML, so intended only for tiny RPCs (e.g. `GetMe`).
   * - `false`: client-only; never executed on server during `GET /`.
   */
  preload?: boolean | "inline";
  /** Client-side freshness window in ms across route transitions (`Infinity` caches until invalidated). */
  staleTimeMs?: number;
};

export type DecoderMap = Record<string, (bytes: Uint8Array) => unknown>;

export type HydratePreloadOptions = {
  /** Optional router whose `loadInitial()` runs after parallel preloads settle. */
  router?: { loadInitial(): Promise<void> };
  onError?: (error: unknown, method: string) => void;
};

type RawPreloadFrame = {
  method: string;
  req: Uint8Array;
  resp: Uint8Array;
};

const textDecoder = new TextDecoder();

// Zero-copy parser for binary-framed preloads:
// repeated [uint32 methodLen][method UTF-8][uint32 reqLen][req bytes][uint32 respLen][resp bytes]
function parseRawFrames(buf: ArrayBuffer): RawPreloadFrame[] {
  const view = new DataView(buf);
  const len = buf.byteLength;
  const frames: RawPreloadFrame[] = [];
  let off = 0;

  while (off < len) {
    if (off + 4 > len) break;
    const methodLen = view.getUint32(off, false);
    off += 4;
    if (off + methodLen > len) break;
    const method = textDecoder.decode(new Uint8Array(buf, off, methodLen));
    off += methodLen;

    if (off + 4 > len) break;
    const reqLen = view.getUint32(off, false);
    off += 4;
    if (off + reqLen > len) break;
    const req = new Uint8Array(buf, off, reqLen);
    off += reqLen;

    if (off + 4 > len) break;
    const respLen = view.getUint32(off, false);
    off += 4;
    if (off + respLen > len) break;
    const resp = new Uint8Array(buf, off, respLen);
    off += respLen;

    frames.push({ method, req, resp });
  }

  return frames;
}

function decodeFrames(
  frames: RawPreloadFrame[],
  requestDecoders: DecoderMap,
  responseDecoders: DecoderMap,
  options?: HydratePreloadOptions,
): DecodedRpc[] {
  const results: DecodedRpc[] = [];
  for (const frame of frames) {
    const reqDecoder = requestDecoders[frame.method];
    const resDecoder = responseDecoders[frame.method];
    if (!resDecoder) {
      console.warn(`[Preload] No decoder for method: ${frame.method}`);
      continue;
    }
    try {
      const request =
        frame.req.byteLength > 0 && reqDecoder ? reqDecoder(frame.req) : {};
      const response = resDecoder(frame.resp);
      results.push({ method: frame.method, request, response });
    } catch (err) {
      options?.onError?.(err, frame.method);
      console.error(`[Preload] Failed to decode ${frame.method}:`, err);
    }
  }
  return results;
}

function decodeBase64ToArrayBuffer(b64: string): ArrayBuffer {
  const bin = atob(b64);
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) {
    bytes[i] = bin.charCodeAt(i);
  }
  return bytes.buffer;
}

function bytesEqual(a: Uint8Array, b: Uint8Array): boolean {
  if (a.byteLength !== b.byteLength) return false;
  for (let i = 0; i < a.byteLength; i++) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

/**
 * Synchronously decodes and consumes inline HTML preloads (`window.__PRELOAD_INLINE__`).
 * Useful for seeding any client cache or store before first render.
 */
export function readInlinePreloads(
  requestDecoders: DecoderMap,
  responseDecoders: DecoderMap,
  options?: Omit<HydratePreloadOptions, "router">,
): DecodedRpc[] {
  if (typeof window === "undefined") return [];
  const b64 = window.__PRELOAD_INLINE__;
  if (!b64) return [];
  delete window.__PRELOAD_INLINE__;

  try {
    return decodeFrames(
      parseRawFrames(decodeBase64ToArrayBuffer(b64)),
      requestDecoders,
      responseDecoders,
      options,
    );
  } catch (err) {
    options?.onError?.(err, "__preload_inline");
    console.warn("[Preload] Failed to decode inline preload data:", err);
    return [];
  }
}

export type WithPreloadOptions = {
  /** Default deadline in ms when waiting on `/__preload` (defaults to transport's `timeoutMs` if created via `createRpcTransport`). */
  timeoutMs?: number;
};

/**
 * Wraps any `RpcTransport` to consume in-flight parallel `/__preload` binary frames one-shot.
 * Works with any client router, cache, or plain generated service client without requiring StoreRegistry.
 */
export function withPreload(
  transport: RpcTransport,
  preloadOptions?: WithPreloadOptions,
): RpcTransport {
  const defaultTimeoutMs =
    preloadOptions?.timeoutMs ??
    (transport as { [TRANSPORT_DEFAULT_TIMEOUT_MS]?: number })[
      TRANSPORT_DEFAULT_TIMEOUT_MS
    ] ??
    0;
  const hasWin = typeof window !== "undefined";
  const methodsHint = hasWin ? window.__PRELOAD_METHODS__ : undefined;
  const hasExplicitMethods = Array.isArray(methodsHint);
  const pendingMethods = new Set<string>(hasExplicitMethods ? methodsHint : []);
  // In Vite dev mode (gappPreloadPlugin), __PRELOAD__ is injected without __PRELOAD_METHODS__.
  let unknownMethods = !hasExplicitMethods && hasWin && window.__PRELOAD__ !== undefined;
  if (hasWin) {
    delete window.__PRELOAD_METHODS__;
  }

  let batchPromise: Promise<Map<string, RawPreloadFrame[]>> | null = null;
  const loadBatch = (): Promise<Map<string, RawPreloadFrame[]>> => {
    if (!batchPromise) {
      const pending =
        typeof window !== "undefined" ? window.__PRELOAD__ : undefined;
      if (typeof window !== "undefined") {
        delete window.__PRELOAD__;
      }
      batchPromise = pending
        ? pending
            .then((buf) => {
              const byMethod = new Map<string, RawPreloadFrame[]>();
              if (buf && buf.byteLength > 0) {
                for (const frame of parseRawFrames(buf)) {
                  const list = byMethod.get(frame.method);
                  if (list) list.push(frame);
                  else byMethod.set(frame.method, [frame]);
                }
              }
              if (unknownMethods) {
                unknownMethods = false;
                for (const m of byMethod.keys()) pendingMethods.add(m);
              }
              return byMethod;
            })
            .catch(() => {
              unknownMethods = false;
              return new Map<string, RawPreloadFrame[]>();
            })
        : Promise.resolve().then(() => {
            unknownMethods = false;
            return new Map<string, RawPreloadFrame[]>();
          });
    }
    return batchPromise;
  };

  return {
    async request(
      service: string,
      method: string,
      data: Uint8Array,
      options?: RpcCallOptions,
    ): Promise<Uint8Array> {
      const shortSvc = service ? shortServiceName(service) : "";
      const fullMethod =
        shortSvc && !method.includes("/") ? `${shortSvc}/${method}` : method;
      if (!unknownMethods && !pendingMethods.has(fullMethod)) {
        return transport.request(service, method, data, options);
      }

      const timeoutMs =
        options?.timeoutMs !== undefined ? options.timeoutMs : defaultTimeoutMs;
      const startMs = timeoutMs > 0 ? Date.now() : 0;
      const { signal, cleanup } = createDeadlineSignal(options?.signal, timeoutMs);
      let batch: Map<string, RawPreloadFrame[]>;
      try {
        batch = await raceWithSignal(loadBatch(), signal);
      } finally {
        cleanup();
      }

      const entries = batch.get(fullMethod);
      if (entries && entries.length > 0) {
        const idx = entries.findIndex((e) => bytesEqual(e.req, data));
        if (idx !== -1) {
          const [hit] = entries.splice(idx, 1);
          if (entries.length === 0) {
            batch.delete(fullMethod);
            pendingMethods.delete(fullMethod);
          }
          return hit!.resp;
        }
      } else {
        pendingMethods.delete(fullMethod);
      }

      if (timeoutMs > 0) {
        const remaining = timeoutMs - (Date.now() - startMs);
        if (remaining <= 0) {
          throw makeAbortError("TimeoutError", "The operation timed out.");
        }
        return transport.request(service, method, data, {
          ...options,
          timeoutMs: remaining,
        });
      }
      return transport.request(service, method, data, options);
    },
  };
}

async function decodeParallel(
  requestDecoders: DecoderMap,
  responseDecoders: DecoderMap,
  options?: HydratePreloadOptions,
): Promise<DecodedRpc[]> {
  if (typeof window === "undefined") return [];
  const pending = window.__PRELOAD__;
  if (!pending) return [];
  delete window.__PRELOAD__;
  delete window.__PRELOAD_METHODS__;

  try {
    const buf = await pending;
    if (!buf || buf.byteLength === 0) return [];
    return decodeFrames(
      parseRawFrames(buf),
      requestDecoders,
      responseDecoders,
      options,
    );
  } catch (err) {
    options?.onError?.(err, "__preload");
    console.warn("[Preload] Failed to load preload data:", err);
    return [];
  }
}

/**
 * Hydrates server-preloaded RPCs into `registry` in a single call:
 * 1. Synchronously decodes and hydrates inline HTML preloads (`window.__PRELOAD_INLINE__`) before returning.
 * 2. Asynchronously awaits and hydrates parallel `/__preload` entries, then invokes `router.loadInitial()` if provided.
 */
export function hydratePreloaded(
  registry: StoreRegistry,
  requestDecoders: DecoderMap,
  responseDecoders: DecoderMap,
  options?: HydratePreloadOptions,
): Promise<DecodedRpc[]> {
  const inline = readInlinePreloads(requestDecoders, responseDecoders, options);
  if (inline.length > 0) {
    registry.hydrate(inline);
  }

  return decodeParallel(requestDecoders, responseDecoders, options).then(
    async (parallel) => {
      if (parallel.length > 0) {
        registry.hydrate(parallel);
      }
      if (options?.router) {
        await options.router.loadInitial();
      }
      return inline.length > 0 ? [...inline, ...parallel] : parallel;
    },
  );
}
