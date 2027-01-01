pub mod auth;
pub mod error;
pub mod preload;
pub mod rpc;
pub mod ws;

use std::path::{Path, PathBuf};
use std::sync::Arc;

use axum::body::Body;
use axum::extract::Request;
use axum::response::Response;
use axum::routing::{any, get};
use http::{HeaderValue, Method, header};
use prost::Message;
use tower::ServiceExt;
use tower_http::compression::CompressionLayer;
use tower_http::services::ServeDir;

pub use axum::Router;
pub use auth::{
    async_auth_middleware, auth_middleware, auth_token, bearer_token, has_auth_token,
    insert_auth_token, require_auth,
};
pub use error::{
    CODE_ALREADY_EXISTS, CODE_INTERNAL, CODE_NOT_FOUND, CODE_PERMISSION_DENIED, CODE_RATE_LIMITED,
    CODE_UNAUTHENTICATED, CODE_UNAVAILABLE, CODE_VALIDATION_ERROR, RpcError,
};
pub use preload::{
    BuildRequestFn, ExtendContextFn, HeadFn, PageMeta, PreloadEngine, PreloadEngineConfig,
    RouteSpec, RpcSpec,
};
pub use rpc::{
    BoxFuture, CorsConfig, DEFAULT_MAX_BODY_BYTES, Dispatcher, Middleware, Observer, RawHandler,
    RpcContext, RpcEvent, RpcSource, UNKNOWN_RPC_METHOD,
};
pub use ws::{
    DEFAULT_WS_MAX_MESSAGE_BYTES, DEFAULT_WS_PING_INTERVAL, WS_AUTH_B64_PREFIX, WS_AUTH_PREFIX,
    WS_SUBPROTOCOL, WsConfig, WsConn, WsError, WsReceiver, WsSender, ws_bearer_token, ws_route,
};

/// Cache-Control policy for mounted static asset directories.
#[derive(Clone, Debug)]
pub enum CachePolicy {
    /// Content-hashed immutable bundles (`public, max-age=31536000, immutable`).
    Immutable,
    /// Public cache for `secs` seconds (`public, max-age=<secs>`).
    MaxAge(u64),
    /// Revalidate on every request (`no-cache`).
    NoCache,
}

impl CachePolicy {
    fn header_value(&self) -> HeaderValue {
        match self {
            CachePolicy::Immutable => {
                HeaderValue::from_static("public, max-age=31536000, immutable")
            }
            CachePolicy::MaxAge(secs) => HeaderValue::from_str(&format!("public, max-age={secs}"))
                .unwrap_or_else(|_| HeaderValue::from_static("no-cache")),
            CachePolicy::NoCache => HeaderValue::from_static("no-cache"),
        }
    }
}

struct AssetMount {
    prefix: String,
    dir: PathBuf,
    cache: CachePolicy,
}

/// Composable builder for mounting gapp alongside existing Axum routes, WebSockets, and multiple asset mounts.
pub struct GappApp {
    dispatcher: Arc<Dispatcher>,
    preload: Option<Arc<PreloadEngine>>,
    assets: Vec<AssetMount>,
    health_path: Option<String>,
    extra_routers: Vec<Router>,
    gzip: bool,
}

impl GappApp {
    pub fn new(dispatcher: Arc<Dispatcher>) -> Self {
        Self {
            dispatcher,
            preload: None,
            assets: Vec::new(),
            health_path: Some("/health".to_string()),
            extra_routers: Vec::new(),
            gzip: true,
        }
    }

    pub fn preload(mut self, preload: Arc<PreloadEngine>) -> Self {
        self.preload = Some(preload);
        self
    }

    /// Mounts a static directory at `prefix` (e.g. `"/static"`, `"/assets"`, `"/card-art"`) with a cache policy.
    pub fn mount_assets(
        mut self,
        prefix: impl Into<String>,
        dir: impl AsRef<Path>,
        cache: CachePolicy,
    ) -> Self {
        self.assets.push(AssetMount {
            prefix: prefix.into(),
            dir: dir.as_ref().to_path_buf(),
            cache,
        });
        self
    }

