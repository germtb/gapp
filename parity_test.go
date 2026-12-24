//go:build parity

package gapp

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func startGoParityServer(t *testing.T, pubDir string) string {
	t.Helper()

	d := NewDispatcher(WithMaxBodyBytes(64))
	d.Use(AuthMiddleware(func(r *http.Request) any {
		if u := r.Header.Get("X-User"); u != "" {
			return u
		}
		return nil
	}))

	Handle(d, "Echo", func(ctx context.Context, req *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		return wrapperspb.String("echo:" + req.Value), nil
	})
	Handle(d, "GetAbout", func(ctx context.Context, req *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		return wrapperspb.String("about"), nil
	})
	Handle(d, "GetItem", RequireAuth(func(ctx context.Context, req *descriptorpb.FieldDescriptorProto) (*wrapperspb.StringValue, error) {
		user, _ := AuthToken[string](ctx)
		return wrapperspb.String(user + ":" + req.GetName()), nil
	}))
	Handle(d, "Search", func(ctx context.Context, req *descriptorpb.FieldDescriptorProto) (*wrapperspb.StringValue, error) {
		return wrapperspb.String(req.GetName() + "#" + strconv.Itoa(int(req.GetNumber()))), nil
	})
	Handle(d, "Secret", RequireAuth(func(ctx context.Context, req *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		user, _ := AuthToken[string](ctx)
		return wrapperspb.String(user), nil
	}))
	var notesMu sync.Mutex
	var notes []string

	Handle(d, "Boom", func(ctx context.Context, req *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		panic("intentional test panic")
	})
	Handle(d, "AddNote", RequireAuth(func(ctx context.Context, req *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		user, _ := AuthToken[string](ctx)
		notesMu.Lock()
		defer notesMu.Unlock()
		notes = append(notes, user+":"+req.Value)
		return wrapperspb.String(strings.Join(notes, "|")), nil
	}))
	Handle(d, "ListNotes", func(ctx context.Context, req *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		notesMu.Lock()
		defer notesMu.Unlock()
		return wrapperspb.String(strings.Join(notes, "|")), nil
	})

	preload := NewPreloadEngine(PreloadEngineConfig{
		AppName:      "ParityApp",
		ManifestPath: filepath.Join(pubDir, ".vite", "manifest.json"),
		PublicDir:    pubDir,
		Dispatcher:   d,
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
		Routes: []RouteSpec{
			{Pattern: "/", Rpcs: []RpcSpec{{Method: "ListNotes"}}},
			{Pattern: "/items/:id", Rpcs: []RpcSpec{{Method: "GetItem", Params: map[string]string{"name": ":id"}}}},
			{Pattern: "/items/about", Rpcs: []RpcSpec{{Method: "GetAbout"}}},
			{Pattern: "/search", Rpcs: []RpcSpec{{Method: "Search", Params: map[string]string{"name": "?q", "number": "?page?"}}}},
			{Pattern: "/posts/:slug"},
		},
	})

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.Handle("/assets/", http.StripPrefix("/assets/", StaticAssets(filepath.Join(pubDir, "assets"))))
	mux.Handle("/rpc", d)
	mux.Handle("/rpc/", d)
	mux.HandleFunc("/__preload", preload.HandlePreloadEndpoint)
	mux.HandleFunc("/", preload.ServeHTML)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: Compress(mux)}
	go srv.Serve(ln)
	t.Cleanup(func() { _ = srv.Close() })
	return "http://" + ln.Addr().String()
}

func startRustParityServer(t *testing.T, pubDir string) string {
	t.Helper()

	build := exec.Command("cargo", "build", "--example", "parity_server")
	build.Dir = "rust"
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("cargo build parity_server failed: %v\n%s", err, out)
	}

	// Pick a free port
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	_ = ln.Close()

	cmd := exec.Command("./target/debug/examples/parity_server")
	cmd.Dir = "rust"
	cmd.Env = append(os.Environ(), "PORT="+port, "PUBLIC_DIR="+pubDir)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start rust parity_server: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	baseURL := "http://127.0.0.1:" + port
	client := &http.Client{Timeout: 500 * time.Millisecond}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(baseURL + "/health")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return baseURL
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("timed out waiting for rust parity_server")
	return ""
}

type httpRes struct {
	status  int
	headers http.Header
	body    []byte
}

func doReq(t *testing.T, client *http.Client, method, url string, headers map[string]string, body []byte) httpRes {
	t.Helper()
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return httpRes{status: resp.StatusCode, headers: resp.Header, body: b}
}

