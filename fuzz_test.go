package gapp

import "testing"

func FuzzMatchPattern(f *testing.F) {
	f.Add("/", "/")
	f.Add("/users/:id", "/users/123")
	f.Add("/users/:id?", "/users/")
	f.Add("/users/:id/:tab?", "/users/a%20b/posts?x=1#top")
	f.Add("/:a/:b/:c", "/%ZZ/foo:bar/baz")

	f.Fuzz(func(t *testing.T, pattern, path string) {
		_, _ = matchPattern(pattern, path)
	})
}

func FuzzSubstituteParams(f *testing.F) {
	f.Add(":id", "id", "urn:foo:1", "q=hello&page=2")
	f.Add("?q", "id", "1", "q=shoes&page=3")
	f.Add("?page?", "id", "1", "q=shoes")
	f.Add(":id_extra", "id", "1", "")

	f.Fuzz(func(t *testing.T, tmpl, routeKey, routeVal, rawQuery string) {
		_, _ = substituteParams(
			map[string]string{"k": tmpl},
			map[string]string{routeKey: routeVal},
			rawQuery,
		)
	})
}

func FuzzQueryParamOK(f *testing.F) {
	f.Add("a=1&b=hello+world&c=%2Ftest", "b")
	f.Add("bad=%ZZ&empty=&=nokey", "bad")
	f.Add("", "x")

	f.Fuzz(func(t *testing.T, rawQuery, key string) {
		_, _ = queryParamOK(rawQuery, key)
	})
}
