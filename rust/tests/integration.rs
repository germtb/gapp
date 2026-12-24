use std::collections::{HashMap, HashSet};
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
        app_name: "Aether".to_string(),
        viewport: "width=device-width, initial-scale=1.0, viewport-fit=cover".to_string(),
        extra_head: r#"<link rel="icon" href="/favicon.ico">"#.to_string(),
        skip_prefixes: vec!["/v1/".to_string()],
        allowed_methods: Some(HashSet::from(["cards.Catalog/List".to_string()])),
        dispatcher: Some(Arc::clone(&dispatcher)),
        routes: vec![RouteSpec {
            pattern: "/".to_string(),
            rpcs: vec![
                RpcSpec {
                    method: "cards.Catalog/List".to_string(),
                    params: HashMap::new(),
                },
                RpcSpec {
                    method: "cards.Shop/OpenPack".to_string(), // blocked by allowed_methods!
                    params: HashMap::new(),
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
