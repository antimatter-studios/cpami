package accounts

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"cpami/internal/accounts/accountstest"
)

// signedIn stores the fixture's device token the way an approved flow does.
func signedIn(t *testing.T, r *Registry) {
	t.Helper()
	err := saveSession(r.SessionFile, Session{Token: accountstest.OpenScaleDeviceToken, AccountID: accountstest.OpenScaleAccountID})
	if err != nil {
		t.Fatal(err)
	}
}

func planCalls(srv *accountstest.Server) []accountstest.APIRequest {
	var out []accountstest.APIRequest
	for _, c := range srv.APIRequests() {
		if strings.HasSuffix(c.URL, "/api/cli/plan") {
			out = append(out, c)
		}
	}
	return out
}

// Signed in, the plan's slots become the lanes in use: priority 1 and side 1 is 2,
// from the provider, and the plan is read with the device token as a literal bearer
// and the account header, never $TOKEN$.
func TestPlanSlotsBecomeLiveConcurrency(t *testing.T) {
	srv := accountstest.New(t)
	r := signInRegistry(t, srv)
	signedIn(t, r)
	osc := list(t, r)["openscale:account"]

	c := osc.Capacity.Concurrency
	if !c.Known || c.InUse == nil || *c.InUse != 2 || c.Source != "provider" || c.Reason != "" {
		t.Fatalf("concurrency = %+v (in use %v), want known, 2 in use, from the provider", c, c.InUse)
	}
	if osc.Capacity.LanesTotal != 6 {
		t.Errorf("lanes total = %d, want 6", osc.Capacity.LanesTotal)
	}
	if !osc.Usable || osc.Warning != "" || osc.Status != StatusReady || osc.lastError != "" {
		t.Errorf("a plan read must not change the account: %+v", osc)
	}

	calls := planCalls(srv)
	if len(calls) != 1 {
		t.Fatalf("plan calls = %d, want 1", len(calls))
	}
	p := calls[0]
	if p.Method != "GET" || p.URL != "https://api.openscale.so/api/cli/plan" || p.AuthIndex != accountstest.OpenScaleAuthIndex {
		t.Errorf("plan call = %+v", p)
	}
	if p.Header["Authorization"] != "Bearer "+accountstest.OpenScaleDeviceToken || p.Header["X-Opscale-Account"] != accountstest.OpenScaleAccountID {
		t.Errorf("plan headers = %v, want the device token as a literal and the account", p.Header)
	}
	// Every other OpenScale read still uses the credential's own token.
	for _, c := range srv.APIRequests() {
		if !strings.HasSuffix(c.URL, "/api/cli/plan") && c.Header["Authorization"] != "Bearer $TOKEN$" {
			t.Errorf("%s sent %q", c.URL, c.Header["Authorization"])
		}
	}
	// The token is in no output of the model.
	b, _ := json.Marshal(osc)
	for _, secret := range []string{accountstest.OpenScaleDeviceToken, accountstest.OpenScaleUpstreamKey} {
		if strings.Contains(string(b), secret) {
			t.Errorf("the account holds %q: %s", secret, b)
		}
	}
	if !strings.Contains(string(b), `"in_use": 2`) && !strings.Contains(string(b), `"in_use":2`) {
		t.Errorf("the account JSON does not carry in_use: %s", b)
	}
}

