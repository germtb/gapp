use std::collections::HashMap;
use std::future::Future;
use std::panic::AssertUnwindSafe;
use std::pin::Pin;
use std::sync::Arc;
use std::time::{Duration, Instant};

use axum::body::Body;
use axum::response::{IntoResponse, Response};
use bytes::Bytes;
use futures_util::FutureExt;
use http::{Extensions, HeaderMap, HeaderName, HeaderValue, Method, Request, StatusCode, header};
use prost::Message;

use crate::error::{CODE_INTERNAL, CODE_PERMISSION_DENIED, CODE_VALIDATION_ERROR, RpcError};

pub const DEFAULT_MAX_BODY_BYTES: usize = 4 << 20; // 4 MiB

/// Bounded method label emitted when an RPC does not match a registered handler.
pub const UNKNOWN_RPC_METHOD: &str = "<unknown>";

const MAX_REQUEST_ID_LEN: usize = 128;

/// Origin of an RPC invocation.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum RpcSource {
    Http,
    Preload,
}

impl RpcSource {
    pub const fn as_str(&self) -> &'static str {
        match self {
            RpcSource::Http => "http",
            RpcSource::Preload => "preload",
        }
    }
}

/// Structured, cardinality-safe observation emitted for completed RPC invocations.
/// Also attached to HTTP response extensions so outer Axum/Tower middleware can inspect it.
#[derive(Clone, Debug)]
pub struct RpcEvent {
    /// Resolved registered method name (e.g. `"cards.Decks/SaveDeck"`), or `"<unknown>"`.
    pub method: Arc<str>,
    pub source: RpcSource,
    pub duration: Duration,
    pub status: u16,
    pub error_code: Option<String>,
    pub request_bytes: usize,
    pub response_bytes: usize,
    /// Optional request correlation ID from `X-Request-ID` (bounded to 128 bytes).
    pub request_id: Option<String>,
}

/// Context passed to RPC handlers and middleware (works identically for `/rpc/*` and `/__preload`).
pub struct RpcContext {
    pub method: String,
    pub headers: HeaderMap,
    pub extensions: Extensions,
}

pub type BoxFuture<'a, T> = Pin<Box<dyn Future<Output = T> + Send + 'a>>;
pub type RawHandler = Arc<dyn Fn(RpcContext, Bytes) -> BoxFuture<'static, Result<Bytes, RpcError>> + Send + Sync>;
pub type Middleware = Arc<dyn Fn(RawHandler) -> RawHandler + Send + Sync>;
pub type Observer = Arc<dyn Fn(&RpcEvent) + Send + Sync>;

/// Cross-Origin Resource Sharing configuration (disabled / same-origin by default).
#[derive(Clone, Default)]
pub struct CorsConfig {
    pub allowed_origins: Vec<String>,
    pub allow_origin: Option<Arc<dyn Fn(&str) -> bool + Send + Sync>>,
    pub allowed_headers: Vec<String>,
}

/// Routes unary protobuf RPC calls through middleware with CSRF, CORS, body limit, observability, and panic recovery.
pub struct Dispatcher {
    handlers: HashMap<String, (Arc<str>, RawHandler)>,
    short_index: HashMap<String, Option<String>>, // short -> Some(unique_full) | None (ambiguous)
    middlewares: Vec<Middleware>,
    observers: Vec<Observer>,
    unknown_method: Arc<str>,
    cors: Option<CorsConfig>,
    max_body_bytes: usize,
}

impl Default for Dispatcher {
    fn default() -> Self {
        Self::new()
    }
}

impl Dispatcher {
    pub fn new() -> Self {
        Self {
            handlers: HashMap::new(),
            short_index: HashMap::new(),
            middlewares: Vec::new(),
            observers: Vec::new(),
            unknown_method: Arc::from(UNKNOWN_RPC_METHOD),
            cors: None,
            max_body_bytes: DEFAULT_MAX_BODY_BYTES,
        }
    }

    fn index_method(&mut self, key: &str) {
        if let Some((_, short)) = key.rsplit_once('/') {
            let short = short.to_string();
            match self.short_index.get(&short) {
                None => {
                    self.short_index.insert(short, Some(key.to_string()));
                }
                Some(Some(prev)) if prev == key => {}
                _ => {
                    self.short_index.insert(short, None); // ambiguous across services
                }
            }
        }
    }

    pub fn with_cors(mut self, cors: CorsConfig) -> Self {
        self.cors = Some(cors);
        self
    }

    pub fn with_max_body_bytes(mut self, max_bytes: usize) -> Self {
        if max_bytes > 0 {
            self.max_body_bytes = max_bytes;
        }
        self
    }

