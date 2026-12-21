package gapp

import (
	"context"
	"net/http"
	"reflect"

	"google.golang.org/protobuf/proto"
)

type authTokenKeyType struct{}

var authTokenKey = authTokenKeyType{}

// WithAuthToken stores a non-nil auth token in ctx.
func WithAuthToken(ctx context.Context, token any) context.Context {
	if isNilValue(token) {
		return ctx
	}
	return context.WithValue(ctx, authTokenKey, token)
}

// AuthToken retrieves the typed auth token from ctx.
func AuthToken[T any](ctx context.Context) (T, bool) {
	v, ok := ctx.Value(authTokenKey).(T)
	return v, ok
}

// HasAuthToken reports whether ctx carries an auth token.
func HasAuthToken(ctx context.Context) bool {
	return ctx.Value(authTokenKey) != nil
}

// AuthMiddleware validates requests and stores non-nil tokens in the request context.
func AuthMiddleware(validate func(r *http.Request) any) Middleware {
	return func(next Handler) Handler {
		return func(w http.ResponseWriter, r *http.Request, body []byte) ([]byte, error) {
			if token := validate(r); !isNilValue(token) {
				r = r.WithContext(WithAuthToken(r.Context(), token))
			}
			return next(w, r, body)
		}
	}
}

// RequireAuth wraps a typed RPC handler to reject unauthenticated requests with 401.
func RequireAuth[Req proto.Message, Resp proto.Message](
	fn func(ctx context.Context, req Req) (Resp, error),
) func(ctx context.Context, req Req) (Resp, error) {
	return func(ctx context.Context, req Req) (Resp, error) {
		if !HasAuthToken(ctx) {
			var zero Resp
			return zero, ErrUnauthenticated("authentication required")
		}
		return fn(ctx, req)
	}
}

func isNilValue(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan:
		return rv.IsNil()
	}
	return false
}
