use std::collections::BTreeMap;
use std::fmt;

use axum::response::{IntoResponse, Response};
use http::{HeaderValue, StatusCode, header};
use serde::{Deserialize, Serialize};

pub const CODE_VALIDATION_ERROR: &str = "VALIDATION_ERROR";
pub const CODE_NOT_FOUND: &str = "NOT_FOUND";
pub const CODE_ALREADY_EXISTS: &str = "ALREADY_EXISTS";
pub const CODE_UNAUTHENTICATED: &str = "UNAUTHENTICATED";
pub const CODE_PERMISSION_DENIED: &str = "PERMISSION_DENIED";
pub const CODE_RATE_LIMITED: &str = "RATE_LIMITED";
pub const CODE_UNAVAILABLE: &str = "UNAVAILABLE";
pub const CODE_INTERNAL: &str = "INTERNAL";

/// Structured error serialized as JSON for RPC error responses (matches Go gapp.RpcError).
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct RpcError {
    pub code: String,
    pub message: String,
    #[serde(default, skip_serializing_if = "BTreeMap::is_empty")]
    pub details: BTreeMap<String, String>,
}

impl RpcError {
    pub fn new(code: impl Into<String>, message: impl Into<String>) -> Self {
        Self {
            code: code.into(),
            message: message.into(),
            details: BTreeMap::new(),
        }
    }

    pub fn validation(msg: impl Into<String>) -> Self {
        Self::new(CODE_VALIDATION_ERROR, msg)
    }

    pub fn not_found(msg: impl Into<String>) -> Self {
        Self::new(CODE_NOT_FOUND, msg)
    }

    pub fn already_exists(msg: impl Into<String>) -> Self {
        Self::new(CODE_ALREADY_EXISTS, msg)
    }

    pub fn unauthenticated(msg: impl Into<String>) -> Self {
        Self::new(CODE_UNAUTHENTICATED, msg)
    }

    pub fn permission_denied(msg: impl Into<String>) -> Self {
        Self::new(CODE_PERMISSION_DENIED, msg)
    }

    pub fn rate_limited(msg: impl Into<String>) -> Self {
        Self::new(CODE_RATE_LIMITED, msg)
    }

    pub fn unavailable(msg: impl Into<String>) -> Self {
        Self::new(CODE_UNAVAILABLE, msg)
    }

    pub fn internal(msg: impl Into<String>) -> Self {
        Self::new(CODE_INTERNAL, msg)
    }

    /// Merges extra details into a copy of this error.
    pub fn with_details<I, K, V>(mut self, extra: I) -> Self
    where
        I: IntoIterator<Item = (K, V)>,
        K: Into<String>,
        V: Into<String>,
    {
        for (k, v) in extra {
            self.details.insert(k.into(), v.into());
        }
        self
    }

    pub fn http_status(&self) -> StatusCode {
        match self.code.as_str() {
            CODE_VALIDATION_ERROR => StatusCode::BAD_REQUEST,
            CODE_NOT_FOUND => StatusCode::NOT_FOUND,
            CODE_ALREADY_EXISTS => StatusCode::CONFLICT,
            CODE_UNAUTHENTICATED => StatusCode::UNAUTHORIZED,
            CODE_PERMISSION_DENIED => StatusCode::FORBIDDEN,
            CODE_RATE_LIMITED => StatusCode::TOO_MANY_REQUESTS,
            CODE_UNAVAILABLE => StatusCode::SERVICE_UNAVAILABLE,
            _ => StatusCode::INTERNAL_SERVER_ERROR,
        }
    }
}

impl fmt::Display for RpcError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "{}: {}", self.code, self.message)
    }
}

impl std::error::Error for RpcError {}

impl IntoResponse for RpcError {
    fn into_response(self) -> Response {
        let status = self.http_status();
        let body = serde_json::to_vec(&self)
            .unwrap_or_else(|_| br#"{"code":"INTERNAL","message":"Internal server error"}"#.to_vec());
        let mut resp = Response::new(axum::body::Body::from(body));
        *resp.status_mut() = status;
        resp.headers_mut().insert(
            header::CONTENT_TYPE,
            HeaderValue::from_static("application/json"),
        );
        resp
    }
}