    /// Registers an observer callback invoked with bounded metadata for every completed RPC (HTTP + Preload).
    pub fn observe<F>(&mut self, observer: F)
    where
        F: Fn(&RpcEvent) + Send + Sync + 'static,
    {
        self.observers.push(Arc::new(observer));
    }

    /// Builder-style variant of `observe`.
    pub fn with_observer<F>(mut self, observer: F) -> Self
    where
        F: Fn(&RpcEvent) + Send + Sync + 'static,
    {
        self.observe(observer);
        self
    }

    /// Registers a typed protobuf RPC handler (auto-decodes request and encodes response).
    pub fn handle<Req, Resp, F, Fut>(&mut self, method: impl Into<String>, handler: F)
    where
        Req: Message + Default + 'static,
        Resp: Message + 'static,
        F: Fn(RpcContext, Req) -> Fut + Send + Sync + 'static,
        Fut: Future<Output = Result<Resp, RpcError>> + Send + 'static,
    {
        let handler = Arc::new(handler);
        let raw: RawHandler = Arc::new(move |ctx, body| {
            let handler = Arc::clone(&handler);
            Box::pin(async move {
                let req = if body.is_empty() {
                    Req::default()
                } else {
                    Req::decode(body).map_err(|_| RpcError::validation("invalid request body"))?
                };
                let resp = handler(ctx, req).await?;
                let mut out = Vec::with_capacity(resp.encoded_len());
                resp.encode(&mut out)
                    .map_err(|_| RpcError::internal("failed to encode response"))?;
                Ok(Bytes::from(out))
            })
        });
        let key = method.into();
        let canonical: Arc<str> = Arc::from(key.as_str());
        self.index_method(&key);
        self.handlers.insert(key, (canonical, raw));
    }

    /// Registers a raw bytes handler.
    pub fn handle_raw(&mut self, method: impl Into<String>, handler: RawHandler) {
        let key = method.into();
        let canonical: Arc<str> = Arc::from(key.as_str());
        self.index_method(&key);
        self.handlers.insert(key, (canonical, handler));
    }

    /// Appends middleware (first added = outermost).
    pub fn use_middleware(&mut self, middleware: Middleware) {
        self.middlewares.push(middleware);
    }

    /// Builds a frozen `Arc<Dispatcher>` ready for serving.
    pub fn into_shared(self) -> Arc<Self> {
        Arc::new(self)
    }

    /// Executes an RPC through the full middleware chain with fresh extensions.
    pub async fn invoke(
        self: &Arc<Self>,
        headers: HeaderMap,
        method: String,
        body: Bytes,
    ) -> Result<Bytes, RpcError> {
        self.invoke_with_extensions(headers, Extensions::new(), method, body)
            .await
    }

    /// Executes an RPC through the full middleware chain, preserving incoming HTTP extensions.
    pub async fn invoke_with_extensions(
        self: &Arc<Self>,
        headers: HeaderMap,
        extensions: Extensions,
        method: String,
        body: Bytes,
    ) -> Result<Bytes, RpcError> {
        let (res, _) = self
            .invoke_observed(headers, extensions, method, body, RpcSource::Http)
            .await;
        res
    }

    pub(crate) async fn invoke_observed(
        self: &Arc<Self>,
        headers: HeaderMap,
        extensions: Extensions,
        method: String,
        body: Bytes,
        source: RpcSource,
    ) -> (Result<Bytes, RpcError>, RpcEvent) {
        let start = Instant::now();
        let request_bytes = body.len();
        let request_id = extract_request_id(&headers);
        let resolved = self.resolve_method(&headers, &method);

        let this = Arc::clone(self);
        let mut chain: RawHandler = Arc::new(move |ctx, body| {
            let this = Arc::clone(&this);
            Box::pin(async move { this.dispatch(ctx, body).await })
        });
        for mw in self.middlewares.iter().rev() {
            chain = mw(chain);
        }

        let ctx = RpcContext {
            method,
            headers,
            extensions,
        };

        let result = match AssertUnwindSafe(chain(ctx, body)).catch_unwind().await {
            Ok(res) => res,
            Err(_) => Err(RpcError::internal("Internal server error")),
        };

        let (status, error_code, response_bytes) = match &result {
            Ok(resp) => (StatusCode::OK.as_u16(), None, resp.len()),
            Err(err) => (err.http_status().as_u16(), Some(err.code.clone()), 0),
        };

        let event = RpcEvent {
            method: resolved,
            source,
            duration: start.elapsed(),
            status,
            error_code,
            request_bytes,
            response_bytes,
            request_id,
        };
        self.emit(&event);
        (result, event)
    }

