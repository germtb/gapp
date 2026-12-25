# gapp

Full-stack Go/Rust + TypeScript framework with protobuf RPC, code generation, and binary preloading.

## Features

- **Type-safe RPCs** — Define services in protobuf, get generated Go service interfaces and TypeScript clients
- **Code generation** — Single `gapp codegen` command compiles `proto/` with embedded `protocompile` (no `protoc` needed)
- **Binary preloading** — Early-flushed HTML with parallel binary `/__preload` fetches, plus optional synchronous inline preloading (`preload: "inline"`) for tiny RPCs like `GetMe`
- **React hooks** — `useStore` and `useCurrentRoute` built on `useSyncExternalStore`
- **Client-side routing** — Type-safe router that auto-executes route `rpcs` on soft navigation
- **Production defaults** — Pooled gzip compression (`gapp.Compress`), immutable asset caching (`gapp.StaticAssets`), same-origin default CORS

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
├── proto/service.proto     # Service definitions (supports multiple .proto files)
├── server/
│   ├── main.go             # Go server implementing generated service interface
│   └── generated/          # Generated protobuf structs, service interfaces, preload routes
└── client/
    ├── src/
    │   ├── generated/      # Generated TypeScript client + preload decoders
    │   ├── routes/         # Route definitions with typed RPC declarations
    │   └── stores/         # Reactive stores
    └── vite.config.ts
```

## Packages

| Package | Description |
|---------|-------------|
| `github.com/germtb/gapp` | Go server runtime — dispatcher, binary preload engine, gzip, static assets, auth |
| `rust/` (`gapp` crate) | Rust server runtime (`axum` + `prost`) — wire-identical to Go |
| `swift/` (`Gapp` SPM package) | Swift client (`iOS 16+` / `macOS 13+`, `URLSession` + `SwiftProtobuf`) |
| `@gapp/client` | Client runtime — stores, RPC transport, router, binary preloading (zero runtime deps) |
| `@gapp/react` | React bindings — `useStore`, `useCurrentRoute`, `useIsNavigating` |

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
| `gapp codegen` | Generate Go/Rust + TypeScript from `proto/` (`--proto`, `--backend`, `--preload-only`, `--force`) |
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

## Benchmarks

```bash
go test -run=^$ -bench=. -benchmem ./...
npm run bench
```

## Releasing

Keep Go module, CLI submodule, and npm versions aligned (e.g. `0.3.0`):

```bash
git tag v0.3.0 && git tag cmd/gapp/v0.3.0 && git push --tags
npm run build && npm publish --workspace=client --access public && npm publish --workspace=react --access public
```

## Examples

- [`examples/with-auth`](./examples/with-auth) — Authentication with siauth, protected RPC handlers

## License

MIT