    /// Overrides the default `/health` endpoint path.
    pub fn health_path(mut self, path: impl Into<String>) -> Self {
        self.health_path = Some(path.into());
        self
    }

    /// Disables the built-in `/health` route so the application can supply its own.
    pub fn without_health(mut self) -> Self {
        self.health_path = None;
        self
    }

    /// Merges an existing Axum `Router` (custom HTTP endpoints, operational routes).
    pub fn merge(mut self, router: Router) -> Self {
        self.extra_routers.push(router);
        self
    }

    /// Mounts a typed binary-protobuf WebSocket endpoint at `path` (e.g. `"/v1/ws"`).
    pub fn ws<In, Out, F, Fut>(
        mut self,
        path: impl Into<String>,
        config: WsConfig,
        handler: F,
    ) -> Self
    where
        In: Message + Default + 'static,
        Out: Message + 'static,
        F: Fn(WsConn<In, Out>) -> Fut + Send + Sync + 'static,
        Fut: std::future::Future<Output = ()> + Send + 'static,
    {
        self.extra_routers
            .push(Router::new().route(&path.into(), ws_route(config, handler)));
        self
    }

    pub fn compression(mut self, enabled: bool) -> Self {
        self.gzip = enabled;
        self
    }

    pub fn into_router(self) -> Router {
        let mut r = Router::new();

        if let Some(health) = self.health_path {
            r = r.route(
                &health,
                get(|| async {
                    let mut resp = Response::new(Body::from(r#"{"status":"ok"}"#));
                    resp.headers_mut().insert(
                        header::CONTENT_TYPE,
                        HeaderValue::from_static("application/json"),
                    );
                    resp
                }),
            );
        }

        for mount in self.assets {
            r = r.merge(asset_mount_router(&mount.prefix, &mount.dir, mount.cache));
        }

        r = r.merge(rpc_routes(self.dispatcher));

        for extra in self.extra_routers {
            r = r.merge(extra);
        }

        if let Some(preload) = self.preload {
            let p_pre = Arc::clone(&preload);
            let p_html = preload;
            r = r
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
                }));
        }

        if self.gzip {
            r = r.layer(CompressionLayer::new().gzip(true));
        }
        r
    }
}

fn asset_mount_router(prefix: &str, dir: &Path, cache: CachePolicy) -> Router {
    let normalized = format!("/{}", prefix.trim_matches('/'));
    let pattern = format!("{normalized}/{{*file}}");
    let serve_dir = ServeDir::new(dir);
    let cache_hdr = cache.header_value();

    Router::new().route(
        &pattern,
        get(move |req: Request<Body>| {
            let svc = serve_dir.clone();
            let prefix = normalized.clone();
            let cache_hdr = cache_hdr.clone();
            async move {
                let method = req.method().clone();
                let stripped = strip_prefix(req, &prefix);
                let mut resp = svc
                    .oneshot(stripped)
                    .await
                    .unwrap_or_else(|e| match e {});
                if (method == Method::GET || method == Method::HEAD)
                    && resp.status().is_success()
                {
                    resp.headers_mut()
                        .insert(header::CACHE_CONTROL, cache_hdr);
                }
                resp
            }
        }),
    )
}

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

/// Convenience wrapper building a standard gapp Axum router with `/health`, `/assets/*` (immutable), `/rpc/*`, `/__preload`, `/`, and gzip.
pub fn router(
    dispatcher: Arc<Dispatcher>,
    preload: Arc<PreloadEngine>,
    assets_dir: impl AsRef<Path>,
) -> Router {
    GappApp::new(dispatcher)
        .preload(preload)
        .mount_assets("/assets", assets_dir, CachePolicy::Immutable)
        .into_router()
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
        if let Ok(mut sig) =
            tokio::signal::unix::signal(tokio::signal::unix::SignalKind::terminate())
        {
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
