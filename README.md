# gapp

Full-stack Go + TypeScript framework with protobuf RPC, code generation, and binary preloading.

## Features

- **Type-safe RPCs** — Define services in protobuf, get generated Go service interfaces and TypeScript clients
- **Code generation** — Single `gapp codegen` command compiles `proto/` with embedded `protocompile` (no `protoc` needed)
- **Binary preloading** — Early-flushed HTML shell with in-flight binary protobuf preloads (zero base64, zero SSR attack surface)
- **React hooks** — `useStore` and `useCurrentRoute` built on `useSyncExternalStore`
- **Client-side routing** — Type-safe router that auto-executes route `rpcs` on soft navigation
- **Production defaults** — Pooled gzip compression (`gapp.Compress`), immutable asset caching (`gapp.StaticAssets`), same-origin default CORS

## Quick Start

```bash
# Install the CLI
go install github.com/germtb/gapp/cmd/gapp@latest

# Create a new project
gapp init myapp --framework react -y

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
| `@gapp/client` | Client runtime — stores, RPC transport, router, binary preloading (zero runtime deps) |
| `@gapp/react` | React bindings — `useStore`, `useCurrentRoute` |

## CLI Commands

| Command | Description |
|---------|-------------|
| `gapp init <name>` | Create a new project (`--framework react\|vanilla`, `--module`, `-y`) |
| `gapp codegen` | Generate Go + TypeScript from `proto/` (`--proto`, `--preload-only`, `--force`) |
| `gapp run [path]` | Start Go server + Vite dev server with hot reload (`-p`/`--port`) |
| `gapp build [path]` | Build single production binary + assets (`-o`) |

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
