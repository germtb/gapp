use gapp::{Dispatcher, GappApp, RpcContext, RpcError, WsConfig, WsConn, async_auth_middleware};
use prost::Message;

#[derive(Clone, PartialEq, Message)]
struct EchoMsg {
    #[prost(string, tag = "1")]
    text: String,
}

#[tokio::main]
async fn main() {
    let mut d = Dispatcher::new();
    d.use_middleware(async_auth_middleware(|headers| async move {
        let tok = gapp::ws_bearer_token(&headers);
        Ok(Some(tok.unwrap_or_default()))
    }));
    d.handle(
        "test.echo.Echo/Say",
        |ctx: RpcContext, req: EchoMsg| async move {
            let tok = ctx
                .extensions
                .get::<String>()
                .cloned()
                .unwrap_or_default();
            Ok(EchoMsg {
                text: format!("rust:{}:{tok}", req.text),
            })
        },
    );
    d.handle(
        "test.echo.Echo/Bad",
        |_ctx: RpcContext, _req: EchoMsg| async move {
            Err::<EchoMsg, _>(
                RpcError::validation("bad input").with_details([("text", "required")]),
            )
        },
    );
    d.handle(
        "test.echo.Echo/Secret",
        |_ctx: RpcContext, _req: EchoMsg| async move {
            Err::<EchoMsg, _>(RpcError::unauthenticated("expired"))
        },
    );

    let ws_cfg = WsConfig::default().with_auth(|headers| async move {
        match gapp::ws_bearer_token(&headers) {
            Some(tok) if tok == "valid-tok" => Ok(Some(tok)),
            _ => Err(RpcError::unauthenticated("missing token")),
        }
    });

    let app = GappApp::new(d.into_shared())
        .ws(
            "/ws/test.echo.Echo/Connect",
            ws_cfg.clone(),
            |mut conn: WsConn<EchoMsg, EchoMsg>| async move {
                let tok = conn
                    .extensions()
                    .get::<String>()
                    .cloned()
                    .unwrap_or_default();
                if conn
                    .send(&EchoMsg {
                        text: format!("welcome:{tok}"),
                    })
                    .await
                    .is_err()
                {
                    return;
                }
                while let Some(Ok(msg)) = conn.recv().await {
                    if msg.text == "kick" {
                        conn.close_with(4401, "kicked").await;
                        return;
                    }
                    let _ = conn
                        .send(&EchoMsg {
                            text: format!("echo:{}", msg.text),
                        })
                        .await;
                }
            },
        )
        .ws(
            "/ws/test.echo.Echo/Watch",
            ws_cfg,
            |mut conn: WsConn<EchoMsg, EchoMsg>| async move {
                if let Some(Ok(req)) = conn.recv().await {
                    let _ = conn
                        .send(&EchoMsg {
                            text: format!("{}:1", req.text),
                        })
                        .await;
                    let _ = conn
                        .send(&EchoMsg {
                            text: format!("{}:2", req.text),
                        })
                        .await;
                    conn.close().await;
                }
            },
        )
        .into_router();

    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let local = listener.local_addr().unwrap();
    println!("READY http://{local}");
    axum::serve(listener, app).await.unwrap();
}
