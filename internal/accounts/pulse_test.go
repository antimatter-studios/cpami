package accounts

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"cpami/internal/accounts/accountstest"
)

func bucket(label string, success, failed int) map[string]any {
	return map[string]any{"time": label, "success": success, "failed": failed}
}

func pulseOf(t *testing.T, srv *accountstest.Server) Pulse {
	t.Helper()
	return newRegistry(srv).Pulse(context.Background())
}

// Two credentials report overlapping buckets: the sum is per bucket time, and
// the totals are over the buckets returned.
func TestPulseSumsAcrossCredentialsByBucketTime(t *testing.T) {
	srv := accountstest.New(t)
	srv.Set(func(s *accountstest.State) {
		s.AuthFiles = []map[string]any{
			{"provider": "claude", "email": "alice@example.com", "recent_requests": []map[string]any{
				bucket("23:30-23:40", 3, 1), bucket("23:40-23:50", 0, 0), bucket("23:50-00:00", 5, 0),
			}},
			{"provider": "codex", "email": "bob@example.com", "recent_requests": []map[string]any{
				bucket("23:40-23:50", 2, 2), bucket("23:50-00:00", 1, 1), bucket("00:00-00:10", 4, 0),
			}},
			{"provider": "claude", "email": "carol@example.com", "disabled": true}, // no recent_requests at all
		}
	})
	p := pulseOf(t, srv)

	want := []PulseBucket{
		{"23:30-23:40", 3, 1},
		{"23:40-23:50", 2, 2},
		{"23:50-00:00", 6, 1},
		{"00:00-00:10", 4, 0}, // after midnight is newer, though it sorts first as text
	}
	if p.Error != "" {
		t.Fatalf("error = %q", p.Error)
	}
	if fmt.Sprint(p.Buckets) != fmt.Sprint(want) {
		t.Errorf("buckets = %v, want %v", p.Buckets, want)
	}
	if p.Success != 15 || p.Failed != 4 || p.Requests != 19 {
		t.Errorf("success/failed/requests = %d/%d/%d, want 15/4/19", p.Success, p.Failed, p.Requests)
	}
	if p.AsOf.IsZero() {
		t.Error("as_of is missing")
	}
}

// The pulse is the last 12 buckets, so a credential that lists more is cut.
func TestPulseKeepsTheLastTwelveBuckets(t *testing.T) {
	srv := accountstest.New(t)
	var list []map[string]any
	for i := 0; i < 20; i++ { // 22:00 to 01:20, across midnight
		start := (22*60 + i*10) % (24 * 60)
		end := (start + 10) % (24 * 60)
		list = append(list, bucket(fmt.Sprintf("%02d:%02d-%02d:%02d", start/60, start%60, end/60, end%60), 1, 0))
	}
	srv.Set(func(s *accountstest.State) {
		s.AuthFiles = []map[string]any{{"provider": "claude", "recent_requests": list}}
	})
	p := pulseOf(t, srv)

	if len(p.Buckets) != 12 {
		t.Fatalf("buckets = %d, want 12", len(p.Buckets))
	}
	if first, last := p.Buckets[0].Time, p.Buckets[11].Time; first != "23:20-23:30" || last != "01:10-01:20" {
		t.Errorf("window = %s .. %s, want 23:20-23:30 .. 01:10-01:20", first, last)
	}
	if p.Requests != 12 {
		t.Errorf("requests = %d, want 12: only the buckets returned are counted", p.Requests)
	}
}

