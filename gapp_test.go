package gapp

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func newRpcReq(target string, body []byte) *http.Request {
	req := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/x-protobuf")
	return req
}

func decodePreloadBatch(t *testing.T, data []byte) []preloadedEntry {
	t.Helper()
	var out []preloadedEntry
	off := 0
	for off < len(data) {
		readChunk := func() []byte {
			if off+4 > len(data) {
				t.Fatalf("truncated length at offset %d", off)
			}
			n := int(binary.BigEndian.Uint32(data[off:]))
			off += 4
			if off+n > len(data) {
				t.Fatalf("truncated payload len %d at offset %d", n, off)
			}
			b := data[off : off+n]
			off += n
			return b
		}
		method := string(readChunk())
		req := readChunk()
		resp := readChunk()
		out = append(out, preloadedEntry{method: method, req: req, resp: resp})
	}
	return out
}

func TestDispatcherTypedHandleAndErrors(t *testing.T) {
	d := NewDispatcher()
	Handle(d, "Echo", func(ctx context.Context, req *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		return wrapperspb.String("echo:" + req.Value), nil
	})

	reqBytes, _ := proto.Marshal(wrapperspb.String("hi"))
	rec := httptest.NewRecorder()
	d.ServeHTTP(rec, newRpcReq("/rpc/Echo", reqBytes))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp wrapperspb.StringValue
	if err := proto.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.Value != "echo:hi" {
		t.Errorf("resp.Value = %q, want %q", resp.Value, "echo:hi")
	}

	rec = httptest.NewRecorder()
	d.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/rpc/Echo", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET status = %d, want 405", rec.Code)
	}

	rec = httptest.NewRecorder()
	d.ServeHTTP(rec, newRpcReq("/rpc/", nil))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("missing method status = %d, want 400", rec.Code)
	}

	rec = httptest.NewRecorder()
	d.ServeHTTP(rec, newRpcReq("/rpc/Nope", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown method status = %d, want 404", rec.Code)
	}
}

func TestDispatcherCSRFAndPanicRecovery(t *testing.T) {
	d := NewDispatcher()
	Handle(d, "Boom", func(ctx context.Context, req *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		panic("unexpected nil")
	})

	// Non-protobuf Content-Type (e.g. HTML form CSRF) -> 415
	formReq := httptest.NewRequest(http.MethodPost, "/rpc/Boom", strings.NewReader("x=1"))
	formReq.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	d.ServeHTTP(rec, formReq)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain status = %d, want 415", rec.Code)
	}

	// Cross-site Sec-Fetch-Site when CORS disabled -> 403
	crossReq := newRpcReq("/rpc/Boom", nil)
	crossReq.Header.Set("Sec-Fetch-Site", "cross-site")
	rec = httptest.NewRecorder()
	d.ServeHTTP(rec, crossReq)
	if rec.Code != http.StatusForbidden {
		t.Errorf("cross-site status = %d, want 403", rec.Code)
	}

	// ProtectCSRF helper guards external handlers (e.g. siauth /rpc/auth)
	called := false
	guarded := ProtectCSRF(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))
	rec = httptest.NewRecorder()
	guarded.ServeHTTP(rec, crossReq)
	if rec.Code != http.StatusForbidden || called {
		t.Errorf("ProtectCSRF failed to block cross-site: status=%d called=%v", rec.Code, called)
	}
	rec = httptest.NewRecorder()
	guarded.ServeHTTP(rec, newRpcReq("/rpc/auth", nil))
	if rec.Code != http.StatusOK || !called {
		t.Errorf("ProtectCSRF blocked valid request: status=%d called=%v", rec.Code, called)
	}

	// Panic recovery returns structured 500 RpcError
	rec = httptest.NewRecorder()
	d.ServeHTTP(rec, newRpcReq("/rpc/Boom", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("panic status = %d, want 500", rec.Code)
	}
	var rpcErr RpcError
	if err := json.Unmarshal(rec.Body.Bytes(), &rpcErr); err != nil || rpcErr.Code != CodeInternal {
		t.Errorf("expected INTERNAL RpcError, got %q", rec.Body.String())
	}
}

func TestDispatcherMaxBodyBytes(t *testing.T) {
	d := NewDispatcher(WithMaxBodyBytes(8))
	Handle(d, "Echo", func(ctx context.Context, req *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		return req, nil
	})

	rec := httptest.NewRecorder()
	d.ServeHTTP(rec, newRpcReq("/rpc/Echo", make([]byte, 32)))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversize body status = %d, want 413", rec.Code)
	}
}

