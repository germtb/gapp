import crypto from "node:crypto";
import fs from "node:fs";
import zlib from "node:zlib";

// Minimal zero-dep protobuf wire encoder/decoder matching proto3 wire format
class WireWriter {
  constructor() {
    this.chunks = [];
    this.len = 0;
  }
  varint(v) {
    let n = BigInt(v);
    const out = [];
    while (n > 0x7fn) {
      out.push(Number((n & 0x7fn) | 0x80n));
      n >>= 7n;
    }
    out.push(Number(n));
    const b = Buffer.from(out);
    this.chunks.push(b);
    this.len += b.length;
  }
  tag(field, wireType) {
    this.varint((field << 3) | wireType);
  }
  string(field, s) {
    if (!s) return;
    const b = Buffer.from(s, "utf8");
    this.tag(field, 2);
    this.varint(b.length);
    this.chunks.push(b);
    this.len += b.length;
  }
  bool(field, v) {
    if (!v) return;
    this.tag(field, 0);
    this.varint(1);
  }
  int64(field, v) {
    if (!v) return;
    this.tag(field, 0);
    this.varint(v);
  }
  double(field, v) {
    if (!v) return;
    this.tag(field, 1);
    const b = Buffer.allocUnsafe(8);
    b.writeDoubleLE(v, 0);
    this.chunks.push(b);
    this.len += 8;
  }
  message(field, inner) {
    this.tag(field, 2);
    this.varint(inner.length);
    this.chunks.push(inner);
    this.len += inner.length;
  }
  finish() {
    return Buffer.concat(this.chunks, this.len);
  }
}

const words = [
  "alpha", "bravo", "charlie", "delta", "echo", "foxtrot", "golf", "hotel",
  "india", "juliet", "kilo", "lima", "mike", "november", "oscar", "papa",
  "metric", "latency", "server", "client", "router", "proto", "binary",
  "query", "cache", "index", "token", "session", "deploy", "worker",
];
let seed = 42;
const rand = () => (seed = (seed * 1664525 + 1013904223) >>> 0) / 4294967296;
const randTitle = () =>
  Array.from({ length: 5 }, () => words[Math.floor(rand() * words.length)]).join(" ");

function makeVariedItems(n) {
  return Array.from({ length: n }, (_, i) => ({
    id: crypto.createHash("sha256").update("id:" + i).digest("hex").slice(0, 16),
    title: randTitle(),
    completed: rand() > 0.5,
    createdAt: 1700000000000 + Math.floor(rand() * 1e9),
    score: Math.round(rand() * 10000) / 100,
    count: Math.floor(rand() * 50000),
    status: Math.floor(rand() * 5),
  }));
}

function encodeItemsProto(items) {
  const w = new WireWriter();
  for (const it of items) {
    const iw = new WireWriter();
    iw.string(1, it.id);
    iw.string(2, it.title);
    iw.bool(3, it.completed);
    iw.int64(4, it.createdAt);
    iw.double(5, it.score);
    iw.int64(6, it.count);
    iw.int64(7, it.status);
    w.message(1, iw.finish());
  }
  return w.finish();
}

function encodeBinaryPreload(method, req, resp) {
  const m = Buffer.from(method, "utf8");
  const buf = Buffer.allocUnsafe(12 + m.length + req.length + resp.length);
  let off = 0;
  buf.writeUInt32BE(m.length, off); off += 4;
  m.copy(buf, off); off += m.length;
  buf.writeUInt32BE(req.length, off); off += 4;
  req.copy(buf, off); off += req.length;
  buf.writeUInt32BE(resp.length, off); off += 4;
  resp.copy(buf, off);
  return buf;
}

const gz = (b) => zlib.gzipSync(b, { level: 6 }).length;
const br = (b) =>
  zlib.brotliCompressSync(b, {
    params: { [zlib.constants.BROTLI_PARAM_QUALITY]: 5 },
  }).length;

for (const n of [10, 100, 1000]) {
  const items = makeVariedItems(n);
  const jsonBuf = Buffer.from(JSON.stringify({ items }));
  const protoBuf = encodeItemsProto(items);
  const binaryPreload = encodeBinaryPreload("GetItems", Buffer.alloc(0), protoBuf);
  const oldBase64Preload = Buffer.from(
    JSON.stringify([{ method: "GetItems", requestBytes: "", responseBytes: protoBuf.toString("base64") }]),
  );

  console.log(`\n=== ${n} varied items ===`);
  console.table({
    "RPC: JSON":              { raw: jsonBuf.length,          gzip: gz(jsonBuf),          brotli: br(jsonBuf) },
    "RPC: Protobuf":          { raw: protoBuf.length,         gzip: gz(protoBuf),         brotli: br(protoBuf) },
    "Preload: Binary (now)":  { raw: binaryPreload.length,    gzip: gz(binaryPreload),    brotli: br(binaryPreload) },
    "Preload: Base64 (old)":  { raw: oldBase64Preload.length, gzip: gz(oldBase64Preload), brotli: br(oldBase64Preload) },
  });
}

// Numeric-heavy dataset
const pts = Array.from({ length: 500 }, (_, i) => ({
  ts: 1700000000 + i * 60,
  lat: 37.7 + rand() * 0.2,
  lng: -122.4 + rand() * 0.2,
  val: Math.floor(rand() * 100000),
}));
const jsonPts = Buffer.from(JSON.stringify({ pts }));
const pw = new WireWriter();
for (const p of pts) {
  const iw = new WireWriter();
  iw.int64(1, p.ts);
  iw.double(2, p.lat);
  iw.double(3, p.lng);
  iw.int64(4, p.val);
  pw.message(1, iw.finish());
}
const protoPts = pw.finish();
const binPreloadPts = encodeBinaryPreload("GetMetrics", Buffer.alloc(0), protoPts);
const oldB64Pts = Buffer.from(
  JSON.stringify([{ method: "GetMetrics", requestBytes: "", responseBytes: protoPts.toString("base64") }]),
);

console.log(`\n=== 500 numeric points ===`);
console.table({
  "RPC: JSON":             { raw: jsonPts.length,       gzip: gz(jsonPts),       brotli: br(jsonPts) },
  "RPC: Protobuf":         { raw: protoPts.length,      gzip: gz(protoPts),      brotli: br(protoPts) },
  "Preload: Binary (now)": { raw: binPreloadPts.length, gzip: gz(binPreloadPts), brotli: br(binPreloadPts) },
  "Preload: Base64 (old)": { raw: oldB64Pts.length,     gzip: gz(oldB64Pts),     brotli: br(oldB64Pts) },
});

// Built package sizes
console.log(`\n=== Package bundle sizes ===`);
const distFiles = [
  "client/dist/index.js",
  "client/dist/vitePlugin.js",
  "react/dist/index.js",
];
const rows = {};
for (const f of distFiles) {
  if (fs.existsSync(f)) {
    const b = fs.readFileSync(f);
    rows[f] = { raw: b.length, gzip: gz(b), brotli: br(b) };
  }
}
console.table(rows);
