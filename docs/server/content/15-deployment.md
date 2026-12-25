---
slug: deployment
title: CLI & Deployment
section: Reference
description: CLI command reference and deploying single-binary Go or Rust apps to Hetzner, Caddy, and Fly.io.
---

# CLI & Deployment

## CLI commands

| Command | Description |
|---|---|
| `gapp init <name>` | Create a new project (`--framework react\|vanilla`, `--backend go\|rust`, `--module`, `-y`) |
| `gapp codegen` | Compile `proto/` and route preloads (`--project`, `--proto`, `--backend`, `--swift-out`, `--preload-only`) |
| `gapp run [path]` | Run backend + Vite dev server + proto/route watchers (`-p`/`--port`) |
| `gapp build [path]` | Build production binary + Vite assets (`-o`) |
| `gapp call <url> <pkg.Svc/Method> [json]` | Invoke any binary protobuf RPC with JSON input/output (`--project`, `--proto`, `-H`) |

## Single-binary deployment (Hetzner + Caddy)

A Go or Rust gapp production server compiles to a single static binary alongside your built Vite `public/` directory — no Node.js runtime on the server.

```dockerfile
FROM scratch
COPY --from=go /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=go /out/server /server
COPY --from=web /app/public /public
ENV PORT=8080
EXPOSE 8080
ENTRYPOINT ["/server"]
```

Put Caddy in front for automatic HTTPS:

```text
app.example.com {
    encode zstd gzip
    reverse_proxy 127.0.0.1:8080
}
```

## Fly.io

```bash
fly launch
fly deploy
```

## Caching & health checks

- `/assets/*` sends `Cache-Control: public, max-age=31536000, immutable` (safe for Cloudflare or any CDN).
- HTML responses and `/__preload` always send `Cache-Control: no-store` so user-specific cookies and inline preloads are never cached across visitors.
- Mount `/health` returning `200 {"status":"ok"}` for container and load-balancer checks.
- Machine-readable docs index for AI agents is served at [`/llms.txt`](/llms.txt).
