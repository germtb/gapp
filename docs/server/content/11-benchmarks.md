---
slug: benchmarks
title: Benchmarks
section: Reference
description: Real HTTP throughput, memory, binary size, and client JS bundle comparisons (Go & Rust gapp vs Next.js 15).
---

# Benchmarks

Measured on Apple M5 Max (100-item payload, 16 concurrent HTTP clients, gzip enabled):

| Framework | RPC / API req/s | RPC p50 | Page + Preload req/s | Page p50 | RSS Memory | Binary / First-Load JS |
|---|---:|---:|---:|---:|---:|---:|
| **Rust `gapp --release`** | **48,105** | 274 µs | **21,714** | 696 µs | **15.8 MB** | 3.2 MB bin / 13 KB gz client |
| **Go `gapp`** | **41,029** | 322 µs | **20,149** | 754 µs | 81.7 MB | 13.6 MB bin / 13 KB gz client |
| **Next.js 15.5 (`next start`)** | 3,875 | 3.37 ms | 660 | 22.47 ms | 395.4 MB | 103 KB gz first-load JS |

## Isolated Go hot-path allocations

```text
BenchmarkDispatcher_RPC_100            4156 ns/op    0 B/op   0 allocs/op
BenchmarkDispatcher_RPC_Gzip_100      15633 ns/op   79 B/op   0 allocs/op
BenchmarkPreload_ServeHTML_Static        49 ns/op    0 B/op   0 allocs/op
BenchmarkPreload_BinaryEndpoint_100    4166 ns/op    0 B/op   0 allocs/op
```

## Client bundle size

| Package | Runtime deps | Gzipped size |
|---|---:|---:|
| `@gapp/client` | 0 | **11.2 KB** |
| `@gapp/react` | 0 | **1.8 KB** |
| **Total client framework** | **0** | **13.0 KB** |

## Run benchmarks yourself

```bash
go test -run=^$ -bench=. -benchmem ./...
npm run bench
```