func TestDispatcherCORSDefaultsSameOrigin(t *testing.T) {
	d := NewDispatcher()
	Handle(d, "Ping", func(ctx context.Context, req *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		return wrapperspb.String("pong"), nil
	})

	req := newRpcReq("/rpc/Ping", nil)
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	d.ServeHTTP(rec, req)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("default CORS reflected origin %q, want empty", got)
	}

	dCors := NewDispatcher(WithCORS(CORSConfig{AllowedOrigins: []string{"https://app.example"}}))
	Handle(dCors, "Ping", func(ctx context.Context, req *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		return wrapperspb.String("pong"), nil
	})

	req = httptest.NewRequest(http.MethodOptions, "/rpc/Ping", nil)
	req.Header.Set("Origin", "https://app.example")
	rec = httptest.NewRecorder()
	dCors.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Errorf("OPTIONS status = %d, want 204", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://app.example" {
		t.Errorf("ACAO = %q, want https://app.example", got)
	}
	if got := rec.Header().Get("Vary"); !strings.Contains(got, "Origin") {
		t.Errorf("Vary = %q, want Origin", got)
	}
}

func TestAuthMiddlewareTypedNilDoesNotBypassRequireAuth(t *testing.T) {
	type userToken struct{ Name string }

	d := NewDispatcher()
	d.Use(AuthMiddleware(func(r *http.Request) any {
		var tok *userToken
		if name := r.Header.Get("X-User"); name != "" {
			tok = &userToken{Name: name}
		}
		return tok
	}))

	Handle(d, "Secret", RequireAuth(func(ctx context.Context, req *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		tok, ok := AuthToken[*userToken](ctx)
		if !ok {
			t.Fatal("expected token in context")
		}
		return wrapperspb.String(tok.Name), nil
	}))

	rec := httptest.NewRecorder()
	d.ServeHTTP(rec, newRpcReq("/rpc/Secret", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("typed-nil auth status = %d, want 401", rec.Code)
	}

	req := newRpcReq("/rpc/Secret", nil)
	req.Header.Set("X-User", "alice")
	rec = httptest.NewRecorder()
	d.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("authed status = %d, want 200", rec.Code)
	}
	var resp wrapperspb.StringValue
	_ = proto.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Value != "alice" {
		t.Errorf("resp.Value = %q, want alice", resp.Value)
	}
}

func TestPreloadEngineBinaryInFlightAndFallback(t *testing.T) {
	var calls atomic.Int32
	d := NewDispatcher()
	d.Use(AuthMiddleware(func(r *http.Request) any {
		if u := r.Header.Get("X-User"); u != "" {
			return u
		}
		return nil
	}))

	Handle(d, "GetAbout", func(ctx context.Context, req *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		calls.Add(1)
		return wrapperspb.String("about"), nil
	})
	Handle(d, "GetItem", RequireAuth(func(ctx context.Context, req *descriptorpb.FieldDescriptorProto) (*wrapperspb.StringValue, error) {
		calls.Add(1)
		user, _ := AuthToken[string](ctx)
		return wrapperspb.String(user + ":" + req.GetName()), nil
	}))

	preload := NewPreloadEngine(PreloadEngineConfig{
		Dispatcher: d,
		Routes: []RouteSpec{
			{Pattern: "/docs/:slug?", Rpcs: []RpcSpec{{Method: "GetAbout"}}},
			{Pattern: "/items/:id", Rpcs: []RpcSpec{{Method: "GetItem", Params: map[string]string{"name": ":id"}}}},
			{Pattern: "/items/about", Rpcs: []RpcSpec{{Method: "GetAbout"}}},
		},
	})

	if _, ok := matchPattern("/docs/:slug?", "/docs"); !ok {
		t.Fatal("expected /docs/:slug? to match /docs")
	}
	if p, ok := matchPattern("/docs/:slug?", "/docs/intro?q=1"); !ok || p["slug"] != "intro" {
		t.Fatalf("expected /docs/:slug? to match /docs/intro?q=1, got %v %v", p, ok)
	}

	// ServeHTML flushes HTML with security headers + binary preload fetch
	htmlReq := httptest.NewRequest(http.MethodGet, "/items/urn:foo:1", nil)
	htmlReq.Header.Set("X-User", "bob")
	rec := httptest.NewRecorder()
	preload.ServeHTML(rec, htmlReq)
	html := rec.Body.String()

	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("missing security headers: %v", rec.Header())
	}
	urlMatch := regexp.MustCompile(`fetch\("([^"]+)"`).FindStringSubmatch(html)
	if len(urlMatch) != 2 {
		t.Fatalf("HTML missing preload fetch URL: %s", html)
	}

	preReq := httptest.NewRequest(http.MethodGet, urlMatch[1], nil)
	preReq.Header.Set("Origin", "https://evil.example")
	preRec := httptest.NewRecorder()
	preload.HandlePreloadEndpoint(preRec, preReq)

	if preRec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("preload endpoint should not reflect CORS origin")
	}
	if ct := preRec.Header().Get("Content-Type"); ct != "application/x-protobuf" {
		t.Errorf("Content-Type = %q, want application/x-protobuf", ct)
	}
	if calls.Load() != 1 {
		t.Errorf("handler calls = %d, want 1 (in-flight reuse)", calls.Load())
	}

	entries := decodePreloadBatch(t, preRec.Body.Bytes())
	if len(entries) != 1 || entries[0].method != "GetItem" {
		t.Fatalf("got %+v, want [GetItem]", entries)
	}
	var got wrapperspb.StringValue
	_ = proto.Unmarshal(entries[0].resp, &got)
	if got.Value != "bob:urn:foo:1" {
		t.Errorf("preloaded value = %q, want %q", got.Value, "bob:urn:foo:1")
	}

	fallbackReq := httptest.NewRequest(http.MethodGet, "/__preload?path=/items/about", nil)
	fallbackRec := httptest.NewRecorder()
	preload.HandlePreloadEndpoint(fallbackRec, fallbackReq)
	entries = decodePreloadBatch(t, fallbackRec.Body.Bytes())
	if len(entries) != 1 || entries[0].method != "GetAbout" {
		t.Fatalf("fallback got %+v, want [GetAbout]", entries)
	}
}

