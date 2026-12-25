package gapp

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
)

const (
	preloadTTL            = 10 * time.Second
	defaultPreloadTimeout = 2 * time.Second
	maxPendingPreloads    = 4096
	defaultHTMLShell      = `<!doctype html><html lang="en"><head><meta charset="UTF-8" /><meta name="viewport" content="width=device-width, initial-scale=1.0" /></head><body><div id="root"></div></body></html>`
)

var (
	hdrContentTypeHTML = []string{"text/html; charset=utf-8"}
	hdrNoCacheHTML     = []string{"no-cache, no-store, must-revalidate"}
	hdrNoStore         = []string{"no-store"}
	hdrNoSniff         = []string{"nosniff"}
	hdrFrameDeny       = []string{"DENY"}
	hdrReferrerPolicy  = []string{"strict-origin-when-cross-origin"}
)

type preloadedEntry struct {
	method  string
	req     []byte
	resp    []byte
	cookies []string
}

type pendingPreload struct {
	done      chan struct{}
	data      []byte
	cookies   []string
	createdAt time.Time
}

type compiledSegment struct {
	raw      string
	name     string
	dynamic  bool
	optional bool
}

type compiledRoute struct {
	spec              RouteSpec
	segments          []compiledSegment
	hasParams         bool
	inlineRpcs        []RpcSpec
	parallelRpcs      []RpcSpec
	parallelMethodsJS []byte
}

// RouteSpec defines preload configuration for a route pattern.
type RouteSpec struct {
	Pattern string
	Rpcs    []RpcSpec
}

// RpcSpec defines an RPC to preload with optional parameter mappings (e.g. {"id": ":id", "q": "?q"}).
// Setting Inline=true embeds the response synchronously in HTML <head> (intended for tiny RPCs like GetMe);
// Inline=false (default) executes in parallel via /__preload.
type RpcSpec struct {
	Method string
	Params map[string]string
	Inline bool
}

// PageMeta sets per-route HTML <head> metadata for SEO and social link previews.
type PageMeta struct {
	Title       string
	Description string
	OGImage     string
	Canonical   string
}

// PreloadEngineConfig configures a PreloadEngine.
type PreloadEngineConfig struct {
	Routes         []RouteSpec
	GlobalRpcs     []RpcSpec // app-wide RPCs preloaded on every matched route (e.g. inline GetMe)
	Dispatcher     *Dispatcher
	BuildRequest   func(method string, params map[string]string) (proto.Message, error)
	HeadFunc       func(r *http.Request, pattern string, params map[string]string) PageMeta
	HtmlPath       string        // built index.html template (defaults to "<PublicDir>/index.html")
	PublicDir      string        // root static dir for favicon.ico, robots.txt, etc. (defaults to "public")
	SkipPrefixes   []string      // extra path prefixes excluded from SPA HTML fallback
	AllowedMethods []string      // optional allowlist of read-only RPC methods permitted during preload
	PreloadTimeout time.Duration // max execution time per preload batch (defaults to 2s)
}

// PreloadEngine handles route-based binary RPC preloading and early-flushed HTML serving.
type PreloadEngine struct {
	routes          []compiledRoute
	globalInline    []RpcSpec
	globalParallel  []RpcSpec
	globalMethodsJS []byte
	dispatcher      *Dispatcher
	buildRequest    func(method string, params map[string]string) (proto.Message, error)
	headFunc        func(r *http.Request, pattern string, params map[string]string) PageMeta
	skipPrefixes    []string
	allowedMethods  map[string]struct{}
	preloadTimeout  time.Duration
	headPrefix      []byte
	headSuffix      []byte
	staticHTML      []byte
	staticFiles     map[string]string // "/favicon.ico" -> "public/favicon.ico"

	mu      sync.Mutex
	pending map[string]*pendingPreload
}

