package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"cpami/internal/accounts"
	"cpami/internal/accounts/accountstest"
)

func pulseFiles(s *accountstest.State) {
	s.AuthFiles = []map[string]any{
		{"provider": "claude", "email": "alice@example.com", "recent_requests": []map[string]any{
			{"time": "10:00-10:10", "success": 3, "failed": 1},
			{"time": "10:10-10:20", "success": 2, "failed": 0},
		}},
		{"provider": "codex", "email": "bob@example.com", "recent_requests": []map[string]any{
			{"time": "10:10-10:20", "success": 4, "failed": 2},
		}},
	}
}

func TestAPIPulse(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	srv.Set(pulseFiles)
	rec := get(New(reg), "/api/pulse")

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	// The page asks every 5 seconds, so nothing may keep a copy.
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("content type %q", ct)
	}
	var p accounts.Pulse
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("not a pulse: %v: %s", err, rec.Body)
	}
	if len(p.Buckets) != 2 || p.Buckets[1].Success != 6 || p.Buckets[1].Failed != 2 {
		t.Errorf("buckets = %+v, want the 10:10 bucket summed over both credentials", p.Buckets)
	}
	if p.Success != 9 || p.Failed != 3 || p.Requests != 12 || p.AsOf.IsZero() || p.Error != "" {
		t.Errorf("pulse = %+v, want 9/3/12 with an as_of and no error", p)
	}
	for _, secret := range []string{accountstest.UpstreamKey, accountstest.OpenScaleUpstreamKey, accountstest.ManagementKey, "alice@example.com"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Errorf("the pulse holds %q", secret)
		}
	}
}

// It is behind the normal gate: no key off loopback is a 401, and a read from
// loopback needs none, like every other read.
func TestAPIPulseIsGated(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	h := New(reg)
	if rec := request(h, http.MethodGet, "/api/pulse", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("no key: %d, want 401", rec.Code)
	}
	if rec := request(h, http.MethodGet, "/api/pulse", "Bearer wrong"); rec.Code != http.StatusUnauthorized {
		t.Errorf("wrong key: %d, want 401", rec.Code)
	}
	if rec := request(h, http.MethodPost, "/api/pulse", bearerKey); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d, want 405", rec.Code)
	}
}

// A gateway that fails answers 502 with the same shape and an error, so the page
// keeps what it drew.
func TestAPIPulseGatewayError(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)
	if rec := get(h, "/api/pulse"); rec.Code != http.StatusOK { // verifies the key while the gateway is up
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	srv.Set(func(s *accountstest.State) { s.GatewayStatus = 502 })
	rec := get(h, "/api/pulse")

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status %d, want 502: %s", rec.Code, rec.Body)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	var p accounts.Pulse
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Error == "" || p.Buckets == nil || len(p.Buckets) != 0 || p.Requests != 0 {
		t.Errorf("pulse = %+v, want the empty shape with an error", p)
	}
	if !strings.Contains(rec.Body.String(), `"buckets": []`) {
		t.Errorf("buckets must stay a list: %s", rec.Body)
	}
	for _, leak := range []string{accountstest.ManagementKey, accountstest.UpstreamKey, srv.URL} {
		if strings.Contains(rec.Body.String(), leak) {
			t.Errorf("the error holds %q: %s", leak, rec.Body)
		}
	}
}

// The pulse sits on the dashboard only, and the 20-second swap never carries it,
// so a refresh cannot clear the chart.
func TestPulseIsOnTheDashboardOnly(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	h := New(reg)

	for _, path := range []string{"/", "/dashboard"} {
		body := get(h, path).Body.String()
		for _, want := range []string{`id="pulse"`, `/api/pulse`, "10-minute buckets"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s does not contain %q", path, want)
			}
		}
	}
	for _, path := range []string{"/accounts", "/fragment", "/fragment?page=dashboard", "/fragment?page=accounts"} {
		body := get(h, path).Body.String()
		if strings.Contains(body, `id="pulse"`) {
			t.Errorf("%s carries the pulse; only the dashboard has it, and no fragment swaps it", path)
		}
	}
	// The accounts page ships the script too, but with no element it never polls.
	if body := get(h, "/accounts").Body.String(); strings.Contains(body, `class="spark"`) {
		t.Error("the accounts page draws a sparkline")
	}
}
