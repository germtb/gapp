use std::collections::HashMap;
use std::future::Future;
use std::panic::AssertUnwindSafe;
use std::pin::Pin;
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use axum::body::Body;
use axum::response::{IntoResponse, Response};
use bytes::Bytes;
use futures_util::FutureExt;
use http::{Extensions, HeaderMap, HeaderName, HeaderValue, Method, Request, StatusCode, header};
use prost::Message;

use crate::error::{CODE_PERMISSION_DENIED, CODE_UNAVAILABLE, CODE_VALIDATION_ERROR, RpcError};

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
    pub source: RpcSource,
    pub headers: HeaderMap,
    pub extensions: Extensions,
    response_headers: Arc<Mutex<HeaderMap>>,
}

impl RpcContext {
    /// Sets (replaces) a header on the outgoing HTTP RPC response.
    pub fn set_response_header(&self, name: HeaderName, value: HeaderValue) {
        if let Ok(mut h) = self.response_headers.lock() {
            h.insert(name, value);
        }
    }

    /// Appends a header on the outgoing HTTP RPC response (preserves multiple `Set-Cookie` headers).
    pub fn append_response_header(&self, name: HeaderName, value: HeaderValue) {
        if let Ok(mut h) = self.response_headers.lock() {
            h.append(name, value);
        }
    }

    /// Appends a `Set-Cookie` header value to the outgoing HTTP RPC response.
    pub fn set_cookie(&self, cookie: impl AsRef<str>) {
        if let Ok(val) = HeaderValue::from_str(cookie.as_ref()) {
            self.append_response_header(header::SET_COOKIE, val);
        }
    }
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
    pub exposed_headers: Vec<String>,
    /// Preflight cache duration in seconds (`None` defaults to 600; `Some(0)` disables).
    pub max_age: Option<u32>,
}

/// Routes unary protobuf RPC calls through middleware with CSRF, CORS, body limit, observability, and panic recovery.
pub struct Dispatcher {
    handlers: HashMap<String, (Arc<str>, RawHandler)>,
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
            middlewares: Vec::new(),
            observers: Vec::new(),
            unknown_method: Arc::from(UNKNOWN_RPC_METHOD),
            cors: None,
            max_body_bytes: DEFAULT_MAX_BODY_BYTES,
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
        self.handlers.insert(key, (canonical, raw));
    }

    /// Registers a raw bytes handler.
    pub fn handle_raw(&mut self, method: impl Into<String>, handler: RawHandler) {
        let key = method.into();
        let canonical: Arc<str> = Arc::from(key.as_str());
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
        let (res, _, _) = self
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
    ) -> (Result<Bytes, RpcError>, HeaderMap, RpcEvent) {
        let start = Instant::now();
        let request_bytes = body.len();
        let request_id = extract_request_id(&headers);
        let resolved = self.resolve_method(&method);
        let response_headers = Arc::new(Mutex::new(HeaderMap::new()));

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
            source,
            headers,
            extensions,
            response_headers: Arc::clone(&response_headers),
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
        let out_headers = response_headers
            .lock()
            .map(|mut h| std::mem::take(&mut *h))
            .unwrap_or_default();
        (result, out_headers, event)
    }

    fn emit(&self, event: &RpcEvent) {
        for obs in &self.observers {
            obs(event);
        }
    }

    /// Resolves a raw RPC method to its registered canonical method name, or `"<unknown>"`.
    pub fn resolve_method(&self, method: &str) -> Arc<str> {
        self.handlers
            .get(method)
            .map(|(name, _)| Arc::clone(name))
            .unwrap_or_else(|| Arc::clone(&self.unknown_method))
    }

    async fn dispatch(&self, ctx: RpcContext, body: Bytes) -> Result<Bytes, RpcError> {
        let (_, handler) = self.handlers.get(&ctx.method).ok_or_else(|| {
            RpcError::not_found(format!("unknown RPC method: {}", ctx.method))
        })?;
        handler(ctx, body).await
    }

    /// Handles an incoming HTTP request to `/rpc` or `/rpc/<Method>`.
    pub async fn serve_http(self: Arc<Self>, req: Request<Body>) -> Response {
        let start = Instant::now();
        let mut cors_headers = HeaderMap::new();
        if let Some(cors) = &self.cors {
            apply_cors(
                &mut cors_headers,
                req.headers(),
                cors,
                req.method() == Method::OPTIONS,
            );
            if req.method() == Method::OPTIONS {
                let mut resp = StatusCode::NO_CONTENT.into_response();
                resp.headers_mut().extend(cors_headers);
                return resp;
            }
        }

        let with_cors = |mut resp: Response| {
            resp.headers_mut().extend(cors_headers.clone());
            resp
        };

        if req.method() != Method::POST {
            return with_cors(StatusCode::METHOD_NOT_ALLOWED.into_response());
        }

        let request_id = extract_request_id(req.headers());
        let raw_method = extract_rpc_method(req.uri().path());
        let resolved_method = self.resolve_method(&raw_method);

        let reject = |mut resp: Response, method: Arc<str>, code: &'static str| -> Response {
            let event = RpcEvent {
                method,
                source: RpcSource::Http,
                duration: start.elapsed(),
                status: resp.status().as_u16(),
                error_code: Some(code.to_string()),
                request_bytes: 0,
                response_bytes: 0,
                request_id: request_id.clone(),
            };
            self.emit(&event);
            resp.extensions_mut().insert(event);
            with_cors(resp)
        };

        if !has_protobuf_content_type(req.headers()) {
            let mut resp = Response::new(Body::from(
                r#"{"code":"VALIDATION_ERROR","message":"Content-Type must be application/x-protobuf"}"#,
            ));
            *resp.status_mut() = StatusCode::UNSUPPORTED_MEDIA_TYPE;
            resp.headers_mut().insert(
                header::CONTENT_TYPE,
                HeaderValue::from_static("application/json"),
            );
            return reject(resp, resolved_method, CODE_VALIDATION_ERROR);
        }

        if self.cors.is_none() && is_cross_site(req.headers()) {
            return reject(
                RpcError::permission_denied("cross-site request blocked").into_response(),
                resolved_method,
                CODE_PERMISSION_DENIED,
            );
        }

        if raw_method.is_empty() {
            return reject(
                RpcError::validation("missing RPC method").into_response(),
                Arc::clone(&self.unknown_method),
                CODE_VALIDATION_ERROR,
            );
        }

        let (parts, body) = req.into_parts();
        let body_bytes = match axum::body::to_bytes(body, self.max_body_bytes).await {
            Ok(b) => b,
            Err(_) => {
                let mut resp = (
                    StatusCode::PAYLOAD_TOO_LARGE,
                    r#"{"code":"VALIDATION_ERROR","message":"request body too large"}"#,
                )
                    .into_response();
                resp.headers_mut().insert(
                    header::CONTENT_TYPE,
                    HeaderValue::from_static("application/json"),
                );
                return reject(resp, resolved_method, CODE_VALIDATION_ERROR);
            }
        };

        let server_timeout = parse_gapp_timeout(&parts.headers);
        let req_len = body_bytes.len();
        let request_id = extract_request_id(&parts.headers);

        let invoke_fut = self.invoke_observed(
            parts.headers,
            parts.extensions,
            raw_method,
            body_bytes,
            RpcSource::Http,
        );

        let (result, resp_headers, event) = if let Some(dur) = server_timeout {
            match tokio::time::timeout(dur, invoke_fut).await {
                Ok(done) => done,
                Err(_) => {
                    let event = RpcEvent {
                        method: Arc::clone(&resolved_method),
                        source: RpcSource::Http,
                        duration: start.elapsed(),
                        status: StatusCode::SERVICE_UNAVAILABLE.as_u16(),
                        error_code: Some(CODE_UNAVAILABLE.to_string()),
                        request_bytes: req_len,
                        response_bytes: 0,
                        request_id,
                    };
                    self.emit(&event);
                    (
                        Err(RpcError::unavailable("request deadline exceeded")),
                        HeaderMap::new(),
                        event,
                    )
                }
            }
        } else {
            invoke_fut.await
        };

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
        let mut last_name: Option<HeaderName> = None;
        for (name, val) in resp_headers {
            if let Some(n) = name {
                last_name = Some(n);
            }
            if let Some(n) = &last_name
                && *n != header::CONTENT_TYPE
            {
                resp.headers_mut().append(n.clone(), val);
            }
        }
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
        .is_some_and(|ct| {
            let media = ct.split(';').next().unwrap_or("").trim();
            media.eq_ignore_ascii_case("application/x-protobuf")
                || media.eq_ignore_ascii_case("application/protobuf")
        })
}