    fn emit(&self, event: &RpcEvent) {
        for obs in &self.observers {
            obs(event);
        }
    }

    /// Resolves a raw RPC method + headers to its registered canonical method name, or `"<unknown>"`.
    pub fn resolve_method(&self, headers: &HeaderMap, method: &str) -> Arc<str> {
        self.lookup(headers, method)
            .map(|(name, _)| Arc::clone(name))
            .unwrap_or_else(|| Arc::clone(&self.unknown_method))
    }

    async fn dispatch(&self, ctx: RpcContext, body: Bytes) -> Result<Bytes, RpcError> {
        let (_, handler) = self.lookup(&ctx.headers, &ctx.method).ok_or_else(|| {
            RpcError::not_found(format!("unknown RPC method: {}", ctx.method))
        })?;
        handler(ctx, body).await
    }

    fn lookup(&self, headers: &HeaderMap, method: &str) -> Option<&(Arc<str>, RawHandler)> {
        if !method.contains('/')
            && let Some(svc) = headers.get("x-rpc-service").and_then(|v| v.to_str().ok())
            && !svc.is_empty()
            && let Some(h) = self.handlers.get(&format!("{svc}/{method}"))
        {
            return Some(h);
        }
        if let Some(h) = self.handlers.get(method) {
            return Some(h);
        }
        if !method.contains('/') {
            if let Some(Some(full)) = self.short_index.get(method) {
                return self.handlers.get(full);
            }
            return None;
        }
        if let Some((_, short)) = method.rsplit_once('/') {
            return self.handlers.get(short);
        }
        None
    }

    /// Handles an incoming HTTP request to `/rpc` or `/rpc/<Method>`.
    pub async fn serve_http(self: Arc<Self>, req: Request<Body>) -> Response {
        let start = Instant::now();
        let mut cors_headers = HeaderMap::new();
        if let Some(cors) = &self.cors {
            apply_cors(&mut cors_headers, req.headers(), cors);
            if req.method() == Method::OPTIONS {
                let mut resp = StatusCode::NO_CONTENT.into_response();
                resp.headers_mut().extend(cors_headers);
                return resp;
            }
        }

        let with_cors = |mut resp: Response| {
            resp.headers_mut().extend(cors_headers);
            resp
        };

        if req.method() != Method::POST {
            return with_cors(StatusCode::METHOD_NOT_ALLOWED.into_response());
        }

        let request_id = extract_request_id(req.headers());
        let raw_method = extract_rpc_method(req.uri().path(), req.headers());
        let resolved_method = self.resolve_method(req.headers(), &raw_method);

        if !has_protobuf_content_type(req.headers()) {
            let mut resp = Response::new(Body::from(
                r#"{"code":"VALIDATION_ERROR","message":"Content-Type must be application/x-protobuf"}"#,
            ));
            *resp.status_mut() = StatusCode::UNSUPPORTED_MEDIA_TYPE;
            resp.headers_mut().insert(
                header::CONTENT_TYPE,
                HeaderValue::from_static("application/json"),
            );
            let event = RpcEvent {
                method: resolved_method,
                source: RpcSource::Http,
                duration: start.elapsed(),
                status: StatusCode::UNSUPPORTED_MEDIA_TYPE.as_u16(),
                error_code: Some(CODE_VALIDATION_ERROR.to_string()),
                request_bytes: 0,
                response_bytes: 0,
                request_id,
            };
            self.emit(&event);
            resp.extensions_mut().insert(event);
            return with_cors(resp);
        }

        if self.cors.is_none() && is_cross_site(req.headers()) {
            let mut resp = RpcError::permission_denied("cross-site request blocked").into_response();
            let event = RpcEvent {
                method: resolved_method,
                source: RpcSource::Http,
                duration: start.elapsed(),
                status: StatusCode::FORBIDDEN.as_u16(),
                error_code: Some(CODE_PERMISSION_DENIED.to_string()),
                request_bytes: 0,
                response_bytes: 0,
                request_id,
            };
            self.emit(&event);
            resp.extensions_mut().insert(event);
            return with_cors(resp);
        }

        if raw_method.is_empty() {
            let mut resp = RpcError::validation("missing RPC method").into_response();
            let event = RpcEvent {
                method: Arc::clone(&self.unknown_method),
                source: RpcSource::Http,
                duration: start.elapsed(),
                status: StatusCode::BAD_REQUEST.as_u16(),
                error_code: Some(CODE_VALIDATION_ERROR.to_string()),
                request_bytes: 0,
                response_bytes: 0,
                request_id,
            };
            self.emit(&event);
            resp.extensions_mut().insert(event);
            return with_cors(resp);
        }

        let (parts, body) = req.into_parts();
        let body_bytes = match axum::body::to_bytes(body, self.max_body_bytes).await {
            Ok(b) => b,
            Err(_) => {
                let mut resp = StatusCode::PAYLOAD_TOO_LARGE.into_response();
                resp.headers_mut().insert(
                    header::CONTENT_TYPE,
                    HeaderValue::from_static("application/json"),
                );
                let event = RpcEvent {
                    method: resolved_method,
                    source: RpcSource::Http,
                    duration: start.elapsed(),
                    status: StatusCode::PAYLOAD_TOO_LARGE.as_u16(),
                    error_code: Some(CODE_INTERNAL.to_string()),
                    request_bytes: 0,
                    response_bytes: 0,
                    request_id,
                };
                self.emit(&event);
                resp.extensions_mut().insert(event);
                return with_cors(resp);
            }
        };

        let (result, event) = self
            .invoke_observed(
                parts.headers,
                parts.extensions,
                raw_method,
                body_bytes,
                RpcSource::Http,
            )
            .await;

        let mut resp = match result {
            Ok(resp_bytes) => {
                let mut resp = Response::new(Body::from(resp_bytes));
                *resp.status_mut() = StatusCode::OK;
                resp.headers_mut().insert(
                    header::CONTENT_TYPE,
                    HeaderValue::from_static("application/x-protobuf"),
                );
                resp
            }
            Err(rpc_err) => rpc_err.into_response(),
        };
        resp.extensions_mut().insert(event);
        with_cors(resp)
    }
}