func TestGoRustParity(t *testing.T) {
	pubDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(pubDir, ".vite"), 0755)
	_ = os.MkdirAll(filepath.Join(pubDir, "assets"), 0755)
	_ = os.WriteFile(filepath.Join(pubDir, ".vite", "manifest.json"), []byte(`{"index.html":{"file":"assets/app.js"}}`), 0644)
	_ = os.WriteFile(filepath.Join(pubDir, "assets", "app.js"), []byte(`console.log("parity");`), 0644)
	_ = os.WriteFile(filepath.Join(pubDir, "robots.txt"), []byte("User-agent: *\nAllow: /\n"), 0644)

	goURL := startGoParityServer(t, pubDir)
	rustURL := startRustParityServer(t, pubDir)
	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}

	echoReq, _ := proto.Marshal(wrapperspb.String("hello"))
	pbHeaders := map[string]string{"Content-Type": "application/x-protobuf"}

	// 1. Exact byte-for-byte protobuf RPC parity (path & header fallback)
	t.Run("rpc_echo_and_header_fallback", func(t *testing.T) {
		g := doReq(t, client, http.MethodPost, goURL+"/rpc/Echo", pbHeaders, echoReq)
		r := doReq(t, client, http.MethodPost, rustURL+"/rpc/Echo", pbHeaders, echoReq)
		if g.status != 200 || r.status != 200 || !bytes.Equal(g.body, r.body) {
			t.Fatalf("mismatch: go=(%d, %x) rust=(%d, %x)", g.status, g.body, r.status, r.body)
		}

		hdr := map[string]string{"Content-Type": "application/x-protobuf", "X-Rpc-Method": "Echo"}
		g2 := doReq(t, client, http.MethodPost, goURL+"/rpc", hdr, echoReq)
		r2 := doReq(t, client, http.MethodPost, rustURL+"/rpc", hdr, echoReq)
		if g2.status != 200 || r2.status != 200 || !bytes.Equal(g2.body, r2.body) {
			t.Fatalf("header fallback mismatch: go=(%d, %x) rust=(%d, %x)", g2.status, g2.body, r2.status, r2.body)
		}
	})

	// 2. HTTP error codes, CSRF, body limit, auth, and panic recovery parity
	t.Run("rpc_errors_csrf_auth_panic", func(t *testing.T) {
		cases := []struct {
			name       string
			method     string
			path       string
			headers    map[string]string
			body       []byte
			wantStatus int
			wantCode   string
		}{
			{"get_405", http.MethodGet, "/rpc/Echo", nil, nil, 405, ""},
			{"bad_ct_415", http.MethodPost, "/rpc/Echo", map[string]string{"Content-Type": "text/plain"}, []byte("hi"), 415, CodeValidationError},
			{"cross_site_403", http.MethodPost, "/rpc/Echo", map[string]string{"Content-Type": "application/x-protobuf", "Sec-Fetch-Site": "cross-site"}, nil, 403, CodePermissionDenied},
			{"missing_method_400", http.MethodPost, "/rpc/", pbHeaders, nil, 400, CodeValidationError},
			{"unknown_404", http.MethodPost, "/rpc/Nope", pbHeaders, nil, 404, CodeNotFound},
			{"oversize_413", http.MethodPost, "/rpc/Echo", pbHeaders, make([]byte, 128), 413, ""},
			{"unauthed_401", http.MethodPost, "/rpc/Secret", pbHeaders, nil, 401, CodeUnauthenticated},
			{"panic_500", http.MethodPost, "/rpc/Boom", pbHeaders, nil, 500, CodeInternal},
		}

		for _, tc := range cases {
			g := doReq(t, client, tc.method, goURL+tc.path, tc.headers, tc.body)
			r := doReq(t, client, tc.method, rustURL+tc.path, tc.headers, tc.body)
			if g.status != tc.wantStatus || r.status != tc.wantStatus {
				t.Errorf("%s: status go=%d rust=%d want=%d", tc.name, g.status, r.status, tc.wantStatus)
			}
			if tc.wantCode != "" {
				var ge, re RpcError
				_ = json.Unmarshal(g.body, &ge)
				_ = json.Unmarshal(r.body, &re)
				if ge.Code != tc.wantCode || re.Code != tc.wantCode {
					t.Errorf("%s: code go=%q rust=%q want=%q", tc.name, ge.Code, re.Code, tc.wantCode)
				}
			}
		}

		// Authenticated RPC returns identical protobuf bytes
		authHdr := map[string]string{"Content-Type": "application/x-protobuf", "X-User": "alice"}
		g := doReq(t, client, http.MethodPost, goURL+"/rpc/Secret", authHdr, nil)
		r := doReq(t, client, http.MethodPost, rustURL+"/rpc/Secret", authHdr, nil)
		if g.status != 200 || r.status != 200 || !bytes.Equal(g.body, r.body) {
			t.Fatalf("authed Secret mismatch: go=(%d,%x) rust=(%d,%x)", g.status, g.body, r.status, r.body)
		}
	})

	// 3. Gzip compression parity (payload > 32B so tower-http's SizeAbove(32) compresses)
	t.Run("rpc_gzip", func(t *testing.T) {
		bigStr := strings.Repeat("hello-", 8) // 48B (fits under 64B max body limit, > 32B gzip threshold)
		bigReq, _ := proto.Marshal(wrapperspb.String(bigStr))
		hdr := map[string]string{"Content-Type": "application/x-protobuf", "Accept-Encoding": "gzip"}
		for name, base := range map[string]string{"go": goURL, "rust": rustURL} {
			res := doReq(t, client, http.MethodPost, base+"/rpc/Echo", hdr, bigReq)
			if res.headers.Get("Content-Encoding") != "gzip" {
				t.Errorf("%s missing gzip header", name)
				continue
			}
			gr, err := gzip.NewReader(bytes.NewReader(res.body))
			if err != nil {
				t.Fatalf("%s gzip reader: %v", name, err)
			}
			dec, _ := io.ReadAll(gr)
			_ = gr.Close()
			var sv wrapperspb.StringValue
			_ = proto.Unmarshal(dec, &sv)
			if sv.Value != "echo:"+bigStr {
				t.Errorf("%s decoded = %q, want %q", name, sv.Value, "echo:"+bigStr)
			}
		}
	})

	// 4. Binary preload byte-for-byte parity (in-flight + auth + specificity + query params)
	t.Run("binary_preload_parity", func(t *testing.T) {
		fetchRe := regexp.MustCompile(`fetch\("([^"]+)"`)

		checkFlow := func(path string, headers map[string]string) {
			gHTML := doReq(t, client, http.MethodGet, goURL+path, headers, nil)
			rHTML := doReq(t, client, http.MethodGet, rustURL+path, headers, nil)
			if gHTML.status != 200 || rHTML.status != 200 {
				t.Fatalf("%s HTML status go=%d rust=%d", path, gHTML.status, rHTML.status)
			}
			for _, hdr := range []string{"X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy"} {
				if gHTML.headers.Get(hdr) != rHTML.headers.Get(hdr) {
					t.Errorf("%s header %s mismatch: go=%q rust=%q", path, hdr, gHTML.headers.Get(hdr), rHTML.headers.Get(hdr))
				}
			}

			gm := fetchRe.FindSubmatch(gHTML.body)
			rm := fetchRe.FindSubmatch(rHTML.body)
			if len(gm) != 2 || len(rm) != 2 {
				t.Fatalf("%s missing preload URL: go=%q rust=%q", path, string(gHTML.body), string(rHTML.body))
			}

			gBin := doReq(t, client, http.MethodGet, goURL+string(gm[1]), headers, nil)
			rBin := doReq(t, client, http.MethodGet, rustURL+string(rm[1]), headers, nil)
			if gBin.status != 200 || rBin.status != 200 {
				t.Fatalf("%s preload status go=%d rust=%d", path, gBin.status, rBin.status)
			}
			if !bytes.Equal(gBin.body, rBin.body) {
				t.Fatalf("%s binary preload bytes differ!\ngo:   %x\nrust: %x", path, gBin.body, rBin.body)
			}
		}

		checkFlow("/items/urn:foo:1", map[string]string{"X-User": "bob"})
		checkFlow("/items/about", nil)
		checkFlow("/search?q=hats&page=3", nil)
		checkFlow("/search?q=shoes", nil)
		checkFlow("/search", nil) // missing required ?q -> both return 0 bytes
	})

	// 5. Static files, SEO meta, 404, immutable assets parity
	t.Run("static_seo_404_assets", func(t *testing.T) {
		gRob := doReq(t, client, http.MethodGet, goURL+"/robots.txt", nil, nil)
		rRob := doReq(t, client, http.MethodGet, rustURL+"/robots.txt", nil, nil)
		if gRob.status != 200 || rRob.status != 200 || !bytes.Equal(gRob.body, rRob.body) {
			t.Errorf("robots.txt mismatch")
		}

		gPost := doReq(t, client, http.MethodGet, goURL+"/posts/hello", nil, nil)
		rPost := doReq(t, client, http.MethodGet, rustURL+"/posts/hello", nil, nil)
		if gPost.status != 200 || rPost.status != 200 {
			t.Fatalf("posts status go=%d rust=%d", gPost.status, rPost.status)
		}
		for _, want := range []string{
			`<title>Post: hello</title>`,
			`Read &lt;great&gt; article`,
			`https://cdn.example/og.png`,
			`https://example.com/posts/hello`,
		} {
			if !strings.Contains(string(gPost.body), want) || !strings.Contains(string(rPost.body), want) {
				t.Errorf("SEO HTML missing %q", want)
			}
		}

		g404 := doReq(t, client, http.MethodGet, goURL+"/missing-page", nil, nil)
		r404 := doReq(t, client, http.MethodGet, rustURL+"/missing-page", nil, nil)
		if g404.status != 404 || r404.status != 404 {
			t.Errorf("404 status go=%d rust=%d", g404.status, r404.status)
		}

		gJS := doReq(t, client, http.MethodGet, goURL+"/assets/app.js", nil, nil)
		rJS := doReq(t, client, http.MethodGet, rustURL+"/assets/app.js", nil, nil)
		if gJS.status != 200 || rJS.status != 200 || !bytes.Equal(gJS.body, rJS.body) {
			t.Errorf("asset mismatch")
		}
		if !strings.Contains(gJS.headers.Get("Cache-Control"), "immutable") ||
			!strings.Contains(rJS.headers.Get("Cache-Control"), "immutable") {
			t.Errorf("immutable Cache-Control mismatch: go=%q rust=%q",
				gJS.headers.Get("Cache-Control"), rJS.headers.Get("Cache-Control"))
		}
	})

	fmt.Println("Go <-> Rust wire parity verified byte-for-byte!")
}

