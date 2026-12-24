use std::fmt;
use std::future::Future;
use std::marker::PhantomData;
use std::pin::Pin;
use std::sync::Arc;
use std::time::Duration;

use axum::extract::FromRequestParts;
use axum::extract::ws::{CloseFrame, Message as AxumMessage, WebSocket, WebSocketUpgrade};
use axum::response::IntoResponse;
use axum::routing::{MethodRouter, get};
use bytes::Bytes;
use futures_util::stream::{SplitSink, SplitStream};
use futures_util::{SinkExt, StreamExt};
use http::{Extensions, HeaderMap, Request, header};
use prost::Message;
use tokio::sync::Mutex;

use crate::auth::bearer_token;
use crate::error::RpcError;
use crate::rpc::CorsConfig;

pub const WS_SUBPROTOCOL: &str = "gapp";
pub const WS_AUTH_PREFIX: &str = "gapp.auth.";
pub const WS_AUTH_B64_PREFIX: &str = "gapp.auth.b64.";
pub const DEFAULT_WS_MAX_MESSAGE_BYTES: usize = 128 * 1024;
pub const DEFAULT_WS_PING_INTERVAL: Duration = Duration::from_secs(25);

type WsAuthFn = Arc<
    dyn Fn(HeaderMap, Extensions) -> Pin<Box<dyn Future<Output = Result<Extensions, RpcError>> + Send>>
        + Send
        + Sync,
>;

/// Configuration for a typed binary-protobuf WebSocket endpoint.
#[derive(Clone)]
pub struct WsConfig {
    pub max_message_bytes: usize,
    pub ping_interval: Option<Duration>,
    pub cors: Option<CorsConfig>,
    auth: Option<WsAuthFn>,
}

impl Default for WsConfig {
    fn default() -> Self {
        Self {
            max_message_bytes: DEFAULT_WS_MAX_MESSAGE_BYTES,
            ping_interval: Some(DEFAULT_WS_PING_INTERVAL),
            cors: None,
            auth: None,
        }
    }
}

impl WsConfig {
    pub fn with_max_message_bytes(mut self, max_bytes: usize) -> Self {
        if max_bytes > 0 {
            self.max_message_bytes = max_bytes;
        }
        self
    }

    pub fn with_ping_interval(mut self, interval: Option<Duration>) -> Self {
        self.ping_interval = interval;
        self
    }

    pub fn with_cors(mut self, cors: CorsConfig) -> Self {
        self.cors = Some(cors);
        self
    }

    /// Runs async authentication BEFORE upgrading the HTTP request to WebSocket.
    /// Any value returned in `Ok(T)` is inserted into `conn.extensions()`.
    pub fn with_auth<T, F, Fut>(mut self, verify: F) -> Self
    where
        T: Clone + Send + Sync + 'static,
        F: Fn(HeaderMap) -> Fut + Send + Sync + 'static,
        Fut: Future<Output = Result<Option<T>, RpcError>> + Send + 'static,
    {
        let verify = Arc::new(verify);
        self.auth = Some(Arc::new(move |headers, mut ext| {
            let verify = Arc::clone(&verify);
            Box::pin(async move {
                match verify(headers).await? {
                    Some(identity) => {
                        ext.insert(identity);
                        Ok(ext)
                    }
                    None => Err(RpcError::unauthenticated("authentication required")),
                }
            })
        }));
        self
    }
}

/// Errors returned by typed WebSocket send/receive operations.
#[derive(Debug)]
pub enum WsError {
    Decode(prost::DecodeError),
    Encode(prost::EncodeError),
    TooLarge,
    Transport(String),
}

impl fmt::Display for WsError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            WsError::Decode(e) => write!(f, "protobuf decode error: {e}"),
            WsError::Encode(e) => write!(f, "protobuf encode error: {e}"),
            WsError::TooLarge => write!(f, "websocket frame exceeds max_message_bytes"),
            WsError::Transport(e) => write!(f, "websocket transport error: {e}"),
        }
    }
}

impl std::error::Error for WsError {}

/// Extracts a Bearer token from `Authorization: Bearer ...` OR browser `Sec-WebSocket-Protocol: gapp.auth.<token>`.
/// Avoids putting credentials in WebSocket URLs (`?token=...`).
pub fn ws_bearer_token(headers: &HeaderMap) -> Option<String> {
    if let Some(tok) = bearer_token(headers) {
        return Some(tok.to_string());
    }
    for val in headers.get_all(header::SEC_WEBSOCKET_PROTOCOL) {
        let Ok(raw) = val.to_str() else { continue };
        for proto in raw.split(',').map(str::trim) {
            if let Some(b64) = proto.strip_prefix(WS_AUTH_B64_PREFIX)
                && let Some(decoded) = decode_base64url(b64)
                && !decoded.is_empty()
            {
                return Some(decoded);
            }
            if let Some(tok) = proto.strip_prefix(WS_AUTH_PREFIX)
                && !tok.is_empty()
            {
                return Some(tok.to_string());
            }
        }
    }
    None
}

