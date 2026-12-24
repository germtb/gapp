use std::collections::HashMap;
use std::sync::{Arc, Mutex};
use std::sync::atomic::{AtomicUsize, Ordering};

use bytes::Bytes;
use gapp::{
    Dispatcher, PageMeta, PreloadEngine, PreloadEngineConfig, RouteSpec, RpcSpec,
    auth_middleware, listen_and_serve, require_auth, router,
};
use prost::Message;

// Matches google.protobuf.StringValue (field 1: string value)
#[derive(Clone, PartialEq, Message)]
struct StringValue {
    #[prost(string, tag = "1")]
    value: String,
}

// Matches descriptorpb.FieldDescriptorProto (proto2 optional fields: tag 1 = name, tag 3 = number)
#[derive(Clone, PartialEq, Message)]
struct QueryReq {
    #[prost(string, optional, tag = "1")]
    name: Option<String>,
    #[prost(int32, optional, tag = "3")]
    number: Option<i32>,
}

#[tokio::main]
async fn main() {
    let port = std::env::var("PORT").unwrap_or_else(|_| "18991".to_string());
    let pub_dir = std::env::var("PUBLIC_DIR").expect("PUBLIC_DIR required");
    let manifest_path = format!("{pub_dir}/.vite/manifest.json");
    let assets_dir = format!("{pub_dir}/assets");

    let item_calls = Arc::new(AtomicUsize::new(0));
    let notes = Arc::new(Mutex::new(Vec::<String>::new()));
    let mut d = Dispatcher::new().with_max_body_bytes(64);

    d.use_middleware(auth_middleware(|headers| {
        headers
            .get("x-user")
            .and_then(|v| v.to_str().ok())
            .filter(|s| !s.is_empty())
            .map(|s| s.to_string())
    }));

    d.handle("Echo", |_ctx, req: StringValue| async move {
        Ok(StringValue {
            value: format!("echo:{}", req.value),
        })
    });

    d.handle("GetAbout", |_ctx, _req: StringValue| async move {
        Ok(StringValue {
            value: "about".to_string(),
        })
    });

    let calls = Arc::clone(&item_calls);
    d.handle("GetItem", move |ctx, req: QueryReq| {
        let calls = Arc::clone(&calls);
        async move {
            let user = require_auth::<String>(&ctx)?.clone();
            calls.fetch_add(1, Ordering::SeqCst);
            Ok(StringValue {
                value: format!("{user}:{}", req.name.unwrap_or_default()),
            })
        }
    });

    d.handle("Search", |_ctx, req: QueryReq| async move {
        Ok(StringValue {
            value: format!(
                "{}#{}",
                req.name.unwrap_or_default(),
                req.number.unwrap_or(0)
            ),
        })
    });

    d.handle("Secret", |ctx, _req: StringValue| async move {
        let user = require_auth::<String>(&ctx)?.clone();
        Ok(StringValue { value: user })
    });

    d.handle("Boom", |_ctx, _req: StringValue| async move {
        panic!("intentional test panic");
        #[allow(unreachable_code)]
        Ok(StringValue::default())
    });

    let notes_add = Arc::clone(&notes);
    d.handle("AddNote", move |ctx, req: StringValue| {
        let notes = Arc::clone(&notes_add);
        async move {
            let user = require_auth::<String>(&ctx)?.clone();
            let mut list = notes.lock().unwrap();
            list.push(format!("{user}:{}", req.value));
            Ok(StringValue {
                value: list.join("|"),
            })
        }
    });

    let notes_list = Arc::clone(&notes);
    d.handle("ListNotes", move |_ctx, _req: StringValue| {
        let notes = Arc::clone(&notes_list);
        async move {
            let list = notes.lock().unwrap();
            Ok(StringValue {
                value: list.join("|"),
            })
        }
    });

    let dispatcher = d.into_shared();

    let build_request = Arc::new(|method: &str, params: &HashMap<String, String>| {
        match method {
            "GetItem" | "Search" => {
                let name = params.get("name").cloned();
                let number = match params.get("number") {
                    Some(v) => Some(v.parse::<i32>().map_err(|e| e.to_string())?),
                    None => None,
                };
                let msg = QueryReq { name, number };
                let mut out = Vec::with_capacity(msg.encoded_len());
                msg.encode(&mut out).map_err(|e| e.to_string())?;
                Ok(Bytes::from(out))
            }
            _ => Err(format!("unknown method {method}")),
        }
    });

    let head_func = Arc::new(|_headers: &http::HeaderMap, pattern: &str, params: &HashMap<String, String>| {
        if pattern == "/posts/:slug" {
            let slug = params.get("slug").cloned().unwrap_or_default();
            return PageMeta {
                title: format!("Post: {slug}"),
                description: "Read <great> article".to_string(),
                og_image: "https://cdn.example/og.png".to_string(),
                canonical: format!("https://example.com/posts/{slug}"),
            };
        }
        PageMeta::default()
    });

    let preload = PreloadEngine::new(PreloadEngineConfig {
        app_name: "ParityApp".to_string(),
        manifest_path,
        public_dir: pub_dir,
        dispatcher: Some(Arc::clone(&dispatcher)),
        build_request: Some(build_request),
        head_func: Some(head_func),
        routes: vec![
            RouteSpec {
                pattern: "/".to_string(),
                rpcs: vec![RpcSpec {
                    method: "ListNotes".to_string(),
                    params: HashMap::new(),
                }],
            },
            RouteSpec {
                pattern: "/items/:id".to_string(),
                rpcs: vec![RpcSpec {
                    method: "GetItem".to_string(),
                    params: HashMap::from([("name".to_string(), ":id".to_string())]),
                }],
            },
            RouteSpec {
                pattern: "/items/about".to_string(),
                rpcs: vec![RpcSpec {
                    method: "GetAbout".to_string(),
                    params: HashMap::new(),
                }],
            },
            RouteSpec {
                pattern: "/search".to_string(),
                rpcs: vec![RpcSpec {
                    method: "Search".to_string(),
                    params: HashMap::from([
                        ("name".to_string(), "?q".to_string()),
                        ("number".to_string(), "?page?".to_string()),
                    ]),
                }],
            },
            RouteSpec {
                pattern: "/posts/:slug".to_string(),
                rpcs: vec![],
            },
        ],
        ..Default::default()
    });

    let app = router(dispatcher, preload, assets_dir);
    listen_and_serve(&format!("127.0.0.1:{port}"), app)
        .await
        .expect("server failed");
}
