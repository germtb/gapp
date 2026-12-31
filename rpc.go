package gapp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const (
	defaultMaxBodyBytes = 4 << 20 // 4 MiB
	maxPooledBufBytes   = 256 << 10
	maxRequestIDLen     = 128

	// UnknownRPCMethod is the bounded method label used in RpcEvent when an RPC does not match any registered handler.
	UnknownRPCMethod = "<unknown>"
)

// RpcSource identifies whether an RPC invocation originated from HTTP or preloading.
type RpcSource uint8

const (
	RpcSourceHTTP RpcSource = iota
	RpcSourcePreload
)

func (s RpcSource) String() string {
	if s == RpcSourcePreload {
		return "preload"
	}
	return "http"
}

// RpcEvent holds structured, cardinality-safe metadata for a completed RPC invocation.
type RpcEvent struct {
	Method        string    // resolved registered method name, or UnknownRPCMethod
	Source        RpcSource // RpcSourceHTTP or RpcSourcePreload
	Duration      time.Duration
	Status        int    // HTTP status code (200 on success)
	ErrorCode     string // empty on success, else structured RpcError code
	RequestBytes  int
	ResponseBytes int
	RequestID     string // optional X-Request-ID header (capped at 128 bytes)
}

// Observer receives a cardinality-safe RpcEvent after each completed RPC invocation.
type Observer func(ctx context.Context, event RpcEvent)

var (
	hdrContentTypeProtobuf = []string{"application/x-protobuf"}
	byteBufPool            = sync.Pool{
		New: func() any {
			b := make([]byte, 0, 4096)
			return &b
		},
	}
	discardWriterPool = sync.Pool{
		New: func() any {
			return &discardResponseWriter{header: make(http.Header, 4)}
		},
	}
)

func getBuf(hint int) *[]byte {
	bp := byteBufPool.Get().(*[]byte)
	if cap(*bp) < hint {
		*bp = make([]byte, 0, hint)
	} else {
		*bp = (*bp)[:0]
	}
	return bp
}

func putBuf(bp *[]byte) {
	if cap(*bp) <= maxPooledBufBytes {
		*bp = (*bp)[:0]
		byteBufPool.Put(bp)
	}
}

type rpcMetaKeyType struct{}

var rpcMetaKey = rpcMetaKeyType{}

type rpcMeta struct {
	method     string
	source     RpcSource
	respHeader http.Header
}

// RpcMethod returns the RPC method name stored in ctx during dispatch.
func RpcMethod(ctx context.Context) string {
	m, _ := ctx.Value(rpcMetaKey).(rpcMeta)
	return m.method
}

// RpcSourceFromContext returns whether the current RPC originated from HTTP or server-side Preload.
func RpcSourceFromContext(ctx context.Context) RpcSource {
	m, _ := ctx.Value(rpcMetaKey).(rpcMeta)
	return m.source
}

// IsPreload reports whether the current RPC handler is running during server-side HTML/route preloading.
func IsPreload(ctx context.Context) bool {
	return RpcSourceFromContext(ctx) == RpcSourcePreload
}

// ResponseHeader returns the outgoing HTTP response headers for the current RPC,
// or nil when invoked outside an HTTP RPC request (e.g. during preloading).
func ResponseHeader(ctx context.Context) http.Header {
	m, _ := ctx.Value(rpcMetaKey).(rpcMeta)
	return m.respHeader
}

// SetResponseHeader sets (replaces) a header on the outgoing HTTP RPC response.
func SetResponseHeader(ctx context.Context, key, value string) {
	if h := ResponseHeader(ctx); h != nil && !strings.EqualFold(key, "Content-Type") {
		h.Set(key, value)
	}
}

// AddResponseHeader appends a header on the outgoing HTTP RPC response (preserves multiple Set-Cookie headers).
func AddResponseHeader(ctx context.Context, key, value string) {
	if h := ResponseHeader(ctx); h != nil && !strings.EqualFold(key, "Content-Type") {
		h.Add(key, value)
	}
}

// SetCookie appends a Set-Cookie header to the outgoing HTTP RPC response.
func SetCookie(ctx context.Context, cookie *http.Cookie) {
	if h := ResponseHeader(ctx); h != nil && cookie != nil {
		if v := cookie.String(); v != "" {
			h.Add("Set-Cookie", v)
		}
	}
}

