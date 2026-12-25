use std::cmp::Ordering;
use std::collections::{HashMap, HashSet};
use std::future::Future;
use std::path::{Path, PathBuf};
use std::pin::Pin;
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use axum::body::Body;
use axum::response::{IntoResponse, Response};
use bytes::Bytes;
use http::{Extensions, HeaderMap, HeaderValue, Method, Request, StatusCode, header};
use percent_encoding::{NON_ALPHANUMERIC, percent_decode_str, utf8_percent_encode};
use tokio::sync::watch;

use crate::rpc::{Dispatcher, RpcSource};

const PRELOAD_TTL: Duration = Duration::from_secs(10);
const MAX_PENDING_PRELOADS: usize = 4096;
const DEFAULT_HTML_SHELL: &[u8] = br#"<!doctype html><html lang="en"><head><meta charset="UTF-8" /><meta name="viewport" content="width=device-width, initial-scale=1.0" /></head><body><div id="root"></div></body></html>"#;

/// Preload specification for a route pattern.
#[derive(Clone, Debug)]
pub struct RouteSpec {
    pub pattern: String,
    pub rpcs: Vec<RpcSpec>,
}

/// Single RPC to preload, with optional param templates (e.g. `:id`, `?q`, `?page?`).
#[derive(Clone, Debug)]
pub struct RpcSpec {
    pub method: String,
    pub params: HashMap<String, String>,
}

/// Per-route HTML `<head>` metadata for SEO and social previews.
#[derive(Clone, Debug, Default)]
pub struct PageMeta {
    pub title: String,
    pub description: String,
    pub og_image: String,
    pub canonical: String,
}

pub type BuildRequestFn =
    Arc<dyn Fn(&str, &HashMap<String, String>) -> Result<Bytes, String> + Send + Sync>;

pub type HeadFn =
    Arc<dyn Fn(&HeaderMap, &str, &HashMap<String, String>) -> PageMeta + Send + Sync>;

pub type ExtendContextFn = Arc<dyn Fn(&HeaderMap, &mut Extensions) + Send + Sync>;

pub type BootstrapFn = Arc<
    dyn Fn(HeaderMap) -> Pin<Box<dyn Future<Output = Option<serde_json::Value>> + Send>>
        + Send
        + Sync,
>;

/// Helper for constructing an async `BootstrapFn` returning tiny JSON state embedded as `window.__BOOTSTRAP__`.
pub fn bootstrap_fn<F, Fut>(f: F) -> BootstrapFn
where
    F: Fn(HeaderMap) -> Fut + Send + Sync + 'static,
    Fut: Future<Output = Option<serde_json::Value>> + Send + 'static,
{
    Arc::new(move |headers| Box::pin(f(headers)))
}

pub struct PreloadEngineConfig {
    pub routes: Vec<RouteSpec>,
    pub dispatcher: Option<Arc<Dispatcher>>,
    pub build_request: Option<BuildRequestFn>,
    pub head_func: Option<HeadFn>,
    /// Optional async callback returning tiny JSON state (e.g. `{id, username}`) embedded synchronously as `window.__BOOTSTRAP__`.
    pub bootstrap_func: Option<BootstrapFn>,
    pub extend_context: Option<ExtendContextFn>,
    /// Built `index.html` template path (defaults to `<public_dir>/index.html`).
    pub html_path: String,
    pub public_dir: String,
    pub skip_prefixes: Vec<String>,
    pub allowed_methods: Option<HashSet<String>>,
}

impl Default for PreloadEngineConfig {
    fn default() -> Self {
        Self {
            routes: Vec::new(),
            dispatcher: None,
            build_request: None,
            head_func: None,
            bootstrap_func: None,
            extend_context: None,
            html_path: String::new(),
            public_dir: "public".to_string(),
            skip_prefixes: Vec::new(),
            allowed_methods: None,
        }
    }
}

#[derive(Clone)]
struct CompiledSegment {
    raw: String,
    name: String,
    dynamic: bool,
    optional: bool,
}

