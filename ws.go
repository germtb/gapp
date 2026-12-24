package gapp

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"
)

const (
	WsSubprotocol          = "gapp"
	WsAuthPrefix           = "gapp.auth."
	WsAuthB64Prefix        = "gapp.auth.b64."
	DefaultWsMaxMessage    = 128 * 1024
	DefaultWsPingInterval  = 25 * time.Second
)

// WsConfig configures a typed binary-protobuf WebSocket endpoint.
type WsConfig struct {
	MaxMessageBytes int64
	PingInterval    time.Duration // 0 uses DefaultWsPingInterval; < 0 disables keepalive pings
	CORS            *CORSConfig
	// Auth runs BEFORE upgrading the HTTP request to WebSocket. Return an *RpcError to reject with HTTP status.
	Auth func(r *http.Request) (context.Context, error)
}

// WsBearerToken extracts a Bearer token from Authorization header OR browser Sec-WebSocket-Protocol (`gapp.auth.<token>`).
func WsBearerToken(r *http.Request) string {
	if auth := r.Header.Get("Authorization"); len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		if tok := strings.TrimSpace(auth[7:]); tok != "" {
			return tok
		}
	}
	for _, hdr := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, part := range strings.Split(hdr, ",") {
			p := strings.TrimSpace(part)
			if b64, ok := strings.CutPrefix(p, WsAuthB64Prefix); ok && b64 != "" {
				if raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(b64, "=")); err == nil && len(raw) > 0 {
					return string(raw)
				}
			}
			if tok, ok := strings.CutPrefix(p, WsAuthPrefix); ok && tok != "" {
				return tok
			}
		}
	}
	return ""
}

// WsConn is a typed full-duplex binary-protobuf WebSocket connection.
type WsConn[In any, Out proto.Message, PIn interface {
	*In
	proto.Message
}] struct {
	conn *websocket.Conn
	req  *http.Request
}

// Recv blocks until the next binary protobuf frame arrives and decodes it into PIn.
func (c *WsConn[In, Out, PIn]) Recv(ctx context.Context) (PIn, error) {
	for {
		typ, data, err := c.conn.Read(ctx)
		if err != nil {
			return nil, err
		}
		if typ != websocket.MessageBinary {
			continue
		}
		msg := PIn(new(In))
		if err := proto.Unmarshal(data, msg); err != nil {
			return nil, err
		}
		return msg, nil
	}
}

// Send marshals msg as protobuf and writes a single binary WebSocket frame.
func (c *WsConn[In, Out, PIn]) Send(ctx context.Context, msg Out) error {
	data, err := proto.Marshal(msg)
	if err != nil {
		return err
	}
	return c.conn.Write(ctx, websocket.MessageBinary, data)
}

// Close initiates a clean WebSocket close handshake.
func (c *WsConn[In, Out, PIn]) Close(code websocket.StatusCode, reason string) error {
	return c.conn.Close(code, reason)
}

// Request returns the original HTTP upgrade request.
func (c *WsConn[In, Out, PIn]) Request() *http.Request {
	return c.req
}

// HandleWs returns an http.Handler serving a typed binary-protobuf WebSocket endpoint.
func HandleWs[In any, Out proto.Message, PIn interface {
	*In
	proto.Message
}](cfg WsConfig, fn func(ctx context.Context, conn *WsConn[In, Out, PIn])) http.Handler {
	maxBytes := cfg.MaxMessageBytes
	if maxBytes <= 0 {
		maxBytes = DefaultWsMaxMessage
	}
	pingInterval := cfg.PingInterval
	if pingInterval == 0 {
		pingInterval = DefaultWsPingInterval
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isWsOriginAllowed(r, cfg.CORS) {
			writeRpcError(w, ErrPermissionDenied("cross-site websocket blocked"))
			return
		}

		ctx := r.Context()
		if cfg.Auth != nil {
			nextCtx, err := cfg.Auth(r)
			if err != nil {
				var rpcErr *RpcError
				if errors.As(err, &rpcErr) {
					writeRpcError(w, rpcErr)
				} else {
					writeRpcError(w, ErrUnauthenticated("authentication required"))
				}
				return
			}
			if nextCtx != nil {
				ctx = nextCtx
				r = r.WithContext(ctx)
			}
		}

		acceptOpts := &websocket.AcceptOptions{
			InsecureSkipVerify: true, // Origin already validated by isWsOriginAllowed above
		}
		if wsOffersSubprotocol(r, WsSubprotocol) {
			acceptOpts.Subprotocols = []string{WsSubprotocol}
		}

		rawConn, err := websocket.Accept(w, r, acceptOpts)
		if err != nil {
			return
		}
		rawConn.SetReadLimit(maxBytes)

		connCtx, cancel := context.WithCancel(ctx)
		defer func() {
			cancel()
			_ = rawConn.CloseNow()
		}()

		if pingInterval > 0 {
			go func() {
				ticker := time.NewTicker(pingInterval)
				defer ticker.Stop()
				for {
					select {
					case <-connCtx.Done():
						return
					case <-ticker.C:
						pCtx, pCancel := context.WithTimeout(connCtx, 10*time.Second)
						err := rawConn.Ping(pCtx)
						pCancel()
						if err != nil {
							cancel()
							return
						}
					}
				}
			}()
		}

		fn(connCtx, &WsConn[In, Out, PIn]{conn: rawConn, req: r})
	})
}

func wsOffersSubprotocol(r *http.Request, target string) bool {
	for _, hdr := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, part := range strings.Split(hdr, ",") {
			if strings.TrimSpace(part) == target {
				return true
			}
		}
	}
	return false
}

func isWsOriginAllowed(r *http.Request, cors *CORSConfig) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	if cors != nil {
		if cors.AllowOrigin != nil {
			return cors.AllowOrigin(origin)
		}
		for _, o := range cors.AllowedOrigins {
			if o == "*" || o == origin {
				return true
			}
		}
		return false
	}
	originHost := strings.TrimPrefix(origin, "https://")
	originHost = strings.TrimPrefix(originHost, "http://")
	if idx := strings.IndexByte(originHost, '/'); idx != -1 {
		originHost = originHost[:idx]
	}
	return strings.EqualFold(originHost, r.Host)
}
