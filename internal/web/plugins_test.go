package web

import (
	"net/http"
	"strings"
	"testing"
)

// /api/plugins is the read-only plugin surface: enabled, installed, available.
func TestPluginsAPI(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	h := New(reg)
	rec := get(h, "/api/plugins")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET: %d %s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{`"available": 2`, `"id": "official/b"`, `"installed": true`, `"update_available": true`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("the answer does not carry %s", want)
		}
	}
	if strings.Contains(rec.Body.String(), `"id": "official/a"`) {
		t.Error("an uninstalled plugin must not be in the installed list")
	}
	if rec := request(h, http.MethodPost, "/api/plugins", bearerKey); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d, want 405", rec.Code)
	}
	if rec := request(h, http.MethodGet, "/api/plugins", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("GET with no key: %d, want 401", rec.Code)
	}
}