// Handler handles a raw RPC call and returns serialized protobuf bytes or an error.
type Handler func(w http.ResponseWriter, r *http.Request, body []byte) ([]byte, error)

// Middleware wraps an RPC Handler for pre/post processing.
type Middleware func(next Handler) Handler

// CORSConfig controls Cross-Origin Resource Sharing behavior.
type CORSConfig struct {
	AllowedOrigins []string                 // specific origins, or ["*"] for all
	AllowOrigin    func(origin string) bool // dynamic check, takes precedence over AllowedOrigins
	AllowedHeaders []string                 // defaults to Content-Type, Authorization, X-Request-ID, Gapp-Timeout-Ms if nil
	ExposedHeaders []string                 // optional Access-Control-Expose-Headers
	MaxAge         int                      // preflight cache seconds (0 defaults to 600; < 0 disables)
}

// DispatcherOption configures a Dispatcher.
type DispatcherOption func(*Dispatcher)

// WithCORS enables CORS on the dispatcher (disabled/same-origin by default).
func WithCORS(config CORSConfig) DispatcherOption {
	return func(d *Dispatcher) {
		c := config
		d.cors = &c
	}
}

// WithMaxBodyBytes sets the maximum request body size in bytes (default 4 MiB).
func WithMaxBodyBytes(n int64) DispatcherOption {
	return func(d *Dispatcher) {
		if n > 0 {
			d.maxBodyBytes = n
		}
	}
}

// WithObserver registers an Observer invoked for every completed RPC (HTTP and Preload).
func WithObserver(fn Observer) DispatcherOption {
	return func(d *Dispatcher) {
		if fn != nil {
			d.observers = append(d.observers, fn)
		}
	}
}

type appendHandler func(ctx context.Context, body []byte, dst []byte) ([]byte, error)

// Dispatcher routes unary RPC calls to registered handlers through middleware.
type Dispatcher struct {
	handlers     map[string]Handler
	fastHandlers map[string]appendHandler
	reqFactories map[string]func() proto.Message
	middlewares  []Middleware
	observers    []Observer
	chain        Handler
	cors         *CORSConfig
	maxBodyBytes int64
}

// NewDispatcher creates a Dispatcher with the given options.
func NewDispatcher(opts ...DispatcherOption) *Dispatcher {
	d := &Dispatcher{
		handlers:     make(map[string]Handler),
		fastHandlers: make(map[string]appendHandler),
		reqFactories: make(map[string]func() proto.Message),
		maxBodyBytes: defaultMaxBodyBytes,
	}
	d.chain = d.dispatch
	for _, opt := range opts {
		opt(d)
	}
	return d
}

// Handle registers a typed protobuf RPC handler on d.
func Handle[Req any, Resp proto.Message, PReq interface {
	*Req
	proto.Message
}](d *Dispatcher, method string, fn func(ctx context.Context, req PReq) (Resp, error)) {
	var emptyReq PReq
	probe := PReq(new(Req))
	if probe.ProtoReflect().Descriptor().Fields().Len() == 0 {
		emptyReq = probe
	}

	d.reqFactories[method] = func() proto.Message {
		return PReq(new(Req))
	}

	run := func(ctx context.Context, body []byte, dst []byte) ([]byte, error) {
		var req PReq
		if len(body) == 0 && emptyReq != nil {
			req = emptyReq
		} else {
			req = PReq(new(Req))
			if len(body) > 0 {
				if err := proto.Unmarshal(body, req); err != nil {
					return nil, ErrValidation("invalid request body")
				}
			}
		}
		resp, err := fn(ctx, req)
		if err != nil {
			return nil, err
		}
		return proto.MarshalOptions{}.MarshalAppend(dst, resp)
	}

	d.fastHandlers[method] = run
	d.handlers[method] = func(w http.ResponseWriter, r *http.Request, body []byte) ([]byte, error) {
		return run(r.Context(), body, nil)
	}
}

// HandleRaw registers a low-level handler with direct HTTP access.
func (d *Dispatcher) HandleRaw(method string, h Handler) {
	delete(d.fastHandlers, method)
	d.handlers[method] = h
}