#[derive(Clone)]
struct CompiledRoute {
    spec: RouteSpec,
    segments: Vec<CompiledSegment>,
}

struct PendingPreload {
    rx: watch::Receiver<Option<Bytes>>,
    created_at: Instant,
}

struct PreloadedEntry {
    method: String,
    req: Bytes,
    resp: Bytes,
}

/// Handles route-based binary RPC preloading, early-flushed HTML serving, SEO meta, 404s, and root static files.
pub struct PreloadEngine {
    routes: Vec<CompiledRoute>,
    dispatcher: Option<Arc<Dispatcher>>,
    build_request: Option<BuildRequestFn>,
    head_func: Option<HeadFn>,
    bootstrap_func: Option<BootstrapFn>,
    extend_context: Option<ExtendContextFn>,
    skip_prefixes: Vec<String>,
    allowed_methods: Option<HashSet<String>>,
    head_prefix: Vec<u8>,
    head_suffix: Vec<u8>,
    static_html: Bytes,
    static_files: HashMap<String, PathBuf>,
    pending: Mutex<HashMap<String, PendingPreload>>,
}

impl PreloadEngine {
    pub fn new(config: PreloadEngineConfig) -> Arc<Self> {
        let public_dir = if config.public_dir.is_empty() {
            "public".to_string()
        } else {
            config.public_dir
        };
        let html_path = if config.html_path.is_empty() {
            Path::new(&public_dir).join("index.html")
        } else {
            PathBuf::from(&config.html_path)
        };

        let raw = std::fs::read(&html_path)
            .ok()
            .filter(|b| !b.is_empty())
            .unwrap_or_else(|| DEFAULT_HTML_SHELL.to_vec());
        let (head_prefix, head_suffix) = split_html_template(&raw);
        let mut static_html = Vec::with_capacity(head_prefix.len() + head_suffix.len());
        static_html.extend_from_slice(&head_prefix);
        static_html.extend_from_slice(&head_suffix);

        let mut sorted = config.routes;
        sorted.sort_by(compare_route_spec);
        let routes = sorted.into_iter().map(compile_route).collect();

        Arc::new(Self {
            routes,
            dispatcher: config.dispatcher,
            build_request: config.build_request,
            head_func: config.head_func,
            bootstrap_func: config.bootstrap_func,
            extend_context: config.extend_context,
            skip_prefixes: config.skip_prefixes,
            allowed_methods: config.allowed_methods,
            head_prefix,
            head_suffix,
            static_html: Bytes::from(static_html),
            static_files: index_root_static_files(&public_dir),
            pending: Mutex::new(HashMap::new()),
        })
    }

