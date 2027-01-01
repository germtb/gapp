---
slug: deployment
title: Deployment
section: Reference
description: Deploying a gapp server to Hetzner, Caddy, Fly.io, and behind load balancers or Cloudflare.
---

# Deployment

A gapp server serves unary RPCs, WebSockets, and your built Vite `public/` directory from one compiled server binary alongside your static `public/` assets.

## Single-binary Docker (Hetzner + Caddy)

`gapp init` generates a complete multi-stage `Dockerfile` whose final image contains only the static server binary and built Vite assets:

```dockerfile
# Final runtime stage (following server and Vite build stages)
FROM scratch
COPY --from=server-builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=server-builder /out/server /server
COPY --from=web-builder /app/public /public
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

## Load balancing

Load balancing is completely external (Cloudflare, Caddy, AWS ALB, Fly.io, nginx) and requires no sticky sessions:

- **Unary `/rpc/*`**: Stateless at the transport layer; round-robin freely across replicas backed by your database/session store.
- **Preloads**: `preload: "inline"` needs no cross-replica state. With parallel `preload: true`, if `/__preload?id=...&path=...` lands on a different replica than the HTML request, that replica seamlessly falls back to executing `path` live.
- **WebSockets `/ws/*`**: Standard L7 proxies pin each upgraded connection automatically. For cross-replica broadcasts, use Redis / NATS / Postgres `LISTEN` in your handler.
- **Caching**: `/assets/*` sends `Cache-Control: public, max-age=31536000, immutable` (edge-cacheable). HTML and `/__preload` send `Cache-Control: no-store` so authenticated data is never cached across visitors. Ensure SSL/redirect rules don't `301`/`302` redirect `/rpc/*` requests.

## CORS for split origins

When your web app and gapp server run on different origins (`app.example.com` → `api.example.com`), pass the same `CORSConfig` to both `Dispatcher` and `WsConfig`, and pass `url: "https://api.example.com/rpc"` (plus `credentials: "include"` for cross-origin cookies) to `createClient()`:

### Go

```go
cors := gapp.CORSConfig{
	AllowedOrigins: []string{"https://app.example.com"},
	ExposedHeaders: []string{"X-Request-ID"},
}
d := gapp.NewDispatcher(gapp.WithCORS(cors))
wsCfg := gapp.WsConfig{CORS: &cors, Auth: verifyWs}
```

### Rust

```rust
let cors = gapp::CorsConfig {
    allowed_origins: vec!["https://app.example.com".into()],
    exposed_headers: vec!["X-Request-ID".into()],
    ..Default::default()
};
let mut d = Dispatcher::new().with_cors(cors.clone());
let ws_cfg = gapp::WsConfig::default().with_cors(cors).with_auth(verify_ws);
```

## Health checks

Mount `/health` returning `200 {"status":"ok"}` for container and load-balancer checks.

## AI agents

The full docs index is served in plain Markdown at [`/llms.txt`](/llms.txt).
