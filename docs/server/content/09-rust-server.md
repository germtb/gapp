---
slug: rust-server
title: Rust Server & gapp-build
section: Backends
description: Composable Axum/Prost GappApp builder, async auth middleware, Set-Cookie, observability, and single-source gapp-build.
---

# Rust Server & `gapp-build`

The `gapp` crate (Axum 0.8 + Prost 0.13, MSRV 1.88) is wire-identical to Go, and `gapp-build` eliminates duplicate `build.rs` Prost configuration across Cargo workspaces.

## Composable `GappApp` server

```rust
use std::sync::Arc;
use gapp::{CachePolicy, Dispatcher, GappApp, PreloadEngine, PreloadEngineConfig, RpcError, async_auth_middleware};

let mut d = Dispatcher::new();
d.observe(|ev| {
    tracing::info!(method = %ev.method, status = ev.status, ms = ev.duration.as_millis(), "rpc");
});
d.use_middleware(async_auth_middleware(move |headers| {
    let db = db.clone();
    async move {
        let Some(tok) = gapp::bearer_token(&headers) else { return Ok(None) };
        db.authenticate(tok).await.map_err(RpcError::internal)
    }
}));
generated::service::register_decks(&mut d, Arc::clone(&state));
let dispatcher = d.into_shared();

let preload = PreloadEngine::new(PreloadEngineConfig {
    routes: generated::preload_routes::route_preloads(),
    global_rpcs: generated::preload_routes::global_preloads(),
    dispatcher: Some(Arc::clone(&dispatcher)),
    build_request: Some(Arc::new(generated::service::build_preload_request)),
    public_dir: "public".into(),
    ..Default::default()
});

let router = GappApp::new(dispatcher)
    .preload(preload)
    .mount_assets("/static", "public/static", CachePolicy::Immutable)
    .health_path("/v1/health")
    .ws("/v1/ws", ws_cfg, handle_ws)
    .merge(custom_axum_router)
    .into_router();
```

## Response headers, cookies & observability

- **`ctx.set_cookie("session=...; Path=/; HttpOnly; Secure; SameSite=Lax")`** — Appends `Set-Cookie` on RPCs and preloads (including `401` cookie clears).
- **`ctx.set_response_header` / `ctx.append_response_header`** — Sets arbitrary response headers without ever corrupting `Content-Type`.
- **`response.extensions().get::<gapp::RpcEvent>()`** — Every HTTP RPC response carries its resolved `RpcEvent`, so outer Axum/Tower middleware can log canonical method names instead of `/rpc/{*method}`.

## Single-source `gapp-build`

In multi-crate workspaces where a `protocol` or `engine` crate shares protobuf models without depending on `axum`/`gapp`:

```rust
// crates/protocol/build.rs (deps: prost only; build-dep: gapp-build)
fn main() {
    gapp_build::compile_shared_models().unwrap();
}

// crates/server/build.rs (build-dep: gapp-build)
fn main() {
    gapp_build::compile().unwrap();
}
```

Both crates read the same `codegen.rust` block in `gapp.json` (`sharedModels`, `externPaths`, `btreeMap`, `typeAttributes`, `fieldAttributes`) and emit `cargo:rerun-if-changed` automatically.
