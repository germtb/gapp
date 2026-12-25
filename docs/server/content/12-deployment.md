---
slug: deployment
title: CLI & Deployment
section: Reference
description: gapp CLI command reference and deploying single-binary Go/Rust apps to Hetzner, Fly.io, and Caddy.
---

# CLI & Deployment

## CLI commands

| Command | Description |
|---|---|
| `gapp init <name>` | Scaffold a project (`--framework react\|vanilla`, `--backend go\|rust`, `--module`, `-y`) |
| `gapp codegen` | Generate Go/Rust + TypeScript + optional Swift (`--project`, `--proto`, `--backend`, `--swift-out`, `--preload-only`) |
| `gapp run [path]` | Run backend server + Vite dev server + proto/route watchers (`-p`/`--port`) |
| `gapp build [path]` | Compile single production binary + Vite assets (`-o`) |

## Deploying to Hetzner (Docker + Caddy)

Every `gapp init` project (and this documentation site itself) ships with a multi-stage `Dockerfile` producing a static `CGO_ENABLED=0` binary or release Rust binary.

```dockerfile
FROM scratch
COPY --from=go /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=go /out/gapp-docs /gapp-docs
COPY --from=web /repo/docs/server/public /public
ENV PORT=8080
EXPOSE 8080
ENTRYPOINT ["/gapp-docs"]
```

Put Caddy in front for automatic Let's Encrypt HTTPS:

```text
gapp.example.com {
    reverse_proxy 127.0.0.1:8080
}
```

## Deploying to Fly.io

```bash
fly launch   # auto-detects Dockerfile
fly deploy
```

## CDN caching notes

- `/assets/*` (via `StaticAssets` / `CachePolicy::Immutable`) sends `Cache-Control: public, max-age=31536000, immutable` — safe to cache indefinitely on Cloudflare or any CDN.
- HTML (`/`, `/docs/*`) and `/__preload` always send `Cache-Control: no-store` so user-specific cookies and preloads are never cached across visitors.
- Every server exposes `/health` returning `200 {"status":"ok"}`.
