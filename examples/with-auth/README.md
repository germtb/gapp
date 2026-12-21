# Gapp + siauth Example

A complete, runnable gapp project showing how to integrate authentication using [siauth](https://github.com/germtb/siauth).

The same pattern works with any auth library — gapp provides generic helpers
(`AuthMiddleware`, `RequireAuth`, `WithAuthToken`, `AuthToken`, `HasAuthToken`)
that work with any token type.

## Running

```bash
gapp run examples/with-auth
```

## What this demonstrates

**Server (`server/main.go`):**
- `gapp.AuthMiddleware(fn)` — wraps any validation function as middleware (runs on both `/rpc` and preloads)
- `gapp.RequireAuth(handler)` — protects individual typed handlers (returns 401 if unauthenticated)
- `gapp.AuthToken[*siauth.Token](ctx)` — retrieves the typed token from `ctx`
- Mounting a separate RPC endpoint at `/rpc/auth`

**Client (`client/src/`):**
- Second `createRpcTransport` for auth RPCs (`/rpc/auth`)
- `AuthStore` reacting to auth RPC events (`Status`, `Logout`)
- Auth guard pattern in app entry point
- Login/signup form component
