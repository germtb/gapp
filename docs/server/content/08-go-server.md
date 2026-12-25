---
slug: go-server
title: Go Server Runtime
section: Backends
description: Zero-allocation Go Dispatcher, PreloadEngine, AuthMiddleware, SetCookie, Observe, Compress, and StaticAssets.
---

# Go Server Runtime

Import `github.com/germtb/gapp`. All hot paths use pooled buffers and pre-compiled routes.

## Minimal server

```go
package main

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/germtb/gapp"
	pb "myapp/generated"
)

func main() {
	d := gapp.NewDispatcher()
	d.Observe(func(ctx context.Context, ev gapp.RpcEvent) {
		slog.Info("rpc", "method", ev.Method, "status", ev.Status, "ms", ev.Duration.Milliseconds())
	})
	d.Use(gapp.AuthMiddleware(func(r *http.Request) any {
		c, err := r.Cookie("session")
		if err != nil {
			return nil
		}
		return validateSession(c.Value)
	}))

	pb.RegisterApp(d, &App{})

	preload := gapp.NewPreloadEngine(gapp.PreloadEngineConfig{
		Routes:     pb.RoutePreloads,
		GlobalRpcs: pb.GlobalPreloads,
		Dispatcher: d,
		PublicDir:  "public",
		HtmlPath:   "public/index.html",
	})

	mux := http.NewServeMux()
	mux.Handle("/assets/", http.StripPrefix("/assets/", gapp.StaticAssets("public/assets")))
	mux.Handle("/rpc/", d)
	mux.HandleFunc("/__preload", preload.HandlePreloadEndpoint)
	mux.HandleFunc("/", preload.ServeHTML)

	_ = gapp.ListenAndServe(":8080", gapp.Compress(mux))
}
```

## Key primitives

- **`gapp.Handle(d, "pkg.Svc/Method", fn)`** — Registers a typed protobuf handler (generated `Register<Svc>` calls this for you).
- **`gapp.AuthMiddleware` / `gapp.RequireAuth` / `gapp.AuthToken[T](ctx)`** — Generic auth middleware shared across `/rpc/*` and `/__preload`.
- **`gapp.SetCookie(ctx, &http.Cookie{...})` / `gapp.SetResponseHeader` / `gapp.AddResponseHeader`** — Set HTTP response headers from typed handlers (forwarded on RPCs and preloads; preserves multiple `Set-Cookie` headers).
- **`d.Observe(fn)` / `gapp.WithObserver(fn)`** — Cardinality-safe observability (`ev.Method` is always a registered method or `"<unknown>"`).
- **`gapp.Compress(h)`** — Pooled gzip compression for responses >= 1 KB.
- **`gapp.StaticAssets(dir)`** — Immutable `Cache-Control: public, max-age=31536000, immutable` for Vite hashed assets.
- **`gapp.ListenAndServe(addr, h)`** — Graceful shutdown on `SIGINT`/`SIGTERM` with safe HTTP timeouts.
