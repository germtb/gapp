---
slug: deployment
title: CLI & Deployment
section: Reference
description: CLI command reference and deploying a gapp server to Hetzner, Caddy, and Fly.io.
---

# CLI & Deployment

## CLI commands

| Command | Description |
|---|---|
| `gapp init <name>` | Create a new project (`--server go\|rust`, `--clients react\|vanilla\|ios\|android[,...]`, `--module`, `-y`) |
| `gapp add client <kind>` | Add a `react`, `vanilla`, `ios`, or `android` client to an existing project (`--name`, `--dir`, `--project`) |
| `gapp codegen` | Compile `proto/` for server and all configured clients (`--project`, `--client`, `--proto`, `--preload-only`) |
| `gapp run [path]` | Run server + web client dev server + watchers (`-p`/`--port`, `--client`) |
| `gapp build [path]` | Build production server + web assets (`-o`, `--client`) |
| `gapp call <url> <pkg.Svc/Method> [json]` | Invoke any binary protobuf RPC with JSON input/output (`--project`, `--proto`, `-H`) |

## Single-binary deployment (Hetzner + Caddy)

A gapp server serves RPCs, WebSockets, and your built Vite `public/` directory directly — no Node.js SSR runtime in production.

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