// Use appends a middleware (first added = outermost).
func (d *Dispatcher) Use(m Middleware) {
	d.middlewares = append(d.middlewares, m)
	chain := d.dispatch
	for i := len(d.middlewares) - 1; i >= 0; i-- {
		chain = d.middlewares[i](chain)
	}
	d.chain = chain
}

// Observe registers an Observer invoked for every completed RPC (HTTP and Preload).
func (d *Dispatcher) Observe(fn Observer) {
	if fn != nil {
		d.observers = append(d.observers, fn)
	}
}

// ResolveMethod resolves r to its registered canonical RPC method name, or UnknownRPCMethod.
func (d *Dispatcher) ResolveMethod(r *http.Request) string {
	return d.resolvedLabel(extractRpcMethod(r))
}

// Invoke executes a registered RPC through the full middleware chain.
func (d *Dispatcher) Invoke(r *http.Request, method string, body []byte) ([]byte, error) {
	return d.invokeAppend(r, method, body, nil, RpcSourceHTTP, nil)
}

func (d *Dispatcher) emit(ctx context.Context, ev RpcEvent) {
	for _, obs := range d.observers {
		obs(ctx, ev)
	}
}

func (d *Dispatcher) recordEvent(r *http.Request, method string, source RpcSource, start time.Time, status int, errCode string, reqLen, respLen int) {
	if len(d.observers) == 0 {
		return
	}
	if method == "" {
		method = UnknownRPCMethod
	}
	d.emit(r.Context(), RpcEvent{
		Method:        method,
		Source:        source,
		Duration:      time.Since(start),
		Status:        status,
		ErrorCode:     errCode,
		RequestBytes:  reqLen,
		ResponseBytes: respLen,
		RequestID:     extractRequestID(r),
	})
}

func extractRequestID(r *http.Request) string {
	id := strings.TrimSpace(r.Header.Get("X-Request-ID"))
	if len(id) > maxRequestIDLen {
		return id[:maxRequestIDLen]
	}
	return id
}

func classifyErr(err error) (status int, code string) {
	var rpcErr *RpcError
	if errors.As(err, &rpcErr) {
		return httpStatusForCode(rpcErr.Code), rpcErr.Code
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return http.StatusServiceUnavailable, CodeUnavailable
	}
	return http.StatusInternalServerError, CodeInternal
}

func (d *Dispatcher) resolvedLabel(method string) string {
	if _, ok := d.handlers[method]; ok {
		return method
	}
	return UnknownRPCMethod
}

func (d *Dispatcher) invokeAppend(r *http.Request, method string, body []byte, dst []byte, source RpcSource, cookies *[]string) ([]byte, error) {
	observe := len(d.observers) > 0
	var start time.Time
	if observe {
		start = time.Now()
	}

	dw := discardWriterPool.Get().(*discardResponseWriter)
	clear(dw.header)
	defer discardWriterPool.Put(dw)

	ctx := context.WithValue(r.Context(), rpcMetaKey, rpcMeta{method: method, source: source, respHeader: dw.header})

	var out []byte
	var err error
	if len(d.middlewares) == 0 {
		if fh, ok := d.fastHandlers[method]; ok {
			out, err = fh(ctx, body, dst)
			if cookies != nil {
				if vals := dw.header["Set-Cookie"]; len(vals) > 0 {
					*cookies = append(*cookies, vals...)
				}
			}
			if observe {
				if err != nil {
					st, code := classifyErr(err)
					d.recordEvent(r, method, source, start, st, code, len(body), 0)
				} else {
					d.recordEvent(r, method, source, start, http.StatusOK, "", len(body), len(out)-len(dst))
				}
			}
			return out, err
		}
	}

	req := r.WithContext(ctx)
	out, err = d.chain(dw, req, body)
	if cookies != nil {
		if vals := dw.header["Set-Cookie"]; len(vals) > 0 {
			*cookies = append(*cookies, vals...)
		}
	}
	if observe {
		if err != nil {
			st, code := classifyErr(err)
			d.recordEvent(r, d.resolvedLabel(method), source, start, st, code, len(body), 0)
		} else {
			d.recordEvent(r, d.resolvedLabel(method), source, start, http.StatusOK, "", len(body), len(out))
		}
	}
	if err != nil {
		return nil, err
	}
	if dst != nil {
		return append(dst, out...), nil
	}
	return out, nil
}

