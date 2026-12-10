package web

import (
	"net/http"
	"strings"
	"testing"
)

// /api/version reads the gateway's own version and the newest release.
func TestVersionAPI(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	h := New(reg)

	rec := get(h, "/api/version")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET: %d %s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{`"version": "v8.1.17"`, `"commit": "b2e9927"`, `"latest": "v8.1.20"`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("the answer does not carry %s", want)
		}
	}
	if rec := request(h, http.MethodPost, "/api/version", bearerKey); rec.Code != http.StatusMethodNotAllowed ||
		rec.Header().Get("Allow") == "" {
		t.Errorf("POST: %d Allow=%q", rec.Code, rec.Header().Get("Allow"))
	}
	if rec := request(h, http.MethodGet, "/api/version", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("GET with no key: %d, want 401", rec.Code)
	}
}
