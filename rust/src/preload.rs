use std::cmp::Ordering;
use std::collections::{HashMap, HashSet};
use std::path::{Path, PathBuf};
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
const DEFAULT_PRELOAD_TIMEOUT: Duration = Duration::from_secs(2);
const MAX_PENDING_PRELOADS: usize = 4096;
const DEFAULT_HTML_SHELL: &[u8] = br#"<!doctype html><html lang="en"><head><meta charset="UTF-8" /><meta name="viewport" content="width=device-width, initial-scale=1.0" /></head><body><div id="root"></div></body></html>"#;

/// Preload specification for a route pattern.
#[derive(Clone, Debug)]
pub struct RouteSpec {
    pub pattern: String,
    pub rpcs: Vec<RpcSpec>,
}

/// Single RPC to preload, with optional param templates (e.g. `:id`, `?q`, `?page?`).
/// Setting `inline: true` embeds the response synchronously in HTML `<head>` (intended for tiny RPCs like `GetMe`);
/// `inline: false` (default) executes in parallel via `/__preload`.
#[derive(Clone, Debug, Default)]
pub struct RpcSpec {
    pub method: String,
    pub params: HashMap<String, String>,
    pub inline: bool,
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

pub struct PreloadEngineConfig {
    pub routes: Vec<RouteSpec>,
    /// App-wide RPCs preloaded on every matched route (e.g. inline `GetMe`).
    pub global_rpcs: Vec<RpcSpec>,
    pub dispatcher: Option<Arc<Dispatcher>>,
    pub build_request: Option<BuildRequestFn>,
    pub head_func: Option<HeadFn>,
    pub extend_context: Option<ExtendContextFn>,
    /// Built `index.html` template path (defaults to `<public_dir>/index.html`).
    pub html_path: String,
    pub public_dir: String,
    pub skip_prefixes: Vec<String>,
    pub allowed_methods: Option<HashSet<String>>,
    /// Maximum execution duration for each preload batch (defaults to 2s).
    pub preload_timeout: Duration,
}

impl Default for PreloadEngineConfig {
    fn default() -> Self {
        Self {
            routes: Vec::new(),
            global_rpcs: Vec::new(),
            dispatcher: None,
            build_request: None,
            head_func: None,
            extend_context: None,
            html_path: String::new(),
            public_dir: "public".to_string(),
            skip_prefixes: Vec::new(),
            allowed_methods: None,
            preload_timeout: DEFAULT_PRELOAD_TIMEOUT,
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
    inline_rpcs: Vec<RpcSpec>,
    parallel_rpcs: Vec<RpcSpec>,
    parallel_methods_js: Vec<u8>,
}

#[derive(Clone, Default)]
struct PreloadResult {
    data: Bytes,
    cookies: Vec<HeaderValue>,
}

struct PendingPreload {
    rx: watch::Receiver<Option<PreloadResult>>,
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
    global_inline: Vec<RpcSpec>,
    global_parallel: Vec<RpcSpec>,
    global_methods_js: Vec<u8>,
    dispatcher: Option<Arc<Dispatcher>>,
    build_request: Option<BuildRequestFn>,
    head_func: Option<HeadFn>,
    extend_context: Option<ExtendContextFn>,
    skip_prefixes: Vec<String>,
    allowed_methods: Option<HashSet<String>>,
    preload_timeout: Duration,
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

        let allowed = config.allowed_methods.as_ref().filter(|s| !s.is_empty());
        let is_allowed = |method: &str| allowed.is_none_or(|set| set.contains(method));

        let mut global_inline = Vec::new();
        let mut global_parallel = Vec::new();
        for spec in config.global_rpcs {
            if !is_allowed(&spec.method) {
                continue;
            }
            if spec.inline {
                global_inline.push(spec);
            } else {
                global_parallel.push(spec);
            }
        }

        let preload_timeout = if config.preload_timeout.is_zero() {
            DEFAULT_PRELOAD_TIMEOUT
        } else {
            config.preload_timeout
        };
        let global_methods_js = build_preload_methods_js(&global_parallel);

        let mut sorted = config.routes;
        sorted.sort_by(compare_route_spec);
        let routes = sorted
            .into_iter()
            .map(|r| compile_route(r, &global_inline, &global_parallel, allowed))
            .collect();

        Arc::new(Self {
            routes,
            global_inline,
            global_parallel,
            global_methods_js,
            dispatcher: config.dispatcher,
            build_request: config.build_request,
            head_func: config.head_func,
            extend_context: config.extend_context,
            skip_prefixes: config.skip_prefixes,
            allowed_methods: config.allowed_methods,
            preload_timeout,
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

        let (inline_specs, parallel_specs, parallel_methods_js): (&[RpcSpec], &[RpcSpec], &[u8]) =
            if self.dispatcher.is_some() {
                if let Some((r, _)) = &matched {
                    (&r.inline_rpcs, &r.parallel_rpcs, &r.parallel_methods_js)
                } else if self.routes.is_empty() {
                    (&self.global_inline, &self.global_parallel, &self.global_methods_js)
                } else {
                    (&[], &[], &[])
                }
            } else {
                (&[], &[], &[])
            };

        if inline_specs.is_empty() && parallel_specs.is_empty() && self.head_func.is_none() {
            return html_response(status, self.static_html.clone(), &[]);
        }

        let empty_params = HashMap::new();
        let route_params = matched.as_ref().map_or(&empty_params, |(_, p)| p);
        let raw_query = req.uri().query().unwrap_or("");

        // Start parallel background RPCs BEFORE awaiting inline RPCs so both overlap
        let preload_id = if !parallel_specs.is_empty() {
            self.start_background_preload(
                req.headers().clone(),
                parallel_specs.to_vec(),
                route_params.clone(),
                raw_query.to_string(),
            )
        } else {
            None
        };

        let (inline_b64, inline_cookies) = if !inline_specs.is_empty() {
            let result = tokio::time::timeout(
                self.preload_timeout,
                self.execute_specs(req.headers(), inline_specs, route_params, raw_query),
            )
            .await
            .unwrap_or_default();
            let b64 = if result.data.is_empty() {
                None
            } else {
                Some(base64_encode(&result.data))
            };
            (b64, result.cookies)
        } else {
            (None, Vec::new())
        };

        if parallel_specs.is_empty() && self.head_func.is_none() && inline_b64.is_none() {
            return html_response(status, self.static_html.clone(), &inline_cookies);
        }

        let mut buf = Vec::with_capacity(
            self.head_prefix.len()
                + self.head_suffix.len()
                + inline_b64.as_ref().map_or(0, String::len)
                + parallel_methods_js.len()
                + 256,
        );
        if let Some(head_fn) = &self.head_func {
            let pattern = matched
                .as_ref()
                .map_or("", |(r, _)| r.spec.pattern.as_str());
            let meta = head_fn(req.headers(), pattern, route_params);
            append_page_meta(&mut buf, &self.head_prefix, &meta);
        } else {
            buf.extend_from_slice(&self.head_prefix);
        }

        if let Some(b64) = inline_b64 {
            buf.extend_from_slice(br#"<script>window.__PRELOAD_INLINE__=""#);
            buf.extend_from_slice(b64.as_bytes());
            buf.extend_from_slice(br#"";</script>"#);
        }

        if !parallel_specs.is_empty() {
            let full_path = if raw_query.is_empty() {
                path.to_string()
            } else {
                format!("{path}?{raw_query}")
            };
            let escaped = query_escape(&full_path);
            buf.extend_from_slice(b"<script>");
            buf.extend_from_slice(parallel_methods_js);
            buf.extend_from_slice(br#"window.__PRELOAD__=fetch("/__preload?"#);
            if let Some(tok) = preload_id {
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
        html_response(status, Bytes::from(buf), &inline_cookies)
    }

    fn start_background_preload(
        self: &Arc<Self>,
        headers: HeaderMap,
        specs: Vec<RpcSpec>,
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
            let result = tokio::time::timeout(
                engine.preload_timeout,
                engine.execute_specs(&headers, &specs, &route_params, &raw_query),
            )
            .await
            .unwrap_or_default();
            let _ = tx.send(Some(result));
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
                let result = loop {
                    if let Some(r) = pending.rx.borrow().clone() {
                        break r;
                    }
                    if pending.rx.changed().await.is_err() {
                        break PreloadResult::default();
                    }
                };
                return binary_preload_response(result.data, &result.cookies);
            }
        }

        if self.dispatcher.is_none() {
            return binary_preload_response(Bytes::new(), &[]);
        }

        let full_path = query_param(raw_query, "path")
            .filter(|s| !s.is_empty())
            .unwrap_or_else(|| "/".to_string());
        let (route_path, route_query) = match full_path.split_once('?') {
            Some((p, q)) => (p, q),
            None => (full_path.as_str(), ""),
        };

        let matched = match_compiled_routes(&self.routes, route_path);
        let empty_params = HashMap::new();
        let (specs, route_params): (&[RpcSpec], &HashMap<String, String>) = match &matched {
            Some((r, p)) => (&r.parallel_rpcs, p),
            None if self.routes.is_empty() => (&self.global_parallel, &empty_params),
            None => return binary_preload_response(Bytes::new(), &[]),
        };
        if specs.is_empty() {
            return binary_preload_response(Bytes::new(), &[]);
        }

        let result = tokio::time::timeout(
            self.preload_timeout,
            self.execute_specs(req.headers(), specs, route_params, route_query),
        )
        .await
        .unwrap_or_default();

        binary_preload_response(result.data, &result.cookies)
    }

    async fn execute_specs(
        &self,
        headers: &HeaderMap,
        specs: &[RpcSpec],
        route_params: &HashMap<String, String>,
        route_query: &str,
    ) -> PreloadResult {
        let Some(dispatcher) = &self.dispatcher else {
            return PreloadResult::default();
        };

        if specs.len() == 1 {
            let (entry, cookies) = self
                .run_spec(dispatcher, headers, &specs[0], route_params, route_query)
                .await;
            let data = match entry {
                Some(e) => encode_preloaded_batch(&[e]),
                None => Bytes::new(),
            };
            return PreloadResult { data, cookies };
        }

        let futs = specs.iter().map(|spec| {
            self.run_spec(dispatcher, headers, spec, route_params, route_query)
        });
        let results = futures_util::future::join_all(futs).await;
        let mut entries = Vec::with_capacity(results.len());
        let mut cookies = Vec::new();
        for (entry, c) in results {
            if let Some(e) = entry {
                entries.push(e);
            }
            cookies.extend(c);
        }
        PreloadResult {
            data: encode_preloaded_batch(&entries),
            cookies,
        }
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
    ) -> (Option<PreloadedEntry>, Vec<HeaderValue>) {
        if !self.is_preload_allowed(&spec.method) {
            return (None, Vec::new());
        }
        let Some(rpc_params) = substitute_params(&spec.params, route_params, route_query) else {
            return (None, Vec::new());
        };
        let req_bytes = if rpc_params.is_empty() {
            Bytes::new()
        } else {
            let Some(builder) = self.build_request.as_ref() else {
                return (None, Vec::new());
            };
            match builder(&spec.method, &rpc_params) {
                Ok(b) => b,
                Err(_) => return (None, Vec::new()),
            }
        };

        let mut ext = Extensions::new();
        if let Some(extend) = &self.extend_context {
            extend(headers, &mut ext);
        }

        let (res, resp_headers, _) = dispatcher
            .invoke_observed(
                headers.clone(),
                ext,
                spec.method.clone(),
                req_bytes.clone(),
                RpcSource::Preload,
            )
            .await;
        let cookies: Vec<HeaderValue> = resp_headers
            .get_all(header::SET_COOKIE)
            .iter()
            .cloned()
            .collect();
        let entry = res.ok().map(|resp_bytes| PreloadedEntry {
            method: spec.method.clone(),
            req: req_bytes,
            resp: resp_bytes,
        });
        (entry, cookies)
    }
}

fn split_html_template(raw: &[u8]) -> (Vec<u8>, Vec<u8>) {
    let lower = String::from_utf8_lossy(raw).to_ascii_lowercase();
    if let Some(idx) = lower.find("</head>") {
        (raw[..idx].to_vec(), raw[idx..].to_vec())
    } else {
        (raw.to_vec(), Vec::new())
    }
}

fn html_response(status: StatusCode, body: Bytes, cookies: &[HeaderValue]) -> Response {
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
    for c in cookies {
        h.append(header::SET_COOKIE, c.clone());
    }
    resp
}

fn binary_preload_response(data: Bytes, cookies: &[HeaderValue]) -> Response {
    let mut resp = Response::new(Body::from(data));
    *resp.status_mut() = StatusCode::OK;
    let h = resp.headers_mut();
    h.insert(
        header::CONTENT_TYPE,
        HeaderValue::from_static("application/x-protobuf"),
    );
    h.insert(header::CACHE_CONTROL, HeaderValue::from_static("no-store"));
    for c in cookies {
        h.append(header::SET_COOKIE, c.clone());
    }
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
        dst.extend_from_slice(br#"<meta property="og:title" content=""#);
        dst.extend_from_slice(title_esc.as_bytes());
        dst.extend_from_slice(br#"">"#);
    } else {
        dst.extend_from_slice(prefix);
    }

    if !meta.description.is_empty() {
        let desc = html_escape(&meta.description);
        dst.extend_from_slice(br#"<meta name="description" content=""#);
        dst.extend_from_slice(desc.as_bytes());
        dst.extend_from_slice(br#""><meta property="og:description" content=""#);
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

fn build_preload_methods_js(specs: &[RpcSpec]) -> Vec<u8> {
    if specs.is_empty() {
        return Vec::new();
    }
    let mut out = String::from("window.__PRELOAD_METHODS__=[");
    let mut seen = HashSet::with_capacity(specs.len());
    let mut first = true;
    for s in specs {
        if !seen.insert(s.method.as_str()) {
            continue;
        }
        if !first {
            out.push(',');
        }
        first = false;
        out.push('"');
        for ch in s.method.chars() {
            match ch {
                '\\' => out.push_str(r"\\"),
                '"' => out.push_str(r#"\""#),
                '<' => out.push_str(r"\u003c"),
                '>' => out.push_str(r"\u003e"),
                '&' => out.push_str(r"\u0026"),
                '\n' => out.push_str(r"\n"),
                '\r' => out.push_str(r"\r"),
                _ => out.push(ch),
            }
        }
        out.push('"');
    }
    out.push_str("];");
    out.into_bytes()
}

fn compile_route(
    spec: RouteSpec,
    global_inline: &[RpcSpec],
    global_parallel: &[RpcSpec],
    allowed: Option<&HashSet<String>>,
) -> CompiledRoute {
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
    let mut inline_rpcs = global_inline.to_vec();
    let mut parallel_rpcs = global_parallel.to_vec();
    for r in &spec.rpcs {
        if let Some(set) = allowed
            && !set.contains(&r.method)
        {
            continue;
        }
        if r.inline {
            inline_rpcs.push(r.clone());
        } else {
            parallel_rpcs.push(r.clone());
        }
    }
    let parallel_methods_js = build_preload_methods_js(&parallel_rpcs);
    CompiledRoute {
        spec,
        segments,
        inline_rpcs,
        parallel_rpcs,
        parallel_methods_js,
    }
}

fn base64_encode(input: &[u8]) -> String {
    const TABLE: &[u8; 64] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    let mut out = String::with_capacity(input.len().div_ceil(3) * 4);
    for chunk in input.chunks(3) {
        let b0 = u32::from(chunk[0]);
        let b1 = if chunk.len() > 1 { u32::from(chunk[1]) } else { 0 };
        let b2 = if chunk.len() > 2 { u32::from(chunk[2]) } else { 0 };
        let n = (b0 << 16) | (b1 << 8) | b2;
        out.push(TABLE[((n >> 18) & 63) as usize] as char);
        out.push(TABLE[((n >> 12) & 63) as usize] as char);
        out.push(if chunk.len() > 1 { TABLE[((n >> 6) & 63) as usize] as char } else { '=' });
        out.push(if chunk.len() > 2 { TABLE[(n & 63) as usize] as char } else { '=' });
    }
    out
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