// TestGoRustDifferentialFuzz throws 300+ randomized HTTP requests (RPC + preload + HTML)
// at both Go and Rust servers and asserts identical status, error codes, and binary bytes.
func TestGoRustDifferentialFuzz(t *testing.T) {
	pubDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(pubDir, ".vite"), 0755)
	_ = os.MkdirAll(filepath.Join(pubDir, "assets"), 0755)
	_ = os.WriteFile(filepath.Join(pubDir, ".vite", "manifest.json"), []byte(`{"index.html":{"file":"assets/app.js"}}`), 0644)
	_ = os.WriteFile(filepath.Join(pubDir, "assets", "app.js"), []byte(`console.log(1);`), 0644)
	_ = os.WriteFile(filepath.Join(pubDir, "robots.txt"), []byte("ok\n"), 0644)

	goURL := startGoParityServer(t, pubDir)
	rustURL := startRustParityServer(t, pubDir)
	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}

	seed := uint64(42)
	if envSeed := os.Getenv("GAPP_FUZZ_SEED"); envSeed != "" {
		if parsed, err := strconv.ParseUint(envSeed, 10, 64); err == nil {
			seed = parsed
		}
	}
	rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))

	methods := []string{"POST", "POST", "POST", "GET", "PUT", "DELETE", "OPTIONS", "PATCH"}
	rpcPaths := []string{"/rpc/Echo", "/rpc/Secret", "/rpc/GetAbout", "/rpc/Nope", "/rpc/", "/rpc", "/rpc/app.Svc/Echo"}
	contentTypes := []string{"application/x-protobuf", "application/x-protobuf", "application/x-protobuf; charset=utf-8", "text/plain", "application/json", ""}
	secFetchSites := []string{"", "same-origin", "none", "cross-site", "same-site"}
	users := []string{"", "alice", "bob"}
	sampleStrings := []string{"", "hi", "urn:item:42", "<script>x</script>", "a/b?c=1&d=2", "日本語🚀", "hello world+plus", strings.Repeat("a", 40)}

	// 1. 400 randomized RPC requests
	for i := range 400 {
		m := methods[rng.IntN(len(methods))]
		p := rpcPaths[rng.IntN(len(rpcPaths))]
		ct := contentTypes[rng.IntN(len(contentTypes))]
		sfs := secFetchSites[rng.IntN(len(secFetchSites))]
		user := users[rng.IntN(len(users))]

		hdrs := map[string]string{}
		if ct != "" {
			hdrs["Content-Type"] = ct
		}
		if sfs != "" {
			hdrs["Sec-Fetch-Site"] = sfs
		}
		if user != "" {
			hdrs["X-User"] = user
		}
		if p == "/rpc" && rng.IntN(2) == 0 {
			hdrs["X-Rpc-Method"] = []string{"Echo", "Secret", "Nope", ""}[rng.IntN(4)]
		}

		var body []byte
		switch rng.IntN(5) {
		case 0:
			body = nil
		case 1, 2:
			body, _ = proto.Marshal(wrapperspb.String(sampleStrings[rng.IntN(len(sampleStrings))]))
		case 3:
			// Genuine malformed protobuf frames (truncated varint, overlong length prefix, invalid wire type 6/7)
			malformed := [][]byte{
				{0x80},
				{0x0a, 0x7f, 'a', 'b'},
				{0x0e},
				{0x0f},
				{0x0a, 0xff, 0xff, 0xff, 0xff, 0x0f},
				{0x0a, 0x02, 0xff, 0xfe}, // invalid UTF-8 in proto3 string
			}
			body = malformed[rng.IntN(len(malformed))]
		case 4:
			// Exact boundary sizes around 64B max body limit using valid StringValue payloads
			// StringValue encoding of n 'x' bytes is 2 + n bytes (for n < 128)
			strLen := []int{60, 61, 62, 63, 90}[rng.IntN(5)] // total bytes: 62, 63, 64, 65, 92
			body, _ = proto.Marshal(wrapperspb.String(strings.Repeat("x", strLen)))
		}

		g := doReq(t, client, m, goURL+p, hdrs, body)
		r := doReq(t, client, m, rustURL+p, hdrs, body)

		if g.status != r.status {
			t.Fatalf("rpc fuzz #%d (%s %s ct=%q sfs=%q user=%q bodyLen=%d): status go=%d rust=%d\ngo=%q\nrust=%q",
				i, m, p, ct, sfs, user, len(body), g.status, r.status, g.body, r.body)
		}
		if g.status == http.StatusOK {
			if !bytes.Equal(g.body, r.body) {
				t.Fatalf("rpc fuzz #%d (%s %s): 200 body mismatch go=%x rust=%x", i, m, p, g.body, r.body)
			}
		} else if strings.Contains(g.headers.Get("Content-Type"), "application/json") && len(g.body) > 0 {
			var ge, re RpcError
			_ = json.Unmarshal(g.body, &ge)
			_ = json.Unmarshal(r.body, &re)
			if ge.Code != re.Code {
				t.Fatalf("rpc fuzz #%d (%s %s): error code go=%q rust=%q", i, m, p, ge.Code, re.Code)
			}
		}
	}

	// 2. 120 randomized preload & HTML route requests
	slugs := []string{"123", "urn:foo:1", "hello-world", "a%20b", "about", "x<script>y", "caf%C3%A9"}
	pages := []string{"", "0", "1", "42", "-5", "notanint"}
	for i := range 120 {
		var routePath string
		switch rng.IntN(5) {
		case 0:
			routePath = "/items/" + slugs[rng.IntN(len(slugs))]
		case 1:
			q := url.QueryEscape(sampleStrings[rng.IntN(len(sampleStrings))])
			pg := pages[rng.IntN(len(pages))]
			if pg != "" {
				routePath = "/search?q=" + q + "&page=" + url.QueryEscape(pg)
			} else {
				routePath = "/search?q=" + q
			}
		case 2:
			routePath = "/posts/" + url.PathEscape(slugs[rng.IntN(len(slugs))])
		case 3:
			routePath = "/" + slugs[rng.IntN(len(slugs))] + "/unknown"
		case 4:
			routePath = "/robots.txt"
		}
		if rng.IntN(3) == 0 && !strings.Contains(routePath, "?") && routePath != "/robots.txt" {
			routePath += "/"
		}

		hdrs := map[string]string{}
		if user := users[rng.IntN(len(users))]; user != "" {
			hdrs["X-User"] = user
		}

		gHTML := doReq(t, client, http.MethodGet, goURL+routePath, hdrs, nil)
		rHTML := doReq(t, client, http.MethodGet, rustURL+routePath, hdrs, nil)
		if gHTML.status != rHTML.status {
			t.Fatalf("route fuzz #%d (%s): HTML status go=%d rust=%d", i, routePath, gHTML.status, rHTML.status)
		}

		// Differential check direct /__preload?path=...
		preURL := "/__preload?path=" + url.QueryEscape(routePath)
		gPre := doReq(t, client, http.MethodGet, goURL+preURL, hdrs, nil)
		rPre := doReq(t, client, http.MethodGet, rustURL+preURL, hdrs, nil)
		if gPre.status != rPre.status || !bytes.Equal(gPre.body, rPre.body) {
			t.Fatalf("preload fuzz #%d (%s): go=(%d,%x) rust=(%d,%x)", i, routePath, gPre.status, gPre.body, rPre.status, rPre.body)
		}
	}
}

