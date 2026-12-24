use std::any::Any;
use std::future::Future;
use std::sync::Arc;

use http::{Extensions, HeaderMap, header};

use crate::error::RpcError;
use crate::rpc::{Middleware, RpcContext};

#[derive(Clone)]
struct StoredAuthToken(Arc<dyn Any + Send + Sync>);

/// Extracts the token from `Authorization: Bearer <token>`.
pub fn bearer_token(headers: &HeaderMap) -> Option<&str> {
    headers
        .get(header::AUTHORIZATION)
        .and_then(|v| v.to_str().ok())
        .and_then(|s| s.strip_prefix("Bearer "))
        .filter(|s| !s.is_empty())
}

/// Stores a typed auth token in request extensions.
pub fn insert_auth_token<T: Send + Sync + 'static>(ext: &mut Extensions, token: T) {
    ext.insert(StoredAuthToken(Arc::new(token)));
}

/// Retrieves a typed auth token stored by `auth_middleware` or `async_auth_middleware`.
pub fn auth_token<T: Send + Sync + 'static>(ctx: &RpcContext) -> Option<&T> {
    ctx.extensions
        .get::<StoredAuthToken>()
        .and_then(|stored| stored.0.downcast_ref::<T>())
}

/// Reports whether `ctx` carries any auth token.
pub fn has_auth_token(ctx: &RpcContext) -> bool {
    ctx.extensions.get::<StoredAuthToken>().is_some()
}

/// Synchronous auth middleware: attaches `Some(token)` to `RpcContext`.
pub fn auth_middleware<T, F>(validate: F) -> Middleware
where
    T: Send + Sync + 'static,
    F: Fn(&HeaderMap) -> Option<T> + Send + Sync + 'static,
{
    let validate = Arc::new(validate);
    Arc::new(move |next| {
        let validate = Arc::clone(&validate);
        Arc::new(move |mut ctx, body| {
            let validate = Arc::clone(&validate);
            let next = Arc::clone(&next);
            Box::pin(async move {
                if let Some(tok) = validate(&ctx.headers) {
                    insert_auth_token(&mut ctx.extensions, tok);
                }
                next(ctx, body).await
            })
        })
    })
}

/// Asynchronous auth middleware for DB lookups, IDP verification, or token refresh.
/// - `Ok(Some(identity))` attaches the typed identity to `ctx`.
/// - `Ok(None)` lets public handlers proceed unauthenticated.
/// - `Err(rpc_err)` rejects the request immediately with a structured `RpcError`.
pub fn async_auth_middleware<T, F, Fut>(validate: F) -> Middleware
where
    T: Send + Sync + 'static,
    F: Fn(HeaderMap) -> Fut + Send + Sync + 'static,
    Fut: Future<Output = Result<Option<T>, RpcError>> + Send + 'static,
{
    let validate = Arc::new(validate);
    Arc::new(move |next| {
        let validate = Arc::clone(&validate);
        Arc::new(move |mut ctx, body| {
            let validate = Arc::clone(&validate);
            let next = Arc::clone(&next);
            Box::pin(async move {
                if let Some(tok) = validate(ctx.headers.clone()).await? {
                    insert_auth_token(&mut ctx.extensions, tok);
                }
                next(ctx, body).await
            })
        })
    })
}

/// Rejects unauthenticated RPC calls with 401 UNAUTHENTICATED.
pub fn require_auth<T: Send + Sync + 'static>(ctx: &RpcContext) -> Result<&T, RpcError> {
    auth_token::<T>(ctx).ok_or_else(|| RpcError::unauthenticated("authentication required"))
}
