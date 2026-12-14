package web

import (
	"bytes"
	"os"
	"testing"
	"time"

	"cpami/internal/accounts"
)

// TestPreviewDump renders the dashboard with fixture data and writes it to
// /tmp/cpami-preview.html, so a change to the panels can be looked at without a
// gateway and without a session. It is a development harness, not an assertion:
// CPAMI_PREVIEW unset skips it.
func TestPreviewDump(t *testing.T) {
	out := os.Getenv("CPAMI_PREVIEW")
	if out == "" {
		t.Skip("set CPAMI_PREVIEW to a path to write the rendered dashboard")
	}
	w := New(&accounts.Registry{})
	hours := func(base int64) []int64 {
		points := make([]int64, 24)
		for i := range points {
			points[i] = base + int64(i%5)*base/7
		}
		return points
	}
	asOf, _ := time.Parse(time.RFC3339, "2026-12-14T10:30:00Z")
	headroom := 0.71
	snap := accounts.Snapshot{AsOf: asOf, Accounts: []accounts.Account{
		{
			ID: "claude:chris.alex.thomas@gmail.com", Provider: "claude", Kind: accounts.KindSubscription,
			Status: accounts.StatusReady, Usable: true, Email: "chris.alex.thomas@gmail.com",
			Quota: accounts.Quota{Kind: accounts.QuotaWindow, Window: &accounts.Window{
				Label: "7-day window", UsedPercentage: 68, RemainingPercentage: 32, WindowMinutes: "10080",
				ResetAt: "2026-12-16T12:00:00Z", ObservedAt: "2026-12-14T10:30:00Z",
			}},
		},
		{
			ID: "codex:chris.alex.thomas@gmail.com", Provider: "codex", Kind: accounts.KindSubscription,
			Status: accounts.StatusReady, Usable: true, Email: "chris.alex.thomas@gmail.com",
			Quota: accounts.Quota{Kind: accounts.QuotaWindow, Window: &accounts.Window{
				Label: "7-day window", UsedPercentage: 0, RemainingPercentage: 100, WindowMinutes: "10080",
				ResetAt: "2026-12-19T11:00:00Z", ObservedAt: "2026-12-14T10:30:00Z",
			}},
		},
		{
			ID: "openrouter:account", Provider: "openrouter", Kind: accounts.KindAPIKey,
			Status: accounts.StatusReady, Usable: true,
			Quota: accounts.Quota{Kind: accounts.QuotaCredits, Credits: &accounts.Credits{
				Total: 260, Used: 253.74, Remaining: 6.26, Today: 0.0, Week: 14.3, Month: 61.2, Currency: "USD",
			}},
		},
		{
			ID: "openscale:account", Provider: "openscale", Kind: accounts.KindAPIKey,
			Status: accounts.StatusReady, Usable: true,
			Quota: accounts.Quota{Kind: accounts.QuotaPlan, Plan: &accounts.Plan{
				Name: "unlimited", Covered: true, RateHeadroom: &headroom,
				Limits: &accounts.Limits{RequestsPerMinute: 600, TokensPerMinute: 24000000},
				Peak:   &accounts.Peak{Requests: 366, Tokens: 17040000},
			}},
		},
	}}
	usage := map[string]accounts.AccountKeys{
		"claude:chris.alex.thomas@gmail.com": {Requests: 1637, Tokens: 45500000, Keys: []accounts.KeyUsage{
			{Machine: "homelab", Requests: 1284, Input: 34200000, Output: 4000000, Hourly: hours(48), LastUsed: "2026-12-14T10:29:41Z"},
			{Machine: "personal-macbook", Requests: 312, Input: 5900000, Output: 500000, Hourly: hours(12), LastUsed: "2026-12-14T10:11:02Z"},
			{Machine: "agent-tv", Requests: 41, Input: 850000, Output: 50000, Hourly: hours(2), LastUsed: "2026-12-14T09:58:20Z"},
		}},
		"codex:chris.alex.thomas@gmail.com": {Requests: 12, Tokens: 240000, Keys: []accounts.KeyUsage{
			{Machine: "homelab", Requests: 12, Input: 210000, Output: 30000, Hourly: hours(1)},
		}},
		"openrouter:account": {Requests: 96, Tokens: 2100000, Keys: []accounts.KeyUsage{
			{Machine: "personal-macbook", Requests: 96, Input: 1900000, Output: 200000, Hourly: hours(6)},
		}},
		"openscale:account": {Requests: 420, Tokens: 112800000, Keys: []accounts.KeyUsage{
			{Machine: "homelab", Requests: 402, Input: 108000000, Output: 4400000, Hourly: hours(18)},
			{Machine: "agent-tv", Requests: 18, Input: 380000, Output: 20000, Hourly: hours(2)},
		}},
	}
	data := struct {
		Snapshot accounts.Snapshot
		SignedIn bool
		Routing  accounts.Routing
		Base     string
		Usage    map[string]accounts.AccountKeys
	}{Snapshot: snap, SignedIn: true, Usage: usage}

	var buf bytes.Buffer
	if err := w.tpl.ExecuteTemplate(&buf, "dashboard.html", data); err != nil {
		t.Fatalf("render: %v", err)
	}
	if err := os.WriteFile(out, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
}
