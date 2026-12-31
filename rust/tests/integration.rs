use std::collections::HashSet;
use std::sync::Arc;

use axum::Router;
use axum::body::Body;
use axum::routing::get;
use http::{Request, StatusCode, header};
use prost::Message;
use tower::ServiceExt;

use gapp::{
    CachePolicy, Dispatcher, GappApp, PreloadEngine, PreloadEngineConfig, RouteSpec, RpcError,
    RpcSpec, async_auth_middleware, bearer_token, require_auth,
};

#[derive(Clone, PartialEq, Message)]
struct StrMsg {
    #[prost(string, tag = "1")]
    value: String,
}

#[derive(Clone, Debug)]
struct RequestId(String);

#[derive(Clone, Debug)]
struct UserIdentity {
    name: String,
}

fn rpc_post(uri: &str, msg: &StrMsg) -> Request<Body> {
    let mut buf = Vec::new();
    msg.encode(&mut buf).unwrap();
    Request::builder()
        .method("POST")
        .uri(uri)
        .header(header::CONTENT_TYPE, "application/x-protobuf")
        .body(Body::from(buf))
        .unwrap()
}

#[tokio::test]
async fn qualified_services_extensions_and_async_auth() {
    let mut d = Dispatcher::new();

    // Async auth middleware with Bearer token + structured error on banned token
    d.use_middleware(async_auth_middleware(|headers| async move {
        match bearer_token(&headers) {
            Some("valid-tok") => Ok(Some(UserIdentity {
                name: "alice".to_string(),
            })),
            Some("rate-limited") => Err(RpcError::rate_limited("slow down")),
            _ => Ok(None),
        }
    }));

    // Two different services defining the exact same short method name `GetActive`
    d.handle("cards.League/GetActive", |ctx, _req: StrMsg| async move {
        let req_id = ctx
            .extensions
            .get::<RequestId>()
            .map(|r| r.0.clone())
            .unwrap_or_default();
        Ok(StrMsg {
            value: format!("league:{req_id}"),
        })
    });

    d.handle("cards.Sealed/GetActive", |ctx, _req: StrMsg| async move {
        let user = require_auth::<UserIdentity>(&ctx)?.name.clone();
        Ok(StrMsg {
            value: format!("sealed:{user}"),
        })
    });

    let dispatcher = d.into_shared();
    let app = GappApp::new(dispatcher)
        .without_health()
        .compression(false)
        .into_router();

    // 1. Qualified League/GetActive preserves Axum RequestId extension!
    let mut req = rpc_post("/rpc/cards.League/GetActive", &StrMsg::default());
    req.extensions_mut().insert(RequestId("req-42".to_string()));
    let resp = app.clone().oneshot(req).await.unwrap();
    assert_eq!(resp.status(), StatusCode::OK);
    let body = axum::body::to_bytes(resp.into_body(), 1024).await.unwrap();
    assert_eq!(StrMsg::decode(body).unwrap().value, "league:req-42");

    // 2. Qualified Sealed/GetActive authenticates via async_auth_middleware Bearer token
    let mut req = rpc_post("/rpc/cards.Sealed/GetActive", &StrMsg::default());
    req.headers_mut()
        .insert(header::AUTHORIZATION, "Bearer valid-tok".parse().unwrap());
    let resp = app.clone().oneshot(req).await.unwrap();
    assert_eq!(resp.status(), StatusCode::OK);
    let body = axum::body::to_bytes(resp.into_body(), 1024).await.unwrap();
    assert_eq!(StrMsg::decode(body).unwrap().value, "sealed:alice");

    // 3. Async middleware structured error short-circuits with 429
    let mut req = rpc_post("/rpc/cards.League/GetActive", &StrMsg::default());
    req.headers_mut()
        .insert(header::AUTHORIZATION, "Bearer rate-limited".parse().unwrap());
    let resp = app.clone().oneshot(req).await.unwrap();
    assert_eq!(resp.status(), StatusCode::TOO_MANY_REQUESTS);

    // 4. Ambiguous unqualified short name `/rpc/GetActive` returns 404 (never silently collides!)
    let resp = app
        .oneshot(rpc_post("/rpc/GetActive", &StrMsg::default()))
        .await
        .unwrap();
    assert_eq!(resp.status(), StatusCode::NOT_FOUND);
}

