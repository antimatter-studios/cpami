package accounts

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatalf("bad time %q", s)
	}
	return v
}

// TestLastKnownSurvivesThrottleAndRestart: a successful provider read is kept on
// disk with when it was live; a new process whose refresh is throttled (HTTP
// 429) still has that reading, marks itself stale and reports the error, and the
// old time stays its observed_at rather than being replaced with now.
func TestLastKnownSurvivesThrottleAndRestart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "quota.json")
	throttle := false
	var calls int
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v0/management/auth-files":
			_, _ = w.Write([]byte(`{"files":[
              {"provider":"claude","email":"a@b","auth_index":"1","status":"active"}]}`))
		case "/v0/management/api-call":
			calls++
			if throttle {
				_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 429, "body": ""})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status_code": 200,
				"body":        `{"seven_day":{"utilization":33.0,"resets_at":"2026-12-23T12:00:00Z"}}`,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer gateway.Close()

	reg := &Registry{GatewayURL: gateway.URL, GatewayKey: "k", AskProviders: true, LastKnownFile: file}
	snap, err := reg.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	live := snap.Accounts[0].Quota.Window.ObservedAt
	if live == "" {
		t.Fatal("the first read has no observed_at")
	}
	if _, errParse := time.Parse(time.RFC3339, live); errParse != nil {
		t.Fatalf("observed_at = %q", live)
	}
	if fi, errStat := os.Stat(file); errStat != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("last-known file: %v, want mode 0600", errStat)
	}

	// A second process (a restart) with the provider throttling: the reading is
	// the one that was last live, and the answer says it is stale.
	throttle = true
	reg2 := &Registry{GatewayURL: gateway.URL, GatewayKey: "k", AskProviders: true, LastKnownFile: file}
	snap2, err := reg2.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	a := snap2.Accounts[0]
	if a.Quota.Window == nil || a.Quota.Window.UsedPercentage != 33 {
		t.Fatalf("quota after throttle = %+v, want the last known 33%%", a.Quota)
	}
	if a.Quota.Window.ObservedAt != live {
		t.Errorf("observed_at = %q, want the last live time %q", a.Quota.Window.ObservedAt, live)
	}
	if !a.Stale() || !strings.Contains(a.RefreshError(), "429") {
		t.Errorf("stale=%v error=%q, want stale with HTTP 429", a.Stale(), a.RefreshError())
	}
	if a.Usable != true {
		t.Errorf("usable = %v, want true from the last known quota", a.Usable)
	}
	raw, _ := json.Marshal(a)
	fr := map[string]any{}
	var full map[string]json.RawMessage
	if err := json.Unmarshal(raw, &full); err == nil {
		_ = json.Unmarshal(full["freshness"], &fr)
	}
	if fr["stale"] != true || fr["observed_at"] != live || fr["last_error"] == nil || fr["failed_at"] == nil {
		t.Errorf("freshness = %v, want stale with the old observed_at, last_error and failed_at", fr)
	}

	// Once the provider answers again, the reading is fresh again.
	throttle = false
	reg3 := &Registry{GatewayURL: gateway.URL, GatewayKey: "k", AskProviders: true, LastKnownFile: file}
	snap3, err := reg3.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	a3 := snap3.Accounts[0]
	if a3.Stale() || a3.RefreshError() != "" {
		t.Errorf("a fresh answer is stale: stale=%v error=%q", a3.Stale(), a3.RefreshError())
	}
	next, errParse := time.Parse(time.RFC3339, a3.Quota.Window.ObservedAt)
	if errParse != nil || next.Before(mustTime(t, live)) {
		t.Errorf("observed_at = %q, is older than %q", a3.Quota.Window.ObservedAt, live)
	}
}

// LastKnownPath is an XDG cache path, not a path in the OS tree: the default is
// ~/.cache/cpami/quota.json (LOCALAPPDATA on Windows), XDG_CACHE_HOME moves
// it, CPAMI_CACHE_FILE overrides both, and no home means nothing is kept.
func TestLastKnownPathIsXDG(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	cases := []struct {
		name string
		goos string
		env  map[string]string
		want string
	}{
		{"home", "linux", map[string]string{"HOME": "/home/a"}, "/home/a/.cache/cpami/quota.json"},
		{"xdg cache", "linux", map[string]string{"HOME": "/home/a", "XDG_CACHE_HOME": "/c"}, "/c/cpami/quota.json"},
		{"override", "linux", map[string]string{"HOME": "/home/a", "CPAMI_CACHE_FILE": "/x/q.json"}, "/x/q.json"},
		{"windows", "windows", map[string]string{"USERPROFILE": `C:\Users\a`, "LOCALAPPDATA": `C:\Users\a\AppData\Local`}, filepath.Join(`C:\Users\a\AppData\Local`, "cpami", "quota.json")},
		{"no home", "linux", map[string]string{}, ""},
	}
	for _, c := range cases {
		if got := LastKnownPath(env(c.env), c.goos); got != c.want {
			t.Errorf("%s: LastKnownPath = %q, want %q", c.name, got, c.want)
		}
	}
}