    /// Serves root static files from `public/` or flushes the HTML shell with in-flight binary preloads.
    pub async fn serve_html(self: Arc<Self>, req: Request<Body>) -> Response {
        let path = req.uri().path();
        if path.starts_with("/assets/")
            || path.starts_with("/rpc")
            || path.starts_with("/__preload")
            || self.skip_prefixes.iter().any(|p| path.starts_with(p))
        {
            return StatusCode::NOT_FOUND.into_response();
        }

        if let Some(fp) = self.static_files.get(path) {
            return serve_static_file(fp).await;
        }

        let matched = match_compiled_routes(&self.routes, path);
        let status = if !self.routes.is_empty() && matched.is_none() {
            StatusCode::NOT_FOUND
        } else {
            StatusCode::OK
        };

        let has_preloads = self.dispatcher.is_some()
            && matched
                .as_ref()
                .is_some_and(|(r, _)| !r.spec.rpcs.is_empty());

        let bootstrap_json = match &self.bootstrap_func {
            Some(f) => f(req.headers().clone())
                .await
                .and_then(|v| serialize_safe_script_json(&v)),
            None => None,
        };

        if !has_preloads && self.head_func.is_none() && bootstrap_json.is_none() {
            return html_response(status, self.static_html.clone());
        }

        let mut buf = Vec::with_capacity(
            self.head_prefix.len()
                + self.head_suffix.len()
                + bootstrap_json.as_ref().map_or(0, String::len)
                + 256,
        );
        if let Some(head_fn) = &self.head_func {
            let (pattern, empty_map);
            let params_ref = match &matched {
                Some((r, p)) => {
                    pattern = r.spec.pattern.as_str();
                    p
                }
                None => {
                    pattern = "";
                    empty_map = HashMap::new();
                    &empty_map
                }
            };
            let meta = head_fn(req.headers(), pattern, params_ref);
            append_page_meta(&mut buf, &self.head_prefix, &meta);
        } else {
            buf.extend_from_slice(&self.head_prefix);
        }

        if let Some(json) = bootstrap_json {
            buf.extend_from_slice(b"<script>window.__BOOTSTRAP__=");
            buf.extend_from_slice(json.as_bytes());
            buf.extend_from_slice(b";</script>");
        }

        if has_preloads && let Some((route, route_params)) = matched {
            let raw_query = req.uri().query().unwrap_or("");
            let id = self.start_background_preload(
                req.headers().clone(),
                route.clone(),
                route_params,
                raw_query.to_string(),
            );
            let full_path = if raw_query.is_empty() {
                path.to_string()
            } else {
                format!("{path}?{raw_query}")
            };
            let escaped = query_escape(&full_path);
            buf.extend_from_slice(br#"<script>window.__PRELOAD__=fetch("/__preload?"#);
            if let Some(tok) = id {
                buf.extend_from_slice(b"id=");
                buf.extend_from_slice(tok.as_bytes());
                buf.extend_from_slice(b"&path=");
            } else {
                buf.extend_from_slice(b"path=");
            }
            buf.extend_from_slice(escaped.as_bytes());
            buf.extend_from_slice(
                br#"",{credentials:"same-origin"}).then(function(r){return r.ok?r.arrayBuffer():null});</script>"#,
            );
        }

        buf.extend_from_slice(&self.head_suffix);
        html_response(status, Bytes::from(buf))
    }

    fn start_background_preload(
        self: &Arc<Self>,
        headers: HeaderMap,
        route: CompiledRoute,
        route_params: HashMap<String, String>,
        raw_query: String,
    ) -> Option<String> {
        let mut raw = [0u8; 16];
        getrandom::fill(&mut raw).ok()?;
        let id = hex_encode(&raw);

        let (tx, rx) = watch::channel(None);
        let now = Instant::now();
        {
            let mut map = self.pending.lock().ok()?;
            if map.len() >= 64 {
                map.retain(|_, v| now.duration_since(v.created_at) <= PRELOAD_TTL);
            }
            if map.len() >= MAX_PENDING_PRELOADS {
                return None;
            }
            map.insert(
                id.clone(),
                PendingPreload {
                    rx,
                    created_at: now,
                },
            );
        }

        let engine = Arc::clone(self);
        tokio::spawn(async move {
            let data = tokio::time::timeout(
                Duration::from_secs(2),
                engine.execute_route(&headers, &route, &route_params, &raw_query),
            )
            .await
            .unwrap_or_default();
            let _ = tx.send(Some(data));
        });

        Some(id)
    }

    /// Serves `GET /__preload?id=...&path=...` as raw binary length-framed protobufs.
    pub async fn handle_preload_endpoint(self: Arc<Self>, req: Request<Body>) -> Response {
        if req.method() != Method::GET {
            return StatusCode::METHOD_NOT_ALLOWED.into_response();
        }

        let raw_query = req.uri().query().unwrap_or("");
        if let Some(id) = query_param(raw_query, "id")
            && !id.is_empty()
        {
            let entry = self
                .pending
                .lock()
                .ok()
                .and_then(|mut map| map.remove(&id));
            if let Some(mut pending) = entry {
                let data = loop {
                    if let Some(d) = pending.rx.borrow().clone() {
                        break d;
                    }
                    if pending.rx.changed().await.is_err() {
                        break Bytes::new();
                    }
                };
                return binary_preload_response(data);
            }
        }

        if self.dispatcher.is_none() {
            return binary_preload_response(Bytes::new());
        }

        let full_path = query_param(raw_query, "path")
            .filter(|s| !s.is_empty())
            .unwrap_or_else(|| "/".to_string());
        let (route_path, route_query) = match full_path.split_once('?') {
            Some((p, q)) => (p, q),
            None => (full_path.as_str(), ""),
        };

        let Some((route, route_params)) = match_compiled_routes(&self.routes, route_path) else {
            return binary_preload_response(Bytes::new());
        };
        if route.spec.rpcs.is_empty() {
            return binary_preload_response(Bytes::new());
        }

        let data = tokio::time::timeout(
            Duration::from_secs(2),
            self.execute_route(req.headers(), &route, &route_params, route_query),
        )
        .await
        .unwrap_or_default();

        binary_preload_response(data)
    }

    async fn execute_route(
        &self,
        headers: &HeaderMap,
        route: &CompiledRoute,
        route_params: &HashMap<String, String>,
        route_query: &str,
    ) -> Bytes {
        let Some(dispatcher) = &self.dispatcher else {
            return Bytes::new();
        };

        if route.spec.rpcs.len() == 1 {
            let Some(entry) = self
                .run_spec(dispatcher, headers, &route.spec.rpcs[0], route_params, route_query)
                .await
            else {
                return Bytes::new();
            };
            return encode_preloaded_batch(&[entry]);
        }

        let futs = route.spec.rpcs.iter().map(|spec| {
            self.run_spec(dispatcher, headers, spec, route_params, route_query)
        });
        let results = futures_util::future::join_all(futs).await;
        let entries: Vec<PreloadedEntry> = results.into_iter().flatten().collect();
        encode_preloaded_batch(&entries)
    }

    fn is_preload_allowed(&self, method: &str) -> bool {
        self.allowed_methods
            .as_ref()
            .is_none_or(|allowed| allowed.contains(method))
    }

    async fn run_spec(
        &self,
        dispatcher: &Arc<Dispatcher>,
        headers: &HeaderMap,
        spec: &RpcSpec,
        route_params: &HashMap<String, String>,
        route_query: &str,
    ) -> Option<PreloadedEntry> {
        if !self.is_preload_allowed(&spec.method) {
            return None;
        }
        let rpc_params = substitute_params(&spec.params, route_params, route_query)?;
        let req_bytes = if rpc_params.is_empty() {
            Bytes::new()
        } else {
            let builder = self.build_request.as_ref()?;
            builder(&spec.method, &rpc_params).ok()?
        };

        let mut ext = Extensions::new();
        if let Some(extend) = &self.extend_context {
            extend(headers, &mut ext);
        }

        let (res, _) = dispatcher
            .invoke_observed(
                headers.clone(),
                ext,
                spec.method.clone(),
                req_bytes.clone(),
                RpcSource::Preload,
            )
            .await;
        let resp_bytes = res.ok()?;

        Some(PreloadedEntry {
            method: spec.method.clone(),
            req: req_bytes,
            resp: resp_bytes,
        })
    }
}

/// Serializes a JSON value safe for direct embedding inside an HTML `<script>` tag.
/// Escapes `<`, `>`, `&`, U+2028, and U+2029 (matching Go's `marshalSafeScriptJSON`).
fn serialize_safe_script_json(v: &serde_json::Value) -> Option<String> {
    let raw = serde_json::to_string(v).ok()?;
    let mut out = String::with_capacity(raw.len());
    for c in raw.chars() {
        match c {
            '<' => out.push_str(r"\u003c"),
            '>' => out.push_str(r"\u003e"),
            '&' => out.push_str(r"\u0026"),
            '\u{2028}' => out.push_str(r"\u2028"),
            '\u{2029}' => out.push_str(r"\u2029"),
            _ => out.push(c),
        }
    }
    Some(out)
}

fn split_html_template(raw: &[u8]) -> (Vec<u8>, Vec<u8>) {
    let lower = String::from_utf8_lossy(raw).to_ascii_lowercase();
    if let Some(idx) = lower.find("</head>") {
        (raw[..idx].to_vec(), raw[idx..].to_vec())
    } else {
        (raw.to_vec(), Vec::new())
    }
}

fn html_response(status: StatusCode, body: Bytes) -> Response {
    let mut resp = Response::new(Body::from(body));
    *resp.status_mut() = status;
    let h = resp.headers_mut();
    h.insert(
        header::CONTENT_TYPE,
        HeaderValue::from_static("text/html; charset=utf-8"),
    );
    h.insert(
        header::CACHE_CONTROL,
        HeaderValue::from_static("no-cache, no-store, must-revalidate"),
    );
    h.insert(
        header::X_CONTENT_TYPE_OPTIONS,
        HeaderValue::from_static("nosniff"),
    );
    h.insert(header::X_FRAME_OPTIONS, HeaderValue::from_static("DENY"));
    h.insert(
        header::REFERRER_POLICY,
        HeaderValue::from_static("strict-origin-when-cross-origin"),
    );
    resp
}

fn binary_preload_response(data: Bytes) -> Response {
    let mut resp = Response::new(Body::from(data));
    *resp.status_mut() = StatusCode::OK;
    let h = resp.headers_mut();
    h.insert(
        header::CONTENT_TYPE,
        HeaderValue::from_static("application/x-protobuf"),
    );
    h.insert(header::CACHE_CONTROL, HeaderValue::from_static("no-store"));
    resp
}

async fn serve_static_file(path: &Path) -> Response {
    match tokio::fs::read(path).await {
        Ok(bytes) => {
            let mut resp = Response::new(Body::from(bytes));
            *resp.status_mut() = StatusCode::OK;
            let ct = content_type_for_path(path);
            resp.headers_mut()
                .insert(header::CONTENT_TYPE, HeaderValue::from_static(ct));
            resp.headers_mut().insert(
                header::X_CONTENT_TYPE_OPTIONS,
                HeaderValue::from_static("nosniff"),
            );
            resp
        }
        Err(_) => StatusCode::NOT_FOUND.into_response(),
    }
}

fn content_type_for_path(path: &Path) -> &'static str {
    match path.extension().and_then(|e| e.to_str()).unwrap_or("") {
        "txt" => "text/plain; charset=utf-8",
        "xml" => "application/xml; charset=utf-8",
        "json" | "webmanifest" => "application/json",
        "ico" => "image/x-icon",
        "png" => "image/png",
        "svg" => "image/svg+xml",
        "jpg" | "jpeg" => "image/jpeg",
        "webp" => "image/webp",
        "css" => "text/css; charset=utf-8",
        "js" => "application/javascript; charset=utf-8",
        _ => "application/octet-stream",
    }
}

