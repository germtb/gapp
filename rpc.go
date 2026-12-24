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
	Method        string        // resolved registered method name, or UnknownRPCMethod
	Source        RpcSource     // RpcSourceHTTP or RpcSourcePreload
	Duration      time.Duration
	Status        int           // HTTP status code (200 on success)
	ErrorCode     string        // empty on success, else structured RpcError code
	RequestBytes  int
	ResponseBytes int
	RequestID     string        // optional X-Request-ID header (capped at 128 bytes)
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

type rpcMethodKeyType struct{}

var rpcMethodKey = rpcMethodKeyType{}

// RpcMethod returns the RPC method name stored in ctx during dispatch.
func RpcMethod(ctx context.Context) string {
	m, _ := ctx.Value(rpcMethodKey).(string)
	return m
}

// Handler handles a raw RPC call and returns serialized protobuf bytes or an error.
type Handler func(w http.ResponseWriter, r *http.Request, body []byte) ([]byte, error)

// Middleware wraps an RPC Handler for pre/post processing.
type Middleware func(next Handler) Handler

// CORSConfig controls Cross-Origin Resource Sharing behavior.
type CORSConfig struct {
	AllowedOrigins []string                 // specific origins, or ["*"] for all
	AllowOrigin    func(origin string) bool // dynamic check, takes precedence over AllowedOrigins
	AllowedHeaders []string                 // defaults to standard RPC headers if nil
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
	shortIndex   map[string]string // short method -> unique full key ("" if ambiguous)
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
		shortIndex:   make(map[string]string),
		maxBodyBytes: defaultMaxBodyBytes,
	}
	d.chain = d.dispatch
	for _, opt := range opts {
		opt(d)
	}
	return d
}

func (d *Dispatcher) indexMethod(key string) {
	if idx := strings.LastIndexByte(key, '/'); idx != -1 {
		short := key[idx+1:]
		if prev, exists := d.shortIndex[short]; !exists {
			d.shortIndex[short] = key
		} else if prev != key {
			d.shortIndex[short] = "" // ambiguous across multiple services
		}
	}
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
	d.indexMethod(method)
}

// HandleRaw registers a low-level handler with direct HTTP access.
func (d *Dispatcher) HandleRaw(method string, h Handler) {
	delete(d.fastHandlers, method)
	d.handlers[method] = h
	d.indexMethod(method)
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
	raw := extractRpcMethod(r)
	if raw == "" {
		return UnknownRPCMethod
	}
	if key := d.resolveKey(r.Header.Get("X-Rpc-Service"), raw); key != "" {
		return key
	}
	return UnknownRPCMethod
}

// Invoke executes a registered RPC through the full middleware chain.
func (d *Dispatcher) Invoke(r *http.Request, method string, body []byte) ([]byte, error) {
	return d.invokeAppend(r, method, body, nil, RpcSourceHTTP)
}

func (d *Dispatcher) resolveKey(service, method string) string {
	if service != "" && strings.IndexByte(method, '/') == -1 {
		qualified := service + "/" + method
		if _, ok := d.handlers[qualified]; ok {
			return qualified
		}
	}
	if _, ok := d.handlers[method]; ok {
		return method
	}
	// If method is unqualified ("GetItems"), allow unique short-name resolution across services
	if strings.IndexByte(method, '/') == -1 {
		if full := d.shortIndex[method]; full != "" {
			return full
		}
		return ""
	}
	// If caller passed "pkg.Svc/Echo" against a manually-registered short handler "Echo"
	if idx := strings.LastIndexByte(method, '/'); idx != -1 {
		short := method[idx+1:]
		if _, ok := d.handlers[short]; ok {
			return short
		}
	}
	return ""
}

func (d *Dispatcher) emit(ctx context.Context, ev RpcEvent) {
	for _, obs := range d.observers {
		obs(ctx, ev)
	}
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
	return http.StatusInternalServerError, CodeInternal
}

func (d *Dispatcher) resolvedLabel(service, method string) string {
	if key := d.resolveKey(service, method); key != "" {
		return key
	}
	return UnknownRPCMethod
}

