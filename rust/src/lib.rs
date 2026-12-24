pub mod auth;
pub mod error;
pub mod preload;
pub mod rpc;

use std::path::Path;
use std::sync::Arc;

use axum::Router;
use axum::body::Body;
use axum::extract::Request;
use axum::response::Response;
use axum::routing::{any, get};
use http::{HeaderValue, Method, header};
use tower::ServiceExt;
use tower_http::compression::CompressionLayer;
use tower_http::services::ServeDir;

pub use auth::{auth_middleware, auth_token, has_auth_token, insert_auth_token, require_auth};
pub use error::{
    CODE_ALREADY_EXISTS, CODE_INTERNAL, CODE_NOT_FOUND, CODE_PERMISSION_DENIED, CODE_RATE_LIMITED,
    CODE_UNAUTHENTICATED, CODE_VALIDATION_ERROR, RpcError,
};
pub use preload::{
    BuildRequestFn, HeadFn, PageMeta, PreloadEngine, PreloadEngineConfig, RouteSpec, RpcSpec,
};
pub use rpc::{CorsConfig, Dispatcher, Middleware, RawHandler, RpcContext};

/// Returns just the `/rpc` and `/rpc/*` routes for incremental adoption inside an existing Axum router.
pub fn rpc_routes(dispatcher: Arc<Dispatcher>) -> Router {
    let d_root = Arc::clone(&dispatcher);
    let d_slash = Arc::clone(&dispatcher);
    let d_sub = dispatcher;

    Router::new()
        .route(
            "/rpc",
            any(move |req: Request<Body>| {
                let d = Arc::clone(&d_root);
                async move { d.serve_http(req).await }
            }),
        )
        .route(
            "/rpc/",
            any(move |req: Request<Body>| {
                let d = Arc::clone(&d_slash);
                async move { d.serve_http(req).await }
            }),
        )
        .route(
            "/rpc/{*method}",
            any(move |req: Request<Body>| {
                let d = Arc::clone(&d_sub);
                async move { d.serve_http(req).await }
            }),
        )
}

/// Builds a complete gapp Axum router with `/health`, `/assets/*` (immutable), `/rpc/*`, `/__preload`, `/`, and gzip compression.
pub fn router(dispatcher: Arc<Dispatcher>, preload: Arc<PreloadEngine>, assets_dir: impl AsRef<Path>) -> Router {
    let p_pre = Arc::clone(&preload);
    let p_html = preload;
    let serve_assets = ServeDir::new(assets_dir);

    Router::new()
        .route(
            "/health",
            get(|| async {
                let mut resp = Response::new(Body::from(r#"{"status":"ok"}"#));
                resp.headers_mut().insert(
                    header::CONTENT_TYPE,
                    HeaderValue::from_static("application/json"),
                );
                resp
            }),
        )
        .route(
            "/assets/{*file}",
            get(move |req: Request<Body>| {
                let svc = serve_assets.clone();
                async move {
                    let method = req.method().clone();
                    let stripped = strip_prefix(req, "/assets");
                    let mut resp = svc
                        .oneshot(stripped)
                        .await
                        .unwrap_or_else(|e| match e {});
                    if (method == Method::GET || method == Method::HEAD)
                        && resp.status().is_success()
                    {
                        resp.headers_mut().insert(
                            header::CACHE_CONTROL,
                            HeaderValue::from_static("public, max-age=31536000, immutable"),
                        );
                    }
                    resp
                }
            }),
        )
        .merge(rpc_routes(dispatcher))
        .route(
            "/__preload",
            any(move |req: Request<Body>| {
                let p = Arc::clone(&p_pre);
                async move { p.handle_preload_endpoint(req).await }
            }),
        )
        .fallback(any(move |req: Request<Body>| {
            let p = Arc::clone(&p_html);
            async move { p.serve_html(req).await }
        }))
        .layer(CompressionLayer::new().gzip(true))
}

fn strip_prefix(mut req: Request<Body>, prefix: &str) -> Request<Body> {
    let new_path = req
        .uri()
        .path()
        .strip_prefix(prefix)
        .filter(|s| !s.is_empty())
        .unwrap_or("/");
    if let Ok(uri) = new_path.parse() {
        *req.uri_mut() = uri;
    }
    req
}

/// Starts the HTTP server on `addr` with graceful SIGINT/SIGTERM shutdown.
pub async fn listen_and_serve(addr: &str, app: Router) -> std::io::Result<()> {
    let listener = tokio::net::TcpListener::bind(addr).await?;
    axum::serve(listener, app)
        .with_graceful_shutdown(shutdown_signal())
        .await
}

async fn shutdown_signal() {
    let ctrl_c = async {
        let _ = tokio::signal::ctrl_c().await;
    };
    #[cfg(unix)]
    let terminate = async {
        if let Ok(mut sig) = tokio::signal::unix::signal(tokio::signal::unix::SignalKind::terminate()) {
            sig.recv().await;
        }
    };
    #[cfg(not(unix))]
    let terminate = std::future::pending::<()>();

    tokio::select! {
        _ = ctrl_c => {},
        _ = terminate => {},
    }
}