fn encode_preloaded_batch(entries: &[PreloadedEntry]) -> Bytes {
    if entries.is_empty() {
        return Bytes::new();
    }
    let total: usize = entries
        .iter()
        .map(|e| 12 + e.method.len() + e.req.len() + e.resp.len())
        .sum();
    let mut buf = Vec::with_capacity(total);
    for e in entries {
        buf.extend_from_slice(&(e.method.len() as u32).to_be_bytes());
        buf.extend_from_slice(e.method.as_bytes());
        buf.extend_from_slice(&(e.req.len() as u32).to_be_bytes());
        buf.extend_from_slice(&e.req);
        buf.extend_from_slice(&(e.resp.len() as u32).to_be_bytes());
        buf.extend_from_slice(&e.resp);
    }
    Bytes::from(buf)
}

fn index_root_static_files(public_dir: &str) -> HashMap<String, PathBuf> {
    let mut files = HashMap::new();
    let Ok(entries) = std::fs::read_dir(public_dir) else {
        return files;
    };
    for entry in entries.flatten() {
        let Ok(ft) = entry.file_type() else {
            continue;
        };
        if !ft.is_file() {
            continue;
        }
        let name = entry.file_name();
        let Some(name_str) = name.to_str() else {
            continue;
        };
        if name_str.starts_with('.') || name_str == "index.html" {
            continue;
        }
        files.insert(format!("/{name_str}"), entry.path());
    }
    files
}

