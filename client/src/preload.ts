import type { DecodedRpc } from "./store";

declare global {
  interface Window {
    __BOOTSTRAP__?: unknown;
    __PRELOAD__?: Promise<ArrayBuffer | null>;
  }
}

/** Synchronously reads server-embedded `window.__BOOTSTRAP__` data on frame 0 (e.g. `{ id, username }`). */
export function getBootstrapData<T = unknown>(consume = false): T | undefined {
  if (typeof window === "undefined") {
    return undefined;
  }
  const value = window.__BOOTSTRAP__ as T | undefined;
  if (consume && value !== undefined) {
    delete window.__BOOTSTRAP__;
  }
  return value;
}

export type RpcDeclaration<Method extends string = string> = {
  method: Method;
  params?: Record<string, string>;
  /** Set `false` for authenticated/client-only route RPCs that must not run during unauthenticated HTML preload (default: true). */
  preload?: boolean;
};

export type DecoderMap = Record<string, (bytes: Uint8Array) => unknown>;

export type DecodePreloadOptions = {
  onError?: (error: unknown, method: string) => void;
};

const textDecoder = new TextDecoder();

// Zero-copy decoder for binary-framed preloads:
// repeated [uint32 methodLen][method UTF-8][uint32 reqLen][req bytes][uint32 respLen][resp bytes]
function decodeBinaryBatch(
  buf: ArrayBuffer,
  requestDecoders: DecoderMap,
  responseDecoders: DecoderMap,
  options?: DecodePreloadOptions,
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

// Awaits the in-flight binary preload fetch and decodes all RPC entries zero-copy.
export async function decodeAllPreloaded(
  requestDecoders: DecoderMap,
  responseDecoders: DecoderMap,
  options?: DecodePreloadOptions,
): Promise<DecodedRpc[]> {
  if (typeof window === "undefined") {
    return [];
  }

  const pending = window.__PRELOAD__;
  if (!pending) {
    return [];
  }
  delete window.__PRELOAD__;

  try {
    const buf = await pending;
    if (!buf || buf.byteLength === 0) {
      return [];
    }
    return decodeBinaryBatch(buf, requestDecoders, responseDecoders, options);
  } catch (err) {
    options?.onError?.(err, "__preload");
    console.warn("[Preload] Failed to load preload data:", err);
    return [];
  }
}