fn is_cross_site(headers: &HeaderMap) -> bool {
    headers
        .get("sec-fetch-site")
        .and_then(|v| v.to_str().ok())
        .is_some_and(|sfs| !sfs.is_empty() && sfs != "same-origin" && sfs != "none")
}

fn extract_rpc_method(path: &str) -> String {
    let p = path.trim_matches('/');
    if let Some(after) = p.strip_prefix("rpc/") {
        return after.to_string();
    }
    if !p.is_empty() && p != "rpc" {
        return p.to_string();
    }
    String::new()
}

const MAX_GAPP_TIMEOUT_MS: u64 = 3_600_000;

fn parse_gapp_timeout(headers: &HeaderMap) -> Option<Duration> {
    let raw = headers.get("gapp-timeout-ms")?.to_str().ok()?.trim();
    let ms: u64 = raw.parse().ok()?;
    if ms == 0 {
        return None;
    }
    Some(Duration::from_millis(ms.min(MAX_GAPP_TIMEOUT_MS)))
}

fn apply_cors(out: &mut HeaderMap, req_headers: &HeaderMap, cors: &CorsConfig, is_options: bool) {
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
        "Content-Type, Authorization, X-Request-ID, Gapp-Timeout-Ms".to_string()
    };
    if let Ok(val) = HeaderValue::from_str(&allow_headers) {
        out.insert(
            HeaderName::from_static("access-control-allow-headers"),
            val,
        );
    }
    if !cors.exposed_headers.is_empty()
        && let Ok(val) = HeaderValue::from_str(&cors.exposed_headers.join(", "))
    {
        out.insert(header::ACCESS_CONTROL_EXPOSE_HEADERS, val);
    }
    if is_options {
        let max_age = cors.max_age.unwrap_or(600);
        if max_age > 0
            && let Ok(val) = HeaderValue::from_str(&max_age.to_string())
        {
            out.insert(header::ACCESS_CONTROL_MAX_AGE, val);
        }
    }
}