func (d *Dispatcher) dispatch(w http.ResponseWriter, r *http.Request, body []byte) ([]byte, error) {
	method := RpcMethod(r.Context())
	if h, ok := d.handlers[method]; ok {
		return h(w, r, body)
	}
	return nil, ErrNotFound("unknown RPC method: " + method)
}

func extractRpcMethod(r *http.Request) string {
	p := strings.Trim(r.URL.Path, "/")
	if after, ok := strings.CutPrefix(p, "rpc/"); ok {
		return after
	}
	if p != "" && p != "rpc" {
		return p
	}
	return ""
}

func (d *Dispatcher) buildRequest(method string, params map[string]string) ([]byte, error) {
	if len(params) == 0 {
		return nil, nil
	}
	factory, ok := d.reqFactories[method]
	if !ok {
		return nil, fmt.Errorf("no typed request registered for %q; provide PreloadEngineConfig.BuildRequest", method)
	}
	msg := factory()
	m := msg.ProtoReflect()
	fields := m.Descriptor().Fields()
	for k, v := range params {
		fd := fields.ByName(protoreflect.Name(k))
		if fd == nil {
			fd = fields.ByJSONName(k)
		}
		if fd == nil {
			return nil, fmt.Errorf("unknown field %q on request for %q", k, method)
		}
		val, err := parseProtoScalar(fd.Kind(), v)
		if err != nil {
			return nil, fmt.Errorf("field %q on %q: %w", k, method, err)
		}
		m.Set(fd, val)
	}
	return proto.Marshal(msg)
}

func parseProtoScalar(kind protoreflect.Kind, raw string) (protoreflect.Value, error) {
	switch kind {
	case protoreflect.StringKind:
		return protoreflect.ValueOfString(raw), nil
	case protoreflect.BoolKind:
		b, err := strconv.ParseBool(raw)
		return protoreflect.ValueOfBool(b), err
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		n, err := strconv.ParseInt(raw, 10, 32)
		return protoreflect.ValueOfInt32(int32(n)), err
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		n, err := strconv.ParseInt(raw, 10, 64)
		return protoreflect.ValueOfInt64(n), err
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		n, err := strconv.ParseUint(raw, 10, 32)
		return protoreflect.ValueOfUint32(uint32(n)), err
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		n, err := strconv.ParseUint(raw, 10, 64)
		return protoreflect.ValueOfUint64(n), err
	case protoreflect.FloatKind:
		f, err := strconv.ParseFloat(raw, 32)
		return protoreflect.ValueOfFloat32(float32(f)), err
	case protoreflect.DoubleKind:
		f, err := strconv.ParseFloat(raw, 64)
		return protoreflect.ValueOfFloat64(f), err
	default:
		return protoreflect.Value{}, fmt.Errorf("unsupported param field kind %s", kind)
	}
}

