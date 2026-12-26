package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand"
	"strings"
	"testing"

	"cpami/internal/accounts/accountstest"
)

func win(id string, used float64) Account {
	a := Account{ID: id, Provider: strings.SplitN(id, ":", 2)[0], Quota: Quota{Kind: QuotaWindow, Window: &Window{Name: "seven_day", UsedPercentage: used}}}
	derive(&a)
	return a
}

func cred(id string, remaining, total float64) Account {
	a := Account{ID: id, Provider: strings.SplitN(id, ":", 2)[0], Quota: Quota{Kind: QuotaCredits, Credits: &Credits{Remaining: remaining, Total: total}}}
	derive(&a)
	return a
}

func plan(id string, headroom *float64) Account {
	a := Account{ID: id, Provider: strings.SplitN(id, ":", 2)[0], Quota: Quota{Kind: QuotaPlan, Plan: &Plan{Covered: true, RateHeadroom: headroom, LanesTotal: 2}}}
	derive(&a)
	return a
}

func idsOf(as []Account) string {
	out := make([]string, len(as))
	for i, a := range as {
		out[i] = a.ID
	}
	return strings.Join(out, " ")
}

// The most quota left comes first, whatever the kind: a window by its unused
// share, credits by the share of the balance left, a plan by its rate headroom
// (one the provider did not report is not an exhausted one). Ties break by
// balance, then id, so the order never depends on the order the accounts came in.
func TestRankByQuotaLeft(t *testing.T) {
	h := func(v float64) *float64 { return &v }
	accs := []Account{
		win("claude:a@x", 42),                 // 0.58
		win("codex:b@x", 10),                  // 0.90
		win("claude:z@x", 10),                 // 0.90, the same as codex:b@x: the id decides
		cred("openrouter:account", 15, 20),    // 0.75
		cred("openrouter:account-2", 75, 100), // 0.75, a larger balance than the one above
		plan("openscale:account", h(0.95)),    // 0.95
		plan("openscale:other", nil),          // unreported headroom: 1
		win("claude:full@x", 99),              // 0.01
	}
	const want = "openscale:other openscale:account claude:z@x codex:b@x openrouter:account-2 openrouter:account claude:a@x claude:full@x"
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 20; i++ {
		rng.Shuffle(len(accs), func(i, j int) { accs[i], accs[j] = accs[j], accs[i] })
		got := append([]Account(nil), accs...)
		rankWithPolicy(got, RouteRule{Rank: "quota"})
		if idsOf(got) != want {
			t.Fatalf("input %s\n got %s\nwant %s", idsOf(accs), idsOf(got), want)
		}
	}
}

// For the opencode agent type the free plan comes before the metered balance,
// however much the balance has left; within a provider the most left is first.
func TestRankOpencodePrefersThePlan(t *testing.T) {
	h := func(v float64) *float64 { return &v }
	accs := []Account{
		cred("openrouter:account", 20, 20),  // 1.00: the fullest account in the list
		plan("openscale:account", h(0.10)),  // 0.10
		cred("openrouter:account-2", 1, 20), // 0.05
		plan("openscale:b", h(0.50)),        // 0.50
	}
	rankWithPolicy(accs, DefaultRoutePolicy().Rules["opencode"])
	if got, want := idsOf(accs), "openscale:b openscale:account openrouter:account openrouter:account-2"; got != want {
		t.Errorf("opencode order\n got %s\nwant %s", got, want)
	}
}

func TestNext(t *testing.T) {
	srv := accountstest.New(t)
	r := newRegistry(srv)
	ctx := context.Background()

	next := func(f Filter, override string) (Account, error) {
		t.Helper()
		a, snap, err := r.Next(ctx, f, override)
		if len(snap.Accounts) == 0 {
			t.Errorf("Next returned no snapshot with err = %v", err)
		}
		return a, err
	}

	// codex:bob and openscale:account both have 90% left; the id breaks the tie.
	if a, err := next(Filter{}, ""); err != nil || a.ID != "codex:bob@example.com" {
		t.Errorf("no filter = %q, %v; want codex:bob@example.com", a.ID, err)
	}
	// Filters narrow before they rank, by Type or Provider.
	if a, err := next(Filter{Type: "claude"}, ""); err != nil || a.ID != "claude:alice@example.com" {
		t.Errorf("claude = %q, %v; want the one usable claude account, not disabled carol", a.ID, err)
	}
	if a, err := next(Filter{Provider: "openrouter"}, ""); err != nil || a.ID != "openrouter:account" {
		t.Errorf("openrouter = %q, %v", a.ID, err)
	}
	// opencode uses OpenScale's free plan; paid OpenRouter is skipped unless
	// the policy explicitly allows it.
	if a, err := next(Filter{Type: "opencode"}, ""); err != nil || a.ID != "openscale:account" {
		t.Errorf("opencode = %q, %v; want the free plan", a.ID, err)
	}
	srv.Set(func(s *accountstest.State) { s.PlanCovered = false })
	if _, err := next(Filter{Type: "opencode"}, ""); !errors.Is(err, ErrNoAccount) {
		t.Errorf("opencode with the plan closed: err = %v, want ErrNoAccount (paid OpenRouter skipped)", err)
	}
	// The cost guard can be lifted for one call, or by the policy.
	dec, _, err := r.Decide(ctx, Filter{Type: "opencode"}, "", NextOptions{AllowPaid: boolPtr(true)})
	if err != nil || dec.Selected == nil || dec.Selected.ID != "openrouter:account" {
		t.Errorf("opencode with allow-paid = %+v, %v; want the balance", dec.Selected, err)
	}
	// The decision explains why OpenRouter was skipped by default.
	dec, _, err = r.Decide(ctx, Filter{Type: "opencode"}, "", NextOptions{})
	if !errors.Is(err, ErrNoAccount) || !strings.Contains(dec.Why, "allow_paid is false") {
		t.Errorf("default opencode decision = %q, %v; want the cost guard reason", dec.Why, err)
	}
	srv.Set(func(s *accountstest.State) { s.TotalUsage = s.TotalCredits })
	if _, err := next(Filter{Type: "opencode"}, ""); !errors.Is(err, ErrNoAccount) {
		t.Errorf("opencode with both closed: err = %v, want ErrNoAccount", err)
	}
	if err := (error)(ErrNoAccount); err.Error() != "no usable account" {
		t.Errorf("ErrNoAccount = %q", err)
	}
	srv.Set(func(s *accountstest.State) { s.PlanCovered, s.TotalUsage = true, 5 })

	if _, err := next(Filter{Type: "nosuch"}, ""); !errors.Is(err, ErrNoAccount) {
		t.Errorf("a provider nobody has: err = %v, want ErrNoAccount", err)
	}
}

