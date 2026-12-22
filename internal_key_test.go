package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRequireInternalKey(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	call := func(h http.Handler, path, key string) int {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		if key != "" {
			req.Header.Set("X-Internal-Key", key)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	t.Setenv("INTERNAL_API_KEY", "")
	if got := call(requireInternalKey(ok), "/simulate-series", ""); got != http.StatusOK {
		t.Fatalf("no key configured: want open, got %d", got)
	}

	t.Setenv("INTERNAL_API_KEY", "s3cret")
	h := requireInternalKey(ok)
	cases := []struct {
		path, key string
		want      int
	}{
		{"/simulate-series", "", http.StatusForbidden},
		{"/simulate-series", "wrong", http.StatusForbidden},
		{"/simulate-series", "s3cret", http.StatusOK},
		{"/solve-endgame-exact", "", http.StatusForbidden},
		{"/bulk-move-gen", "", http.StatusForbidden},
		{"/coach-grade", "", http.StatusForbidden},
		{"/generate-moves", "", http.StatusOK}, // open calls stay open
		{"/validate-words", "", http.StatusOK},
	}
	for _, c := range cases {
		if got := call(h, c.path, c.key); got != c.want {
			t.Errorf("%s key=%q: want %d, got %d", c.path, c.key, c.want, got)
		}
	}
}
