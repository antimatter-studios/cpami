package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"cpami/internal/accounts/accountstest"
)

// /api/routing reads the gateway's strategy and writes one of the three.
func TestRoutingAPI(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)

	rec := get(h, "/api/routing")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"strategy": "fill-first"`) {
		t.Fatalf("GET: %d %s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{`"fill-first"`, `"round-robin"`, `"weighted-round-robin"`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("the answer does not list %s", want)
		}
	}

	// A write goes to the gateway and the answer is the new state.
	rec = request(h, http.MethodPatch, "/api/routing", bearerKey)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("an empty body: %d, want 400", rec.Code)
	}
	rec = patchJSON(t, h, "/api/routing", `{"strategy":"round-robin"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"strategy": "round-robin"`) {
		t.Fatalf("PATCH: %d %s", rec.Code, rec.Body.String())
	}
	if srv.RoutingStrategy() != "round-robin" {
		t.Errorf("the gateway holds %q, want round-robin", srv.RoutingStrategy())
	}

	// An unknown strategy is refused before any call.
	rec = patchJSON(t, h, "/api/routing", `{"strategy":"nope"}`)
	if rec.Code != http.StatusBadGateway {
		t.Errorf("an unknown strategy: %d, want 502", rec.Code)
	}
	if srv.RoutingStrategy() != "round-robin" {
		t.Errorf("a refused write changed the gateway: %q", srv.RoutingStrategy())
	}

	// Another method is 405 with Allow.
	rec = request(h, http.MethodDelete, "/api/routing", bearerKey)
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") == "" {
		t.Errorf("DELETE: %d Allow=%q", rec.Code, rec.Header().Get("Allow"))
	}
	// It needs the key, like every other read.
	if rec := request(h, http.MethodGet, "/api/routing", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("GET with no key: %d, want 401", rec.Code)
	}
	var _ = accountstest.ManagementKey
}

// patchJSON sends a PATCH with a JSON body and the key, like the page does.
func patchJSON(t *testing.T, h http.Handler, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPatch, path, strings.NewReader(body))
	req.Header.Set("Authorization", bearerKey)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// The Accounts page carries the routing control: the three strategies, the
// current one selected, and a save.
func TestPageShowsTheRoutingControl(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	h := New(reg)
	body := get(h, "/accounts").Body.String()
	if !strings.Contains(body, `<select class="routing-select"`) || !strings.Contains(body, `data-do="routing-save"`) {
		t.Fatalf("the page has no routing control")
	}
	for _, want := range []string{`value="fill-first" selected`, `value="round-robin"`, `value="weighted-round-robin"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the control does not carry %s", want)
		}
	}
	// The dashboard does not carry it: the Accounts page is the management surface.
	if body := get(h, "/").Body.String(); strings.Contains(body, `<select class="routing-select"`) {
		t.Error("the dashboard must not carry the routing control")
	}
}