func (d *Dispatcher) invokeAppend(r *http.Request, method string, body []byte, dst []byte, source RpcSource) ([]byte, error) {
	observe := len(d.observers) > 0
	var start time.Time
	if observe {
		start = time.Now()
	}

	var out []byte
	var err error
	if len(d.middlewares) == 0 {
		if key := d.resolveKey(r.Header.Get("X-Rpc-Service"), method); key != "" {
			if fh, ok := d.fastHandlers[key]; ok {
				out, err = fh(r.Context(), body, dst)
				if observe {
					ev := RpcEvent{
						Method:       key,
						Source:       source,
						Duration:     time.Since(start),
						Status:       http.StatusOK,
						RequestBytes: len(body),
						RequestID:    extractRequestID(r),
					}
					if err != nil {
						ev.Status, ev.ErrorCode = classifyErr(err)
					} else {
						ev.ResponseBytes = len(out) - len(dst)
					}
					d.emit(r.Context(), ev)
				}
				return out, err
			}
		}
	}
	dw := discardWriterPool.Get().(*discardResponseWriter)
	clear(dw.header)
	defer discardWriterPool.Put(dw)

	req := r.WithContext(context.WithValue(r.Context(), rpcMethodKey, method))
	out, err = d.chain(dw, req, body)
	if observe {
		ev := RpcEvent{
			Method:       d.resolvedLabel(r.Header.Get("X-Rpc-Service"), method),
			Source:       source,
			Duration:     time.Since(start),
			Status:       http.StatusOK,
			RequestBytes: len(body),
			RequestID:    extractRequestID(r),
		}
		if err != nil {
			ev.Status, ev.ErrorCode = classifyErr(err)
		} else {
			ev.ResponseBytes = len(out)
		}
		d.emit(r.Context(), ev)
	}
	if err != nil {
		return nil, err
	}
	if dst != nil {
		return append(dst, out...), nil
	}
	return out, nil
}

func (d *Dispatcher) lookupFast(r *http.Request, method string) (appendHandler, bool) {
	if key := d.resolveKey(r.Header.Get("X-Rpc-Service"), method); key != "" {
		fh, ok := d.fastHandlers[key]
		return fh, ok
	}
	return nil, false
}

func (d *Dispatcher) dispatch(w http.ResponseWriter, r *http.Request, body []byte) ([]byte, error) {
	method := RpcMethod(r.Context())
	if key := d.resolveKey(r.Header.Get("X-Rpc-Service"), method); key != "" {
		if h, ok := d.handlers[key]; ok {
			return h(w, r, body)
		}
	}
	return nil, ErrNotFound("unknown RPC method: " + method)
}

func extractRpcMethod(r *http.Request) string {
	p := strings.Trim(r.URL.Path, "/")
	if after, ok := strings.CutPrefix(p, "rpc/"); ok && after != "" {
		return after
	}
	if p != "" && p != "rpc" {
		return p
	}
	return r.Header.Get("X-Rpc-Method")
}

