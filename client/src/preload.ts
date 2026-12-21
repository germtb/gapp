import type { DecodedRpc } from "./store";

declare global {
  interface Window {
    __PRELOAD__?: Promise<ArrayBuffer | null>;
  }
}

export type RpcDeclaration<Method extends string = string> = {
  method: Method;
  params?: Record<string, string>;
};

export type DecoderMap = Record<string, (bytes: Uint8Array) => unknown>;

const textDecoder = new TextDecoder();

// Zero-copy decoder for binary-framed preloads:
// repeated [uint32 methodLen][method UTF-8][uint32 reqLen][req bytes][uint32 respLen][resp bytes]
function decodeBinaryBatch(
  buf: ArrayBuffer,
  requestDecoders: DecoderMap,
  responseDecoders: DecoderMap,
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
    const method = textDecoder.decode(new Uint8Array(buf, off, methodLen));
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

    const reqDecoder = requestDecoders[method];
    const resDecoder = responseDecoders[method];
    if (!resDecoder) {
      console.warn(`[Preload] No decoder for method: ${method}`);
      continue;
    }

    try {
      const request = reqLen > 0 && reqDecoder ? reqDecoder(reqSlice) : {};
      const response = resDecoder(respSlice);
      results.push({ method, request, response });
    } catch (err) {
      console.error(`[Preload] Failed to decode ${method}:`, err);
    }
  }

  return results;
}

// Awaits the in-flight binary preload fetch and decodes all RPC entries zero-copy.
export async function decodeAllPreloaded(
  requestDecoders: DecoderMap,
  responseDecoders: DecoderMap,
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
    return decodeBinaryBatch(buf, requestDecoders, responseDecoders);
  } catch (err) {
    console.warn("[Preload] Failed to load preload data:", err);
    return [];
  }
}
