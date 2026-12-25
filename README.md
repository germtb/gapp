# gapp

Full-stack protobuf RPC framework with Go & Rust servers, TypeScript/React web clients, and a SwiftPM iOS/macOS client.

## Features

- **Type-safe RPCs** — Single `.proto` schema generates Go, Rust, TypeScript (`RpcCallOptions`), and Swift (`GappCallOptions`) interfaces over canonical `POST /rpc/<pkg>.<Service>/<Method>`
- **Code generation** — Single `gapp codegen` command compiles `proto/` with embedded `protocompile` (no `protoc` needed) and configures Go, Rust, TS, Swift, and preload routes via `gapp.json`
- **Binary preloading** — Serves built Vite `index.html` with parallel binary `/__preload` fetches plus optional synchronous `preload: "inline"` for tiny frame-0 RPCs (e.g. `GetMe`), hydrated via a single `hydrate(registry, router)` call
- **Typed protobuf WebSockets** — Binary-frame WebSockets across Go (`HandleWs`), Rust (`GappApp::ws`), TypeScript (`createRpcWebSocket`), and Swift (`GappWebSocket`) with header/subprotocol auth (never URL tokens), deadlines, and jittered reconnect
- **Client routing & React bindings** — Flat typed router (`globalRpcs`, selective revalidation, cancellation) + `RouterProvider`, `Link`, `RouteView`, `useStore`, `useParams`, `useSearchParams`, `useNavigate`
- **Production defaults** — Pooled gzip (`gapp.Compress`), immutable asset caching, same-origin CSRF/CORS, bounded-cardinality RPC observability (`Observe` / `observe` + Axum response extensions), and response headers / `SetCookie` helpers

## Quick Start

```bash
# Install the CLI
go install github.com/germtb/gapp/cmd/gapp@latest

# Create a new project (Go or Rust backend)
gapp init myapp --framework react -y
gapp init myrustapp --backend rust --framework react -y

# Start development
cd myapp
gapp run --port 8080
```

## Architecture

```
myapp/
├── gapp.json               # Optional layout & codegen config (Cargo workspaces, externPaths, Swift/TS options)
├── proto/service.proto     # Service definitions (supports multiple .proto files & nested packages)
├── server/
│   ├── main.go             # Go or Rust server implementing generated service interfaces
│   └── generated/          # Generated protobufs, service traits/interfaces, preload routes
└── client/
    ├── src/
    │   ├── generated/      # Generated TypeScript clients + preload hydrate()
    │   ├── routes/         # Flat route definitions with typed RPC declarations
    │   └── stores/         # Reactive stores
    └── vite.config.ts
```

## Packages

| Package | Description |
|---------|-------------|
| `github.com/germtb/gapp` | Go server runtime — dispatcher, binary preload engine, WebSockets, observability, gzip, static assets, auth/cookie helpers |
| `rust/` (`gapp` crate) | Rust server runtime (`axum` + `prost`, MSRV 1.88) — wire-identical to Go |
| `rust/gapp-build/` (`gapp-build` crate) | Single-source `build.rs` Prost integration reading `gapp.json` (0 runtime deps, supports shared model crates) |
| `swift/` (`Gapp` SPM package) | Swift client (`iOS 16+` / `macOS 13+` / Linux HTTP) — `GappClient`, `GappWebSocket`, end-to-end deadlines |
| `@gapp/client` | Client runtime — stores, RPC transport (`RpcCallOptions`), router, binary preload, WebSockets (0 runtime deps) |
| `@gapp/react` | React bindings — `RouterProvider`, `Link`, `RouteView`, `useStore`, `useCurrentRoute`, `useIsNavigating`, router hooks |

## Preloading & Global RPCs

Route RPCs and app-wide `globalRpcs` support three preload modes:

- `preload: true` *(default)* — executes in parallel via binary `GET /__preload?id=...` without blocking HTML flush.
- `preload: "inline"` — executes through `Dispatcher` during `GET /` (reusing the app's own cookie/auth middleware) and embeds the binary frame base64-encoded as `window.__PRELOAD_INLINE__`. Because inline RPCs block HTML TTFB and base64-encode into `<head>`, reserve `"inline"` for tiny payloads (e.g. `{ id, username }`). Failed inline RPCs (such as `UNAUTHENTICATED` for logged-out visitors) are omitted cleanly.
- `preload: false` — client-only; skipped on server HTML preload and fetched during client navigation.

```ts
import { hydrate } from "./generated/preload";

const router = new Router(routes, {
  rpc: { "app.Account": accountRpc, "app.Events": eventsRpc },
  globalRpcs: [{ method: "app.Account/GetMe", preload: "inline" }],
});

// Synchronously hydrates inline RPCs before first paint, then awaits parallel /__preload + router.loadInitial()
hydrate(registry, router);
createRoot(document.getElementById("root")!).render(<App />);
```

## CLI Commands

| Command | Description |
|---------|-------------|
| `gapp init <name>` | Create a new project (`--framework react\|vanilla`, `--backend go\|rust`, `--module`, `-y`) |
| `gapp codegen` | Generate Go/Rust + TypeScript + optional Swift from `proto/` (`--project`, `--proto`, `--backend`, `--swift-out`, `--preload-only`) |
| `gapp run [path]` | Start Go or Rust server + Vite dev server with hot reload (`-p`/`--port`) |
| `gapp build [path]` | Build single production binary + assets (`-o`) |

## Deployment

Every `gapp init` project includes a multi-stage `Dockerfile` (`CGO_ENABLED=0` static Go binary + Vite assets, listens on `$PORT`, exposes `/health`).

### Fly.io
```bash
fly launch   # auto-detects Dockerfile
fly deploy
```

### VPS / Hetzner (Docker or single binary)
- **Single binary** (cross-compile from macOS/Linux):
  ```bash
  GOOS=linux GOARCH=amd64 gapp build -o dist
  scp -r dist user@your-server:/srv/myapp
  # on server: cd /srv/myapp && PORT=8080 ./server
  ```
- **Docker**:
  ```bash
  docker build -t myapp .
  docker run -p 8080:8080 -e PORT=8080 myapp
  ```
- **Reverse proxy + HTTPS**: put [Caddy](https://caddyserver.com/) (`reverse_proxy localhost:8080`) or [Coolify](https://coolify.io/) in front for automatic TLS and git-push deploys.
- **Global CDN (optional)**: proxy your domain through Cloudflare (Free tier) — `gapp.StaticAssets` already sends `Cache-Control: immutable` for `/assets/*` and `no-store` for HTML/`/__preload`, so edge caching works out of the box.

## Benchmarks & Conformance

```bash
go test -run=^$ -bench=. -benchmem ./...
npm run bench
go test -tags parity -v -run 'TestGoRust|TestCrossLanguageE2EConformance|TestAppleSwiftWebSocketLifecycle' .
```

## Releasing

Keep Go module, CLI submodule, Rust crates, SwiftPM tag, scaffold templates, and npm versions aligned (e.g. `0.6.0`):

```bash
git tag v0.6.0 && git tag cmd/gapp/v0.6.0 && git push --tags
npm run build && npm publish --workspace=client --access public && npm publish --workspace=react --access public
```

## Examples

- [`examples/with-auth`](./examples/with-auth) — Authentication with siauth, protected RPC handlers

## License

MIT
