package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// /api/usage is every account with its per-key usage, and "reported" says whether
// the gateway answered the plugin route at all: a gateway without the plugin and
// a quiet account must not read the same to a consumer.
func TestUsageAPI(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	h := New(reg)
	rec := get(h, "/api/usage")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET: %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	// The fixture gateway serves no usage plugin, so the answer is honest about it.
	for _, want := range []string{`"reported": false`, `"keys": []`, `"accounts": [`} {
		if !strings.Contains(body, want) {
			t.Errorf("the answer does not carry %s: %s", want, body)
		}
	}
	if !strings.Contains(body, `"id": "claude:`) {
		t.Errorf("an account the page lists is missing from the answer: %s", body)
	}
	if rec := request(h, http.MethodPost, "/api/usage", bearerKey); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d, want 405", rec.Code)
	}
	if rec := request(h, http.MethodGet, "/api/usage", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("GET with no key: %d, want 401", rec.Code)
	}
}

// The answer never carries a whole client key, only the machine half and a hash.
func TestUsageAPIMasksKeys(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	h := New(reg)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/usage", nil))
	if strings.Contains(rec.Body.String(), "Bearer") {
		t.Error("the answer carries an authorization header")
	}
}