// TestGoRustMetamorphicInvariants checks algebraic/metamorphic properties across both Go and Rust.
func TestGoRustMetamorphicInvariants(t *testing.T) {
	pubDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(pubDir, ".vite"), 0755)
	_ = os.MkdirAll(filepath.Join(pubDir, "assets"), 0755)
	_ = os.WriteFile(filepath.Join(pubDir, ".vite", "manifest.json"), []byte(`{"index.html":{"file":"assets/app.js"}}`), 0644)
	_ = os.WriteFile(filepath.Join(pubDir, "assets", "app.js"), []byte(`console.log(1);`), 0644)

	servers := map[string]string{
		"go":   startGoParityServer(t, pubDir),
		"rust": startRustParityServer(t, pubDir),
	}
	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	fetchRe := regexp.MustCompile(`fetch\("([^"]+)"`)

	for name, base := range servers {
		t.Run(name, func(t *testing.T) {
			// M1: Path canonicalization (/items/x == /items/x/)
			a := doReq(t, client, http.MethodGet, base+"/__preload?path="+url.QueryEscape("/items/abc"), map[string]string{"X-User": "u"}, nil)
			b := doReq(t, client, http.MethodGet, base+"/__preload?path="+url.QueryEscape("/items/abc/"), map[string]string{"X-User": "u"}, nil)
			if !bytes.Equal(a.body, b.body) || len(a.body) == 0 {
				t.Errorf("M1 canonicalization failed: %x vs %x", a.body, b.body)
			}

			// M2: Path RPC == Header RPC
			payload, _ := proto.Marshal(wrapperspb.String("metamorphic-payload-value-1234567890"))
			pRes := doReq(t, client, http.MethodPost, base+"/rpc/Echo", map[string]string{"Content-Type": "application/x-protobuf"}, payload)
			hRes := doReq(t, client, http.MethodPost, base+"/rpc", map[string]string{"Content-Type": "application/x-protobuf", "X-Rpc-Method": "Echo"}, payload)
			if pRes.status != hRes.status || !bytes.Equal(pRes.body, hRes.body) {
				t.Errorf("M2 path vs header RPC failed")
			}

			// M3: In-flight preload (GET / -> GET /__preload?id=...) == Direct fallback (GET /__preload?path=...)
			html := doReq(t, client, http.MethodGet, base+"/search?q=boots&page=5", nil, nil)
			m := fetchRe.FindSubmatch(html.body)
			if len(m) != 2 {
				t.Fatalf("M3 missing preload URL")
			}
			inflight := doReq(t, client, http.MethodGet, base+string(m[1]), nil, nil)
			direct := doReq(t, client, http.MethodGet, base+"/__preload?path="+url.QueryEscape("/search?q=boots&page=5"), nil, nil)
			if !bytes.Equal(inflight.body, direct.body) || len(inflight.body) == 0 {
				t.Errorf("M3 in-flight vs fallback mismatch: %x vs %x", inflight.body, direct.body)
			}

			// M4: Query param order invariance (?q=boots&page=5 == ?page=5&q=boots)
			reordered := doReq(t, client, http.MethodGet, base+"/__preload?path="+url.QueryEscape("/search?page=5&q=boots"), nil, nil)
			if !bytes.Equal(direct.body, reordered.body) {
				t.Errorf("M4 query order invariance failed")
			}

			// M5: Gzip transparency (gunzip(gzipped) == raw)
			gzRes := doReq(t, client, http.MethodPost, base+"/rpc/Echo", map[string]string{
				"Content-Type":    "application/x-protobuf",
				"Accept-Encoding": "gzip",
			}, payload)
			if gzRes.headers.Get("Content-Encoding") != "gzip" {
				t.Fatalf("M5 expected gzip response")
			}
			gr, err := gzip.NewReader(bytes.NewReader(gzRes.body))
			if err != nil {
				t.Fatalf("M5 gzip reader: %v", err)
			}
			gunzipped, _ := io.ReadAll(gr)
			_ = gr.Close()
			if !bytes.Equal(gunzipped, pRes.body) {
				t.Errorf("M5 gzip transparency failed")
			}
		})
	}

	// M6: Route registration permutation invariance (20 random shuffles produce identical route matches)
	t.Run("route_permutation_invariance", func(t *testing.T) {
		baseRoutes := []RouteSpec{
			{Pattern: "/"},
			{Pattern: "/users"},
			{Pattern: "/users/settings"},
			{Pattern: "/users/:id"},
			{Pattern: "/users/:id?"},
			{Pattern: "/users/:id/posts"},
			{Pattern: "/users/:id/:tab?"},
			{Pattern: "/:slug?"},
		}
		probes := []string{"/", "/users", "/users/settings", "/users/42", "/users/42/posts", "/users/42/likes", "/about", "/a/b/c"}

		refEngine := NewPreloadEngine(PreloadEngineConfig{Routes: baseRoutes})
		refMatches := make([]string, len(probes))
		for i, p := range probes {
			if r, _ := matchCompiledRoutes(refEngine.routes, p); r != nil {
				refMatches[i] = r.spec.Pattern
			}
		}

		rng := rand.New(rand.NewPCG(7, 11))
		for iter := range 20 {
			perm := slices.Clone(baseRoutes)
			rng.Shuffle(len(perm), func(i, j int) { perm[i], perm[j] = perm[j], perm[i] })
			eng := NewPreloadEngine(PreloadEngineConfig{Routes: perm})
			for i, p := range probes {
				got := ""
				if r, _ := matchCompiledRoutes(eng.routes, p); r != nil {
					got = r.spec.Pattern
				}
				if got != refMatches[i] {
					t.Fatalf("M6 perm #%d path %q matched %q, want %q", iter, p, got, refMatches[i])
				}
			}
		}
	})
}

