package accounts

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestProviderUsageIsTheSource: the provider's usage endpoint wins even when the
// gateway holds rate-limit headers, because the header is a by-product of
// inference and goes stale; a credential with no headers still reports.
func TestProviderUsageIsTheSource(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v0/management/auth-files":
			_, _ = w.Write([]byte(`{"files":[
              {"provider":"claude","email":"a@b","auth_index":"1","status":"active",
               "quota":{"observed_at":"2020-01-01T00:00:00Z","signals":{"Anthropic-Ratelimit-Unified-7d-Utilization":"0.9"}}},
              {"provider":"codex","email":"a@b","auth_index":"2","status":"active"}]}`))
		case "/v0/management/api-call":
			var in struct {
				AuthIndex string `json:"auth_index"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			body := `{"seven_day":{"utilization":33.0,"resets_at":"2026-12-16T12:00:00Z"}}`
			if in.AuthIndex == "2" {
				body = `{"rate_limit":{"primary_window":{"used_percent":7,"limit_window_seconds":604800,"reset_at":1797495226}}}`
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": body})
		default:
			http.NotFound(w, r)
		}
	}))
	defer gateway.Close()

	reg := &Registry{GatewayURL: gateway.URL, GatewayKey: "k", AskProviders: true}
	snap, err := reg.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range snap.Accounts {
		if a.Provider != "claude" && a.Provider != "codex" {
			continue // openscale is not a gateway auth file
		}
		w := a.Quota.Window
		if a.Quota.Kind != QuotaWindow || w == nil {
			t.Fatalf("%s: quota %+v, want a window", a.ID, a.Quota)
		}
		switch a.Provider {
		case "claude":
			// 90% in the header, 33% from the provider: the provider wins.
			if w.UsedPercentage != 33 {
				t.Errorf("claude used %v, want 33", w.UsedPercentage)
			}
		case "codex":
			if w.UsedPercentage != 7 || w.WindowMinutes != "10080" {
				t.Errorf("codex window %+v, want 7%% of 10080 minutes", w)
			}
		}
	}
}