// NewPreloadEngine creates a PreloadEngine from a built index.html template, root static files, and sorted routes.
func NewPreloadEngine(config PreloadEngineConfig) *PreloadEngine {
	publicDir := config.PublicDir
	if publicDir == "" {
		publicDir = "public"
	}
	htmlPath := config.HtmlPath
	if htmlPath == "" {
		htmlPath = filepath.Join(publicDir, "index.html")
	}

	var allowed map[string]struct{}
	if len(config.AllowedMethods) > 0 {
		allowed = make(map[string]struct{}, len(config.AllowedMethods))
		for _, m := range config.AllowedMethods {
			allowed[m] = struct{}{}
		}
	}

	raw, err := os.ReadFile(htmlPath)
	if err != nil || len(raw) == 0 {
		raw = []byte(defaultHTMLShell)
	}
	prefix, suffix := splitHTMLTemplate(raw)
	staticHTML := make([]byte, len(prefix)+len(suffix))
	copy(staticHTML, prefix)
	copy(staticHTML[len(prefix):], suffix)

	var globalInline, globalParallel []RpcSpec
	for _, spec := range config.GlobalRpcs {
		if allowed != nil {
			if _, ok := allowed[spec.Method]; !ok {
				continue
			}
		}
		if spec.Inline {
			globalInline = append(globalInline, spec)
		} else {
			globalParallel = append(globalParallel, spec)
		}
	}

	preloadTimeout := config.PreloadTimeout
	if preloadTimeout <= 0 {
		preloadTimeout = defaultPreloadTimeout
	}

	sorted := slices.Clone(config.Routes)
	slices.SortFunc(sorted, compareRouteSpec)
	compiled := make([]compiledRoute, len(sorted))
	for i, spec := range sorted {
		compiled[i] = compileRoute(spec, globalInline, globalParallel, allowed)
	}

	return &PreloadEngine{
		routes:          compiled,
		globalInline:    globalInline,
		globalParallel:  globalParallel,
		globalMethodsJS: buildPreloadMethodsJS(globalParallel),
		dispatcher:      config.Dispatcher,
		buildRequest:    config.BuildRequest,
		headFunc:        config.HeadFunc,
		skipPrefixes:    slices.Clone(config.SkipPrefixes),
		allowedMethods:  allowed,
		preloadTimeout:  preloadTimeout,
		headPrefix:      prefix,
		headSuffix:      suffix,
		staticHTML:      staticHTML,
		staticFiles:     indexRootStaticFiles(publicDir),
		pending:         make(map[string]*pendingPreload),
	}
}

func splitHTMLTemplate(raw []byte) (prefix, suffix []byte) {
	lower := strings.ToLower(string(raw))
	if idx := strings.Index(lower, "</head>"); idx != -1 {
		return raw[:idx], raw[idx:]
	}
	return raw, nil
}

func indexRootStaticFiles(publicDir string) map[string]string {
	entries, err := os.ReadDir(publicDir)
	if err != nil {
		return nil
	}
	files := make(map[string]string)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || strings.HasPrefix(name, ".") || name == "index.html" {
			continue
		}
		files["/"+name] = filepath.Join(publicDir, name)
	}
	if len(files) == 0 {
		return nil
	}
	return files
}

func compileRoute(spec RouteSpec, globalInline, globalParallel []RpcSpec, allowed map[string]struct{}) compiledRoute {
	parts := splitPattern(spec.Pattern)
	segs := make([]compiledSegment, len(parts))
	hasParams := false
	for i, p := range parts {
		if strings.HasPrefix(p, ":") {
			hasParams = true
			opt := strings.HasSuffix(p, "?")
			name := strings.TrimSuffix(p[1:], "?")
			segs[i] = compiledSegment{raw: p, name: name, dynamic: true, optional: opt}
		} else {
			segs[i] = compiledSegment{raw: p}
		}
	}
	inlineRpcs := slices.Clone(globalInline)
	parallelRpcs := slices.Clone(globalParallel)
	for _, r := range spec.Rpcs {
		if allowed != nil {
			if _, ok := allowed[r.Method]; !ok {
				continue
			}
		}
		if r.Inline {
			inlineRpcs = append(inlineRpcs, r)
		} else {
			parallelRpcs = append(parallelRpcs, r)
		}
	}
	return compiledRoute{
		spec:              spec,
		segments:          segs,
		hasParams:         hasParams,
		inlineRpcs:        inlineRpcs,
		parallelRpcs:      parallelRpcs,
		parallelMethodsJS: buildPreloadMethodsJS(parallelRpcs),
	}
}