// ServeHTTP implements http.Handler for the RPC dispatcher.
func (d *Dispatcher) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	observe := len(d.observers) > 0
	var start time.Time
	if observe {
		start = time.Now()
	}

	var method string
	var resolvedMethod string
	var reqLen int
	defer func() {
		if rec := recover(); rec != nil {
			slog.Error("RPC handler panicked", "panic", rec, "method", method, "stack", string(debug.Stack()))
			writeRpcError(w, ErrInternal("Internal server error"))
			if observe {
				d.recordEvent(r, resolvedMethod, RpcSourceHTTP, start, http.StatusInternalServerError, CodeInternal, reqLen, 0)
			}
		}
	}()

	if d.cors != nil {
		applyCORS(w, r, d.cors)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}

	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	method = extractRpcMethod(r)
	if observe {
		resolvedMethod = d.resolvedLabel(method)
	}

	if !hasProtobufContentType(r) {
		w.Header()["Content-Type"] = hdrContentTypeJSON
		w.WriteHeader(http.StatusUnsupportedMediaType)
		_, _ = w.Write([]byte(`{"code":"VALIDATION_ERROR","message":"Content-Type must be application/x-protobuf"}`))
		if observe {
			d.recordEvent(r, resolvedMethod, RpcSourceHTTP, start, http.StatusUnsupportedMediaType, CodeValidationError, 0, 0)
		}
		return
	}

	if d.cors == nil && isCrossSiteRequest(r) {
		writeRpcError(w, ErrPermissionDenied("cross-site request blocked"))
		if observe {
			d.recordEvent(r, resolvedMethod, RpcSourceHTTP, start, http.StatusForbidden, CodePermissionDenied, 0, 0)
		}
		return
	}

	if method == "" {
		writeRpcError(w, ErrValidation("missing RPC method"))
		if observe {
			d.recordEvent(r, UnknownRPCMethod, RpcSourceHTTP, start, http.StatusBadRequest, CodeValidationError, 0, 0)
		}
		return
	}

	var body []byte
	var reqBp *[]byte
	if r.ContentLength != 0 {
		r.Body = http.MaxBytesReader(w, r.Body, d.maxBodyBytes)
		var bodyErr error
		body, reqBp, bodyErr = readRequestBody(r.Body, r.ContentLength, d.maxBodyBytes)
		if reqBp != nil {
			defer putBuf(reqBp)
		}
		if bodyErr != nil {
			var maxErr *http.MaxBytesError
			if errors.As(bodyErr, &maxErr) {
				w.Header()["Content-Type"] = hdrContentTypeJSON
				w.WriteHeader(http.StatusRequestEntityTooLarge)
				_, _ = w.Write([]byte(`{"code":"VALIDATION_ERROR","message":"request body too large"}`))
				if observe {
					d.recordEvent(r, resolvedMethod, RpcSourceHTTP, start, http.StatusRequestEntityTooLarge, CodeValidationError, 0, 0)
				}
				return
			}
			slog.Error("Failed to read request body", "error", bodyErr)
			writeRpcError(w, ErrValidation("failed to read request body"))
			if observe {
				d.recordEvent(r, resolvedMethod, RpcSourceHTTP, start, http.StatusBadRequest, CodeValidationError, 0, 0)
			}
			return
		}
	}
	reqLen = len(body)

	if slog.Default().Enabled(r.Context(), slog.LevelDebug) {
		slog.Debug("Handling RPC", "method", method)
	}

	baseCtx := r.Context()
	if timeout := parseGappTimeout(r.Header.Get("Gapp-Timeout-Ms")); timeout > 0 {
		var cancel context.CancelFunc
		baseCtx, cancel = context.WithTimeout(baseCtx, timeout)
		defer cancel()
	}
	ctx := context.WithValue(baseCtx, rpcMetaKey, rpcMeta{method: method, source: RpcSourceHTTP, respHeader: w.Header()})

	// Fast path when no middleware wraps the handler
	if len(d.middlewares) == 0 {
		if fh, ok := d.fastHandlers[method]; ok {
			respBp := getBuf(0)
			out, err := fh(ctx, body, *respBp)
			if err != nil {
				putBuf(respBp)
				if errors.Is(ctx.Err(), context.DeadlineExceeded) && !isRpcErr(err) {
					err = ErrUnavailable("request deadline exceeded")
				}
				writeHandlerError(w, method, len(body), err)
				if observe {
					st, code := classifyErr(err)
					d.recordEvent(r, resolvedMethod, RpcSourceHTTP, start, st, code, reqLen, 0)
				}
				return
			}
			*respBp = out
			w.Header()["Content-Type"] = hdrContentTypeProtobuf
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(out)
			respLen := len(out)
			putBuf(respBp)
			if observe {
				d.recordEvent(r, resolvedMethod, RpcSourceHTTP, start, http.StatusOK, "", reqLen, respLen)
			}
			return
		}
	}

	req := r.WithContext(ctx)
	responseBytes, err := d.chain(w, req, body)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) && !isRpcErr(err) {
			err = ErrUnavailable("request deadline exceeded")
		}
		writeHandlerError(w, method, len(body), err)
		if observe {
			st, code := classifyErr(err)
			d.recordEvent(r, resolvedMethod, RpcSourceHTTP, start, st, code, reqLen, 0)
		}
		return
	}

	w.Header()["Content-Type"] = hdrContentTypeProtobuf
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(responseBytes)
	if observe {
		d.recordEvent(r, resolvedMethod, RpcSourceHTTP, start, http.StatusOK, "", reqLen, len(responseBytes))
	}
}