type traceStep struct {
	Name        string            `json:"name"`
	Action      string            `json:"action"` // "http", "rpc", "page_preload"
	HTTPMethod  string            `json:"http_method,omitempty"`
	Path        string            `json:"path,omitempty"`
	RPCMethod   string            `json:"rpc_method,omitempty"`
	UseHeader   bool              `json:"use_header,omitempty"`
	User        string            `json:"user,omitempty"`
	Gzip        bool              `json:"gzip,omitempty"`
	StringBody  string            `json:"string_body,omitempty"`
	RawBody     string            `json:"raw_body,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	ReplayToken bool              `json:"replay_token,omitempty"`
}

type stepTranscript struct {
	Name       string
	Status     int
	Headers    map[string]string
	Body       []byte
	PreloadBin []byte
	ReplayBin  []byte
}

var (
	preloadIDRe = regexp.MustCompile(`id=[0-9a-f]{32}`)
	traceFetch  = regexp.MustCompile(`fetch\("([^"]+)"`)
)

var contractHeaders = []string{
	"Content-Type",
	"Cache-Control",
	"X-Content-Type-Options",
	"X-Frame-Options",
	"Referrer-Policy",
	"Access-Control-Allow-Origin",
}

func captureHeaders(h http.Header) map[string]string {
	out := make(map[string]string, len(contractHeaders))
	for _, k := range contractHeaders {
		if v := h.Get(k); v != "" {
			out[k] = v
		}
	}
	return out
}

