package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"cpami/internal/accounts"
)

// TestBasePathMount is what a proxy mount needs: /dashboard/... reaches the
// routes, the bare mount redirects to a trailing slash, and a path outside the
// mount is not CPAMI's.
func TestBasePathMount(t *testing.T) {
	w := New(&accounts.Registry{GatewayURL: "http://127.0.0.1:1", GatewayKey: "k"})
	w.BasePath("/dashboard")

	for _, tc := range []struct {
		path   string
		status int
		to     string
	}{
		{"/dashboard", http.StatusMovedPermanently, "/dashboard/"},
		{"/dashboard/healthz", http.StatusOK, ""},
		{"/dashboard/", http.StatusUnauthorized, ""},
		{"/healthz", http.StatusNotFound, ""},
		{"/", http.StatusNotFound, ""},
	} {
		rw := httptest.NewRecorder()
		w.ServeHTTP(rw, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rw.Code != tc.status {
			t.Errorf("%s: status %d, want %d", tc.path, rw.Code, tc.status)
		}
		if tc.to != "" && rw.Header().Get("Location") != tc.to {
			t.Errorf("%s: Location %q, want %q", tc.path, rw.Header().Get("Location"), tc.to)
		}
	}
}

// TestBasePathLinks: a page under the mount sends the browser back under it.
func TestBasePathLinks(t *testing.T) {
	w := New(&accounts.Registry{GatewayURL: "http://127.0.0.1:1", GatewayKey: "k"})
	w.BasePath("/dashboard")
	if got := w.base + "/accounts"; got != "/dashboard/accounts" {
		t.Errorf("mount prefix = %q", got)
	}
}