#[tokio::test]
async fn composable_gapp_app_html_shell_and_preload_allowlist() {
    let tmp = std::env::temp_dir().join(format!("gapp_int_{}", std::process::id()));
    let _ = std::fs::remove_dir_all(&tmp);
    std::fs::create_dir_all(tmp.join("static")).unwrap();
    std::fs::create_dir_all(tmp.join("card-art")).unwrap();
    std::fs::write(tmp.join("static/bundle.js"), "console.log(1);").unwrap();
    std::fs::write(tmp.join("card-art/hero.png"), [1u8, 2, 3]).unwrap();
    std::fs::write(
        tmp.join("index.html"),
        r#"<!doctype html><html><head><meta name="viewport" content="width=device-width, initial-scale=1.0, viewport-fit=cover" /><link rel="icon" href="/favicon.ico"></head><body><div id="root"></div></body></html>"#,
    )
    .unwrap();

    let mut d = Dispatcher::new();
    d.handle("cards.Catalog/List", |_ctx, _req: StrMsg| async move {
        Ok(StrMsg {
            value: "catalog".to_string(),
        })
    });
    d.handle("cards.Shop/OpenPack", |_ctx, _req: StrMsg| async move {
        Ok(StrMsg {
            value: "MUTATION_EXECUTED".to_string(),
        })
    });
    let dispatcher = d.into_shared();

    let preload = PreloadEngine::new(PreloadEngineConfig {
        public_dir: tmp.display().to_string(),
        skip_prefixes: vec!["/v1/".to_string()],
        allowed_methods: Some(HashSet::from(["cards.Catalog/List".to_string()])),
        dispatcher: Some(Arc::clone(&dispatcher)),
        routes: vec![RouteSpec {
            pattern: "/".to_string(),
            rpcs: vec![
                RpcSpec {
                    method: "cards.Catalog/List".to_string(),
                    ..Default::default()
                },
                RpcSpec {
                    method: "cards.Shop/OpenPack".to_string(), // blocked by allowed_methods!
                    ..Default::default()
                },
            ],
        }],
        ..Default::default()
    });

    let custom_routes = Router::new().route("/v1/ws-ping", get(|| async { "pong" }));

    let app = GappApp::new(dispatcher)
        .preload(preload)
        .mount_assets("/static", tmp.join("static"), CachePolicy::Immutable)
        .mount_assets("/card-art", tmp.join("card-art"), CachePolicy::MaxAge(3600))
        .health_path("/v1/health")
        .merge(custom_routes)
        .compression(false)
        .into_router();

    // Custom health path & merged route work
    let r = app
        .clone()
        .oneshot(Request::get("/v1/health").body(Body::empty()).unwrap())
        .await
        .unwrap();
    assert_eq!(r.status(), StatusCode::OK);

    let r = app
        .clone()
        .oneshot(Request::get("/v1/ws-ping").body(Body::empty()).unwrap())
        .await
        .unwrap();
    assert_eq!(r.status(), StatusCode::OK);

    // Skipped prefix returns 404 instead of SPA HTML
    let r = app
        .clone()
        .oneshot(Request::get("/v1/nonexistent").body(Body::empty()).unwrap())
        .await
        .unwrap();
    assert_eq!(r.status(), StatusCode::NOT_FOUND);

    // Multiple asset mounts with distinct Cache-Control policies
    let r = app
        .clone()
        .oneshot(Request::get("/static/bundle.js").body(Body::empty()).unwrap())
        .await
        .unwrap();
    assert_eq!(r.status(), StatusCode::OK);
    assert_eq!(
        r.headers().get(header::CACHE_CONTROL).unwrap(),
        "public, max-age=31536000, immutable"
    );

    let r = app
        .clone()
        .oneshot(Request::get("/card-art/hero.png").body(Body::empty()).unwrap())
        .await
        .unwrap();
    assert_eq!(r.status(), StatusCode::OK);
    assert_eq!(
        r.headers().get(header::CACHE_CONTROL).unwrap(),
        "public, max-age=3600"
    );

    // Custom viewport & extra_head appear in HTML shell
    let r = app
        .clone()
        .oneshot(Request::get("/").body(Body::empty()).unwrap())
        .await
        .unwrap();
    let html = String::from_utf8(
        axum::body::to_bytes(r.into_body(), 16 * 1024)
            .await
            .unwrap()
            .to_vec(),
    )
    .unwrap();
    assert!(html.contains("viewport-fit=cover"), "{html}");
    assert!(html.contains(r#"<link rel="icon" href="/favicon.ico">"#), "{html}");

    // Preload executes allowlisted Catalog/List and skips non-allowlisted Shop/OpenPack mutation
    let r = app
        .oneshot(
            Request::get("/__preload?path=/")
                .body(Body::empty())
                .unwrap(),
        )
        .await
        .unwrap();
    let bin = axum::body::to_bytes(r.into_body(), 16 * 1024).await.unwrap();
    let bin_str = String::from_utf8_lossy(&bin);
    assert!(bin_str.contains("cards.Catalog/List"));
    assert!(!bin_str.contains("OpenPack"));
    assert!(!bin_str.contains("MUTATION_EXECUTED"));

    let _ = std::fs::remove_dir_all(&tmp);
}

#[tokio::test]
async fn rpc_observability_emits_bounded_events_and_response_extensions() {
    let events: Arc<std::sync::Mutex<Vec<gapp::RpcEvent>>> = Arc::default();
    let recorded_mw: Arc<std::sync::Mutex<Vec<(String, u16)>>> = Arc::default();

    let mut d = Dispatcher::new();
    d.handle("cards.Decks/SaveDeck", |_ctx, req: StrMsg| async move {
        if req.value.is_empty() {
            return Err(RpcError::validation("empty deck"));
        }
        Ok(StrMsg { value: req.value })
    });
    d.handle("cards.League/GetActive", |_ctx, _req: StrMsg| async move {
        Ok(StrMsg { value: "league".into() })
    });
    d.handle("cards.Sealed/GetActive", |_ctx, _req: StrMsg| async move {
        Ok(StrMsg { value: "sealed".into() })
    });
    {
        let events = Arc::clone(&events);
        d.observe(move |ev| {
            events.lock().unwrap().push(ev.clone());
        });
    }
    let d = d.into_shared();

    let preload = PreloadEngine::new(PreloadEngineConfig {
        dispatcher: Some(Arc::clone(&d)),
        routes: vec![RouteSpec {
            pattern: "/".into(),
            rpcs: vec![RpcSpec {
                method: "cards.League/GetActive".into(),
                ..Default::default()
            }],
        }],
        ..Default::default()
    });

    let recorded_mw_layer = Arc::clone(&recorded_mw);
    let app = gapp::GappApp::new(d)
        .preload(preload)
        .into_router()
        .layer(axum::middleware::from_fn(
            move |req: Request<Body>, next: axum::middleware::Next| {
                let recorded = Arc::clone(&recorded_mw_layer);
                async move {
                    let resp = next.run(req).await;
                    if let Some(ev) = resp.extensions().get::<gapp::RpcEvent>() {
                        recorded
                            .lock()
                            .unwrap()
                            .push((ev.method.to_string(), ev.status));
                    }
                    resp
                }
            },
        ));

    // 1. Canonical qualified method + captures bytes & X-Request-ID
    let body = StrMsg { value: "brass".into() }.encode_to_vec();
    let r = app
        .clone()
        .oneshot(
            Request::post("/rpc/cards.Decks/SaveDeck")
                .header(header::CONTENT_TYPE, "application/x-protobuf")
                .header("x-request-id", "req-abc-123")
                .body(Body::from(body.clone()))
                .unwrap(),
        )
        .await
        .unwrap();
    assert_eq!(r.status(), StatusCode::OK);

    // 2. Application error captures structured error code & HTTP status
    let r = app
        .clone()
        .oneshot(
            Request::post("/rpc/cards.Decks/SaveDeck")
                .header(header::CONTENT_TYPE, "application/x-protobuf")
                .body(Body::empty())
                .unwrap(),
        )
        .await
        .unwrap();
    assert_eq!(r.status(), StatusCode::BAD_REQUEST);

    // 3. Unknown untrusted URL path AND ambiguous short name MUST emit bounded "<unknown>"
    let r = app
        .clone()
        .oneshot(
            Request::post("/rpc/attacker/random-high-cardinality-99999")
                .header(header::CONTENT_TYPE, "application/x-protobuf")
                .body(Body::empty())
                .unwrap(),
        )
        .await
        .unwrap();
    assert_eq!(r.status(), StatusCode::NOT_FOUND);

    let r = app
        .clone()
        .oneshot(
            Request::post("/rpc/GetActive")
                .header(header::CONTENT_TYPE, "application/x-protobuf")
                .body(Body::empty())
                .unwrap(),
        )
        .await
        .unwrap();
    assert_eq!(r.status(), StatusCode::NOT_FOUND);

    // 4. Preload invocation emits RpcSource::Preload
    let r = app
        .oneshot(
            Request::get("/__preload?path=/")
                .body(Body::empty())
                .unwrap(),
        )
        .await
        .unwrap();
    assert_eq!(r.status(), StatusCode::OK);

    let logged = events.lock().unwrap().clone();
    assert_eq!(logged.len(), 5);

    assert_eq!(logged[0].method.as_ref(), "cards.Decks/SaveDeck");
    assert_eq!(logged[0].source, gapp::RpcSource::Http);
    assert_eq!(logged[0].status, 200);
    assert_eq!(logged[0].error_code, None);
    assert_eq!(logged[0].request_bytes, body.len());
    assert_eq!(logged[0].response_bytes, body.len());
    assert_eq!(logged[0].request_id.as_deref(), Some("req-abc-123"));

    assert_eq!(logged[1].method.as_ref(), "cards.Decks/SaveDeck");
    assert_eq!(logged[1].status, 400);
    assert_eq!(logged[1].error_code.as_deref(), Some(gapp::CODE_VALIDATION_ERROR));

    assert_eq!(logged[2].method.as_ref(), gapp::UNKNOWN_RPC_METHOD);
    assert_eq!(logged[2].status, 404);
    assert_eq!(logged[2].error_code.as_deref(), Some(gapp::CODE_NOT_FOUND));

    assert_eq!(logged[3].method.as_ref(), gapp::UNKNOWN_RPC_METHOD);
    assert_eq!(logged[3].status, 404);

    assert_eq!(logged[4].method.as_ref(), "cards.League/GetActive");
    assert_eq!(logged[4].source, gapp::RpcSource::Preload);
    assert_eq!(logged[4].status, 200);

    // Outer HTTP middleware read resolved RpcEvent from Response extensions on all 4 HTTP calls!
    let mw = recorded_mw.lock().unwrap().clone();
    assert_eq!(
        mw,
        vec![
            ("cards.Decks/SaveDeck".to_string(), 200),
            ("cards.Decks/SaveDeck".to_string(), 400),
            (gapp::UNKNOWN_RPC_METHOD.to_string(), 404),
            (gapp::UNKNOWN_RPC_METHOD.to_string(), 404),
        ]
    );
}

#[tokio::test]
async fn preload_html_path_injects_script_before_closing_head() {
    let tmp = std::env::temp_dir().join(format!("gapp_html_{}", std::process::id()));
    let _ = std::fs::remove_dir_all(&tmp);
    std::fs::create_dir_all(&tmp).unwrap();
    let html_path = tmp.join("index.html");
    std::fs::write(
        &html_path,
        r#"<!doctype html><html><head><title>Vite App</title></head><body><div id="app"></div></body></html>"#,
    )
    .unwrap();

    let mut d = Dispatcher::new();
    d.handle("cards.Events/HallOfFame", |_ctx, _req: StrMsg| async move {
        Ok(StrMsg { value: "hall".into() })
    });
    let preload = PreloadEngine::new(PreloadEngineConfig {
        html_path: html_path.display().to_string(),
        dispatcher: Some(d.into_shared()),
        routes: vec![
            RouteSpec { pattern: "/".into(), rpcs: vec![] },
            RouteSpec {
                pattern: "/league".into(),
                rpcs: vec![RpcSpec {
                    method: "cards.Events/HallOfFame".into(),
                    ..Default::default()
                }],
            },
        ],
        ..Default::default()
    });
    let app = GappApp::new(Dispatcher::new().into_shared())
        .preload(preload)
        .into_router();

    let r1 = app.clone().oneshot(Request::get("/").body(Body::empty()).unwrap()).await.unwrap();
    let h1 = String::from_utf8(axum::body::to_bytes(r1.into_body(), 16 * 1024).await.unwrap().to_vec()).unwrap();
    assert!(h1.contains("<title>Vite App</title>"));
    assert!(!h1.contains("__PRELOAD__"));

    let r2 = app.oneshot(Request::get("/league").body(Body::empty()).unwrap()).await.unwrap();
    let h2 = String::from_utf8(axum::body::to_bytes(r2.into_body(), 16 * 1024).await.unwrap().to_vec()).unwrap();
    assert!(h2.contains("<title>Vite App</title>"));
    assert!(h2.find("__PRELOAD__").unwrap() < h2.find("</head>").unwrap());

    let _ = std::fs::remove_dir_all(&tmp);
}

#[tokio::test]
async fn preload_global_inline_and_parallel_overlap() {
    let mut d = Dispatcher::new();
    d.use_middleware(gapp::auth_middleware(|headers| {
        headers
            .get("x-user")
            .and_then(|v| v.to_str().ok())
            .filter(|s| !s.is_empty())
            .map(str::to_string)
    }));
    d.handle("cards.Account/GetMe", |ctx, _req: StrMsg| async move {
        let Ok(user) = require_auth::<String>(&ctx) else {
            ctx.set_cookie("session=; Path=/; Max-Age=0; HttpOnly");
            return Err(RpcError::unauthenticated("not signed in"));
        };
        ctx.set_cookie(format!("session=refreshed-{user}; Path=/; HttpOnly; SameSite=Lax"));
        Ok(StrMsg {
            value: format!("user:{user}"),
        })
    });
    d.handle("cards.Events/HallOfFame", |ctx, _req: StrMsg| async move {
        ctx.set_cookie("hof_seen=1; Path=/");
        Ok(StrMsg {
            value: "hall".into(),
        })
    });

    let preload = PreloadEngine::new(PreloadEngineConfig {
        dispatcher: Some(d.into_shared()),
        global_rpcs: vec![RpcSpec {
            method: "cards.Account/GetMe".into(),
            inline: true,
            ..Default::default()
        }],
        routes: vec![
            RouteSpec { pattern: "/".into(), rpcs: vec![] },
            RouteSpec {
                pattern: "/league".into(),
                rpcs: vec![RpcSpec {
                    method: "cards.Events/HallOfFame".into(),
                    ..Default::default()
                }],
            },
        ],
        ..Default::default()
    });
    let app = GappApp::new(Dispatcher::new().into_shared())
        .preload(preload)
        .into_router();

    // Logged-out visitor on / gets no __PRELOAD_INLINE__, but clearing Set-Cookie IS forwarded!
    let r_anon = app.clone().oneshot(Request::get("/").body(Body::empty()).unwrap()).await.unwrap();
    let anon_cookie = r_anon.headers().get(header::SET_COOKIE).and_then(|v| v.to_str().ok()).unwrap_or("");
    assert!(anon_cookie.contains("Max-Age=0"), "missing clearing cookie: {anon_cookie}");
    let h_anon = String::from_utf8(axum::body::to_bytes(r_anon.into_body(), 16 * 1024).await.unwrap().to_vec()).unwrap();
    assert!(!h_anon.contains("__PRELOAD_INLINE__"));

    // Logged-in visitor on /league gets refreshed Set-Cookie on HTML + __PRELOAD_INLINE__ + parallel __PRELOAD__
    let r_auth = app
        .clone()
        .oneshot(
            Request::get("/league")
                .header("x-user", "alice")
                .body(Body::empty())
                .unwrap(),
        )
        .await
        .unwrap();
    let html_cookie = r_auth.headers().get(header::SET_COOKIE).and_then(|v| v.to_str().ok()).unwrap_or("");
    assert!(html_cookie.contains("session=refreshed-alice"), "missing refreshed cookie: {html_cookie}");
    let h_auth = String::from_utf8(axum::body::to_bytes(r_auth.into_body(), 16 * 1024).await.unwrap().to_vec()).unwrap();
    assert!(h_auth.contains("window.__PRELOAD_INLINE__=\""), "{h_auth}");
    assert!(h_auth.contains("window.__PRELOAD__=fetch("), "{h_auth}");

    // In-flight /__preload?id=... forwards parallel RPC Set-Cookie
    let fetch_start = h_auth.find(r#"fetch(""#).unwrap() + 7;
    let fetch_end = fetch_start + h_auth[fetch_start..].find('"').unwrap();
    let fetch_url = &h_auth[fetch_start..fetch_end];
    let r_inflight = app
        .clone()
        .oneshot(Request::get(fetch_url).body(Body::empty()).unwrap())
        .await
        .unwrap();
    let inflight_cookie = r_inflight.headers().get(header::SET_COOKIE).and_then(|v| v.to_str().ok()).unwrap_or("");
    assert!(inflight_cookie.contains("hof_seen=1"), "missing in-flight cookie: {inflight_cookie}");

    // Fallback /__preload?path=/league returns ONLY parallel HallOfFame AND forwards its Set-Cookie
    let r_pre = app
        .oneshot(
            Request::get("/__preload?path=/league")
                .header("x-user", "alice")
                .body(Body::empty())
                .unwrap(),
        )
        .await
        .unwrap();
    let pre_cookie = r_pre.headers().get(header::SET_COOKIE).and_then(|v| v.to_str().ok()).unwrap_or("");
    assert!(pre_cookie.contains("hof_seen=1"), "missing fallback preload cookie: {pre_cookie}");
    let bin = axum::body::to_bytes(r_pre.into_body(), 16 * 1024).await.unwrap();
    let bin_str = String::from_utf8_lossy(&bin);
    assert!(bin_str.contains("cards.Events/HallOfFame"));
    assert!(!bin_str.contains("cards.Account/GetMe"));
}

#[tokio::test]
async fn rpc_response_headers_and_multiple_set_cookies() {
    let mut d = Dispatcher::new();
    d.handle("cards.Account/Login", |ctx, req: StrMsg| async move {
        ctx.set_cookie("session=tok-1; Path=/; HttpOnly; SameSite=Lax");
        ctx.set_cookie("theme=dark; Path=/");
        ctx.set_response_header(
            header::HeaderName::from_static("x-custom"),
            header::HeaderValue::from_static("v1"),
        );
        // Must not overwrite protocol Content-Type
        ctx.set_response_header(
            header::CONTENT_TYPE,
            header::HeaderValue::from_static("text/plain"),
        );
        if req.value == "fail" {
            return Err(RpcError::unauthenticated("bad password"));
        }
        Ok(StrMsg { value: "ok".into() })
    });
    let app = GappApp::new(d.into_shared()).compression(false).into_router();

    let resp = app
        .clone()
        .oneshot(rpc_post("/rpc/cards.Account/Login", &StrMsg::default()))
        .await
        .unwrap();
    assert_eq!(resp.status(), StatusCode::OK);
    assert_eq!(resp.headers().get(header::CONTENT_TYPE).unwrap(), "application/x-protobuf");
    assert_eq!(resp.headers().get("x-custom").unwrap(), "v1");
    let cookies: Vec<&str> = resp
        .headers()
        .get_all(header::SET_COOKIE)
        .iter()
        .map(|v| v.to_str().unwrap())
        .collect();
    assert_eq!(
        cookies,
        vec![
            "session=tok-1; Path=/; HttpOnly; SameSite=Lax",
            "theme=dark; Path=/",
        ]
    );

    // Error response preserves Set-Cookie headers and application/json Content-Type
    let resp_err = app
        .oneshot(rpc_post("/rpc/cards.Account/Login", &StrMsg { value: "fail".into() }))
        .await
        .unwrap();
    assert_eq!(resp_err.status(), StatusCode::UNAUTHORIZED);
    assert_eq!(resp_err.headers().get(header::CONTENT_TYPE).unwrap(), "application/json");
    assert_eq!(resp_err.headers().get_all(header::SET_COOKIE).iter().count(), 2);
}

#[tokio::test]
async fn preload_allowed_methods_filters_preload_execution() {
    let mut d = Dispatcher::new();
    d.handle("app.Posts/Get", |_ctx, _: StrMsg| async {
        Ok(StrMsg { value: "ok".into() })
    });
    d.handle("app.Blocked/Secret", |_ctx, _: StrMsg| async {
        Ok(StrMsg { value: "secret".into() })
    });
    let mut allowed = std::collections::HashSet::new();
    allowed.insert("app.Posts/Get".to_string());

    let engine = PreloadEngine::new(PreloadEngineConfig {
        dispatcher: Some(d.into_shared()),
        allowed_methods: Some(allowed),
        routes: vec![RouteSpec {
            pattern: "/post".into(),
            rpcs: vec![
                RpcSpec { method: "app.Posts/Get".into(), params: std::collections::HashMap::new(), inline: false },
                RpcSpec { method: "app.Blocked/Secret".into(), params: std::collections::HashMap::new(), inline: false },
            ],
        }],
        ..Default::default()
    });
    let app = axum::Router::new().route("/__preload", axum::routing::get({
        let e = Arc::clone(&engine);
        move |req| Arc::clone(&e).handle_preload_endpoint(req)
    }));

    let resp = app
        .oneshot(Request::get("/__preload?path=/post").body(Body::empty()).unwrap())
        .await
        .unwrap();
    let bin = axum::body::to_bytes(resp.into_body(), 64 * 1024).await.unwrap();
    let body = String::from_utf8_lossy(&bin);
    assert!(body.contains("app.Posts/Get"), "missing allowed method: {body}");
    assert!(!body.contains("app.Blocked/Secret"), "blocked method leaked: {body}");
}

#[tokio::test]
async fn unavailable_deadline_and_cors_defaults() {
    let mut d = Dispatcher::new().with_cors(gapp::CorsConfig {
        allowed_origins: vec!["https://app.example".into()],
        exposed_headers: vec!["X-Request-ID".into(), "Retry-After".into()],
        ..Default::default()
    });
    d.handle("app.Svc/Down", |_ctx, _: StrMsg| async {
        Err::<StrMsg, _>(RpcError::unavailable("maintenance"))
    });
    d.handle("app.Svc/Slow", |_ctx, _: StrMsg| async {
        tokio::time::sleep(std::time::Duration::from_millis(300)).await;
        Ok(StrMsg { value: "late".into() })
    });
    let app = GappApp::new(d.into_shared()).into_router();

    // 1. CORS preflight
    let opt = app
        .clone()
        .oneshot(
            Request::builder()
                .method("OPTIONS")
                .uri("/rpc/app.Svc/Down")
                .header(header::ORIGIN, "https://app.example")
                .body(Body::empty())
                .unwrap(),
        )
        .await
        .unwrap();
    assert_eq!(opt.status(), StatusCode::NO_CONTENT);
    let allow = opt.headers().get("access-control-allow-headers").unwrap().to_str().unwrap();
    assert!(allow.contains("X-Request-ID") && allow.contains("Gapp-Timeout-Ms"), "allow={allow}");
    assert_eq!(opt.headers().get(header::ACCESS_CONTROL_EXPOSE_HEADERS).unwrap(), "X-Request-ID, Retry-After");
    assert_eq!(opt.headers().get(header::ACCESS_CONTROL_MAX_AGE).unwrap(), "600");

    // 2. UNAVAILABLE -> 503
    let down = app.clone().oneshot(rpc_post("/rpc/app.Svc/Down", &StrMsg::default())).await.unwrap();
    assert_eq!(down.status(), StatusCode::SERVICE_UNAVAILABLE);
    let down_body = String::from_utf8(axum::body::to_bytes(down.into_body(), 4096).await.unwrap().to_vec()).unwrap();
    assert!(down_body.contains("\"UNAVAILABLE\""), "body={down_body}");

    // 3. Gapp-Timeout-Ms enforces server deadline -> 503 UNAVAILABLE
    let slow_req = Request::post("/rpc/app.Svc/Slow")
        .header(header::CONTENT_TYPE, "application/x-protobuf")
        .header("Gapp-Timeout-Ms", "30")
        .body(Body::empty())
        .unwrap();
    let slow = app.oneshot(slow_req).await.unwrap();
    assert_eq!(slow.status(), StatusCode::SERVICE_UNAVAILABLE);
    let slow_body = String::from_utf8(axum::body::to_bytes(slow.into_body(), 4096).await.unwrap().to_vec()).unwrap();
    assert!(slow_body.contains("\"UNAVAILABLE\""), "body={slow_body}");

    // 4. RpcContext.source distinguishes Http vs Preload
    let mut d2 = Dispatcher::new();
    d2.handle("app.Svc/Source", |ctx: gapp::RpcContext, _: StrMsg| async move {
        Ok(StrMsg {
            value: ctx.source.as_str().to_string(),
        })
    });
    let shared = d2.into_shared();
    let preload = PreloadEngine::new(PreloadEngineConfig {
        dispatcher: Some(Arc::clone(&shared)),
        routes: vec![RouteSpec {
            pattern: "/src".into(),
            rpcs: vec![RpcSpec { method: "app.Svc/Source".into(), ..Default::default() }],
        }],
        ..Default::default()
    });
    let app2 = GappApp::new(shared).preload(preload).into_router();
    let http_resp = app2.clone().oneshot(rpc_post("/rpc/app.Svc/Source", &StrMsg::default())).await.unwrap();
    let http_msg = StrMsg::decode(axum::body::to_bytes(http_resp.into_body(), 4096).await.unwrap()).unwrap();
    assert_eq!(http_msg.value, "http");

    let pre_resp = app2.oneshot(Request::get("/__preload?path=/src").body(Body::empty()).unwrap()).await.unwrap();
    let pre_bin = axum::body::to_bytes(pre_resp.into_body(), 4096).await.unwrap();
    assert!(String::from_utf8_lossy(&pre_bin).contains("preload"));
}
