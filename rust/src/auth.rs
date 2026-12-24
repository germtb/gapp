use std::any::Any;
use std::sync::Arc;

use http::{HeaderMap, Extensions};

use crate::error::RpcError;
use crate::rpc::{Middleware, RpcContext};

#[derive(Clone)]
struct StoredAuthToken(Arc<dyn Any + Send + Sync>);

/// Stores a typed auth token in request extensions.
pub fn insert_auth_token<T: Send + Sync + 'static>(ext: &mut Extensions, token: T) {
    ext.insert(StoredAuthToken(Arc::new(token)));
}

/// Retrieves a typed auth token stored by `auth_middleware`.
pub fn auth_token<T: Send + Sync + 'static>(ctx: &RpcContext) -> Option<&T> {
    ctx.extensions
        .get::<StoredAuthToken>()
        .and_then(|stored| stored.0.downcast_ref::<T>())
}

/// Reports whether `ctx` carries any auth token.
pub fn has_auth_token(ctx: &RpcContext) -> bool {
    ctx.extensions.get::<StoredAuthToken>().is_some()
}

/// Middleware that validates incoming request headers and attaches non-None tokens to `RpcContext`.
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

/// Rejects unauthenticated RPC calls with 401 UNAUTHENTICATED.
pub fn require_auth<T: Send + Sync + 'static>(ctx: &RpcContext) -> Result<&T, RpcError> {
    auth_token::<T>(ctx).ok_or_else(|| RpcError::unauthenticated("authentication required"))
}