/// Cloneable typed binary-protobuf WebSocket sender (safe for server push across tasks).
pub struct WsSender<Out> {
    sink: Arc<Mutex<SplitSink<WebSocket, AxumMessage>>>,
    _marker: PhantomData<fn(&Out)>,
}

impl<Out> Clone for WsSender<Out> {
    fn clone(&self) -> Self {
        Self {
            sink: Arc::clone(&self.sink),
            _marker: PhantomData,
        }
    }
}

impl<Out: Message> WsSender<Out> {
    pub async fn send(&self, msg: &Out) -> Result<(), WsError> {
        let mut buf = Vec::with_capacity(msg.encoded_len());
        msg.encode(&mut buf).map_err(WsError::Encode)?;
        let mut sink = self.sink.lock().await;
        sink.send(AxumMessage::Binary(Bytes::from(buf)))
            .await
            .map_err(|e| WsError::Transport(e.to_string()))
    }

    pub async fn close(&self) {
        let mut sink = self.sink.lock().await;
        let _ = sink.send(AxumMessage::Close(None)).await;
    }

    pub async fn close_with(&self, code: u16, reason: impl Into<String>) {
        let mut sink = self.sink.lock().await;
        let _ = sink
            .send(AxumMessage::Close(Some(CloseFrame {
                code,
                reason: reason.into().into(),
            })))
            .await;
    }
}

struct AbortOnDrop(tokio::task::JoinHandle<()>);

impl Drop for AbortOnDrop {
    fn drop(&mut self) {
        self.0.abort();
    }
}

/// Typed binary-protobuf WebSocket receiver.
pub struct WsReceiver<In> {
    stream: SplitStream<WebSocket>,
    max_message_bytes: usize,
    _ping_guard: Option<AbortOnDrop>,
    _marker: PhantomData<fn() -> In>,
}

impl<In: Message + Default> WsReceiver<In> {
    pub async fn recv(&mut self) -> Option<Result<In, WsError>> {
        while let Some(item) = self.stream.next().await {
            match item {
                Ok(AxumMessage::Binary(data)) => {
                    if data.len() > self.max_message_bytes {
                        return Some(Err(WsError::TooLarge));
                    }
                    return Some(In::decode(data).map_err(WsError::Decode));
                }
                Ok(AxumMessage::Close(_)) => return None,
                Ok(AxumMessage::Ping(_)) | Ok(AxumMessage::Pong(_)) | Ok(AxumMessage::Text(_)) => {
                    continue;
                }
                Err(e) => return Some(Err(WsError::Transport(e.to_string()))),
            }
        }
        None
    }
}

/// Typed full-duplex binary-protobuf WebSocket connection.
pub struct WsConn<In, Out> {
    sender: WsSender<Out>,
    receiver: WsReceiver<In>,
    headers: HeaderMap,
    extensions: Extensions,
}

impl<In: Message + Default, Out: Message> WsConn<In, Out> {
    pub async fn recv(&mut self) -> Option<Result<In, WsError>> {
        self.receiver.recv().await
    }

    pub async fn send(&self, msg: &Out) -> Result<(), WsError> {
        self.sender.send(msg).await
    }

    pub fn sender(&self) -> WsSender<Out> {
        self.sender.clone()
    }

    pub async fn close(self) {
        self.sender.close().await;
    }

    pub async fn close_with(self, code: u16, reason: impl Into<String>) {
        self.sender.close_with(code, reason).await;
    }

    /// Returns the typed authentication identity stored by `WsConfig::with_auth`.
    pub fn auth<T: Send + Sync + 'static>(&self) -> Option<&T> {
        self.extensions.get::<T>()
    }

    /// Splits into independent sender + receiver handles (ping keepalive cancels on receiver drop).
    pub fn split(self) -> (WsSender<Out>, WsReceiver<In>) {
        (self.sender, self.receiver)
    }

    pub fn headers(&self) -> &HeaderMap {
        &self.headers
    }

    pub fn extensions(&self) -> &Extensions {
        &self.extensions
    }
}