func replayStep(t *testing.T, client *http.Client, baseURL string, step traceStep) stepTranscript {
	t.Helper()
	tr := stepTranscript{Name: step.Name}

	switch step.Action {
	case "http":
		hdrs := make(map[string]string, len(step.Headers)+1)
		for k, v := range step.Headers {
			hdrs[k] = v
		}
		if step.User != "" {
			hdrs["X-User"] = step.User
		}
		res := doReq(t, client, step.HTTPMethod, baseURL+step.Path, hdrs, []byte(step.RawBody))
		tr.Status = res.status
		tr.Headers = captureHeaders(res.headers)
		tr.Body = preloadIDRe.ReplaceAll(res.body, []byte("id=<TOKEN>"))

	case "rpc":
		hdrs := map[string]string{"Content-Type": "application/x-protobuf"}
		if step.User != "" {
			hdrs["X-User"] = step.User
		}
		if step.Gzip {
			hdrs["Accept-Encoding"] = "gzip"
		}
		path := "/rpc/" + step.RPCMethod
		if step.UseHeader {
			path = "/rpc"
			hdrs["X-Rpc-Method"] = step.RPCMethod
		}
		var body []byte
		if step.StringBody != "" {
			body, _ = proto.Marshal(wrapperspb.String(step.StringBody))
		}
		res := doReq(t, client, http.MethodPost, baseURL+path, hdrs, body)
		tr.Status = res.status
		tr.Headers = captureHeaders(res.headers)
		if step.Gzip && res.headers.Get("Content-Encoding") == "gzip" {
			gr, err := gzip.NewReader(bytes.NewReader(res.body))
			if err != nil {
				t.Fatalf("%s: gunzip failed: %v", step.Name, err)
			}
			dec, _ := io.ReadAll(gr)
			_ = gr.Close()
			tr.Body = dec
		} else {
			tr.Body = res.body
		}
		// Normalize trailing newline from Go json.Encoder vs serde_json::to_vec on JSON errors
		if strings.Contains(res.headers.Get("Content-Type"), "application/json") {
			tr.Body = bytes.TrimSpace(tr.Body)
		}

	case "page_preload":
		hdrs := map[string]string{}
		if step.User != "" {
			hdrs["X-User"] = step.User
		}
		htmlRes := doReq(t, client, http.MethodGet, baseURL+step.Path, hdrs, nil)
		tr.Status = htmlRes.status
		tr.Headers = captureHeaders(htmlRes.headers)
		tr.Body = preloadIDRe.ReplaceAll(htmlRes.body, []byte("id=<TOKEN>"))

		if m := traceFetch.FindSubmatch(htmlRes.body); len(m) == 2 {
			preURL := string(m[1])
			preRes := doReq(t, client, http.MethodGet, baseURL+preURL, hdrs, nil)
			if preRes.status != http.StatusOK {
				t.Fatalf("%s: preload status = %d", step.Name, preRes.status)
			}
			tr.PreloadBin = preRes.body
			if step.ReplayToken {
				// Replaying the consumed single-use id must fall back to ?path= identically
				replayRes := doReq(t, client, http.MethodGet, baseURL+preURL, hdrs, nil)
				if replayRes.status != http.StatusOK {
					t.Fatalf("%s: replay preload status = %d", step.Name, replayRes.status)
				}
				tr.ReplayBin = replayRes.body
			}
		}

	default:
		t.Fatalf("unknown trace action %q", step.Action)
	}

	return tr
}