// An override is the caller's choice by name: it wins over the ranking and the
// filter, an unusable account is returned too so the caller can see why, and a
// name that is not in the list is ErrNoAccount.
func TestNextOverride(t *testing.T) {
	srv := accountstest.New(t)
	r := newRegistry(srv)
	ctx := context.Background()

	a, _, err := r.Next(ctx, Filter{}, "claude:alice@example.com") // not the best-ranked
	if err != nil || a.ID != "claude:alice@example.com" || !a.Usable {
		t.Errorf("override = %q usable=%v, %v", a.ID, a.Usable, err)
	}
	a, _, err = r.Next(ctx, Filter{Type: "codex"}, "openrouter:account") // the filter does not apply
	if err != nil || a.ID != "openrouter:account" {
		t.Errorf("override against a filter = %q, %v", a.ID, err)
	}
	a, _, err = r.Next(ctx, Filter{}, "claude:carol@example.com") // disabled
	if err != nil || a.ID != "claude:carol@example.com" || a.Usable || a.Status != StatusDisabled || a.Warning != "disabled" {
		t.Errorf("override of a disabled account = %+v, %v; want the account, with its reason", a, err)
	}
	if _, snap, err := r.Next(ctx, Filter{}, "claude:nobody@example.com"); !errors.Is(err, ErrNoAccount) || len(snap.Accounts) == 0 {
		t.Errorf("override of a missing account: err = %v, accounts = %d", err, len(snap.Accounts))
	}
}

// Next records nothing: the same read gives the same answer however often it is
// asked, from this Registry or another, and it sends the gateway no write.
func TestNextIsStateless(t *testing.T) {
	srv := accountstest.New(t)
	ctx := context.Background()
	first := newRegistry(srv)

	var answers []string
	for _, r := range []*Registry{first, first, newRegistry(srv), NewRegistry()} {
		if r.GatewayKey == "" { // a Registry that was never configured has nothing to read
			if _, _, err := r.Next(ctx, Filter{}, ""); !errors.Is(err, ErrNoAccount) {
				t.Errorf("an unconfigured Registry: err = %v, want ErrNoAccount", err)
			}
			continue
		}
		for i := 0; i < 3; i++ {
			a, _, err := r.Next(ctx, Filter{}, "")
			if err != nil {
				t.Fatal(err)
			}
			answers = append(answers, a.ID)
		}
	}
	for _, id := range answers {
		if id != answers[0] {
			t.Fatalf("answers differ: %v", answers)
		}
	}

	// Reading again shows the same accounts: nothing about them moved. A read's own
	// timestamp is the one thing that does, so it is left out.
	snap := func() string {
		s, err := first.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var lines []string
		for _, a := range s.Accounts {
			q, _ := json.Marshal(a.Quota)
			lines = append(lines, a.ID+" "+string(a.Status)+" "+string(q)+" "+a.Warning)
		}
		return strings.Join(lines, "\n")
	}
	before := snap()
	_, _, _ = first.Next(ctx, Filter{}, "")
	if after := snap(); after != before {
		t.Errorf("Next changed the accounts:\nbefore:\n%s\nafter:\n%s", before, after)
	}

	// The only things asked of the gateway are reads (GET) and the api-call that makes one.
	for _, req := range srv.Requests() {
		if !strings.HasPrefix(req, "GET /v0/management/") && req != "POST /v0/management/api-call" {
			t.Errorf("unexpected request %q: Next must write nothing", req)
		}
	}
}