func TestPulseWithNothingToSumIsZero(t *testing.T) {
	for name, files := range map[string][]map[string]any{
		"no files":          nil,
		"empty list":        {{"provider": "claude", "recent_requests": []map[string]any{}}},
		"null list":         {{"provider": "claude", "recent_requests": nil}},
		"no field":          {{"provider": "codex"}},
		"unreadable labels": {{"provider": "claude", "recent_requests": []map[string]any{bucket("soon", 1, 0), bucket("later", 0, 2)}}},
	} {
		t.Run(name, func(t *testing.T) {
			srv := accountstest.New(t)
			srv.Set(func(s *accountstest.State) { s.AuthFiles = files })
			p := pulseOf(t, srv)

			if p.Error != "" || p.Buckets == nil {
				t.Fatalf("pulse = %+v, want no error and a buckets list", p)
			}
			b, _ := json.Marshal(p)
			if strings.Contains(string(b), `"buckets":null`) {
				t.Errorf("buckets must be a list, never null: %s", b)
			}
			if name == "unreadable labels" {
				// A label that is not a clock time is still counted, in the order met.
				if len(p.Buckets) != 2 || p.Requests != 3 {
					t.Errorf("pulse = %+v, want both buckets and 3 requests", p)
				}
				return
			}
			if len(p.Buckets) != 0 || p.Success != 0 || p.Failed != 0 || p.Requests != 0 {
				t.Errorf("pulse = %+v, want zero", p)
			}
		})
	}
}

// A gateway that fails keeps the shape, says why, and carries no key or address.
func TestPulseGatewayErrorKeepsTheShape(t *testing.T) {
	srv := accountstest.New(t)
	srv.Set(func(s *accountstest.State) { s.GatewayStatus = 502 })
	p := pulseOf(t, srv)

	if p.Error == "" {
		t.Fatal("a failing gateway must set error")
	}
	if p.Buckets == nil || len(p.Buckets) != 0 || p.Requests != 0 {
		t.Errorf("pulse = %+v, want the empty shape", p)
	}
	b, _ := json.Marshal(p)
	for _, leak := range []string{accountstest.ManagementKey, accountstest.UpstreamKey, accountstest.OpenScaleUpstreamKey, srv.URL} {
		if strings.Contains(string(b), leak) {
			t.Errorf("the pulse holds %q: %s", leak, b)
		}
	}
	for _, key := range []string{`"as_of"`, `"buckets":[]`, `"success":0`, `"failed":0`, `"requests":0`, `"error"`} {
		if !strings.Contains(string(b), key) {
			t.Errorf("shape lost %s: %s", key, b)
		}
	}
}

// The gateway rejecting the key, and nothing answering at all, are errors too.
func TestPulseGatewayUnreachableOrRefused(t *testing.T) {
	srv := accountstest.New(t)
	r := newRegistry(srv)
	r.GatewayKey = "not-the-key"
	if p := r.Pulse(context.Background()); p.Error == "" || strings.Contains(p.Error, "not-the-key") {
		t.Errorf("a refused key: error = %q", p.Error)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if p := newRegistry(srv).Pulse(ctx); p.Error == "" || strings.Contains(p.Error, srv.URL) {
		t.Errorf("a cancelled read: error = %q", p.Error)
	}

	if p := NewRegistry().Pulse(context.Background()); p.Error == "" || p.Buckets == nil {
		t.Errorf("an unconfigured gateway: %+v", p)
	}
}

// The pulse is one read of auth-files. It never calls api-key-usage, whose map
// keys are the upstream provider keys, nor the request log, and no provider key
// the gateway lists can reach its answer.
func TestPulseReadsOnlyAuthFilesAndHoldsNoKey(t *testing.T) {
	srv := accountstest.New(t)
	srv.Set(func(s *accountstest.State) {
		s.AuthFiles = []map[string]any{{
			"provider": "claude", "email": "alice@example.com",
			"api-key": accountstest.UpstreamKey, "access_token": accountstest.OpenScaleUpstreamKey,
			"recent_requests": []map[string]any{bucket("10:00-10:10", 7, 0)},
		}}
	})
	p := pulseOf(t, srv)

	if got := srv.Requests(); len(got) != 1 || got[0] != "GET /v0/management/auth-files" {
		t.Errorf("requests = %v, want exactly one read of auth-files", got)
	}
	if p.Requests != 7 {
		t.Errorf("requests = %d, want 7", p.Requests)
	}
	b, _ := json.Marshal(p)
	for _, secret := range []string{accountstest.UpstreamKey, accountstest.OpenScaleUpstreamKey, accountstest.ManagementKey, "alice"} {
		if strings.Contains(string(b), secret) {
			t.Errorf("the pulse holds %q: %s", secret, b)
		}
	}
}
