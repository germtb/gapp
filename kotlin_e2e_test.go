//go:build parity

package gapp_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/coder/websocket"
	"github.com/germtb/gapp"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// TestKotlinLiveServerE2E generates GappService.kt from kotlin/src/test/proto/echo.proto,
// starts a live Go gapp server (unary + bidi WS + server-streaming WS), and executes `gradle test`.
func TestKotlinLiveServerE2E(t *testing.T) {
	if _, err := exec.LookPath("gradle"); err != nil {
		t.Skip("gradle not installed")
	}

	root, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	kotlinDir := filepath.Join(root, "kotlin")
	genOut := filepath.Join(kotlinDir, "src", "test", "kotlin", "dev", "gapp", "testproto")

	// Regenerate GappService.kt using real gapp codegen via gapp.json!
	cfgDir := t.TempDir()
	cfgJSON := `{"proto":"` + filepath.Join(kotlinDir, "src", "test", "proto") + `","clients":{"kotlin":{"lang":"kotlin","out":"` + genOut + `"}}}`
	if err := os.WriteFile(filepath.Join(cfgDir, "gapp.json"), []byte(cfgJSON), 0644); err != nil {
		t.Fatal(err)
	}
	cg := exec.Command("go", "run", ".", "codegen", "--project", cfgDir, "--client", "kotlin")
	cg.Dir = filepath.Join(root, "cmd", "gapp")
	if out, err := cg.CombinedOutput(); err != nil {
		t.Fatalf("gapp codegen --client kotlin failed: %v\n%s", err, out)
	}

	// Start a real Go gapp server speaking the exact test.echo.Echo wire schema
	// (EchoMsg field 1 string has identical protobuf wire format to wrapperspb.StringValue).
	d := gapp.NewDispatcher()
	d.Use(gapp.AuthMiddleware(func(r *http.Request) any {
		return gapp.WsBearerToken(r)
	}))
	gapp.Handle(d, "Echo/Say", func(ctx context.Context, req *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		tok, _ := gapp.AuthToken[string](ctx)
		return wrapperspb.String("go:" + req.Value + ":" + tok), nil
	})
	gapp.Handle(d, "Echo/Bad", func(_ context.Context, _ *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		return nil, gapp.ErrValidation("bad input").WithDetails(map[string]string{"text": "required"})
	})
	gapp.Handle(d, "Echo/Secret", func(_ context.Context, _ *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		return nil, gapp.ErrUnauthenticated("expired")
	})

	wsCfg := gapp.WsConfig{
		Auth: func(r *http.Request) (context.Context, error) {
			tok := gapp.WsBearerToken(r)
			if tok != "valid-tok" {
				return nil, gapp.ErrUnauthenticated("missing token")
			}
			return gapp.WithAuthToken(r.Context(), tok), nil
		},
	}

	mux := http.NewServeMux()
	mux.Handle("/rpc/", d)
	mux.Handle("/ws/Echo/Connect", gapp.HandleWs[wrapperspb.StringValue, *wrapperspb.StringValue](wsCfg, func(ctx context.Context, conn *gapp.WsConn[wrapperspb.StringValue, *wrapperspb.StringValue, *wrapperspb.StringValue]) {
		tok, _ := gapp.AuthToken[string](ctx)
		// Server-first frame immediately after 101 open
		_ = conn.Send(ctx, wrapperspb.String("welcome:"+tok))
		for {
			msg, err := conn.Recv(ctx)
			if err != nil {
				return
			}
			if msg.Value == "kick" {
				_ = conn.Close(websocket.StatusCode(4401), "kicked")
				return
			}
			_ = conn.Send(ctx, wrapperspb.String("echo:"+msg.Value))
		}
	}))
	mux.Handle("/ws/Echo/Watch", gapp.HandleWs[wrapperspb.StringValue, *wrapperspb.StringValue](wsCfg, func(ctx context.Context, conn *gapp.WsConn[wrapperspb.StringValue, *wrapperspb.StringValue, *wrapperspb.StringValue]) {
		req, err := conn.Recv(ctx)
		if err != nil {
			return
		}
		_ = conn.Send(ctx, wrapperspb.String(req.Value+":1"))
		_ = conn.Send(ctx, wrapperspb.String(req.Value+":2"))
		_ = conn.Close(websocket.StatusNormalClosure, "done")
	}))

	srv := httptest.NewServer(gapp.Compress(mux))
	defer srv.Close()

	runGradle := func(t *testing.T, serverName, serverURL string) {
		t.Helper()
		gradle := exec.Command("gradle", "test", "--rerun-tasks")
		gradle.Dir = kotlinDir
		gradle.Env = append(os.Environ(),
			"GAPP_TEST_SERVER_NAME="+serverName,
			"GAPP_TEST_SERVER_URL="+serverURL,
		)
		if out, err := gradle.CombinedOutput(); err != nil {
			t.Fatalf("gradle test against live %s gapp server failed: %v\n%s", serverName, err, out)
		}
	}

	t.Run("go×kotlin", func(t *testing.T) {
		runGradle(t, "go", srv.URL)
	})

	t.Run("rust×kotlin", func(t *testing.T) {
		if _, err := exec.LookPath("cargo"); err != nil {
			t.Skip("cargo not installed")
		}
		rustDir := filepath.Join(root, "conformance", "app", "rust-server")
		build := exec.Command("cargo", "build", "--bin", "echo_server")
		build.Dir = rustDir
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("cargo build --bin echo_server failed: %v\n%s", err, out)
		}
		rustBin := filepath.Join(rustDir, "target", "debug", "echo_server")
		rustURL, stopRust := startE2EServer(t, rustBin)
		defer stopRust()
		runGradle(t, "rust", rustURL)
	})
}