func TestPreloadSEO404AndRootStaticFiles(t *testing.T) {
	pubDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(pubDir, "robots.txt"), []byte("User-agent: *\nAllow: /"), 0644)
	_ = os.WriteFile(filepath.Join(pubDir, "index.html"), []byte(`<!doctype html><html lang="en"><head><title>DefaultApp</title><script type="module" src="/assets/app.js"></script></head><body><div id="root"></div></body></html>`), 0644)

	pe := NewPreloadEngine(PreloadEngineConfig{
		PublicDir: pubDir,
		Routes: []RouteSpec{
			{Pattern: "/"},
			{Pattern: "/posts/:slug"},
		},
		HeadFunc: func(r *http.Request, pattern string, params map[string]string) PageMeta {
			if pattern == "/posts/:slug" {
				return PageMeta{
					Title:       "Post: " + params["slug"],
					Description: "Read <great> article",
					OGImage:     "https://cdn.example/og.png",
					Canonical:   "https://example.com/posts/" + params["slug"],
				}
			}
			return PageMeta{}
		},
	})

	// Root static file /robots.txt is served directly
	rec := httptest.NewRecorder()
	pe.ServeHTML(rec, httptest.NewRequest(http.MethodGet, "/robots.txt", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "User-agent") {
		t.Fatalf("robots.txt = %d %q", rec.Code, rec.Body.String())
	}

	// Matched route with HeadFunc renders escaped SEO + OG tags with 200 OK
	rec = httptest.NewRecorder()
	pe.ServeHTML(rec, httptest.NewRequest(http.MethodGet, "/posts/hello-world", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("matched route status = %d, want 200", rec.Code)
	}
	html := rec.Body.String()
	for _, want := range []string{
		`<title>Post: hello-world</title>`,
		`content="Read &lt;great&gt; article"`,
		`<meta property="og:image" content="https://cdn.example/og.png">`,
		`<link rel="canonical" href="https://example.com/posts/hello-world">`,
		`src="/assets/app.js"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("HTML missing %q:\n%s", want, html)
		}
	}

	// Unknown route returns real HTTP 404 while still serving the SPA shell
	rec = httptest.NewRecorder()
	pe.ServeHTML(rec, httptest.NewRequest(http.MethodGet, "/no-such-page", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown route status = %d, want 404", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `<div id="root"></div>`) {
		t.Errorf("404 response should still render SPA shell")
	}
}

func TestPreloadQueryParams(t *testing.T) {
	d := NewDispatcher()
	Handle(d, "Search", func(ctx context.Context, req *descriptorpb.FieldDescriptorProto) (*wrapperspb.StringValue, error) {
		return wrapperspb.String(req.GetName() + "#" + string(rune('0'+req.GetNumber()))), nil
	})

	preload := NewPreloadEngine(PreloadEngineConfig{
		Dispatcher: d,
		Routes: []RouteSpec{{
			Pattern: "/search",
			Rpcs: []RpcSpec{{
				Method: "Search",
				Params: map[string]string{"name": "?q", "number": "?page?"},
			}},
		}},
	})

	rec := httptest.NewRecorder()
	preload.HandlePreloadEndpoint(rec, httptest.NewRequest(http.MethodGet, "/__preload?path=%2Fsearch", nil))
	if entries := decodePreloadBatch(t, rec.Body.Bytes()); len(entries) != 0 {
		t.Fatalf("expected 0 entries without required ?q, got %+v", entries)
	}

	rec = httptest.NewRecorder()
	preload.HandlePreloadEndpoint(rec, httptest.NewRequest(http.MethodGet, "/__preload?path=%2Fsearch%3Fq%3Dshoes", nil))
	entries := decodePreloadBatch(t, rec.Body.Bytes())
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(entries))
	}
	var got wrapperspb.StringValue
	_ = proto.Unmarshal(entries[0].resp, &got)
	if got.Value != "shoes#0" {
		t.Errorf("got %q, want shoes#0", got.Value)
	}

	htmlRec := httptest.NewRecorder()
	preload.ServeHTML(htmlRec, httptest.NewRequest(http.MethodGet, "/search?q=hats&page=3", nil))
	urlMatch := regexp.MustCompile(`fetch\("([^"]+)"`).FindStringSubmatch(htmlRec.Body.String())
	if len(urlMatch) != 2 {
		t.Fatalf("missing preload URL in HTML: %s", htmlRec.Body.String())
	}
	preRec := httptest.NewRecorder()
	preload.HandlePreloadEndpoint(preRec, httptest.NewRequest(http.MethodGet, urlMatch[1], nil))
	entries = decodePreloadBatch(t, preRec.Body.Bytes())
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry from in-flight query preload, got %d", len(entries))
	}
	got.Reset()
	_ = proto.Unmarshal(entries[0].resp, &got)
	if got.Value != "hats#3" {
		t.Errorf("got %q, want hats#3", got.Value)
	}
}

