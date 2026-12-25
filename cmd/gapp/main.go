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
	fmt.Println(`gapp - Full-stack Go + TypeScript framework

Usage:
  gapp <command> [arguments]

Commands:
  init <name>    Create a new gapp project
  codegen        Run proto codegen (Go + TypeScript)
  run [path]     Start server and client dev server
  build [path]   Build for production
  call           Invoke a binary protobuf RPC from the CLI with JSON input/output
  help           Show this help message

Init Options:
  --module <path>          Go module path (default: project name)
  --framework react|vanilla  Client framework (default: react)
  --backend go|rust        Server backend (default: go)
  -y                       Skip confirmation, use defaults

Codegen Options:
  --backend go|rust      Server backend (auto-detected if omitted)
  --proto <dir|file>     Proto directory or file (default: proto)
  --go-out <dir>         Go output directory (default: server/generated)
  --rust-out <dir>       Rust output directory (default: server/src/generated)
  --ts-out <dir>         TypeScript output directory (default: client/src/generated)
  --swift-out <dir>      Optional Swift output directory (iOS/macOS client)
  --routes-dir <dir>     Routes directory (default: client/src/routes)
  --preload-out <path>   Preload config output (auto-detected per backend)
  --preload-only         Only regenerate preload routes config

Run Options:
  -p, --port <port>      Go server port (default: 8080 or PORT env)

Build Options:
  -o <dir>               Output directory (default: <path>/build)

Examples:
  gapp init myapp -y && gapp run myapp
  gapp run .
  gapp run ./examples/with-auth
  gapp build . -o dist

Use "gapp help" for more information.`)
}