func buildPreloadMethodsJS(specs []RpcSpec) []byte {
	if len(specs) == 0 {
		return nil
	}
	methods := make([]string, 0, len(specs))
	seen := make(map[string]struct{}, len(specs))
	for _, s := range specs {
		if _, dup := seen[s.Method]; dup {
			continue
		}
		seen[s.Method] = struct{}{}
		methods = append(methods, s.Method)
	}
	// json.Marshal escapes '<', '>', '&' as \u003c/\u003e/\u0026 so </script> cannot break out.
	raw, err := json.Marshal(methods)
	if err != nil {
		return nil
	}
	out := make([]byte, 0, len("window.__PRELOAD_METHODS__=")+len(raw)+1)
	out = append(out, "window.__PRELOAD_METHODS__="...)
	out = append(out, raw...)
	out = append(out, ';')
	return out
}

func appendPageMeta(dst []byte, prefix []byte, meta PageMeta) []byte {
	if meta.Title != "" {
		lower := strings.ToLower(string(prefix))
		if s := strings.Index(lower, "<title>"); s != -1 {
			if e := strings.Index(lower[s:], "</title>"); e != -1 {
				dst = append(dst, prefix[:s]...)
				dst = append(dst, `<title>`...)
				dst = append(dst, html.EscapeString(meta.Title)...)
				dst = append(dst, `</title>`...)
				dst = append(dst, prefix[s+e+len("</title>"):]...)
			} else {
				dst = append(dst, prefix...)
			}
		} else {
			dst = append(dst, prefix...)
			dst = append(dst, `<title>`...)
			dst = append(dst, html.EscapeString(meta.Title)...)
			dst = append(dst, `</title>`...)
		}
		dst = append(dst, `<meta property="og:title" content="`...)
		dst = append(dst, html.EscapeString(meta.Title)...)
		dst = append(dst, `">`...)
	} else {
		dst = append(dst, prefix...)
	}

	if meta.Description != "" {
		desc := html.EscapeString(meta.Description)
		dst = append(dst, `<meta name="description" content="`...)
		dst = append(dst, desc...)
		dst = append(dst, `"><meta property="og:description" content="`...)
		dst = append(dst, desc...)
		dst = append(dst, `">`...)
	}
	if meta.OGImage != "" {
		dst = append(dst, `<meta property="og:image" content="`...)
		dst = append(dst, html.EscapeString(meta.OGImage)...)
		dst = append(dst, `">`...)
	}
	if meta.Canonical != "" {
		dst = append(dst, `<link rel="canonical" href="`...)
		dst = append(dst, html.EscapeString(meta.Canonical)...)
		dst = append(dst, `">`...)
	}
	return dst
}

