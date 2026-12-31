package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestAssetsUseSafeCacheAndSecurityHeaders(t *testing.T) {
	assets := fstest.MapFS{"index.html": {Data: []byte("index")}, "assets/app-123.js": {Data: []byte("app")}}
	handler := securityHeaders(assetHandler(assets))
	for _, tc := range []struct {
		path, cache string
		status      int
	}{{"/", "no-cache", 200}, {"/assets/app-123.js", "public, max-age=31536000, immutable", 200}, {"/missing.js", "", 404}} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if w.Code != tc.status || w.Header().Get("Cache-Control") != tc.cache {
			t.Errorf("%s: %d %q", tc.path, w.Code, w.Header().Get("Cache-Control"))
		}
		if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("X-Frame-Options") != "DENY" {
			t.Errorf("%s: missing security headers", tc.path)
		}
	}
}