func TestCompressAndStaticAssets(t *testing.T) {
	payload := strings.Repeat("protobuf-rpc-response-", 50)
	h := Compress(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-protobuf")
		_, _ = w.Write([]byte(payload))
	}))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept-Encoding", "gzip, br")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", rec.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") {
		t.Errorf("Vary = %q, want Accept-Encoding", rec.Header().Get("Vary"))
	}
	if rec.Body.Len() >= len(payload) {
		t.Errorf("compressed len %d >= raw len %d", rec.Body.Len(), len(payload))
	}
	gr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	decoded, _ := io.ReadAll(gr)
	_ = gr.Close()
	if string(decoded) != payload {
		t.Errorf("decoded mismatch")
	}

	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "app.js"), []byte("console.log(1)"), 0644)
	rec = httptest.NewRecorder()
	StaticAssets(dir).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app.js", nil))
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("Cache-Control = %q, want immutable", cc)
	}
}

func TestSubstituteParamsNoPrefixCorruption(t *testing.T) {
	got, ok := substituteParams(
		map[string]string{"a": ":id", "b": ":id_extra"},
		map[string]string{"id": "1", "id_extra": "two:with:colons"},
		"",
	)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if got["a"] != "1" || got["b"] != "two:with:colons" {
		t.Errorf("got %v", got)
	}
	if _, ok := substituteParams(map[string]string{"a": ":missing"}, map[string]string{"id": "1"}, ""); ok {
		t.Error("expected ok=false for unsubstituted param")
	}
}

func TestRpcErrorWithDetailsMerges(t *testing.T) {
	base := ErrValidation("bad").WithDetails(map[string]string{"a": "1"})
	next := base.WithDetails(map[string]string{"b": "2"})
	if len(base.Details) != 1 || next.Details["a"] != "1" || next.Details["b"] != "2" {
		t.Errorf("base=%v next=%v", base.Details, next.Details)
	}
}

func TestDispatcherObservability(t *testing.T) {
	var events []RpcEvent
	d := NewDispatcher()
	d.Observe(func(_ context.Context, ev RpcEvent) {
		events = append(events, ev)
	})
	Handle(d, "cards.Decks/SaveDeck", func(_ context.Context, req *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		if req.Value == "" {
			return nil, ErrValidation("empty deck")
		}
		return wrapperspb.String(req.Value), nil
	})
	Handle(d, "cards.League/GetActive", func(_ context.Context, _ *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		return wrapperspb.String("league"), nil
	})
	Handle(d, "cards.Sealed/GetActive", func(_ context.Context, _ *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		return wrapperspb.String("sealed"), nil
	})

	// 1. Canonical qualified method + bytes + X-Request-ID
	body, _ := proto.Marshal(wrapperspb.String("brass"))
	req := httptest.NewRequest(http.MethodPost, "/rpc/cards.Decks/SaveDeck", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/x-protobuf")
	req.Header.Set("X-Request-ID", "req-go-1")
	rec := httptest.NewRecorder()
	d.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	// 2. Application error
	req2 := httptest.NewRequest(http.MethodPost, "/rpc/cards.Decks/SaveDeck", nil)
	req2.Header.Set("Content-Type", "application/x-protobuf")
	rec2 := httptest.NewRecorder()
	d.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec2.Code)
	}

	// 3. Unknown untrusted URL & ambiguous short method -> bounded UnknownRPCMethod
	for _, p := range []string{"/rpc/attacker/high-card-999", "/rpc/GetActive"} {
		r := httptest.NewRequest(http.MethodPost, p, nil)
		r.Header.Set("Content-Type", "application/x-protobuf")
		w := httptest.NewRecorder()
		d.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404", p, w.Code)
		}
		if got := d.ResolveMethod(r); got != UnknownRPCMethod {
			t.Fatalf("ResolveMethod(%s) = %q, want %q", p, got, UnknownRPCMethod)
		}
	}

	// 4. Preload invocation emits RpcSourcePreload
	pe := NewPreloadEngine(PreloadEngineConfig{
		Dispatcher: d,
		Routes: []RouteSpec{{
			Pattern: "/",
			Rpcs:    []RpcSpec{{Method: "cards.League/GetActive"}},
		}},
	})
	pr := httptest.NewRequest(http.MethodGet, "/__preload?path=/", nil)
	pw := httptest.NewRecorder()
	pe.HandlePreloadEndpoint(pw, pr)
	if pw.Code != http.StatusOK {
		t.Fatalf("preload status = %d", pw.Code)
	}

	if len(events) != 5 {
		t.Fatalf("got %d events, want 5: %+v", len(events), events)
	}
	if events[0].Method != "cards.Decks/SaveDeck" || events[0].Source != RpcSourceHTTP || events[0].Status != 200 || events[0].RequestBytes != len(body) || events[0].ResponseBytes != len(body) || events[0].RequestID != "req-go-1" {
		t.Fatalf("event[0] = %+v", events[0])
	}
	if events[1].Method != "cards.Decks/SaveDeck" || events[1].Status != 400 || events[1].ErrorCode != CodeValidationError {
		t.Fatalf("event[1] = %+v", events[1])
	}
	if events[2].Method != UnknownRPCMethod || events[2].Status != 404 || events[2].ErrorCode != CodeNotFound {
		t.Fatalf("event[2] = %+v", events[2])
	}
	if events[3].Method != UnknownRPCMethod || events[3].Status != 404 {
		t.Fatalf("event[3] = %+v", events[3])
	}
	if events[4].Method != "cards.League/GetActive" || events[4].Source != RpcSourcePreload || events[4].Status != 200 {
		t.Fatalf("event[4] = %+v", events[4])
	}
}

