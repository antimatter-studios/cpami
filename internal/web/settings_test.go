package web

import (
	"net/http"
	"strings"
	"testing"
)

// /api/settings lists the allowlist and writes one field at a time.
func TestSettingsAPI(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)

	rec := get(h, "/api/settings")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET: %d %s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{
		`"key": "logging-to-file"`, `"kind": "bool"`, `"value": true`,
		`"key": "request-retry"`, `"kind": "int"`, `"value": 0`,
		`"key": "ws-auth"`, `"key": "force-model-prefix"`,
	} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("the list does not carry %s", want)
		}
	}

	// A bool, an int and a string-shaped refusal.
	if rec := patchJSON(t, h, "/api/settings", `{"key":"request-log","value":true}`); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"value": true`) {
		t.Fatalf("PATCH request-log: %d %s", rec.Code, rec.Body.String())
	}
	if got := srv.Setting("request-log"); got != true {
		t.Errorf("the gateway holds %v, want true", got)
	}
	if rec := patchJSON(t, h, "/api/settings", `{"key":"request-retry","value":3}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH request-retry: %d %s", rec.Code, rec.Body.String())
	}
	if got := srv.Setting("request-retry"); got != float64(3) {
		t.Errorf("the gateway holds %v, want 3", got)
	}

	// A wrong type is refused before any call, and so is an unknown key.
	before := srv.Setting("request-retry")
	if rec := patchJSON(t, h, "/api/settings", `{"key":"request-retry","value":"three"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("a string for an int: %d, want 400", rec.Code)
	}
	if rec := patchJSON(t, h, "/api/settings", `{"key":"nope","value":true}`); rec.Code != http.StatusBadRequest {
		t.Errorf("an unknown key: %d, want 400", rec.Code)
	}
	if srv.Setting("request-retry") != before {
		t.Error("a refused write changed the gateway")
	}

	// Another method is 405, and the read needs the key.
	if rec := request(h, http.MethodDelete, "/api/settings", bearerKey); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("DELETE: %d, want 405", rec.Code)
	}
	if rec := request(h, http.MethodGet, "/api/settings", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("GET with no key: %d, want 401", rec.Code)
	}
}