func hasProtobufContentType(r *http.Request) bool {
	ct := r.Header.Get("Content-Type")
	if semi := strings.IndexByte(ct, ';'); semi >= 0 {
		ct = ct[:semi]
	}
	ct = strings.TrimSpace(ct)
	return strings.EqualFold(ct, "application/x-protobuf") || strings.EqualFold(ct, "application/protobuf")
}

func isCrossSiteRequest(r *http.Request) bool {
	sfs := r.Header.Get("Sec-Fetch-Site")
	return sfs != "" && sfs != "same-origin" && sfs != "none"
}

// ProtectCSRF blocks cross-site mutations and enforces application/x-protobuf on non-safe methods.
// Useful for wrapping external RPC handlers mounted alongside Dispatcher (e.g. siauth /rpc/auth).
func ProtectCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if !hasProtobufContentType(r) {
				w.Header()["Content-Type"] = hdrContentTypeJSON
				w.WriteHeader(http.StatusUnsupportedMediaType)
				_, _ = w.Write([]byte(`{"code":"VALIDATION_ERROR","message":"Content-Type must be application/x-protobuf"}`))
				return
			}
			if isCrossSiteRequest(r) {
				writeRpcError(w, ErrPermissionDenied("cross-site request blocked"))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

const maxGappTimeoutMs = 3_600_000 // 1 hour upper bound

func parseGappTimeout(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	ms, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || ms <= 0 {
		return 0
	}
	if ms > maxGappTimeoutMs {
		ms = maxGappTimeoutMs
	}
	return time.Duration(ms) * time.Millisecond
}

func isRpcErr(err error) bool {
	var rpcErr *RpcError
	return errors.As(err, &rpcErr)
}

func writeHandlerError(w http.ResponseWriter, method string, bodySize int, err error) {
	slog.Error("Failed to handle request", "error", err, "method", method, "bodySize", bodySize)
	var rpcErr *RpcError
	if errors.As(err, &rpcErr) {
		writeRpcError(w, rpcErr)
	} else if errors.Is(err, context.DeadlineExceeded) {
		writeRpcError(w, ErrUnavailable("request deadline exceeded"))
	} else {
		writeRpcError(w, ErrInternal("Internal server error"))
	}
}

func readRequestBody(r io.Reader, contentLength, maxBytes int64) ([]byte, *[]byte, error) {
	if contentLength > 0 && contentLength <= maxBytes {
		bp := getBuf(int(contentLength))
		buf := (*bp)[:contentLength]
		n, err := io.ReadFull(r, buf)
		*bp = buf[:n]
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return buf[:n], bp, nil
		}
		return buf[:n], bp, err
	}
	b, err := io.ReadAll(r)
	return b, nil, err
}

func applyCORS(w http.ResponseWriter, r *http.Request, cors *CORSConfig) {
	origin := r.Header.Get("Origin")
	if origin != "" {
		allowed := false
		if cors.AllowOrigin != nil {
			allowed = cors.AllowOrigin(origin)
		} else {
			allowed = slices.Contains(cors.AllowedOrigins, "*") || slices.Contains(cors.AllowedOrigins, origin)
		}
		if allowed {
			if cors.AllowOrigin == nil && len(cors.AllowedOrigins) == 1 && cors.AllowedOrigins[0] == "*" {
				w.Header().Set("Access-Control-Allow-Origin", "*")
			} else {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Credentials", "true")
				w.Header().Add("Vary", "Origin")
			}
		}
	}

	w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	if len(cors.AllowedHeaders) > 0 {
		w.Header().Set("Access-Control-Allow-Headers", strings.Join(cors.AllowedHeaders, ", "))
	} else {
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Request-ID, Gapp-Timeout-Ms")
	}
	if len(cors.ExposedHeaders) > 0 {
		w.Header().Set("Access-Control-Expose-Headers", strings.Join(cors.ExposedHeaders, ", "))
	}
	if r.Method == http.MethodOptions {
		maxAge := cors.MaxAge
		if maxAge == 0 {
			maxAge = 600
		}
		if maxAge > 0 {
			w.Header().Set("Access-Control-Max-Age", strconv.Itoa(maxAge))
		}
	}
}

type discardResponseWriter struct {
	header http.Header
}

func (d *discardResponseWriter) Header() http.Header         { return d.header }
func (d *discardResponseWriter) Write(p []byte) (int, error) { return len(p), nil }
func (d *discardResponseWriter) WriteHeader(int)             {}
