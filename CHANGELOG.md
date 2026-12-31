# Changelog

All notable changes to `gapp` are documented here.

## v0.11.0

- WebSocket callback identity across all 5 lifecycle callbacks (`onOpen`, `onMessage`, `onStateChange`, `onClose`, `onError`) on Web, Swift, and Kotlin, plus explicit `ws.reconnect()` preserving `reconnected == true`.
- Bootstrap ordering & server RPC source: `hydrate(client, router, { beforeInitialLoad })`, `RpcDeclaration.once` (skip on navigations & `revalidate()` until `invalidate()`), Rust `RpcContext.source`, and Go `gapp.RpcSourceFromContext(ctx)` / `gapp.IsPreload(ctx)`.
- Middleware-composable generated streaming services: Rust `service::<svc>_streams(cfg, srv) -> gapp::Router` (ready for `.route_layer(...)`) and Go `pb.<Svc>Streams(cfg, srv) http.Handler`.
- Zero-cast typed request-specific loading predicates across Web (`useIsLoading(rpc.Decks.SaveDeck, (req) => req.id === id)`), Swift (`decks.isLoading(.saveDeck) { $0.id == id }`), and Kotlin (`loading.isLoading(DecksClient.Method.SaveDeck) { it.id == id }`).
- Added `gapp doctor [--project .]` diagnostic command (config, toolchains, proto/preload validation, read-only generated-file staleness, and runtime version alignment).
- Removed unused legacy compatibility APIs (`withPreload`, `readInlinePreloads`, `readInline`, `window.__PRELOAD_METHODS__`, proxy-level `latestOnly`, legacy flat `gapp codegen` override flags, and `Router` flat-`rpc` fallback).

## v0.10.0

- Short `<Service>/<Method>` wire addressing across unary HTTP (`/rpc/<Service>/<Method>`), WebSockets (`/ws/<Service>/<Method>`), preload frames, routes, logs, and `gapp call` (with fail-fast duplicate service name validation in `gapp codegen`).
- Unified stream-to-store dispatch across Web, Swift, and Kotlin: incoming WebSocket frames flow into `Store` / `GappStore.reduceRpc` via generated `<Service>RpcEvent`, factory-style stream callbacks (`onOpen` receives the socket + `reconnected`), zero-arg `ws.connect()`, and `401`/`4401` triggering `client`'s `onUnauthorized`.
- Zero-string per-RPC loading tracking on `Client`: `client.isLoading(...)` + single-arg `useIsLoading(client.rpc.Tasks.CreateTask)` (React), `tasks.isLoading(.createTask)` (Swift `Observation`), `TasksClient.Method.CreateTask in client.loading` (Kotlin `StateFlow`), plus `Store.reduceCancelRpc` and zero-string Web store scoping (`new TaskStore(initial, client.rpc.Tasks)`).
- Identical option names and millisecond units across Web, Swift, and Kotlin (`timeoutMs`, `authToken`, `headers`, `onUnauthorized(error)`, `latestOnly`, `handshakeTimeoutMs`, `backoffMs`, `maxBackoffMs`, `jitter`) with Fibonacci reconnect backoff.
- Docs reorganized into single-noun sections with synced **Web | Swift | Kotlin** and **Go | Rust** segmented code tabs.

## v0.9.0

- Pure web client factory API: `createClient()`, `createRouter(routes, { client })`, `hydrate(client, router)`, and static `Store` + `client.register(store)` (eliminates global `configure()` and implicit singletons).
- Unified `GappStore` + `client.register(store)` + generated `<Service>RpcEvent` dispatch in Swift (`Observation.Observable`, iOS 17+ / macOS 14+) and Kotlin (`StateFlow<State>`), with `latestOnly` stale-response suppression and cancellation filtering matching Web.
- Lazy `GappClient.defaultHttpClient` in Kotlin.
- Wire protocol v1 hardening: JSON error body on `413 Payload Too Large`, RFC 9110 case-insensitive `Content-Type` accepting both `application/x-protobuf` and `application/protobuf`, `UNAVAILABLE` (`503`) error code across all 5 runtimes, `Gapp-Timeout-Ms` server-side deadline propagation, CORS defaults (`X-Request-ID`, `Gapp-Timeout-Ms`, `Max-Age`, `ExposedHeaders`), and `4400`/`4404` non-retryable WebSocket close codes across TypeScript, Swift, and Kotlin.
- `gapp codegen` now fails fast with an explicit error on unsupported client-only streaming RPCs (`stream In -> Out`).
- Codegen fixes for streaming `.proto` files: Rust `register_<service>` keyword-prefix fix (e.g. `service Match`), `ts-proto` streaming-method stripping (no `rxjs`), explicit `createRpcWebSocket<In, Out>` generics, `client.streams.*` inheriting `client`'s `authToken`, and `.js` relative import extensions for native Node ESM.
- Expanded cross-language conformance matrix: generated streaming RPCs (`Connect` bidi + `Watch` 0-byte server-streaming) across Go/Rust × TS/Swift and live Rust × Kotlin E2E.
- Modernized `examples/with-auth` to `gapp.json` + `createClient` / `createRouter` and added CI compile checks.

## v0.8.0

- Multi-client `gapp.json` schema (`$schema`, `proto`, `server`, `clients` map with per-client `protos` subset and `routes` opt-out) + published `gapp.schema.json`.
- Multi-client CLI (`gapp init --server --clients`, `gapp add client <react|vanilla|ios|kotlin>`) with SwiftUI `ios/` and Gradle `kotlin/` scaffolds.
- Generated binary WebSocket streaming RPCs (`GET /ws/<pkg>.<Service>/<Method>`) for bidirectional and server-streaming `.proto` methods across Go, Rust, TypeScript, Swift, and Kotlin.
- Kotlin runtime (`com.github.germtb:gapp` via JitPack) for Android, Compose Desktop, and JVM with unary RPCs, `GappWebSocket`, and `gapp codegen` support.
- Buffered hover prefetch (`<Link prefetch="intent">`, `Router.prefetch(to)`, `staleTimeMs`) and hydrated replay caching.

## v0.7.0

- Pure Go/Rust preload hardening (`AllowedMethods` filtering, `<script>` escaping, param-mismatch retention, immediate abort/timeout wake).
- `FetchInitPassthrough` on `RpcTransportConfig` and `RpcCallOptions`.
- Full 4-cell generated E2E conformance matrix (Go/Rust × TS/Swift) + Linux Swift 6 compatibility.

## v0.6.x

- Typed binary-protobuf WebSockets (`HandleWs`, `GappApp::ws`, `createRpcWebSocket`, `GappWebSocket`) with subprotocol auth (`gapp.auth.*`), origin checks, keepalive pings, and jittered reconnect.
- Rust server runtime (`gapp` + `gapp-build`) at wire parity with Go, verified by differential fuzzing.
- Swift client runtime (`GappClient`, `GappRpcError`) and Swift codegen with `Identifiable` conformances.

## v0.3.0 – v0.5.x

- Initial Go server (`Dispatcher`, `PreloadEngine`, `AuthMiddleware`, `Compress`), `@gapp/client` & `@gapp/react`, and `protoc`-free `gapp` CLI (`init`, `codegen`, `run`, `build`, `call`).
