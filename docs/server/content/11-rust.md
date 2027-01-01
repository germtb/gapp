---
slug: rust
title: Rust
section: Servers
description: Composable Axum/Prost GappApp builder, async auth middleware, RpcEvent observability, and single-source gapp-build.
---

# Rust

The `gapp-rs` crate (imported as `gapp`, Axum 0.8 + Prost 0.13, MSRV 1.88) implements the gapp wire protocol, verified by differential fuzzing and cross-language conformance tests.

```toml
# Cargo.toml
[dependencies]
gapp-rs = "0.11.0"

[build-dependencies]
gapp-build = "0.11.0"
```

```rust
use std::sync::Arc;
use gapp::{
    CachePolicy, Dispatcher, GappApp, PreloadEngine, PreloadEngineConfig,
    RpcError, async_auth_middleware,
};

let mut d = Dispatcher::new();
d.observe(|ev| {
    tracing::info!(
        method = %ev.method,
        source = ev.source.as_str(),
        status = ev.status,
        ms = ev.duration.as_millis(),
        "rpc"
    );
});
d.use_middleware(async_auth_middleware(move |headers| {
    let db = db.clone();
    async move {
        let Some(tok) = gapp::bearer_token(&headers) else { return Ok(None) };
        db.authenticate(tok).await.map_err(RpcError::internal)
    }
}));
generated::service::register_tasks(&mut d, Arc::clone(&state));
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
    .merge(generated::service::chat_streams(ws_cfg, Arc::clone(&state)))
    .merge(extra_axum_routes)
    .into_router();
```

## Observability in Axum middleware

Every HTTP RPC response also attaches its resolved `gapp::RpcEvent` into `response.extensions()`. Outer Axum/Tower middleware can read `response.extensions().get::<gapp::RpcEvent>()` to log canonical method names (`Tasks/CreateTask`) instead of Axum's generic `/rpc/{*method}` route template. Inside handlers, `ctx.source` (`RpcSource::Http` vs `RpcSource::Preload`) reports whether the call originated from HTTP or a server-side preload.

## Single-source `gapp-build`

In multi-crate Cargo workspaces, `gapp-build` lets shared domain/engine crates consume generated Prost structs without depending on `axum`, `tokio`, or the `gapp` server runtime:

```rust
// crates/protocol/build.rs  (deps: prost only; build-dep: gapp-build)
fn main() {
    gapp_build::compile_shared_models().unwrap();
}

// crates/server/build.rs  (build-dep: gapp-build)
fn main() {
    gapp_build::compile().unwrap();
}
```

Both build scripts read the same `server` configuration from `gapp.json` (`sharedModels`, `externPaths`, `btreeMap`, `typeAttributes`, `fieldAttributes`) and emit `cargo:rerun-if-changed` automatically.