func TestPreloadHtmlPathTemplateInjection(t *testing.T) {
	dir := t.TempDir()
	htmlPath := filepath.Join(dir, "index.html")
	_ = os.WriteFile(htmlPath, []byte(`<!doctype html><html><head><title>Vite App</title><script type="module" src="/assets/main.js"></script></head><body><div id="app"></div></body></html>`), 0644)

	d := NewDispatcher()
	Handle(d, "cards.Events/HallOfFame", func(_ context.Context, _ *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		return wrapperspb.String("hall"), nil
	})
	pe := NewPreloadEngine(PreloadEngineConfig{
		HtmlPath:   htmlPath,
		Dispatcher: d,
		Routes: []RouteSpec{
			{Pattern: "/", Rpcs: nil},
			{Pattern: "/league", Rpcs: []RpcSpec{{Method: "cards.Events/HallOfFame"}}},
		},
	})

	// Static route serves exact Vite index.html
	w1 := httptest.NewRecorder()
	pe.ServeHTML(w1, httptest.NewRequest(http.MethodGet, "/", nil))
	if w1.Code != http.StatusOK || !strings.Contains(w1.Body.String(), "<title>Vite App</title>") || strings.Contains(w1.Body.String(), "__PRELOAD__") {
		t.Fatalf("unexpected static html: code=%d body=%s", w1.Code, w1.Body.String())
	}

	// Preloaded route injects __PRELOAD__ right before </head> inside Vite index.html
	w2 := httptest.NewRecorder()
	pe.ServeHTML(w2, httptest.NewRequest(http.MethodGet, "/league", nil))
	body := w2.Body.String()
	if w2.Code != http.StatusOK || !strings.Contains(body, "<title>Vite App</title>") || !strings.Contains(body, "__PRELOAD__") || strings.Index(body, "__PRELOAD__") > strings.Index(body, "</head>") {
		t.Fatalf("unexpected preloaded html: code=%d body=%s", w2.Code, body)
	}
}

