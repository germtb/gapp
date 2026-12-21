package gapp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/known/emptypb"
)

type benchWriter struct{ h http.Header }

func (w *benchWriter) Header() http.Header         { return w.h }
func (w *benchWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *benchWriter) WriteHeader(int)             {}

func benchPayload(n int) *descriptorpb.DescriptorProto {
	fields := make([]*descriptorpb.FieldDescriptorProto, n)
	for i := range n {
		name := "field_item_title_description"
		num := int32(i + 1)
		jname := "fieldItemTitleDescription"
		fields[i] = &descriptorpb.FieldDescriptorProto{
			Name:     &name,
			Number:   &num,
			JsonName: &jname,
		}
	}
	root := "ItemList"
	return &descriptorpb.DescriptorProto{Name: &root, Field: fields}
}

func BenchmarkSerialize_Proto_100(b *testing.B) {
	msg := benchPayload(100)
	b.ReportAllocs()
	for b.Loop() {
		_, _ = proto.Marshal(msg)
	}
}

func BenchmarkSerialize_JSON_100(b *testing.B) {
	msg := benchPayload(100)
	b.ReportAllocs()
	for b.Loop() {
		_, _ = json.Marshal(msg)
	}
}

func BenchmarkDispatcher_RPC_100(b *testing.B) {
	d := NewDispatcher()
	payload := benchPayload(100)
	Handle(d, "GetItems", func(ctx context.Context, req *emptypb.Empty) (*descriptorpb.DescriptorProto, error) {
		return payload, nil
	})
	req := httptest.NewRequest(http.MethodPost, "/rpc/GetItems", nil)
	req.Header.Set("Content-Type", "application/x-protobuf")
	w := &benchWriter{h: make(http.Header, 4)}

	b.ReportAllocs()
	for b.Loop() {
		clear(w.h)
		req.Body = http.NoBody
		d.ServeHTTP(w, req)
	}
}

func BenchmarkDispatcher_RPC_Gzip_100(b *testing.B) {
	d := NewDispatcher()
	payload := benchPayload(100)
	Handle(d, "GetItems", func(ctx context.Context, req *emptypb.Empty) (*descriptorpb.DescriptorProto, error) {
		return payload, nil
	})
	h := Compress(d)
	req := httptest.NewRequest(http.MethodPost, "/rpc/GetItems", nil)
	req.Header.Set("Content-Type", "application/x-protobuf")
	req.Header.Set("Accept-Encoding", "gzip")
	w := &benchWriter{h: make(http.Header, 4)}

	b.ReportAllocs()
	for b.Loop() {
		clear(w.h)
		req.Body = http.NoBody
		h.ServeHTTP(w, req)
	}
}

func BenchmarkPreload_ServeHTML_Static(b *testing.B) {
	pe := NewPreloadEngine(PreloadEngineConfig{AppName: "BenchApp"})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := &benchWriter{h: make(http.Header, 4)}

	b.ReportAllocs()
	for b.Loop() {
		clear(w.h)
		pe.ServeHTML(w, req)
	}
}

func BenchmarkPreload_BinaryEndpoint_100(b *testing.B) {
	d := NewDispatcher()
	payload := benchPayload(100)
	Handle(d, "GetItems", func(ctx context.Context, req *emptypb.Empty) (*descriptorpb.DescriptorProto, error) {
		return payload, nil
	})
	pe := NewPreloadEngine(PreloadEngineConfig{
		AppName:    "BenchApp",
		Dispatcher: d,
		Routes:     []RouteSpec{{Pattern: "/", Rpcs: []RpcSpec{{Method: "GetItems"}}}},
	})
	req := httptest.NewRequest(http.MethodGet, "/__preload?path=/", nil)
	w := &benchWriter{h: make(http.Header, 4)}

	b.ReportAllocs()
	for b.Loop() {
		clear(w.h)
		pe.HandlePreloadEndpoint(w, req)
	}
}