fn html_escape(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    for c in s.chars() {
        match c {
            '&' => out.push_str("&amp;"),
            '<' => out.push_str("&lt;"),
            '>' => out.push_str("&gt;"),
            '"' => out.push_str("&#34;"),
            '\'' => out.push_str("&#39;"),
            _ => out.push(c),
        }
    }
    out
}

fn append_page_meta(dst: &mut Vec<u8>, prefix: &[u8], meta: &PageMeta) {
    if !meta.title.is_empty() {
        let lower = String::from_utf8_lossy(prefix).to_ascii_lowercase();
        let title_esc = html_escape(&meta.title);
        if let Some(s) = lower.find("<title>")
            && let Some(e) = lower[s..].find("</title>")
        {
            dst.extend_from_slice(&prefix[..s]);
            dst.extend_from_slice(b"<title>");
            dst.extend_from_slice(title_esc.as_bytes());
            dst.extend_from_slice(b"</title>");
            dst.extend_from_slice(&prefix[s + e + "</title>".len()..]);
        } else {
            dst.extend_from_slice(prefix);
            dst.extend_from_slice(b"<title>");
            dst.extend_from_slice(title_esc.as_bytes());
            dst.extend_from_slice(b"</title>");
        }
    } else {
        dst.extend_from_slice(prefix);
    }

    if !meta.description.is_empty() {
        let desc = html_escape(&meta.description);
        dst.extend_from_slice(br#"<meta name="description" content=""#);
        dst.extend_from_slice(desc.as_bytes());
        dst.extend_from_slice(br#"">"#);
        if !meta.title.is_empty() {
            dst.extend_from_slice(br#"<meta property="og:title" content=""#);
            dst.extend_from_slice(html_escape(&meta.title).as_bytes());
            dst.extend_from_slice(br#"">"#);
        }
        dst.extend_from_slice(br#"<meta property="og:description" content=""#);
        dst.extend_from_slice(desc.as_bytes());
        dst.extend_from_slice(br#"">"#);
    }
    if !meta.og_image.is_empty() {
        dst.extend_from_slice(br#"<meta property="og:image" content=""#);
        dst.extend_from_slice(html_escape(&meta.og_image).as_bytes());
        dst.extend_from_slice(br#"">"#);
    }
    if !meta.canonical.is_empty() {
        dst.extend_from_slice(br#"<link rel="canonical" href=""#);
        dst.extend_from_slice(html_escape(&meta.canonical).as_bytes());
        dst.extend_from_slice(br#"">"#);
    }
}

fn compile_route(spec: RouteSpec) -> CompiledRoute {
    let segments = split_pattern(&spec.pattern)
        .into_iter()
        .map(|p| {
            if let Some(rest) = p.strip_prefix(':') {
                let optional = rest.ends_with('?');
                let name = rest.trim_end_matches('?').to_string();
                CompiledSegment {
                    raw: p.to_string(),
                    name,
                    dynamic: true,
                    optional,
                }
            } else {
                CompiledSegment {
                    raw: p.to_string(),
                    name: String::new(),
                    dynamic: false,
                    optional: false,
                }
            }
        })
        .collect();
    CompiledRoute { spec, segments }
}

fn split_pattern(pattern: &str) -> Vec<&str> {
    let trimmed = pattern.trim_matches('/');
    if trimmed.is_empty() {
        Vec::new()
    } else {
        trimmed.split('/').collect()
    }
}

fn segment_rank(seg: &str) -> u8 {
    if !seg.starts_with(':') {
        3
    } else if seg.ends_with('?') {
        1
    } else {
        2
    }
}

fn compare_route_spec(a: &RouteSpec, b: &RouteSpec) -> Ordering {
    let a_parts = split_pattern(&a.pattern);
    let b_parts = split_pattern(&b.pattern);
    for (ap, bp) in a_parts.iter().zip(b_parts.iter()) {
        let ord = segment_rank(bp).cmp(&segment_rank(ap));
        if ord != Ordering::Equal {
            return ord;
        }
    }
    a_parts
        .len()
        .cmp(&b_parts.len())
        .then_with(|| a.pattern.cmp(&b.pattern))
}

fn match_compiled_routes(
    routes: &[CompiledRoute],
    path: &str,
) -> Option<(CompiledRoute, HashMap<String, String>)> {
    let clean = path.split(['?', '#']).next().unwrap_or("").trim_matches('/');
    for r in routes {
        if let Some(params) = match_compiled(r, clean) {
            return Some((r.clone(), params));
        }
    }
    None
}

fn match_compiled(route: &CompiledRoute, trimmed_path: &str) -> Option<HashMap<String, String>> {
    let mut params = HashMap::new();
    let mut rest = trimmed_path;

    for seg in &route.segments {
        let (has_part, part) = if rest.is_empty() {
            (false, "")
        } else if let Some((p, r)) = rest.split_once('/') {
            rest = r;
            (true, p)
        } else {
            let p = rest;
            rest = "";
            (true, p)
        };

        if seg.dynamic {
            if has_part {
                let decoded = percent_decode_str(part)
                    .decode_utf8()
                    .map(|c| c.into_owned())
                    .unwrap_or_else(|_| part.to_string());
                params.insert(seg.name.clone(), decoded);
            } else if !seg.optional {
                return None;
            }
        } else if !has_part || part != seg.raw {
            return None;
        }
    }

    if !rest.is_empty() {
        return None;
    }
    Some(params)
}

fn query_param(raw_query: &str, key: &str) -> Option<String> {
    for part in raw_query.split('&') {
        if part.is_empty() {
            continue;
        }
        let Some((k, v)) = part.split_once('=') else {
            continue;
        };
        if k != key {
            continue;
        }
        let replaced = v.replace('+', " ");
        let decoded = percent_decode_str(&replaced)
            .decode_utf8()
            .map(|c| c.into_owned())
            .unwrap_or(replaced);
        return Some(decoded);
    }
    None
}

fn query_escape(s: &str) -> String {
    utf8_percent_encode(s, NON_ALPHANUMERIC).to_string()
}

fn substitute_params(
    rpc_params: &HashMap<String, String>,
    route_params: &HashMap<String, String>,
    raw_query: &str,
) -> Option<HashMap<String, String>> {
    if rpc_params.is_empty() {
        return Some(HashMap::new());
    }
    let mut result = HashMap::with_capacity(rpc_params.len());
    for (k, v) in rpc_params {
        if let Some(rest) = v.strip_prefix('?') {
            let optional = rest.ends_with('?');
            let q_key = rest.trim_end_matches('?');
            match query_param(raw_query, q_key) {
                Some(val) if !val.is_empty() => {
                    result.insert(k.clone(), val);
                }
                _ if optional => continue,
                _ => return None,
            }
            continue;
        }

        let replaced = replace_param_tokens(v, route_params)?;
        result.insert(k.clone(), replaced);
    }
    Some(result)
}

fn replace_param_tokens(input: &str, route_params: &HashMap<String, String>) -> Option<String> {
    let bytes = input.as_bytes();
    let mut out = String::with_capacity(input.len());
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == b':' && i + 1 < bytes.len() && is_ident_start(bytes[i + 1]) {
            let start = i + 1;
            let mut end = start + 1;
            while end < bytes.len() && is_ident_cont(bytes[end]) {
                end += 1;
            }
            let name = &input[start..end];
            let val = route_params.get(name)?;
            out.push_str(val);
            i = end;
        } else {
            let ch = input[i..].chars().next()?;
            out.push(ch);
            i += ch.len_utf8();
        }
    }
    Some(out)
}

fn is_ident_start(b: u8) -> bool {
    b.is_ascii_alphabetic() || b == b'_'
}

fn is_ident_cont(b: u8) -> bool {
    b.is_ascii_alphanumeric() || b == b'_'
}

fn hex_encode(bytes: &[u8]) -> String {
    const HEX: &[u8; 16] = b"0123456789abcdef";
    let mut out = String::with_capacity(bytes.len() * 2);
    for &b in bytes {
        out.push(HEX[(b >> 4) as usize] as char);
        out.push(HEX[(b & 0x0f) as usize] as char);
    }
    out
}
