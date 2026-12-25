import type { StoreRegistry } from "./registry";
import type { DecodedRpc } from "./store";

declare global {
  interface Window {
    __PRELOAD_INLINE__?: string;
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
};

export type DecoderMap = Record<string, (bytes: Uint8Array) => unknown>;

export type HydratePreloadOptions = {
  /** Optional router whose `loadInitial()` runs after parallel preloads settle. */
  router?: { loadInitial(): Promise<void> };
  onError?: (error: unknown, method: string) => void;
};

const textDecoder = new TextDecoder();

// Zero-copy decoder for binary-framed preloads:
// repeated [uint32 methodLen][method UTF-8][uint32 reqLen][req bytes][uint32 respLen][resp bytes]
function decodeBinaryBatch(
  buf: ArrayBuffer,
  requestDecoders: DecoderMap,
  responseDecoders: DecoderMap,
  options?: HydratePreloadOptions,
): DecodedRpc[] {
  const view = new DataView(buf);
  const len = buf.byteLength;
  const results: DecodedRpc[] = [];
  let off = 0;

  while (off < len) {
    if (off + 4 > len) break;
    const methodLen = view.getUint32(off, false);
    off += 4;
    if (off + methodLen > len) break;
    const fullMethod = textDecoder.decode(new Uint8Array(buf, off, methodLen));
    off += methodLen;

    if (off + 4 > len) break;
    const reqLen = view.getUint32(off, false);
    off += 4;
    if (off + reqLen > len) break;
    const reqSlice = new Uint8Array(buf, off, reqLen);
    off += reqLen;

    if (off + 4 > len) break;
    const respLen = view.getUint32(off, false);
    off += 4;
    if (off + respLen > len) break;
    const respSlice = new Uint8Array(buf, off, respLen);
    off += respLen;

    const reqDecoder = requestDecoders[fullMethod];
    const resDecoder = responseDecoders[fullMethod];
    if (!resDecoder) {
      console.warn(`[Preload] No decoder for method: ${fullMethod}`);
      continue;
    }

    try {
      const request = reqLen > 0 && reqDecoder ? reqDecoder(reqSlice) : {};
      const response = resDecoder(respSlice);
      results.push({ method: fullMethod, request, response });
    } catch (err) {
      options?.onError?.(err, fullMethod);
      console.error(`[Preload] Failed to decode ${fullMethod}:`, err);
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

function decodeInline(
  requestDecoders: DecoderMap,
  responseDecoders: DecoderMap,
  options?: HydratePreloadOptions,
): DecodedRpc[] {
  if (typeof window === "undefined") return [];
  const b64 = window.__PRELOAD_INLINE__;
  if (!b64) return [];
  delete window.__PRELOAD_INLINE__;

  try {
    return decodeBinaryBatch(
      decodeBase64ToArrayBuffer(b64),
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

async function decodeParallel(
  requestDecoders: DecoderMap,
  responseDecoders: DecoderMap,
  options?: HydratePreloadOptions,
): Promise<DecodedRpc[]> {
  if (typeof window === "undefined") return [];
  const pending = window.__PRELOAD__;
  if (!pending) return [];
  delete window.__PRELOAD__;

  try {
    const buf = await pending;
    if (!buf || buf.byteLength === 0) return [];
    return decodeBinaryBatch(buf, requestDecoders, responseDecoders, options);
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
  const inline = decodeInline(requestDecoders, responseDecoders, options);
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
