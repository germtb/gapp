---
slug: auth-and-cookies
title: Auth & Cookies
section: Core Guides
description: Keep gapp auth-agnostic while sharing HttpOnly cookies on web and Bearer tokens on native mobile clients.
---

# Auth & Cookies

gapp deliberately does **not** bundle an opinionated user database or login system. Instead, it gives you thin middleware and cookie primitives that plug into any auth backend (custom sessions, JWTs, OAuth, or [siauth](https://github.com/germtb/siauth)).

## Recommended dual-client pattern (Web + Native)

For applications targeting both web browsers and native mobile clients:

- **Web**: Set an `HttpOnly; SameSite=Lax; Secure; Path=/` cookie from your `Login` / `Register` RPCs. The browser automatically sends it on `GET /` (enabling authenticated inline and parallel preloads), `POST /rpc/*`, and WebSocket upgrades — with zero `localStorage` XSS exposure.
- **Native (iOS / Android)**: Return the same session token in the protobuf response so native clients store it in Keychain / Keystore and attach `Authorization: Bearer <token>`.

## Setting cookies from typed RPC handlers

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

Both Go and Rust preserve multiple `Set-Cookie` headers, flush cookies on both `Ok` and `Err` responses (e.g. clearing an expired cookie with `Max-Age=0` on `401`), and forward preload `Set-Cookie` headers onto `GET /` and `GET /__preload`.

## Auth middleware

Attach one middleware to `Dispatcher` checking `Authorization: Bearer` first and falling back to the `Cookie` header. That single middleware runs automatically on `/rpc/*`, inline preloads, and parallel `/__preload` requests.