func compareTranscripts(t *testing.T, idx int, g, r stepTranscript) {
	t.Helper()
	if g.Status != r.Status {
		t.Fatalf("step #%d (%s): status go=%d rust=%d", idx, g.Name, g.Status, r.Status)
	}
	for _, k := range contractHeaders {
		gv, rv := g.Headers[k], r.Headers[k]
		if k == "Content-Type" {
			gv, _, _ = strings.Cut(gv, ";")
			rv, _, _ = strings.Cut(rv, ";")
		}
		if gv != rv {
			t.Fatalf("step #%d (%s): header %s mismatch\n  go:   %q\n  rust: %q", idx, g.Name, k, g.Headers[k], r.Headers[k])
		}
	}
	if !bytes.Equal(g.Body, r.Body) {
		t.Fatalf("step #%d (%s): body mismatch\n  go:   %q\n  rust: %q", idx, g.Name, g.Body, r.Body)
	}
	if !bytes.Equal(g.PreloadBin, r.PreloadBin) {
		t.Fatalf("step #%d (%s): preload binary mismatch\n  go:   %x\n  rust: %x", idx, g.Name, g.PreloadBin, r.PreloadBin)
	}
	if !bytes.Equal(g.ReplayBin, r.ReplayBin) {
		t.Fatalf("step #%d (%s): replay preload binary mismatch\n  go:   %x\n  rust: %x", idx, g.Name, g.ReplayBin, r.ReplayBin)
	}
}

