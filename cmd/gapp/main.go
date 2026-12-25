package main

import (
	"fmt"
	"os"

	"github.com/germtb/gapp/cmd/gapp/cmd"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	command := os.Args[1]

	switch command {
	case "init":
		if err := cmd.RunInit(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "gapp: %v\n", err)
			os.Exit(1)
		}
	case "add":
		if err := cmd.RunAdd(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "gapp: %v\n", err)
			os.Exit(1)
		}
	case "codegen":
		if err := cmd.RunCodegen(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "gapp: %v\n", err)
			os.Exit(1)
		}
	case "run":
		if err := cmd.RunRun(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "gapp: %v\n", err)
			os.Exit(1)
		}
	case "build":
		if err := cmd.RunBuild(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "gapp: %v\n", err)
			os.Exit(1)
		}
	case "call":
		if err := cmd.RunCall(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "gapp: %v\n", err)
			os.Exit(1)
		}
	case "help", "-h", "--help":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "gapp: unknown command %q\n", command)
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println(`gapp - Unified app framework

Usage:
  gapp <command> [arguments]

Commands:
  init <name>              Create a new gapp project
  add client <kind>        Add a new client (react, vanilla, ios, android) to an existing project
  codegen                  Run proto codegen for server and all configured clients
  run [path]               Start gapp server and web client dev server
  build [path]             Build for production
  call                     Invoke a binary protobuf RPC from the CLI with JSON input/output
  help                     Show this help message

Init Options:
  --server go|rust         Server language (default: go)
  --clients <list>         Comma-separated clients: react, vanilla, ios, android (default: react with -y)
  --module <path>          Go module path (default: project name)
  -y                       Skip confirmation, use defaults

Add Client Options:
  --name <name>            Client key in gapp.json (default: web, ios, or android)
  --dir <dir>              Target directory relative to project root
  --project <dir>          Project root directory (default: .)

Codegen Options:
  --project <dir>        Project root directory (reads gapp.json if present)
  --client <name>        Only generate for one named client from gapp.json
  --backend go|rust      Server language override (auto-detected if omitted)
  --proto <dir|file>     Proto directory or file (default: proto)
  --go-out <dir>         Go server output directory override
  --rust-out <dir>       Rust server output directory override
  --ts-out <dir>         TypeScript client output directory override
  --swift-out <dir>      Swift client output directory override
  --kotlin-out <dir>     Kotlin client output directory override
  --routes-dir <dir>     Routes directory override for preload scanning
  --preload-out <path>   Preload routes output path override
  --preload-only         Only regenerate preload routes

Run Options:
  -p, --port <port>      Server port (default: 8080 or PORT env)
  --client <name>        Named web client from gapp.json to run alongside server

Build Options:
  -o <dir>               Output directory (default: server.buildOut or <path>/build)
  --client <name>        Named web client from gapp.json to build

Examples:
  gapp init myapp -y && gapp run myapp
  gapp run .
  gapp run ./examples/with-auth
  gapp build . -o dist

Use "gapp help" for more information.`)
}