func (d *Dispatcher) buildRequest(method string, params map[string]string) ([]byte, error) {
	if len(params) == 0 {
		return nil, nil
	}
	key := d.resolveKey("", method)
	factory, ok := d.reqFactories[key]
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
				if resolvedMethod == "" {
					resolvedMethod = UnknownRPCMethod
				}
				d.emit(r.Context(), RpcEvent{
					Method:       resolvedMethod,
					Source:       RpcSourceHTTP,
					Duration:     time.Since(start),
					Status:       http.StatusInternalServerError,
					ErrorCode:    CodeInternal,
					RequestBytes: reqLen,
					RequestID:    extractRequestID(r),
				})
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
		resolvedMethod = d.resolvedLabel(r.Header.Get("X-Rpc-Service"), method)
	}

	if !hasProtobufContentType(r) {
		w.Header()["Content-Type"] = hdrContentTypeJSON
		w.WriteHeader(http.StatusUnsupportedMediaType)
		_, _ = w.Write([]byte(`{"code":"VALIDATION_ERROR","message":"Content-Type must be application/x-protobuf"}`))
		if observe {
			d.emit(r.Context(), RpcEvent{
				Method:    resolvedMethod,
				Source:    RpcSourceHTTP,
				Duration:  time.Since(start),
				Status:    http.StatusUnsupportedMediaType,
				ErrorCode: CodeValidationError,
				RequestID: extractRequestID(r),
			})
		}
		return
	}

	if d.cors == nil && isCrossSiteRequest(r) {
		writeRpcError(w, ErrPermissionDenied("cross-site request blocked"))
		if observe {
			d.emit(r.Context(), RpcEvent{
				Method:    resolvedMethod,
				Source:    RpcSourceHTTP,
				Duration:  time.Since(start),
				Status:    http.StatusForbidden,
				ErrorCode: CodePermissionDenied,
				RequestID: extractRequestID(r),
			})
		}
		return
	}

	if method == "" {
		writeRpcError(w, ErrValidation("missing RPC method"))
		if observe {
			d.emit(r.Context(), RpcEvent{
				Method:    UnknownRPCMethod,
				Source:    RpcSourceHTTP,
				Duration:  time.Since(start),
				Status:    http.StatusBadRequest,
				ErrorCode: CodeValidationError,
				RequestID: extractRequestID(r),
			})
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
				if observe {
					d.emit(r.Context(), RpcEvent{
						Method:    resolvedMethod,
						Source:    RpcSourceHTTP,
						Duration:  time.Since(start),
						Status:    http.StatusRequestEntityTooLarge,
						ErrorCode: CodeInternal,
						RequestID: extractRequestID(r),
					})
				}
				return
			}
			slog.Error("Failed to read request body", "error", bodyErr)
			writeRpcError(w, ErrValidation("failed to read request body"))
			if observe {
				d.emit(r.Context(), RpcEvent{
					Method:    resolvedMethod,
					Source:    RpcSourceHTTP,
					Duration:  time.Since(start),
					Status:    http.StatusBadRequest,
					ErrorCode: CodeValidationError,
					RequestID: extractRequestID(r),
				})
			}
			return
		}
	}
	reqLen = len(body)

	if slog.Default().Enabled(r.Context(), slog.LevelDebug) {
		slog.Debug("Handling RPC", "method", method)
	}

	// Zero-alloc marshal fast path when no middleware wraps the handler
	if len(d.middlewares) == 0 {
		if fh, ok := d.lookupFast(r, method); ok {
			respBp := getBuf(0)
			out, err := fh(r.Context(), body, *respBp)
			if err != nil {
				putBuf(respBp)
				writeHandlerError(w, method, len(body), err)
				if observe {
					st, code := classifyErr(err)
					d.emit(r.Context(), RpcEvent{
						Method:       resolvedMethod,
						Source:       RpcSourceHTTP,
						Duration:     time.Since(start),
						Status:       st,
						ErrorCode:    code,
						RequestBytes: reqLen,
						RequestID:    extractRequestID(r),
					})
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
				d.emit(r.Context(), RpcEvent{
					Method:        resolvedMethod,
					Source:        RpcSourceHTTP,
					Duration:      time.Since(start),
					Status:        http.StatusOK,
					RequestBytes:  reqLen,
					ResponseBytes: respLen,
					RequestID:     extractRequestID(r),
				})
			}
			return
		}
	}

	req := r.WithContext(context.WithValue(r.Context(), rpcMethodKey, method))
	responseBytes, err := d.chain(w, req, body)
	if err != nil {
		writeHandlerError(w, method, len(body), err)
		if observe {
			st, code := classifyErr(err)
			d.emit(r.Context(), RpcEvent{
				Method:       resolvedMethod,
				Source:       RpcSourceHTTP,
				Duration:     time.Since(start),
				Status:       st,
				ErrorCode:    code,
				RequestBytes: reqLen,
				RequestID:    extractRequestID(r),
			})
		}
		return
	}

	w.Header()["Content-Type"] = hdrContentTypeProtobuf
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(responseBytes)
	if observe {
		d.emit(r.Context(), RpcEvent{
			Method:        resolvedMethod,
			Source:        RpcSourceHTTP,
			Duration:      time.Since(start),
			Status:        http.StatusOK,
			RequestBytes:  reqLen,
			ResponseBytes: len(responseBytes),
			RequestID:     extractRequestID(r),
		})
	}
}

func hasProtobufContentType(r *http.Request) bool {
	ct := r.Header.Get("Content-Type")
	return ct == "application/x-protobuf" || strings.HasPrefix(ct, "application/x-protobuf;")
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

func writeHandlerError(w http.ResponseWriter, method string, bodySize int, err error) {
	slog.Error("Failed to handle request", "error", err, "method", method, "bodySize", bodySize)
	var rpcErr *RpcError
	if errors.As(err, &rpcErr) {
		writeRpcError(w, rpcErr)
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
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Rpc-Method, X-Rpc-Service")
	}
}

type discardResponseWriter struct {
	header http.Header
}

func (d *discardResponseWriter) Header() http.Header         { return d.header }
func (d *discardResponseWriter) Write(p []byte) (int, error) { return len(p), nil }
func (d *discardResponseWriter) WriteHeader(int)             {}
