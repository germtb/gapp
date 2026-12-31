# gapp

**Unified app framework** — *native UI on every platform, one protobuf core underneath.*

Keep real native UI everywhere (web, iOS, macOS, Android, desktop) unified around a single `.proto` contract, one gapp server, batched binary web preloading, and typed binary WebSockets.

> Live docs (running on a gapp server): **https://gapp.5-222-32-14.nip.io**

## Features

- **Single `.proto` contract, zero `protoc` required** — Compiles `proto/` with embedded `protocompile` / `protox` into Go interfaces, Rust Axum/Prost traits (`gapp-build`), TypeScript (`createClient`, `createRouter`, `streams`), Swift (`GappClient`, `GappStore`, `Identifiable`), and Kotlin (`GappClient`, `GappStore`, `GappWebSocket`) over `POST /rpc/<Service>/<Method>` and `GET /ws/<Service>/<Method>`
- **Batched binary web preloading** — Serves your built Vite `index.html` while parallel binary `/__preload` overlaps with JS download, plus `preload: "inline"` for tiny frame-0 RPCs (e.g. `GetMe`), wired with `hydrate(client, router)`
- **Unified reactive stores & streaming RPCs** — `Store` / `GappStore` observes both unary RPCs and incoming WebSocket stream frames across Web, Swift (`Observation`), and Kotlin (`StateFlow`), with automatic per-RPC `isLoading` tracking on the client and jittered Fibonacci reconnect
- **Minimal runtime footprint** — `@gapp/client` + `@gapp/react` (~11.2 KB min+gz, 0 runtime deps), pooled gzip (`gapp.Compress`), immutable asset caching, same-origin CSRF/CORS, bounded-cardinality RPC observability, `SetCookie` helpers, and `gapp call` CLI inspector

## Quick Start

```bash
# Install the CLI
go install github.com/germtb/gapp/cmd/gapp@latest

# Create a new project
gapp init myapp --server go --clients react
gapp init myapp --server rust --clients react,ios,kotlin

# Or add another client later
gapp add client ios
gapp add client kotlin
gapp add client react --name admin --dir admin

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
│   ├── main.go             # gapp server implementing generated service interfaces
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
| `swift/` (`Gapp` SPM package) | Swift client (`iOS 17+` / `macOS 14+` / Linux HTTP) — `GappClient`, `GappStore`, `GappWebSocket`, end-to-end deadlines |
| `kotlin/` (`com.github.germtb:gapp`) | Kotlin client (Android / Compose Desktop / JVM 17+ via JitPack) — `GappClient`, `GappStore`, `GappWebSocket`, coroutine deadlines |
| `@gapp/client` | Web runtime — `Store`, `Router`, binary preload `hydrate`, RPC transport, WebSockets (0 runtime deps) |
| `@gapp/react` | React bindings — `RouterProvider`, `Link`, `useStore`, `useIsLoading`, `useCurrentRoute`, `useIsNavigating`, router hooks |

## Preloading & Global RPCs

Route RPCs and app-wide `globalRpcs` support three preload modes:

- `preload: true` *(default)* — executes in parallel via binary `GET /__preload?id=...` without blocking HTML flush.
- `preload: "inline"` — executes through `Dispatcher` during `GET /` (reusing the app's own cookie/auth middleware) and embeds the binary frame base64-encoded as `window.__PRELOAD_INLINE__`. Because inline RPCs block HTML TTFB and base64-encode into `<head>`, reserve `"inline"` for tiny payloads (e.g. `{ id, username }`). Failed inline RPCs (such as `UNAUTHENTICATED` for logged-out visitors) are omitted cleanly.
- `preload: false` — client-only; skipped on server HTML preload and fetched during client navigation.

```ts
import { createClient, createRouter, hydrate } from "./generated/preload";

const client = createClient({ timeoutMs: 15_000 });
const router = createRouter(routes, {
  client,
  globalRpcs: [{ method: "app.Account/GetMe", preload: "inline" }],
});

// Synchronously hydrates inline RPCs before first paint, then awaits parallel /__preload + router.loadInitial()
hydrate(client, router);
createRoot(document.getElementById("root")!).render(<App />);
```

## CLI Commands

| Command | Description |
|---------|-------------|
| `gapp init <name>` | Create a new project (`--server go\|rust`, `--clients react\|vanilla\|ios\|kotlin[,...]`, `--module`, `-y`) |
| `gapp add client <kind>` | Add a `react`, `vanilla`, `ios`, or `kotlin` client to an existing project (`--name`, `--dir`, `--project`) |
| `gapp codegen` | Generate code for `server` and all `clients` in `gapp.json` (`--project`, `--client`, `--proto`, `--preload-only`) |
| `gapp run [path]` | Start gapp server + web dev server with hot reload (`-p`/`--port`, `--client`) |
| `gapp build [path]` | Build production server + web assets (`-o`, `--client`) |
| `gapp call <url> <pkg.Svc/Method> [json]` | Invoke a binary protobuf RPC from the CLI using JSON input/output |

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
go test -tags parity -v -run 'TestGoRust|TestCrossLanguageE2EConformance|TestAppleSwiftWebSocketLifecycle|TestKotlinLiveServerE2E' .
```

## Releasing

Keep Go module, CLI submodule, Rust crates, SwiftPM tag, JitPack Kotlin tag, scaffold templates, and npm versions aligned (e.g. `0.11.0`):

```bash
git tag v0.11.0 && git tag cmd/gapp/v0.11.0 && git push --tags
npm run build && npm publish --workspace=client --access public && npm publish --workspace=react --access public
```

## Examples

- [`examples/with-auth`](./examples/with-auth) — Authentication with siauth, protected RPC handlers

## License

MIT
