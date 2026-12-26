package accounts

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cpami/internal/accounts/accountstest"
)

// A rule can choose by priority, exclude/pin accounts, deny a provider or lift
// the paid guard; the explanation names the criterion for each account.
func TestRoutePolicyChoosesDifferentlyAndExplains(t *testing.T) {
	srv := accountstest.New(t)
	r := newRegistry(srv)
	ctx := context.Background()

	// Default: opencode prefers OpenScale, and skips paid OpenRouter.
	dec, _, err := r.Decide(ctx, Filter{Type: "opencode"}, "", NextOptions{})
	if err != nil || dec.Selected == nil || dec.Selected.ID != "openscale:account" {
		t.Fatalf("default opencode = %+v, %v", dec.Selected, err)
	}
	if !strings.Contains(dec.Why, "OpenScale") || !strings.Contains(dec.Why, "deepseek-v4.1-flash") {
		t.Errorf("why = %q, want OpenScale/model rationale", dec.Why)
	}
	srv.Set(func(s *accountstest.State) { s.PlanCovered = false })
	dec, _, err = r.Decide(ctx, Filter{Type: "opencode"}, "", NextOptions{})
	if !errors.Is(err, ErrNoAccount) || !strings.Contains(dec.Why, "allow_paid is false") {
		t.Fatalf("plan closed = %q, %v; want cost guard explanation", dec.Why, err)
	}
	// Every candidate has a reason; OpenRouter's names the paid guard.
	var sawOpenRouter bool
	for _, c := range dec.Candidates {
		if c.Provider == "openrouter" {
			sawOpenRouter = true
			if !strings.Contains(strings.Join(c.Reasons, " "), "paid") {
				t.Errorf("openrouter candidate = %+v, want paid reason", c)
			}
		}
	}
	if !sawOpenRouter {
		t.Errorf("openrouter candidate missing from %+v", dec.Candidates)
	}

	// A policy allowing paid providers selects OpenRouter when OpenScale is closed.
	allowPaid := DefaultRoutePolicy()
	rule := allowPaid.Rules["opencode"]
	rule.AllowPaid = true
	allowPaid.Rules["opencode"] = rule
	dec, _, err = r.Decide(ctx, Filter{Type: "opencode"}, "", NextOptions{Policy: &allowPaid})
	if err != nil || dec.Selected == nil || dec.Selected.ID != "openrouter:account" {
		t.Fatalf("allow_paid = %+v, %v; want openrouter fallback", dec.Selected, err)
	}

	// A policy denying openscale selects OpenRouter even when openscale is usable.
	srv.Set(func(s *accountstest.State) { s.PlanCovered = true })
	deny := DefaultRoutePolicy()
	rule = deny.Rules["opencode"]
	rule.DenyProviders = []string{"openscale"}
	rule.AllowPaid = true
	deny.Rules["opencode"] = rule
	dec, _, err = r.Decide(ctx, Filter{Type: "opencode"}, "", NextOptions{Policy: &deny})
	if err != nil || dec.Selected == nil || dec.Selected.ID != "openrouter:account" {
		t.Fatalf("deny openscale = %+v, %v; want openrouter", dec.Selected, err)
	}
	for _, c := range dec.Candidates {
		if c.ID == "openscale:account" && !strings.Contains(strings.Join(c.Reasons, " "), "denied") {
			t.Errorf("openscale candidate should say denied: %+v", c)
		}
	}

	// Excluding an account and pinning another both work through the same rule.
	quota := DefaultRoutePolicy()
	quota.Default = RouteRule{Rank: "quota", ExcludeAccounts: []string{"claude:alice@example.com"}, Reason: "alice excluded"}
	dec, _, err = r.Decide(ctx, Filter{Type: "claude"}, "", NextOptions{Policy: &quota})
	if !errors.Is(err, ErrNoAccount) {
		t.Fatalf("excluded only claude = %+v, %v; want no account", dec.Selected, err)
	}
	if !strings.Contains(dec.Why, "excluded by policy") {
		t.Errorf("exclusion explanation = %q", dec.Why)
	}
	pin := DefaultRoutePolicy()
	pin.Default = RouteRule{Rank: "quota", Pin: "claude:alice@example.com", Reason: "pin alice"}
	dec, _, err = r.Decide(ctx, Filter{Type: "claude"}, "", NextOptions{Policy: &pin})
	if err != nil || dec.Selected == nil || dec.Selected.ID != "claude:alice@example.com" {
		t.Fatalf("pin = %+v, %v", dec.Selected, err)
	}
	if !strings.Contains(dec.Why, "pin alice") {
		t.Errorf("pin explanation = %q", dec.Why)
	}

	// A policy file loads, validates and saves with the same decisions.
	path := filepath.Join(t.TempDir(), "routing-policy.json")
	if err := SaveRoutePolicy(path, allowPaid); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadRoutePolicy(path)
	if err != nil || !loaded.Rules["opencode"].AllowPaid {
		t.Fatalf("loaded policy = %+v, %v", loaded, err)
	}
	if err := os.WriteFile(path, []byte(`{"version":1,"rules":{"opencode":{"wat":true}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRoutePolicy(path); err == nil || !strings.Contains(err.Error(), "invalid JSON") {
		t.Errorf("unknown field error = %v", err)
	}
}
