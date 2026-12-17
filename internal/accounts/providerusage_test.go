package accounts

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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

func TestRateLimitedProviderKeepsLastObservation(t *testing.T) {
	var calls atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v0/management/auth-files":
			_, _ = w.Write([]byte(`{"files":[{"provider":"claude","account":"test","auth_index":"test","status":"active",
				"quota":{"observed_at":"2020-01-01T00:00:00Z","signals":{"Anthropic-Ratelimit-Unified-7d-Utilization":"0.12"}}}]}`))
		case "/v0/management/api-call":
			switch calls.Add(1) {
			case 1:
				_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 200,
					"body": `{"seven_day":{"utilization":13.5,"resets_at":"2030-01-07T12:00:00Z"}}`})
			case 2:
				_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 429,
					"header": http.Header{"Retry-After": {"600"}}, "body": "upstream response details"})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 200,
					"body": `{"seven_day":{"utilization":16,"resets_at":"2030-01-07T12:00:00Z"}}`})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer gateway.Close()
	reg := &Registry{GatewayURL: gateway.URL, GatewayKey: "k", AskProviders: true}
	expire := func() {
		entry := reg.usage["test"]
		entry.next = time.Time{}
		reg.usage["test"] = entry
	}

	first := list(t, reg)["claude:test"]
	window := first.Quota.Window
	if window == nil || window.UsedPercentage != 13.5 || window.RemainingPercentage != 86.5 ||
		window.ResetAt != "2030-01-07T12:00:00Z" || first.observedAt != window.ObservedAt {
		t.Fatalf("initial quota = %+v, freshness = %q", window, first.observedAt)
	}
	expire()
	failed := list(t, reg)["claude:test"]
	if failed.Quota.Window != window || failed.observedAt != first.observedAt ||
		failed.lastError != "provider quota request returned HTTP 429" {
		t.Fatalf("failed refresh: quota = %+v, freshness = %q, error = %q",
			failed.Quota.Window, failed.observedAt, failed.lastError)
	}
	retry := reg.usage["test"].next
	if time.Until(retry) < 9*time.Minute {
		t.Fatalf("the retry boundary %v did not honor Retry-After", retry)
	}
	_ = list(t, reg)
	if got := calls.Load(); got != 2 {
		t.Fatalf("provider calls before Retry-After = %d, want 2", got)
	}
	expire()
	refreshed := list(t, reg)["claude:test"]
	if refreshed.Quota.Window == nil || refreshed.Quota.Window.UsedPercentage != 16 || refreshed.lastError != "" {
		t.Fatalf("quota after recovery = %+v, error = %q", refreshed.Quota.Window, refreshed.lastError)
	}
}

func TestConcurrentProviderReadsShareOneRefresh(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		<-release
		_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 200,
			"body": `{"rate_limit":{"primary_window":{"used_percent":47,"limit_window_seconds":604800,"reset_at":1894017600}}}`})
	}))
	defer gateway.Close()
	reg := &Registry{GatewayURL: gateway.URL}
	var group sync.WaitGroup
	const readers = 8
	for range readers {
		group.Go(func() {
			q, failed := reg.providerQuota(context.Background(), "codex", "one")
			if failed != "" || q.Window == nil || q.Window.UsedPercentage != 47 || q.Window.WindowMinutes != "10080" {
				t.Errorf("quota = %+v, error = %q", q.Window, failed)
			}
		})
	}
	close(release)
	group.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("concurrent provider calls = %d, want 1", got)
	}
}