// ServeHTML serves root public files (favicon.ico, robots.txt) or flushes the HTML shell with in-flight binary preloads.
func (p *PreloadEngine) ServeHTML(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/assets/") ||
		strings.HasPrefix(r.URL.Path, "/rpc") ||
		strings.HasPrefix(r.URL.Path, "/__preload") {
		http.NotFound(w, r)
		return
	}
	for _, pref := range p.skipPrefixes {
		if strings.HasPrefix(r.URL.Path, pref) {
			http.NotFound(w, r)
			return
		}
	}

	if len(p.staticFiles) > 0 {
		if fp, ok := p.staticFiles[r.URL.Path]; ok {
			w.Header()["X-Content-Type-Options"] = hdrNoSniff
			http.ServeFile(w, r, fp)
			return
		}
	}

	h := w.Header()
	h["Content-Type"] = hdrContentTypeHTML
	h["Cache-Control"] = hdrNoCacheHTML
	h["X-Content-Type-Options"] = hdrNoSniff
	h["X-Frame-Options"] = hdrFrameDeny
	h["Referrer-Policy"] = hdrReferrerPolicy

	route, routeParams := matchCompiledRoutes(p.routes, r.URL.Path)
	status := http.StatusOK
	if len(p.routes) > 0 && route == nil {
		status = http.StatusNotFound
	}

	var inlineSpecs, parallelSpecs []RpcSpec
	var parallelMethodsJS []byte
	if p.dispatcher != nil {
		if route != nil {
			inlineSpecs = route.inlineRpcs
			parallelSpecs = route.parallelRpcs
			parallelMethodsJS = route.parallelMethodsJS
		} else if len(p.routes) == 0 {
			inlineSpecs = p.globalInline
			parallelSpecs = p.globalParallel
			parallelMethodsJS = p.globalMethodsJS
		}
	}

	if len(inlineSpecs) == 0 && len(parallelSpecs) == 0 && p.headFunc == nil {
		if status != http.StatusOK {
			w.WriteHeader(status)
		}
		_, _ = w.Write(p.staticHTML)
		return
	}

	rawQuery := r.URL.RawQuery
	var preloadID string
	if len(parallelSpecs) > 0 {
		// Start parallel background RPCs BEFORE awaiting inline RPCs so both overlap!
		preloadID = p.startBackgroundPreload(r, parallelSpecs, routeParams, rawQuery)
	}

	var inlineB64 string
	var inlineCookies []string
	if len(inlineSpecs) > 0 {
		inCtx, cancel := context.WithTimeout(r.Context(), p.preloadTimeout)
		inlineBp := getBuf(0)
		inlineData, cookies := p.executeSpecsBytes(r.WithContext(inCtx), inlineSpecs, routeParams, rawQuery, *inlineBp)
		cancel()
		*inlineBp = inlineData
		inlineCookies = cookies
		if len(inlineData) > 0 {
			inlineB64 = base64.StdEncoding.EncodeToString(inlineData)
		}
		putBuf(inlineBp)
	}

	for _, c := range inlineCookies {
		h.Add("Set-Cookie", c)
	}

	if len(parallelSpecs) == 0 && p.headFunc == nil && inlineB64 == "" {
		if status != http.StatusOK {
			w.WriteHeader(status)
		}
		_, _ = w.Write(p.staticHTML)
		return
	}

	bp := getBuf(len(p.headPrefix) + len(p.headSuffix) + len(inlineB64) + len(parallelMethodsJS) + 256)
	buf := *bp
	if p.headFunc != nil {
		pattern := ""
		if route != nil {
			pattern = route.spec.Pattern
		}
		meta := p.headFunc(r, pattern, routeParams)
		buf = appendPageMeta(buf, p.headPrefix, meta)
	} else {
		buf = append(buf, p.headPrefix...)
	}

	if inlineB64 != "" {
		buf = append(buf, `<script>window.__PRELOAD_INLINE__="`...)
		buf = append(buf, inlineB64...)
		buf = append(buf, `";</script>`...)
	}

	if len(parallelSpecs) > 0 {
		fullPath := r.URL.Path
		if rawQuery != "" {
			fullPath = r.URL.Path + "?" + rawQuery
		}
		escapedPath := url.QueryEscape(fullPath)

		buf = append(buf, `<script>`...)
		buf = append(buf, parallelMethodsJS...)
		buf = append(buf, `window.__PRELOAD__=fetch("/__preload?`...)
		if preloadID != "" {
			buf = append(buf, `id=`...)
			buf = append(buf, preloadID...)
			buf = append(buf, `&path=`...)
		} else {
			buf = append(buf, `path=`...)
		}
		buf = append(buf, escapedPath...)
		buf = append(buf, `",{credentials:"same-origin"}).then(function(r){return r.ok?r.arrayBuffer():null});</script>`...)
	}

	buf = append(buf, p.headSuffix...)
	*bp = buf
	if status != http.StatusOK {
		w.WriteHeader(status)
	}
	_, _ = w.Write(buf)
	putBuf(bp)
}

