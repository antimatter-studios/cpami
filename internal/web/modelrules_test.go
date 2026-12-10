package web

import (
	"net/http"
	"strings"
	"testing"
)

// /api/model-rules is the read-only provider exclusion the gateway reports.
func TestModelRulesAPI(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	h := New(reg)
	rec := get(h, "/api/model-rules")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"claude"`) ||
		!strings.Contains(rec.Body.String(), "claude-fable-5") {
		t.Fatalf("GET: %d %s", rec.Code, rec.Body.String())
	}
	if rec := request(h, http.MethodPost, "/api/model-rules", bearerKey); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d, want 405", rec.Code)
	}
	if rec := request(h, http.MethodGet, "/api/model-rules", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("GET with no key: %d, want 401", rec.Code)
	}
}