// In use is priority plus side, never clamped to a tier, waiting is not a lane,
// and a real zero is a known zero. lanes_total is the plan's own size: the
// larger of the plan string's number and the largest tier.
func TestConcurrencyNotCappedAndZero(t *testing.T) {
	cases := []struct {
		name                          string
		priority, side, waiting, tier int
		plan                          string
		wantInUse, wantLanes          int
	}{
		{"6 agents running on a 6 agents plan", 6, 0, 3, 6, "6 agents", 6, 6},
		{"first tier of 1 does not cap 2 running", 2, 0, 0, 1, "6 agents", 2, 6},
		{"waiting is not a lane", 1, 1, 7, 6, "6 agents", 2, 6},
		{"a plan that names no tier is not capped", 5, 4, 0, 0, "6 agents", 9, 6},
		{"idle is a known zero", 0, 0, 0, 6, "6 agents", 0, 6},
		// The tiers list every plan the product sells (up to 28 agents); the
		// plan string is what this account bought, so it wins.
		{"a bigger catalogue tier does not inflate the plan", 1, 0, 0, 8, "6 agents", 1, 6},
		{"a tier names the lanes when the plan string does not", 1, 0, 0, 4, "Plus", 1, 4},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := accountstest.New(t)
			srv.Set(func(s *accountstest.State) {
				s.Plan = c.plan
				s.PlanPriority, s.PlanSide, s.PlanWaiting, s.PlanPrioritySlots = c.priority, c.side, c.waiting, c.tier
			})
			r := signInRegistry(t, srv)
			signedIn(t, r)
			osc := list(t, r)["openscale:account"]
			got := osc.Capacity.Concurrency
			if !got.Known || got.InUse == nil || *got.InUse != c.wantInUse {
				t.Errorf("concurrency = %+v (in use %v), want %d", got, got.InUse, c.wantInUse)
			}
			if osc.Capacity.LanesTotal != c.wantLanes {
				t.Errorf("lanes total = %d, want %d", osc.Capacity.LanesTotal, c.wantLanes)
			}
		})
	}
}

// concurrencyOf alone: no slots is not a zero, and a negative count is zero.
func TestConcurrencyOf(t *testing.T) {
	if _, ok := concurrencyOf(planSlots{}); ok {
		t.Error("a plan with no slots must not give a count")
	}
	var p planSlots
	if err := json.Unmarshal([]byte(`{"slots":{"priority":-3,"side":2.0},"tiers":[{"prioritySlots":0},{"prioritySlots":4,"burst":true}]}`), &p); err != nil {
		t.Fatal(err)
	}
	c, ok := concurrencyOf(p)
	if !ok || !c.Known || *c.InUse != 2 || c.tierLanes != 4 {
		t.Errorf("got %+v %v, want 2 in use and 4 tier lanes", c, ok)
	}
}

// A plan answering 401 login_required keeps the count unknown, with the reason, and
// changes nothing about the account: no warning, still usable, still ready.
func TestPlanLoginRequiredKeepsTheCountUnknown(t *testing.T) {
	srv := accountstest.New(t)
	r := signInRegistry(t, srv)
	signedIn(t, r)
	srv.Set(func(s *accountstest.State) { s.DeviceToken = "another-token" }) // the stored one is no longer accepted

	osc := list(t, r)["openscale:account"]
	c := osc.Capacity.Concurrency
	if c.Known || c.InUse != nil || c.Source != "not reported" || c.Reason != "sign in to OpenScale to read the plan" {
		t.Errorf("concurrency = %+v, want unknown with the sign-in reason and no count", c)
	}
	if !osc.Usable || osc.Warning != "" || osc.Status != StatusReady || osc.lastError != "" {
		t.Errorf("a 401 on the plan must not touch the account: usable=%v warning=%q status=%s lastError=%q", osc.Usable, osc.Warning, osc.Status, osc.lastError)
	}
	if osc.Capacity.LanesTotal != 6 { // the plan string still names the size
		t.Errorf("lanes total = %d, want 6 from the plan string", osc.Capacity.LanesTotal)
	}
	// The stored token is kept: a 401 may be a blip, and Forget is the owner's call.
	if s, _ := loadSession(r.SessionFile); !s.SignedIn() {
		t.Error("a 401 must not delete the stored token")
	}
	b, _ := json.Marshal(osc)
	if strings.Contains(string(b), accountstest.OpenScaleDeviceToken) {
		t.Errorf("the account holds the token: %s", b)
	}
}

// Not signed in: no plan call at all, and the same unknown-with-a-reason.
func TestNotSignedInAsksNoPlan(t *testing.T) {
	srv := accountstest.New(t)
	r := signInRegistry(t, srv) // no file
	osc := list(t, r)["openscale:account"]
	c := osc.Capacity.Concurrency
	if c.Known || c.InUse != nil || c.Reason != "sign in to OpenScale to read the plan" {
		t.Errorf("concurrency = %+v", c)
	}
	if n := len(planCalls(srv)); n != 0 {
		t.Errorf("%d plan calls without a sign-in", n)
	}
	if !osc.Usable || osc.Warning != "" {
		t.Errorf("account = %+v", osc)
	}

	// A registry with no session file at all behaves the same, and reads no file.
	if c := list(t, newRegistry(srv))["openscale:account"].Capacity.Concurrency; c.Known || c.Reason != "sign in to OpenScale to read the plan" {
		t.Errorf("no session file: %+v", c)
	}
}