func (p *PreloadEngine) startBackgroundPreload(r *http.Request, specs []RpcSpec, routeParams map[string]string, rawQuery string) string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return ""
	}
	var hexBuf [32]byte
	hex.Encode(hexBuf[:], raw[:])
	id := string(hexBuf[:])

	now := time.Now()
	entry := &pendingPreload{done: make(chan struct{}), createdAt: now}

	p.mu.Lock()
	if len(p.pending) >= 64 {
		for k, v := range p.pending {
			if now.Sub(v.createdAt) > preloadTTL {
				delete(p.pending, k)
			}
		}
	}
	if len(p.pending) >= maxPendingPreloads {
		p.mu.Unlock()
		return ""
	}
	p.pending[id] = entry
	p.mu.Unlock()

	bgCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), p.preloadTimeout)
	bgReq := r.Clone(bgCtx)

	go func() {
		defer cancel()
		defer close(entry.done)
		entry.data, entry.cookies = p.executeSpecsBytes(bgReq, specs, routeParams, rawQuery, nil)
	}()

	return id
}

// HandlePreloadEndpoint serves GET /__preload?id=...&path=... as raw binary length-framed protobufs.
func (p *PreloadEngine) HandlePreloadEndpoint(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	rawQuery := r.URL.RawQuery
	if id, ok := queryParamOK(rawQuery, "id"); ok && id != "" {
		p.mu.Lock()
		entry, ok := p.pending[id]
		if ok {
			delete(p.pending, id)
		}
		p.mu.Unlock()

		if ok {
			select {
			case <-entry.done:
				w.Header()["Content-Type"] = hdrContentTypeProtobuf
				w.Header()["Cache-Control"] = hdrNoStore
				for _, c := range entry.cookies {
					w.Header().Add("Set-Cookie", c)
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(entry.data)
				return
			case <-r.Context().Done():
				return
			}
		}
	}

	w.Header()["Content-Type"] = hdrContentTypeProtobuf
	w.Header()["Cache-Control"] = hdrNoStore

	if p.dispatcher == nil {
		w.WriteHeader(http.StatusOK)
		return
	}

	path, _ := queryParamOK(rawQuery, "path")
	if path == "" {
		path = "/"
	}
	routePath, routeQuery, _ := strings.Cut(path, "?")

	route, routeParams := matchCompiledRoutes(p.routes, routePath)
	var specs []RpcSpec
	if route != nil {
		specs = route.parallelRpcs
	} else if len(p.routes) == 0 {
		specs = p.globalParallel
	}
	if len(specs) == 0 {
		w.WriteHeader(http.StatusOK)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), p.preloadTimeout)
	defer cancel()
	bp := getBuf(0)
	out, cookies := p.executeSpecsBytes(r.WithContext(ctx), specs, routeParams, routeQuery, *bp)
	*bp = out
	for _, c := range cookies {
		w.Header().Add("Set-Cookie", c)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
	putBuf(bp)
}

// executeSpecsBytes runs specs and appends their binary framing directly into dst.
func (p *PreloadEngine) executeSpecsBytes(r *http.Request, rpcs []RpcSpec, routeParams map[string]string, routeQuery string, dst []byte) ([]byte, []string) {
	if len(rpcs) == 1 {
		return p.appendSpec(r, rpcs[0], routeParams, routeQuery, dst)
	}

	slots := make([]preloadedEntry, len(rpcs))
	present := make([]bool, len(rpcs))
	var wg sync.WaitGroup

	for i, spec := range rpcs {
		wg.Add(1)
		go func(idx int, s RpcSpec) {
			defer wg.Done()
			entry, ok := p.runSpec(r, s, routeParams, routeQuery)
			slots[idx] = entry
			present[idx] = ok
		}(i, spec)
	}
	wg.Wait()

	var cookies []string
	for i := range slots {
		if present[i] {
			dst = appendFramedEntry(dst, slots[i].method, slots[i].req, slots[i].resp)
		}
		if len(slots[i].cookies) > 0 {
			cookies = append(cookies, slots[i].cookies...)
		}
	}
	return dst, cookies
}

// appendSpec runs a single RPC and appends its binary frame into dst using pooled buffers.
func (p *PreloadEngine) appendSpec(r *http.Request, spec RpcSpec, routeParams map[string]string, routeQuery string, dst []byte) ([]byte, []string) {
	reqBytes, ok := p.buildSpecRequest(spec, routeParams, routeQuery)
	if !ok {
		return dst, nil
	}

	var cookies []string
	respBp := getBuf(0)
	respBytes, err := p.dispatcher.invokeAppend(r, spec.Method, reqBytes, *respBp, RpcSourcePreload, &cookies)
	if err != nil {
		putBuf(respBp)
		slog.Debug("Preload: RPC failed", "method", spec.Method, "error", err)
		return dst, cookies
	}
	*respBp = respBytes
	dst = appendFramedEntry(dst, spec.Method, reqBytes, respBytes)
	putBuf(respBp)
	return dst, cookies
}

func (p *PreloadEngine) runSpec(r *http.Request, spec RpcSpec, routeParams map[string]string, routeQuery string) (preloadedEntry, bool) {
	reqBytes, ok := p.buildSpecRequest(spec, routeParams, routeQuery)
	if !ok {
		return preloadedEntry{}, false
	}
	var cookies []string
	respBytes, err := p.dispatcher.invokeAppend(r, spec.Method, reqBytes, nil, RpcSourcePreload, &cookies)
	if err != nil {
		slog.Debug("Preload: RPC failed", "method", spec.Method, "error", err)
		return preloadedEntry{cookies: cookies}, false
	}
	return preloadedEntry{method: spec.Method, req: reqBytes, resp: respBytes, cookies: cookies}, true
}

func (p *PreloadEngine) isPreloadAllowed(method string) bool {
	if len(p.allowedMethods) == 0 {
		return true
	}
	_, ok := p.allowedMethods[method]
	return ok
}

func (p *PreloadEngine) buildSpecRequest(spec RpcSpec, routeParams map[string]string, routeQuery string) ([]byte, bool) {
	if !p.isPreloadAllowed(spec.Method) {
		slog.Debug("Preload: method not in AllowedMethods", "method", spec.Method)
		return nil, false
	}
	rpcParams, ok := substituteParams(spec.Params, routeParams, routeQuery)
	if !ok {
		slog.Debug("Preload: skipping unsubstituted params", "method", spec.Method)
		return nil, false
	}
	if len(rpcParams) == 0 {
		return nil, true
	}

	var reqBytes []byte
	var err error
	if p.buildRequest != nil {
		var msg proto.Message
		msg, err = p.buildRequest(spec.Method, rpcParams)
		if err == nil && msg != nil {
			reqBytes, err = proto.Marshal(msg)
		}
	} else {
		reqBytes, err = p.dispatcher.buildRequest(spec.Method, rpcParams)
	}
	if err != nil {
		slog.Debug("Preload: failed building request", "method", spec.Method, "error", err)
		return nil, false
	}
	return reqBytes, true
}

func appendFramedEntry(dst []byte, method string, req, resp []byte) []byte {
	need := 12 + len(method) + len(req) + len(resp)
	if cap(dst)-len(dst) < need {
		grown := make([]byte, len(dst), len(dst)+need)
		copy(grown, dst)
		dst = grown
	}
	dst = binary.BigEndian.AppendUint32(dst, uint32(len(method)))
	dst = append(dst, method...)
	dst = binary.BigEndian.AppendUint32(dst, uint32(len(req)))
	dst = append(dst, req...)
	dst = binary.BigEndian.AppendUint32(dst, uint32(len(resp)))
	dst = append(dst, resp...)
	return dst
}

// queryParamOK extracts a single query value from RawQuery without allocating a map.
func queryParamOK(rawQuery, key string) (string, bool) {
	for rawQuery != "" {
		var part string
		part, rawQuery, _ = strings.Cut(rawQuery, "&")
		k, v, ok := strings.Cut(part, "=")
		if !ok || k != key {
			continue
		}
		if strings.IndexByte(v, '%') == -1 && strings.IndexByte(v, '+') == -1 {
			return v, true
		}
		if unescaped, err := url.QueryUnescape(v); err == nil {
			return unescaped, true
		}
		return v, true
	}
	return "", false
}

func segmentRank(seg string) int {
	if !strings.HasPrefix(seg, ":") {
		return 3
	}
	if strings.HasSuffix(seg, "?") {
		return 1
	}
	return 2
}

func compareRouteSpec(a, b RouteSpec) int {
	aParts := splitPattern(a.Pattern)
	bParts := splitPattern(b.Pattern)
	n := min(len(aParts), len(bParts))
	for i := range n {
		if c := cmp.Compare(segmentRank(bParts[i]), segmentRank(aParts[i])); c != 0 {
			return c
		}
	}
	if c := cmp.Compare(len(aParts), len(bParts)); c != 0 {
		return c
	}
	return cmp.Compare(a.Pattern, b.Pattern)
}

func matchCompiledRoutes(routes []compiledRoute, path string) (*compiledRoute, map[string]string) {
	if idx := strings.IndexAny(path, "?#"); idx != -1 {
		path = path[:idx]
	}
	path = strings.Trim(path, "/")

	for i := range routes {
		if params, ok := matchCompiled(&routes[i], path); ok {
			return &routes[i], params
		}
	}
	return nil, nil
}

// matchCompiled matches trimmed path against r without allocating on static routes.
func matchCompiled(r *compiledRoute, trimmedPath string) (map[string]string, bool) {
	var params map[string]string
	rest := trimmedPath

	for _, seg := range r.segments {
		var part string
		hasPart := rest != ""
		if hasPart {
			part, rest, _ = strings.Cut(rest, "/")
		}

		if seg.dynamic {
			if hasPart {
				if params == nil {
					params = make(map[string]string, 2)
				}
				if strings.IndexByte(part, '%') != -1 {
					if u, err := url.PathUnescape(part); err == nil {
						part = u
					}
				}
				params[seg.name] = part
			} else if !seg.optional {
				return nil, false
			}
		} else {
			if !hasPart || part != seg.raw {
				return nil, false
			}
		}
	}

	if rest != "" {
		return nil, false
	}
	return params, true
}

func matchPattern(pattern, path string) (map[string]string, bool) {
	r := compileRoute(RouteSpec{Pattern: pattern}, nil, nil, nil)
	if idx := strings.IndexAny(path, "?#"); idx != -1 {
		path = path[:idx]
	}
	return matchCompiled(&r, strings.Trim(path, "/"))
}

func splitPattern(pattern string) []string {
	pattern = strings.Trim(pattern, "/")
	if pattern == "" {
		return nil
	}
	return strings.Split(pattern, "/")
}

var paramTokenRe = regexp.MustCompile(`:([a-zA-Z_][a-zA-Z0-9_]*)`)

func substituteParams(rpcParams, routeParams map[string]string, rawQuery string) (map[string]string, bool) {
	if len(rpcParams) == 0 {
		return nil, true
	}
	var result map[string]string
	for k, v := range rpcParams {
		if strings.HasPrefix(v, "?") {
			optional := strings.HasSuffix(v, "?")
			qKey := strings.TrimSuffix(v[1:], "?")
			val, found := queryParamOK(rawQuery, qKey)
			if !found || val == "" {
				if optional {
					continue
				}
				return nil, false
			}
			if result == nil {
				result = make(map[string]string, len(rpcParams))
			}
			result[k] = val
			continue
		}

		missing := false
		replaced := paramTokenRe.ReplaceAllStringFunc(v, func(tok string) string {
			val, ok := routeParams[tok[1:]]
			if !ok {
				missing = true
				return tok
			}
			return val
		})
		if missing {
			return nil, false
		}
		if result == nil {
			result = make(map[string]string, len(rpcParams))
		}
		result[k] = replaced
	}
	return result, true
}
