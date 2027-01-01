---
slug: authentication
title: Authentication
section: Core
description: Keep gapp auth-agnostic while authenticating native clients via Bearer tokens and web browsers via HttpOnly cookies.
---

# Authentication

gapp is auth-agnostic: plug in any session backend, JWT verifier, OAuth flow, or [siauth](https://github.com/germtb/siauth) using thin middleware and cookie helpers.

## Multi-client session pattern

One `Login` RPC serves every client platform cleanly using the right credential transport for each:

- **Native (iOS / macOS / Android / Desktop)**: Read the session token from the protobuf response, store it in Keychain / Keystore, and attach `Authorization: Bearer <token>` on RPCs and WebSocket upgrades.
- **Web**: Set an `HttpOnly; SameSite=Lax; Secure; Path=/` cookie from the same `Login` RPC. The browser sends it on `GET /`, `POST /rpc/*`, `/__preload`, and WebSocket upgrades.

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

let rpc_auth = auth.clone();
dispatcher.use_middleware(gapp::async_auth_middleware(move |headers| {
    let auth = rpc_auth.clone();
    async move {
        let Some(tok) = extract_token(&headers) else { return Ok(None) };
        match auth.verify(&tok).await {
            Ok(user) => Ok(Some(user)),
            Err(_) => Ok(None), // invalid/expired token -> unauthenticated
        }
    }
}));

// Returning Ok(None) from WsConfig::with_auth rejects the upgrade with HTTP 401.
let ws_auth = auth.clone();
let ws_cfg = gapp::WsConfig::default().with_auth(move |headers| {
    let auth = ws_auth.clone();
    async move {
        let Some(tok) = extract_token(&headers) else { return Ok(None) };
        match auth.verify(&tok).await {
            Ok(user) => Ok(Some(user)),
            Err(_) => Ok(None),
        }
    }
});
```

## Enforcing authentication in handlers

`AuthMiddleware` attaches the verified identity to the request context without blocking public RPCs like `Login`. Protected handlers explicitly require it (or attach `gapp.RequireAuth` middleware to a protected dispatcher):

### Go

```go
func (s *TasksApp) CreateTask(ctx context.Context, req *pb.CreateTaskRequest) (*pb.CreateTaskResponse, error) {
	user, ok := gapp.AuthToken[*User](ctx)
	if !ok {
		return nil, gapp.ErrUnauthenticated("sign in required")
	}
	task, err := s.db.CreateTask(ctx, user.ID, req.Title)
	if err != nil {
		slog.Error("create task failed", "err", err)
		return nil, gapp.ErrInternal("failed to create task")
	}
	return &pb.CreateTaskResponse{Task: task}, nil
}
```

### Rust

```rust
async fn create_task(
    &self,
    ctx: RpcContext,
    req: pb::CreateTaskRequest,
) -> Result<pb::CreateTaskResponse, RpcError> {
    let user = gapp::require_auth::<User>(&ctx)?;
    let task = self.db.create_task(&user.id, &req.title).await.map_err(|err| {
        tracing::error!(?err, "create task failed");
        RpcError::internal("failed to create task")
    })?;
    Ok(pb::CreateTaskResponse { task: Some(task) })
}
```

## Returning tokens and cookies from a handler

For strict `HttpOnly` isolation on the web, only return `token` in the protobuf body when a native client requests it (for example via a `bool issue_bearer_token` field on `Credentials`), while always setting the `HttpOnly` cookie for browsers:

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
	resp := &pb.Session{User: user}
	if req.IssueBearerToken {
		resp.Token = token
	}
	return resp, nil
}
```

### Rust

```rust
async fn login(&self, ctx: RpcContext, req: Credentials) -> Result<Session, RpcError> {
    let (token, user) = self.auth.verify(&req.username, &req.password).await?;
    ctx.set_cookie(format!(
        "session={token}; Path=/; HttpOnly; Secure; SameSite=Lax"
    ));
    Ok(Session {
        token: if req.issue_bearer_token { token } else { String::new() },
        user: Some(user),
    })
}
```

gapp servers preserve multiple `Set-Cookie` headers, flush cookies on both `Ok` and `Err` responses (e.g. clearing an expired cookie with `Max-Age=0` on `401`), and forward preload `Set-Cookie` headers onto `GET /` and `GET /__preload`.