func TestPreloadGlobalInlineAndParallel(t *testing.T) {
	d := NewDispatcher()
	d.Use(AuthMiddleware(func(r *http.Request) any {
		if u := r.Header.Get("X-User"); u != "" {
			return u
		}
		return nil
	}))
	Handle(d, "cards.Account/GetMe", func(ctx context.Context, _ *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		u, ok := AuthToken[string](ctx)
		if !ok {
			SetCookie(ctx, &http.Cookie{Name: "session", Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
			return nil, ErrUnauthenticated("not signed in")
		}
		SetCookie(ctx, &http.Cookie{Name: "session", Value: "refreshed-" + u, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode})
		return wrapperspb.String("user:" + u), nil
	})
	Handle(d, "cards.Events/HallOfFame", func(ctx context.Context, _ *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		SetCookie(ctx, &http.Cookie{Name: "hof_seen", Value: "1", Path: "/"})
		return wrapperspb.String("hall"), nil
	})

	pe := NewPreloadEngine(PreloadEngineConfig{
		Dispatcher: d,
		GlobalRpcs: []RpcSpec{{Method: "cards.Account/GetMe", Inline: true}},
		Routes: []RouteSpec{
			{Pattern: "/"},
			{Pattern: "/league", Rpcs: []RpcSpec{{Method: "cards.Events/HallOfFame"}}},
		},
	})

	// Logged-out visitor on /: inline GetMe fails UNAUTHENTICATED -> omitted from HTML, clearing Set-Cookie still forwarded!
	wAnon := httptest.NewRecorder()
	pe.ServeHTML(wAnon, httptest.NewRequest(http.MethodGet, "/", nil))
	if strings.Contains(wAnon.Body.String(), "__PRELOAD_INLINE__") {
		t.Fatalf("expected no inline script for logged-out user: %s", wAnon.Body.String())
	}
	if anonCookies := wAnon.Header().Values("Set-Cookie"); len(anonCookies) != 1 || !strings.Contains(anonCookies[0], "Max-Age=0") {
		t.Fatalf("expected clearing Set-Cookie on anon HTML, got %v", anonCookies)
	}

	// Logged-in visitor on /league: embeds base64 inline GetMe, forwards refreshed Set-Cookie on HTML, AND parallel __PRELOAD__
	req := httptest.NewRequest(http.MethodGet, "/league", nil)
	req.Header.Set("X-User", "alice")
	wAuth := httptest.NewRecorder()
	pe.ServeHTML(wAuth, req)
	htmlBody := wAuth.Body.String()
	if htmlCookies := wAuth.Header().Values("Set-Cookie"); len(htmlCookies) != 1 || !strings.Contains(htmlCookies[0], "session=refreshed-alice") {
		t.Fatalf("expected refreshed Set-Cookie on HTML, got %v", htmlCookies)
	}
	m := regexp.MustCompile(`window\.__PRELOAD_INLINE__="([^"]+)";`).FindStringSubmatch(htmlBody)
	if len(m) != 2 {
		t.Fatalf("missing __PRELOAD_INLINE__: %s", htmlBody)
	}
	raw, err := base64.StdEncoding.DecodeString(m[1])
	if err != nil {
		t.Fatalf("invalid base64: %v", err)
	}
	entries := decodePreloadBatch(t, raw)
	if len(entries) != 1 || entries[0].method != "cards.Account/GetMe" {
		t.Fatalf("unexpected inline entries: %+v", entries)
	}
	var got wrapperspb.StringValue
	_ = proto.Unmarshal(entries[0].resp, &got)
	if got.Value != "user:alice" {
		t.Fatalf("inline GetMe = %q, want user:alice", got.Value)
	}
	fetchMatch := regexp.MustCompile(`fetch\("([^"]+)"`).FindStringSubmatch(htmlBody)
	if len(fetchMatch) != 2 {
		t.Fatalf("missing parallel __PRELOAD__ on /league: %s", htmlBody)
	}

	// In-flight /__preload?id=... forwards parallel RPC Set-Cookie
	wInFlight := httptest.NewRecorder()
	pe.HandlePreloadEndpoint(wInFlight, httptest.NewRequest(http.MethodGet, fetchMatch[1], nil))
	if c := wInFlight.Header().Values("Set-Cookie"); len(c) != 1 || !strings.Contains(c[0], "hof_seen=1") {
		t.Fatalf("expected hof_seen Set-Cookie on in-flight /__preload, got %v", c)
	}

	// Direct /__preload?path=/league executes ONLY parallel HallOfFame AND forwards its Set-Cookie
	wPre := httptest.NewRecorder()
	preReq := httptest.NewRequest(http.MethodGet, "/__preload?path=/league", nil)
	preReq.Header.Set("X-User", "alice")
	pe.HandlePreloadEndpoint(wPre, preReq)
	if c := wPre.Header().Values("Set-Cookie"); len(c) != 1 || !strings.Contains(c[0], "hof_seen=1") {
		t.Fatalf("expected hof_seen Set-Cookie on fallback /__preload, got %v", c)
	}
	pEntries := decodePreloadBatch(t, wPre.Body.Bytes())
	if len(pEntries) != 1 || pEntries[0].method != "cards.Events/HallOfFame" {
		t.Fatalf("expected only parallel HallOfFame, got %+v", pEntries)
	}
}

func TestResponseHeaderAndSetCookieHelpers(t *testing.T) {
	d := NewDispatcher()
	Handle(d, "cards.Account/Login", func(ctx context.Context, req *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		SetCookie(ctx, &http.Cookie{Name: "session", Value: "tok-1", Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode})
		SetCookie(ctx, &http.Cookie{Name: "theme", Value: "dark", Path: "/"})
		SetResponseHeader(ctx, "X-Custom", "v1")
		SetResponseHeader(ctx, "Content-Type", "text/plain") // must not override protocol Content-Type
		if req.Value == "fail" {
			return nil, ErrUnauthenticated("bad password")
		}
		return wrapperspb.String("ok"), nil
	})

	// Success preserves multiple Set-Cookie headers, custom headers, and application/x-protobuf
	rec := httptest.NewRecorder()
	d.ServeHTTP(rec, newRpcReq("/rpc/cards.Account/Login", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/x-protobuf" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if rec.Header().Get("X-Custom") != "v1" {
		t.Fatalf("X-Custom = %q", rec.Header().Get("X-Custom"))
	}
	cookies := rec.Header().Values("Set-Cookie")
	if len(cookies) != 2 || !strings.Contains(cookies[0], "session=tok-1") || !strings.Contains(cookies[0], "HttpOnly") || !strings.Contains(cookies[1], "theme=dark") {
		t.Fatalf("cookies = %v", cookies)
	}

	// Error response also preserves response headers (e.g. clearing an expired cookie on 401)
	failBody, _ := proto.Marshal(wrapperspb.String("fail"))
	recErr := httptest.NewRecorder()
	d.ServeHTTP(recErr, newRpcReq("/rpc/cards.Account/Login", failBody))
	if recErr.Code != http.StatusUnauthorized || len(recErr.Header().Values("Set-Cookie")) != 2 || recErr.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("err response: code=%d ct=%q cookies=%v", recErr.Code, recErr.Header().Get("Content-Type"), recErr.Header().Values("Set-Cookie"))
	}
}

func TestCompressBypassesWebSocketUpgrade(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("/ws", HandleWs[wrapperspb.StringValue, *wrapperspb.StringValue](
		WsConfig{},
		func(ctx context.Context, conn *WsConn[wrapperspb.StringValue, *wrapperspb.StringValue, *wrapperspb.StringValue]) {
			msg, err := conn.Recv(ctx)
			if err != nil {
				return
			}
			_ = conn.Send(ctx, wrapperspb.String("ws:"+msg.Value))
		},
	))
	srv := httptest.NewServer(Compress(mux))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	wsURL := strings.Replace(srv.URL, "http://", "ws://", 1) + "/ws"
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Accept-Encoding": []string{"gzip"}},
	})
	if err != nil {
		t.Fatalf("WebSocket dial through Compress(mux) failed: %v", err)
	}
	defer conn.CloseNow()

	payload, _ := proto.Marshal(wrapperspb.String("hi"))
	if err := conn.Write(ctx, websocket.MessageBinary, payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, gotBytes, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var got wrapperspb.StringValue
	_ = proto.Unmarshal(gotBytes, &got)
	if got.Value != "ws:hi" {
		t.Fatalf("got %q, want ws:hi", got.Value)
	}
}

func TestPreloadOgTitlePreloadMethodsAndTimeout(t *testing.T) {
	d := NewDispatcher()
	Handle(d, "app.Slow/Wait", func(ctx context.Context, _ *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		select {
		case <-time.After(300 * time.Millisecond):
			return wrapperspb.String("done"), nil
		case <-ctx.Done():
			return nil, ErrInternal("timeout")
		}
	})
	Handle(d, "app.Posts/Get", func(_ context.Context, _ *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		return wrapperspb.String("post"), nil
	})

	pe := NewPreloadEngine(PreloadEngineConfig{
		Dispatcher:     d,
		PreloadTimeout: 30 * time.Millisecond,
		AllowedMethods: []string{"app.Posts/Get", "app.Slow/Wait"},
		HeadFunc: func(_ *http.Request, _ string, _ map[string]string) PageMeta {
			return PageMeta{Title: "Only Title"} // empty Description must still emit og:title!
		},
		Routes: []RouteSpec{
			{
				Pattern: "/post",
				Rpcs: []RpcSpec{
					{Method: "app.Posts/Get"},
					{Method: "app.Blocked/Secret"},
				},
			},
			{Pattern: "/slow", Rpcs: []RpcSpec{{Method: "app.Slow/Wait", Inline: true}}},
			{Pattern: "/slow-parallel", Rpcs: []RpcSpec{{Method: "app.Slow/Wait"}}},
		},
	})

	w := httptest.NewRecorder()
	pe.ServeHTML(w, httptest.NewRequest(http.MethodGet, "/post", nil))
	htmlBody := w.Body.String()
	if !strings.Contains(htmlBody, `<meta property="og:title" content="Only Title">`) {
		t.Fatalf("missing og:title when Description empty: %s", htmlBody)
	}
	if !strings.Contains(htmlBody, `window.__PRELOAD__=fetch(`) {
		t.Fatalf("missing window.__PRELOAD__: %s", htmlBody)
	}

	wPre := httptest.NewRecorder()
	pe.HandlePreloadEndpoint(wPre, httptest.NewRequest(http.MethodGet, "/__preload?path=/post", nil))
	entries := decodePreloadBatch(t, wPre.Body.Bytes())
	if len(entries) != 1 || entries[0].method != "app.Posts/Get" {
		t.Fatalf("AllowedMethods did not filter /__preload: %+v", entries)
	}

	start := time.Now()
	wSlow := httptest.NewRecorder()
	pe.ServeHTML(wSlow, httptest.NewRequest(http.MethodGet, "/slow", nil))
	if elapsed := time.Since(start); elapsed > 180*time.Millisecond {
		t.Fatalf("PreloadTimeout(30ms) inline took %v", elapsed)
	}
	if strings.Contains(wSlow.Body.String(), "__PRELOAD_INLINE__") {
		t.Fatalf("timed-out inline preload should be omitted")
	}

	// HandlePreloadEndpoint fallback path must also enforce PreloadTimeout
	startFb := time.Now()
	wFb := httptest.NewRecorder()
	pe.HandlePreloadEndpoint(wFb, httptest.NewRequest(http.MethodGet, "/__preload?path=/slow-parallel", nil))
	if elapsed := time.Since(startFb); elapsed > 180*time.Millisecond {
		t.Fatalf("PreloadTimeout(30ms) fallback took %v", elapsed)
	}
	if wFb.Body.Len() != 0 {
		t.Fatalf("timed-out fallback preload should return empty body, got %d bytes", wFb.Body.Len())
	}
}

func TestUnavailableDeadlineAndCORSDefaults(t *testing.T) {
	d := NewDispatcher(WithCORS(CORSConfig{
		AllowedOrigins: []string{"https://app.example"},
		ExposedHeaders: []string{"X-Request-ID", "Retry-After"},
	}))
	Handle(d, "app.Svc/Down", func(_ context.Context, _ *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		return nil, ErrUnavailable("maintenance")
	})
	Handle(d, "app.Svc/Slow", func(ctx context.Context, _ *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		select {
		case <-time.After(300 * time.Millisecond):
			return wrapperspb.String("late"), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})

	// 1. CORS preflight allows X-Request-ID + Gapp-Timeout-Ms, exposes headers, caches with Max-Age
	optReq := httptest.NewRequest(http.MethodOptions, "/rpc/app.Svc/Down", nil)
	optReq.Header.Set("Origin", "https://app.example")
	wOpt := httptest.NewRecorder()
	d.ServeHTTP(wOpt, optReq)
	if wOpt.Code != http.StatusNoContent {
		t.Fatalf("preflight status = %d", wOpt.Code)
	}
	allowHdr := wOpt.Header().Get("Access-Control-Allow-Headers")
	if !strings.Contains(allowHdr, "X-Request-ID") || !strings.Contains(allowHdr, "Gapp-Timeout-Ms") {
		t.Fatalf("Allow-Headers = %q", allowHdr)
	}
	if got := wOpt.Header().Get("Access-Control-Expose-Headers"); got != "X-Request-ID, Retry-After" {
		t.Fatalf("Expose-Headers = %q", got)
	}
	if got := wOpt.Header().Get("Access-Control-Max-Age"); got != "600" {
		t.Fatalf("Max-Age = %q", got)
	}

	// 2. UNAVAILABLE maps to 503
	wDown := httptest.NewRecorder()
	d.ServeHTTP(wDown, newRpcReq("/rpc/app.Svc/Down", nil))
	if wDown.Code != http.StatusServiceUnavailable || !strings.Contains(wDown.Body.String(), `"UNAVAILABLE"`) {
		t.Fatalf("Down: code=%d body=%s", wDown.Code, wDown.Body.String())
	}

	// 3. Gapp-Timeout-Ms cancels handler context and returns 503 UNAVAILABLE
	slowReq := newRpcReq("/rpc/app.Svc/Slow", nil)
	slowReq.Header.Set("Gapp-Timeout-Ms", "30")
	wSlow := httptest.NewRecorder()
	d.ServeHTTP(wSlow, slowReq)
	if wSlow.Code != http.StatusServiceUnavailable || !strings.Contains(wSlow.Body.String(), `"UNAVAILABLE"`) {
		t.Fatalf("Slow deadline: code=%d body=%s", wSlow.Code, wSlow.Body.String())
	}

	// 4. RpcSourceFromContext / IsPreload distinguishes HTTP vs Preload
	Handle(d, "app.Svc/Source", func(ctx context.Context, _ *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		if IsPreload(ctx) {
			return wrapperspb.String("preload"), nil
		}
		return wrapperspb.String(RpcSourceFromContext(ctx).String()), nil
	})
	wSrc := httptest.NewRecorder()
	d.ServeHTTP(wSrc, newRpcReq("/rpc/app.Svc/Source", nil))
	var httpSrc wrapperspb.StringValue
	_ = proto.Unmarshal(wSrc.Body.Bytes(), &httpSrc)
	if httpSrc.Value != "http" {
		t.Fatalf("HTTP source = %q, want http", httpSrc.Value)
	}
	pe := NewPreloadEngine(PreloadEngineConfig{
		Dispatcher: d,
		Routes:     []RouteSpec{{Pattern: "/src", Rpcs: []RpcSpec{{Method: "app.Svc/Source"}}}},
	})
	wPreSrc := httptest.NewRecorder()
	pe.HandlePreloadEndpoint(wPreSrc, httptest.NewRequest(http.MethodGet, "/__preload?path=/src", nil))
	entries := decodePreloadBatch(t, wPreSrc.Body.Bytes())
	var preSrc wrapperspb.StringValue
	_ = proto.Unmarshal(entries[0].resp, &preSrc)
	if preSrc.Value != "preload" {
		t.Fatalf("Preload source = %q, want preload", preSrc.Value)
	}
}