// TestGoRustTraceReplay replays conformance/traces.json + an 80-step randomized stateful trace
// against both Go and Rust, asserting byte-for-byte HTML, header, error, and binary parity,
// and verifies @gapp/client hydrates identical store state from both backends' binary preloads.
func TestGoRustTraceReplay(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("conformance", "traces.json"))
	if err != nil {
		t.Fatalf("read conformance/traces.json: %v", err)
	}
	var corpus []traceStep
	if err := json.Unmarshal(raw, &corpus); err != nil {
		t.Fatalf("parse conformance/traces.json: %v", err)
	}

	pubDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(pubDir, ".vite"), 0755)
	_ = os.MkdirAll(filepath.Join(pubDir, "assets"), 0755)
	_ = os.WriteFile(filepath.Join(pubDir, ".vite", "manifest.json"), []byte(`{"index.html":{"file":"assets/app.js"}}`), 0644)
	_ = os.WriteFile(filepath.Join(pubDir, "assets", "app.js"), []byte(`console.log("parity");`), 0644)
	_ = os.WriteFile(filepath.Join(pubDir, "robots.txt"), []byte("User-agent: *\nAllow: /\n"), 0644)

	goURL := startGoParityServer(t, pubDir)
	rustURL := startRustParityServer(t, pubDir)
	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}

	// 1. Replay committed conformance corpus
	var lastGoPreload, lastRustPreload []byte
	for i, step := range corpus {
		gt := replayStep(t, client, goURL, step)
		rt := replayStep(t, client, rustURL, step)
		compareTranscripts(t, i, gt, rt)
		if step.Name == "home_preload_and_token_replay" {
			lastGoPreload = gt.PreloadBin
			lastRustPreload = rt.PreloadBin
		}
	}

	// 2. Replay 80-step deterministic randomized stateful trace
	rng := rand.New(rand.NewPCG(2026, 777))
	users := []string{"", "alice", "bob"}
	words := []string{"alpha", "beta", "gamma", "urn:x:1", "hello"}
	for i := range 80 {
		var step traceStep
		switch rng.IntN(5) {
		case 0:
			step = traceStep{Name: fmt.Sprintf("rand_%d_add", i), Action: "rpc", RPCMethod: "AddNote", User: users[rng.IntN(len(users))], StringBody: words[rng.IntN(len(words))]}
		case 1:
			step = traceStep{Name: fmt.Sprintf("rand_%d_list", i), Action: "rpc", RPCMethod: "ListNotes"}
		case 2:
			step = traceStep{Name: fmt.Sprintf("rand_%d_home", i), Action: "page_preload", Path: "/"}
		case 3:
			step = traceStep{Name: fmt.Sprintf("rand_%d_item", i), Action: "page_preload", Path: "/items/" + words[rng.IntN(len(words))], User: users[rng.IntN(len(users))]}
		case 4:
			step = traceStep{Name: fmt.Sprintf("rand_%d_search", i), Action: "page_preload", Path: fmt.Sprintf("/search?q=%s&page=%d", words[rng.IntN(len(words))], rng.IntN(10))}
		}
		gt := replayStep(t, client, goURL, step)
		rt := replayStep(t, client, rustURL, step)
		compareTranscripts(t, len(corpus)+i, gt, rt)
	}

	// 3. End-to-end client replay: feed Go & Rust binary preloads into @gapp/client StoreRegistry
	if _, err := os.Stat(filepath.Join("client", "dist", "index.js")); err == nil {
		if _, err := exec.LookPath("node"); err == nil {
			script := `
import assert from "node:assert/strict";
import { Store, StoreRegistry, decodeAllPreloaded } from "./client/dist/index.js";

function decodeStringValue(bytes) {
  if (bytes.length >= 2 && bytes[0] === 0x0a) {
    return { value: Buffer.from(bytes.subarray(2, 2 + bytes[1])).toString("utf8") };
  }
  return { value: "" };
}

async function hydrateFromBase64(b64) {
  const raw = Buffer.from(b64, "base64");
  const ab = raw.buffer.slice(raw.byteOffset, raw.byteOffset + raw.byteLength);
  globalThis.window = { __PRELOAD__: Promise.resolve(ab) };
  class NoteStore extends Store {
    reduceRpc(state, ev) {
      if (ev.method === "ListNotes" && ev.result.ok) return { notes: ev.result.value.value };
      return state;
    }
  }
  const reg = new StoreRegistry();
  const store = reg.register(new NoteStore({ notes: "" }));
  const decoded = await decodeAllPreloaded({ ListNotes: decodeStringValue }, { ListNotes: decodeStringValue });
  reg.hydrate(decoded);
  return store.getState();
}

const goState = await hydrateFromBase64(process.argv[1]);
const rustState = await hydrateFromBase64(process.argv[2]);
assert.deepEqual(goState, { notes: "alice:first|bob:second" });
assert.deepEqual(rustState, goState);
`
			cmd := exec.Command(
				"node", "--input-type=module", "-e", script,
				base64.StdEncoding.EncodeToString(lastGoPreload),
				base64.StdEncoding.EncodeToString(lastRustPreload),
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("client replay failed: %v\n%s", err, out)
			}
		}
	}

	// 4. End-to-end Swift client parity against BOTH live Go & Rust servers (when swift is installed)
	if _, err := exec.LookPath("swift"); err == nil {
		for name, srvURL := range map[string]string{"go": goURL, "rust": rustURL} {
			cmd := exec.Command("swift", "test", "--filter", "testLiveServerParity")
			cmd.Env = append(os.Environ(), "GAPP_TEST_SERVER_URL="+srvURL)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("Swift GappClient parity against %s server failed: %v\n%s", name, err, out)
			}
		}
	}
}
