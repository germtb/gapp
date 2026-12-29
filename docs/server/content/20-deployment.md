---
slug: deployment
title: Deployment
section: Reference
description: Deploying a gapp server to Hetzner, Caddy, Fly.io, and behind load balancers or Cloudflare.
---

# Deployment

A gapp server serves unary RPCs, WebSockets, and your built Vite `public/` directory from a single compiled binary — no Node.js SSR runtime in production.

## Single-binary Docker (Hetzner + Caddy)

```dockerfile
FROM scratch
COPY --from=go /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=go /out/server /server
COPY --from=web /app/public /public
ENV PORT=8080
EXPOSE 8080
ENTRYPOINT ["/server"]
```

Put Caddy in front for automatic HTTPS and HTTP/2 + HTTP/3:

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

## Load balancing & Cloudflare

Keep load balancing completely external (Cloudflare, Caddy, AWS ALB, Fly.io, nginx) — no sticky sessions required:

- **Unary `/rpc/*`**: 100% stateless `POST` calls; round-robin freely across replicas.
- **Preloads**: `preload: "inline"` is 100% stateless. With parallel `preload: true`, if `/__preload?id=...&path=...` lands on a different replica than the HTML request, that replica seamlessly falls back to executing `path` live.
- **WebSockets `/ws/*`**: Standard L7 proxies pin each upgraded connection automatically. For cross-replica broadcasts, use Redis / NATS / Postgres `LISTEN` in your handler.
- **Caching**: `/assets/*` sends `Cache-Control: public, max-age=31536000, immutable` (edge-cacheable). HTML and `/__preload` send `Cache-Control: no-store` so authenticated data is never cached across visitors. Ensure SSL/redirect rules don't `301`/`302` redirect `/rpc/*` requests.

## Health checks & AI index

- Mount `/health` returning `200 {"status":"ok"}` for container and load-balancer checks.
- Machine-readable docs index for AI agents is served at [`/llms.txt`](/llms.txt).
