---
slug: authentication
title: Authentication
section: Core
description: Keep gapp auth-agnostic while authenticating native clients via Bearer tokens and web browsers via HttpOnly cookies.
---

# Authentication

gapp deliberately does **not** bundle an opinionated user database or login system. Instead, it gives you thin middleware and session-transport primitives that plug into any auth backend (custom sessions, JWTs, OAuth, or [siauth](https://github.com/germtb/siauth)).

## Multi-client session pattern

One `Login` RPC serves every client platform cleanly using the right credential transport for each:

- **Native (iOS / macOS / Android / Desktop)**: Read the session token from the protobuf response, store it in Keychain / Keystore, and attach `Authorization: Bearer <token>` on RPCs and WebSocket upgrades.
- **Web**: Set an `HttpOnly; SameSite=Lax; Secure; Path=/` cookie from the same `Login` RPC. The browser sends it automatically on `GET /`, `POST /rpc/*`, `/__preload`, and WebSocket upgrades — with zero `localStorage` XSS exposure.

## One auth middleware on the server

Write a single token-extraction helper that checks `Authorization: Bearer` (and WebSocket subprotocol `gapp.auth.*`) first, then falls back to the `Cookie` header. Plug it into `Dispatcher` (covers `/rpc/*` and `/__preload` automatically) and `WsConfig` (covers `/ws/*` pre-upgrade checks).

### Go

```go
func extractToken(r *http.Request) string {
	if tok := gapp.WsBearerToken(r); tok != "" {
		return tok
	}
	if c, err := r.Cookie("session"); err == nil {
		return c.Value
	}
	return ""
}

dispatcher.Use(gapp.AuthMiddleware(func(r *http.Request) any {
	user, err := auth.Verify(extractToken(r))
	if err != nil {
		return nil
	}
	return user
}))

wsCfg := gapp.WsConfig{
	Auth: func(r *http.Request) (context.Context, error) {
		user, err := auth.Verify(extractToken(r))
		if err != nil {
			return nil, gapp.ErrUnauthenticated("authentication required")
		}
		return gapp.WithAuthToken(r.Context(), user), nil
	},
}
```

### Rust

```rust
fn extract_token(headers: &HeaderMap) -> Option<String> {
    if let Some(tok) = gapp::ws_bearer_token(headers) {
        return Some(tok);
    }
    headers
        .get(header::COOKIE)?
        .to_str()
        .ok()?
        .split(';')
        .find_map(|part| part.trim().strip_prefix("session=").map(str::to_string))
}

dispatcher.use_middleware(gapp::async_auth_middleware(move |headers| {
    let auth = auth.clone();
    async move {
        let Some(tok) = extract_token(&headers) else { return Ok(None) };
        auth.verify(&tok).await.map_err(RpcError::internal)
    }
}));

let ws_cfg = gapp::WsConfig::default().with_auth(move |headers| {
    let auth = auth.clone();
    async move {
        let Some(tok) = extract_token(&headers) else { return Ok(None) };
        auth.verify(&tok).await.map_err(RpcError::internal)
    }
});
```

## Returning tokens and cookies from a handler

### Go

```go
func (s *AccountApp) Login(ctx context.Context, req *pb.Credentials) (*pb.Session, error) {
	token, user, err := s.auth.Verify(req.Username, req.Password)
	if err != nil {
		return nil, gapp.ErrUnauthenticated("invalid credentials")
	}
	gapp.SetCookie(ctx, &http.Cookie{
		Name:     "session",
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
	return &pb.Session{Token: token, User: user}, nil
}
```

### Rust

```rust
async fn login(&self, ctx: RpcContext, req: Credentials) -> Result<Session, RpcError> {
    let (token, user) = self.auth.verify(&req.username, &req.password).await?;
    ctx.set_cookie(format!(
        "session={token}; Path=/; HttpOnly; Secure; SameSite=Lax"
    ));
    Ok(Session { token, user: Some(user) })
}
```

gapp servers preserve multiple `Set-Cookie` headers, flush cookies on both `Ok` and `Err` responses (e.g. clearing an expired cookie with `Max-Age=0` on `401`), and forward preload `Set-Cookie` headers onto `GET /` and `GET /__preload`.
