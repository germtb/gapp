package gapp

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"sync"
)

var (
	hdrGzip               = []string{"gzip"}
	hdrImmutable          = []string{"public, max-age=31536000, immutable"}
	hdrVaryAcceptEncoding = []string{"Accept-Encoding"}
)

var gzipWriterPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

var gzipRespWriterPool = sync.Pool{
	New: func() any { return new(gzipResponseWriter) },
}

// Compress wraps an http.Handler with pooled gzip response compression (bypasses WebSocket upgrades).
func Compress(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "" || !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			next.ServeHTTP(w, r)
			return
		}
		if len(w.Header()["Vary"]) == 0 {
			w.Header()["Vary"] = hdrVaryAcceptEncoding
		} else {
			w.Header().Add("Vary", "Accept-Encoding")
		}
		gw := gzipRespWriterPool.Get().(*gzipResponseWriter)
		gw.ResponseWriter = w
		gw.gz = nil
		gw.wroteHeader = false
		gw.bypass = false
		defer func() {
			gw.close()
			gw.ResponseWriter = nil
			gzipRespWriterPool.Put(gw)
		}()
		next.ServeHTTP(gw, r)
	})
}

// StaticAssets serves content-hashed build assets from dir with immutable caching headers.
func StaticAssets(dir string) http.Handler {
	fs := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			w.Header()["Cache-Control"] = hdrImmutable
		}
		fs.ServeHTTP(w, r)
	})
}

type gzipResponseWriter struct {
	http.ResponseWriter
	gz          *gzip.Writer
	wroteHeader bool
	bypass      bool
}

func (g *gzipResponseWriter) Unwrap() http.ResponseWriter {
	return g.ResponseWriter
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	g.wroteHeader = true
	if code == http.StatusSwitchingProtocols || code == http.StatusNoContent || code == http.StatusNotModified || g.Header().Get("Content-Encoding") != "" {
		g.bypass = true
		g.ResponseWriter.WriteHeader(code)
		return
	}
	delete(g.Header(), "Content-Length")
	g.Header()["Content-Encoding"] = hdrGzip
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipResponseWriter) Write(b []byte) (int, error) {
	if !g.wroteHeader {
		if g.Header().Get("Content-Type") == "" {
			g.Header().Set("Content-Type", http.DetectContentType(b))
		}
		g.WriteHeader(http.StatusOK)
	}
	if g.bypass {
		return g.ResponseWriter.Write(b)
	}
	if g.gz == nil {
		g.gz = gzipWriterPool.Get().(*gzip.Writer)
		g.gz.Reset(g.ResponseWriter)
	}
	return g.gz.Write(b)
}

func (g *gzipResponseWriter) Flush() {
	if g.gz != nil {
		_ = g.gz.Flush()
	}
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (g *gzipResponseWriter) close() {
	if g.gz != nil {
		_ = g.gz.Close()
		g.gz.Reset(io.Discard)
		gzipWriterPool.Put(g.gz)
		g.gz = nil
	}
}