/// Builds an Axum GET route for a typed binary-protobuf WebSocket handler.
pub fn ws_route<In, Out, F, Fut>(config: WsConfig, handler: F) -> MethodRouter
where
    In: Message + Default + 'static,
    Out: Message + 'static,
    F: Fn(WsConn<In, Out>) -> Fut + Send + Sync + 'static,
    Fut: Future<Output = ()> + Send + 'static,
{
    let handler = Arc::new(handler);
    get(move |req: Request<axum::body::Body>| {
        let config = config.clone();
        let handler = Arc::clone(&handler);
        async move {
            let (mut parts, _) = req.into_parts();
            if !is_ws_origin_allowed(&parts.headers, config.cors.as_ref()) {
                return RpcError::permission_denied("cross-site websocket blocked").into_response();
            }

            if let Some(auth) = &config.auth {
                match auth(parts.headers.clone(), std::mem::take(&mut parts.extensions)).await {
                    Ok(ext) => parts.extensions = ext,
                    Err(err) => return err.into_response(),
                }
            }

            let ws = match WebSocketUpgrade::from_request_parts(&mut parts, &()).await {
                Ok(ws) => ws,
                Err(rej) => return rej.into_response(),
            };

            let headers = parts.headers;
            let extensions = parts.extensions;
            let max_bytes = config.max_message_bytes;
            let ping_interval = config.ping_interval;

            let mut upgrade = ws.max_message_size(max_bytes);
            if offers_subprotocol(&headers, WS_SUBPROTOCOL) {
                upgrade = upgrade.protocols([WS_SUBPROTOCOL]);
            }

            upgrade.on_upgrade(move |socket| async move {
                let (sink, stream) = socket.split();
                let sink = Arc::new(Mutex::new(sink));
                let ping_task = ping_interval.map(|interval| {
                    let sink = Arc::clone(&sink);
                    tokio::spawn(async move {
                        let mut ticker = tokio::time::interval(interval);
                        ticker.tick().await;
                        loop {
                            ticker.tick().await;
                            let mut guard = sink.lock().await;
                            if guard.send(AxumMessage::Ping(Bytes::new())).await.is_err() {
                                break;
                            }
                        }
                    })
                });
                let conn = WsConn {
                    sender: WsSender {
                        sink,
                        _marker: PhantomData,
                    },
                    receiver: WsReceiver {
                        stream,
                        max_message_bytes: max_bytes,
                        _ping_guard: ping_task.map(AbortOnDrop),
                        _marker: PhantomData,
                    },
                    headers,
                    extensions,
                };
                handler(conn).await;
            })
        }
    })
}

fn offers_subprotocol(headers: &HeaderMap, target: &str) -> bool {
    headers
        .get_all(header::SEC_WEBSOCKET_PROTOCOL)
        .iter()
        .filter_map(|v| v.to_str().ok())
        .flat_map(|s| s.split(','))
        .any(|p| p.trim() == target)
}

fn is_ws_origin_allowed(headers: &HeaderMap, cors: Option<&CorsConfig>) -> bool {
    let Some(origin) = headers.get(header::ORIGIN).and_then(|v| v.to_str().ok()) else {
        return true; // Non-browser native clients (Swift, CLI, tests) omit Origin
    };
    if origin.is_empty() {
        return true;
    }
    if let Some(c) = cors {
        if let Some(check) = &c.allow_origin {
            return check(origin);
        }
        return c.allowed_origins.iter().any(|o| o == "*" || o == origin);
    }
    let Some(host) = headers.get(header::HOST).and_then(|v| v.to_str().ok()) else {
        return false;
    };
    let origin_host = origin
        .strip_prefix("https://")
        .or_else(|| origin.strip_prefix("http://"))
        .unwrap_or(origin)
        .split('/')
        .next()
        .unwrap_or("");
    origin_host.eq_ignore_ascii_case(host)
}

fn decode_base64url(input: &str) -> Option<String> {
    let mut out = Vec::with_capacity(input.len() * 3 / 4);
    let mut buf: u32 = 0;
    let mut bits: u8 = 0;
    for b in input.bytes() {
        let val = match b {
            b'A'..=b'Z' => b - b'A',
            b'a'..=b'z' => b - b'a' + 26,
            b'0'..=b'9' => b - b'0' + 52,
            b'-' => 62,
            b'_' => 63,
            b'=' => break,
            _ => return None,
        };
        buf = (buf << 6) | u32::from(val);
        bits += 6;
        if bits >= 8 {
            bits -= 8;
            out.push((buf >> bits) as u8);
        }
    }
    String::from_utf8(out).ok()
}
