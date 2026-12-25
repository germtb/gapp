---
slug: go-server
title: Go Server
section: Runtimes
description: Go Dispatcher, PreloadEngine, Observability, AuthMiddleware, SetCookie, Compress, and StaticAssets.
---

# Go Server

Import `github.com/germtb/gapp`. All HTTP hot paths use pooled byte buffers and pre-compiled route tables.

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
		slog.Info("rpc",
			"method", ev.Method,
			"source", ev.Source.String(),
			"status", ev.Status,
			"ms", ev.Duration.Milliseconds(),
		)
	})
	d.Use(gapp.AuthMiddleware(func(r *http.Request) any {
		return authenticate(r)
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

## Primitives

- **`gapp.Handle` / `gapp.HandleRaw`**: Registers typed protobuf or low-level handlers.
- **`gapp.AuthMiddleware` / `gapp.RequireAuth` / `gapp.AuthToken[T]`**: Generic typed auth context across RPCs and preloads.
- **`gapp.SetCookie` / `gapp.SetResponseHeader` / `gapp.AddResponseHeader`**: Sets outgoing headers from typed handlers without exposing `http.ResponseWriter`.
- **`d.Observe` / `gapp.WithObserver`**: Cardinality-safe RPC metrics (`ev.Method` is always a registered method or `"<unknown>"`).
- **`gapp.Compress` & `gapp.StaticAssets`**: Pooled gzip compression and `Cache-Control: immutable` asset serving.
- **`gapp.ListenAndServe`**: Graceful `SIGINT`/`SIGTERM` shutdown with safe server timeouts.
