package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestReleaseDistProxiesTheReleaseAsset(t *testing.T) {
	release := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/o/r/releases/download/v3.141.0/SHA256SUMS":
			_, _ = io.WriteString(w, "tagged")
		case "/o/r/releases/latest/download/SHA256SUMS":
			_, _ = io.WriteString(w, "latest")
		default:
			http.NotFound(w, r)
		}
	}))
	defer release.Close()
	mux := http.NewServeMux()
	mux.Handle("GET "+distPath+"{version}/{asset}", releaseDist(release.URL+"/o/r", release.Client()))

	for _, tc := range []struct {
		path, body string
		code       int
	}{
		{"/dist/cappy/v3.141.0/SHA256SUMS", "tagged", http.StatusOK},
		{"/dist/cappy/latest/SHA256SUMS", "latest", http.StatusOK},
		{"/dist/cappy/v3.140.0/SHA256SUMS", "", http.StatusNotFound},
		{"/dist/cappy/v3.141.0/cappy-darwin-arm64", "", http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, tc.path, nil))
		if rec.Code != tc.code || (tc.body != "" && rec.Body.String() != tc.body) {
			t.Errorf("%s: %d %q, want %d %q", tc.path, rec.Code, rec.Body.String(), tc.code, tc.body)
		}
	}
}
