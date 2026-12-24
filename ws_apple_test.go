//go:build parity

package gapp_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"github.com/coder/websocket"
	"github.com/germtb/gapp"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// TestAppleSwiftWebSocketLifecycle starts a live gapp binary-protobuf WebSocket server and runs
// the native Apple URLSessionWebSocketTask lifecycle suite (auth failure, bidirectional protobuf,
// forced server drop + auto-reconnect, handshake timeout, rapid connect/close/connect generation isolation).
func TestAppleSwiftWebSocketLifecycle(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Apple URLSessionWebSocketTask lifecycle tests run on darwin")
	}
	if _, err := exec.LookPath("swift"); err != nil {
		t.Skip("swift not in PATH")
	}

	srv := httptest.NewServer(gapp.HandleWs[wrapperspb.StringValue, *wrapperspb.StringValue](
		gapp.WsConfig{
			Auth: func(r *http.Request) (context.Context, error) {
				if gapp.WsBearerToken(r) != "valid-tok" {
					return nil, gapp.ErrUnauthenticated("invalid token")
				}
				return r.Context(), nil
			},
		},
		func(ctx context.Context, conn *gapp.WsConn[wrapperspb.StringValue, *wrapperspb.StringValue, *wrapperspb.StringValue]) {
			// Push an unsolicited binary protobuf frame immediately after HTTP 101 (before reading from client)
			if err := conn.Send(ctx, wrapperspb.String("server-first:authenticated")); err != nil {
				return
			}
			for {
				msg, err := conn.Recv(ctx)
				if err != nil {
					return
				}
				if msg.Value == "drop-now" {
					// Abrupt retryable disconnect (1011 internal error -> client auto-reconnects)
					_ = conn.Close(websocket.StatusInternalError, "simulated drop")
					return
				}
				_ = conn.Send(ctx, wrapperspb.String("echo:"+msg.Value))
			}
		},
	))
	defer srv.Close()

	wsURL := strings.Replace(srv.URL, "http://", "ws://", 1)
	cmd := exec.Command("swift", "test", "--filter", "GappWebSocketTests")
	cmd.Env = append(os.Environ(), "GAPP_TEST_WS_URL="+wsURL)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Swift Apple WebSocket lifecycle tests failed: %v\n%s", err, string(out))
	}
}