fn extract_request_id(headers: &HeaderMap) -> Option<String> {
    let raw = headers.get("x-request-id")?.to_str().ok()?.trim();
    if raw.is_empty() {
        return None;
    }
    if raw.len() <= MAX_REQUEST_ID_LEN {
        Some(raw.to_string())
    } else {
        Some(raw.chars().take(MAX_REQUEST_ID_LEN).collect())
    }
}

fn has_protobuf_content_type(headers: &HeaderMap) -> bool {
    headers
        .get(header::CONTENT_TYPE)
        .and_then(|v| v.to_str().ok())
        .is_some_and(|ct| ct == "application/x-protobuf" || ct.starts_with("application/x-protobuf;"))
}

fn is_cross_site(headers: &HeaderMap) -> bool {
    headers
        .get("sec-fetch-site")
        .and_then(|v| v.to_str().ok())
        .is_some_and(|sfs| !sfs.is_empty() && sfs != "same-origin" && sfs != "none")
}

fn extract_rpc_method(path: &str, headers: &HeaderMap) -> String {
    let p = path.trim_matches('/');
    if let Some(after) = p.strip_prefix("rpc/")
        && !after.is_empty()
    {
        return after.to_string();
    }
    if !p.is_empty() && p != "rpc" {
        return p.to_string();
    }
    headers
        .get("x-rpc-method")
        .and_then(|v| v.to_str().ok())
        .unwrap_or_default()
        .to_string()
}

fn apply_cors(out: &mut HeaderMap, req_headers: &HeaderMap, cors: &CorsConfig) {
    if let Some(origin) = req_headers.get(header::ORIGIN).and_then(|v| v.to_str().ok())
        && !origin.is_empty()
    {
        let allowed = if let Some(check) = &cors.allow_origin {
            check(origin)
        } else {
            cors.allowed_origins.iter().any(|o| o == "*" || o == origin)
        };
        if allowed {
            if cors.allow_origin.is_none()
                && cors.allowed_origins.len() == 1
                && cors.allowed_origins[0] == "*"
            {
                out.insert(
                    header::ACCESS_CONTROL_ALLOW_ORIGIN,
                    HeaderValue::from_static("*"),
                );
            } else if let Ok(val) = HeaderValue::from_str(origin) {
                out.insert(header::ACCESS_CONTROL_ALLOW_ORIGIN, val);
                out.insert(
                    header::ACCESS_CONTROL_ALLOW_CREDENTIALS,
                    HeaderValue::from_static("true"),
                );
                out.append(header::VARY, HeaderValue::from_static("Origin"));
            }
        }
    }

    out.insert(
        header::ACCESS_CONTROL_ALLOW_METHODS,
        HeaderValue::from_static("POST, OPTIONS"),
    );
    let allow_headers = if !cors.allowed_headers.is_empty() {
        cors.allowed_headers.join(", ")
    } else {
        "Content-Type, Authorization, X-Rpc-Method, X-Rpc-Service".to_string()
    };
    if let Ok(val) = HeaderValue::from_str(&allow_headers) {
        out.insert(
            HeaderName::from_static("access-control-allow-headers"),
            val,
        );
    }
}