// Forgetting the token (DELETE) makes the next read none again.
func TestForgetMakesTheNextReadUnknown(t *testing.T) {
	srv := accountstest.New(t)
	r := signInRegistry(t, srv)
	signedIn(t, r)
	if c := list(t, r)["openscale:account"].Capacity.Concurrency; !c.Known {
		t.Fatalf("signed in: %+v", c)
	}
	if err := NewLogin(r).Forget(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.SessionFile); !os.IsNotExist(err) {
		t.Errorf("the file survived Forget: %v", err)
	}
	before := len(planCalls(srv))
	c := list(t, r)["openscale:account"].Capacity.Concurrency
	if c.Known || c.InUse != nil || c.Reason != "sign in to OpenScale to read the plan" {
		t.Errorf("after forget: %+v", c)
	}
	if len(planCalls(srv)) != before {
		t.Error("the plan was read with no token")
	}
}

// Other failures of the plan read are unknown with their own words, and the
// account stays as it was.
func TestPlanReadFailuresAreUnknownNotZero(t *testing.T) {
	t.Run("the upstream fails", func(t *testing.T) {
		srv := accountstest.New(t)
		r := signInRegistry(t, srv)
		signedIn(t, r)
		srv.Set(func(s *accountstest.State) { s.PlanStatus = 500 })
		osc := list(t, r)["openscale:account"]
		c := osc.Capacity.Concurrency
		if c.Known || c.InUse != nil || !strings.Contains(c.Reason, "could not be read") || !strings.Contains(c.Reason, "500") {
			t.Errorf("concurrency = %+v", c)
		}
		if !osc.Usable || osc.Warning != "" {
			t.Errorf("account = %+v", osc)
		}
	})
	t.Run("the session file is unreadable", func(t *testing.T) {
		srv := accountstest.New(t)
		r := signInRegistry(t, srv)
		if err := os.MkdirAll(r.SessionFile, 0o700); err != nil { // a directory where the file should be
			t.Fatal(err)
		}
		osc := list(t, r)["openscale:account"]
		c := osc.Capacity.Concurrency
		if c.Known || c.InUse != nil || !strings.Contains(c.Reason, "sign-in file cannot be read") {
			t.Errorf("concurrency = %+v", c)
		}
		if !osc.Usable || osc.Warning != "" {
			t.Errorf("account = %+v", osc)
		}
	})
	t.Run("the session file is corrupt", func(t *testing.T) {
		srv := accountstest.New(t)
		r := signInRegistry(t, srv)
		if err := os.MkdirAll(strings.TrimSuffix(r.SessionFile, "/openscale.json"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(r.SessionFile, []byte(`{"token":"`+testToken+`",`), 0o600); err != nil {
			t.Fatal(err)
		}
		osc := list(t, r)["openscale:account"]
		b, _ := json.Marshal(osc)
		if osc.Capacity.Concurrency.Known || strings.Contains(string(b), testToken) {
			t.Errorf("corrupt file: %s", b)
		}
		if !osc.Usable {
			t.Error("a corrupt sign-in file must not make the account unusable")
		}
	})
}

// A plan that is not usable is still unusable whatever the sign-in says, and a
// failing balance read leaves no concurrency to report.
func TestSignInDoesNotChangeUsability(t *testing.T) {
	srv := accountstest.New(t)
	srv.Set(func(s *accountstest.State) { s.PlanCovered = false })
	r := signInRegistry(t, srv)
	signedIn(t, r)
	osc := list(t, r)["openscale:account"]
	if osc.Usable || osc.Warning != "plan not covering; top-up required" {
		t.Errorf("uncovered plan: usable=%v warning=%q", osc.Usable, osc.Warning)
	}
	if c := osc.Capacity.Concurrency; !c.Known || *c.InUse != 2 {
		t.Errorf("an uncovered plan still reports its lanes: %+v", c)
	}
}
