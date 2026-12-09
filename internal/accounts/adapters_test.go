package accounts

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"testing"
	"time"

	"cpami/internal/accounts/accountstest"
)

// newRegistry points every adapter at the fixture. Nothing here reaches the
// network: the client refuses, and fails the test for, any other host.
func newRegistry(srv *accountstest.Server) *Registry {
	r := NewRegistry()
	r.HTTP = srv.Client()
	r.GatewayURL = srv.GatewayURL()
	r.GatewayKey = accountstest.ManagementKey
	return r
}

func list(t *testing.T, r *Registry) map[string]Account {
	t.Helper()
	snap, err := r.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]Account{}
	for _, a := range snap.Accounts {
		byID[a.ID] = a
	}
	return byID
}

func TestGatewayAdapter(t *testing.T) {
	srv := accountstest.New(t)
	got := list(t, newRegistry(srv))

	claude := got["claude:alice@example.com"]
	if claude.Quota.Kind != QuotaWindow || claude.Quota.Window == nil {
		t.Fatalf("claude quota = %+v, want a window", claude.Quota)
	}
	w := claude.Quota.Window
	if w.Name != "seven_day" || w.UsedPercentage != 42 || w.RemainingPercentage != 58 {
		t.Errorf("claude window = %+v", w)
	}
	if want := time.Unix(1790000000, 0).UTC().Format(time.RFC3339); w.ResetAt != want {
		t.Errorf("reset_at = %q, want %q", w.ResetAt, want)
	}
	if w.ObservedAt != "2026-12-09T10:00:00Z" {
		t.Errorf("observed_at = %q, want whole-second UTC", w.ObservedAt)
	}
	if !claude.Usable {
		t.Error("claude at 42% should be usable")
	}

	codex := got["codex:bob@example.com"]
	if cw := codex.Quota.Window; cw == nil || cw.Name != "primary" || cw.WindowMinutes != "10080" || cw.Label != "7-day window" {
		t.Errorf("codex window = %+v", codex.Quota.Window)
	}

	carol := got["claude:carol@example.com"]
	if carol.Usable || !carol.Disabled {
		t.Errorf("disabled account: usable=%v disabled=%v", carol.Usable, carol.Disabled)
	}
	if carol.BackAt != "2026-12-10T07:00:00Z" {
		t.Errorf("back_at = %q, want the retry time normalised to UTC", carol.BackAt)
	}
	if carol.Warning != "disabled" {
		t.Errorf("a disabled account says so in its warning, even with an unknown quota: %q", carol.Warning)
	}
	if carol.Quota.Kind != QuotaUnknown || carol.Quota.Reason == "" {
		t.Errorf("an account without signals must say why: %+v", carol.Quota)
	}
}

func TestGatewayErrorStillListsAnAccount(t *testing.T) {
	srv := accountstest.New(t)
	srv.Set(func(s *accountstest.State) { s.GatewayStatus = 502 })
	got := list(t, newRegistry(srv))

	g, ok := got["gateway:error"]
	if !ok {
		t.Fatalf("a failing gateway must still appear in the list, got %v", got)
	}
	if g.lastError == "" || g.Warning == "" || g.Quota.Kind != QuotaUnknown {
		t.Errorf("gateway error account = %+v", g)
	}
	if g.Usable {
		t.Error("the gateway:error row must never be usable, or next could recommend it")
	}
	b, _ := json.Marshal(g)
	if !strings.Contains(string(b), `"last_error":"`) {
		t.Errorf("freshness.last_error missing from %s", b)
	}
}

// OpenRouter is read through the gateway: the credential is listed under
// openai-compatibility and its balance comes from api-call. CPAMI holds no
// OpenRouter key and dials no OpenRouter host (the fixture client enforces that).
func TestOpenRouterAdapterReadsThroughTheGateway(t *testing.T) {
	srv := accountstest.New(t)
	got := list(t, newRegistry(srv))

	or := got["openrouter:account"]
	c := or.Quota.Credits
	if or.Quota.Kind != QuotaCredits || c == nil {
		t.Fatalf("quota = %+v, want credits", or.Quota)
	}
	if c.Total != 20 || c.Used != 5 || c.Remaining != 15 || c.Today != 0.5 || c.Week != 2 || c.Month != 4 || c.Currency != "USD" {
		t.Errorf("credits = %+v", c)
	}
	if !or.Usable || or.Kind != KindAPIKey || or.Source != "gateway" {
		t.Errorf("account = %+v, want a usable api-key account with source gateway", or)
	}
	if or.observedAt == "" {
		t.Error("the gateway just asked OpenRouter, so the reading has an observed_at")
	}

	// What the gateway was asked to call: a GET of /credits and of /key, nothing else.
	want := []string{"GET https://openrouter.ai/api/v1/credits", "GET https://openrouter.ai/api/v1/key"}
	if calls := srv.APICallsTo("openrouter"); strings.Join(calls, "|") != strings.Join(want, "|") {
		t.Errorf("api-calls = %v, want %v", calls, want)
	}
	// CPAMI itself spoke only to the gateway: no provider path, no upstream key.
	for _, req := range srv.Requests() {
		if strings.Contains(req, "openrouter") || strings.Contains(req, "openscale") {
			t.Errorf("CPAMI called %q; providers are read through the gateway only", req)
		}
	}
	// OpenScale is read the same way.
	if osc := got["openscale:account"]; osc.Source != "gateway" {
		t.Errorf("openscale source = %q, want gateway", osc.Source)
	}
	if len(got) != 5 {
		t.Errorf("accounts = %d, want 5 (alice, bob, carol, openrouter, openscale)", len(got))
	}

	// The upstream api-key the gateway lists, and the masked key label OpenRouter
	// answers with, never reach the model.
	all, _ := json.Marshal(got)
	for _, secret := range []string{accountstest.UpstreamKey, accountstest.OpenScaleUpstreamKey, accountstest.ManagementKey, "sk-or-v1-fix"} {
		if strings.Contains(string(all), secret) {
			t.Errorf("the account list holds %q", secret)
		}
	}
}

func TestOpenRouterEmptyBalanceIsNotUsable(t *testing.T) {
	srv := accountstest.New(t)
	srv.Set(func(s *accountstest.State) { s.TotalUsage = 20 })
	if got := list(t, newRegistry(srv))["openrouter:account"]; got.Usable || got.BackAt != "" || got.Warning != "top-up required" {
		t.Errorf("empty balance: usable=%v back_at=%q warning=%q; want unusable, no back_at, warning top-up required",
			got.Usable, got.BackAt, got.Warning)
	}
}

// When the gateway cannot resolve the credential, the account stays in the list
// with an unknown quota and the reason. The list does not fail.
func TestOpenRouterUnresolvableCredentialStaysVisible(t *testing.T) {
	cases := []struct {
		name   string
		status int
		msg    string
	}{
		{"400 credential not found", 400, "auth credential not found for auth_index"},
		{"404", 404, "not found"},
		{"501", 501, "not implemented"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := accountstest.New(t)
			srv.Set(func(s *accountstest.State) { s.APICallStatus, s.APICallError = c.status, c.msg })
			got := list(t, newRegistry(srv))

			or, ok := got["openrouter:account"]
			if !ok {
				t.Fatalf("an unresolvable credential must still be listed: %v", got)
			}
			if or.Quota.Kind != QuotaUnknown || or.Quota.Reason != "gateway api-call cannot resolve API-key credentials" {
				t.Errorf("quota = %+v", or.Quota)
			}
			if or.Source != "gateway" || or.Kind != KindAPIKey || or.lastError != "" {
				t.Errorf("account = %+v: a gateway that cannot answer is not a provider error", or)
			}
			// Unknown quota is never usable, and always says so in the same words.
			if or.Usable || or.BackAt != "" ||
				or.Warning != "quota not reported: gateway api-call cannot resolve API-key credentials" {
				t.Errorf("usable=%v back_at=%q warning=%q", or.Usable, or.BackAt, or.Warning)
			}
			flat := flatOf(t, or)
			if flat["back_at"] != nil {
				t.Errorf("back_at must be null when it is not a timestamp: %v", flat["back_at"])
			}
			if flat["provider"] != "openrouter" || flat["usable"] != false || flat["account"] != "openrouter:account" || flat["id"] != "openrouter:account" ||
				flat["type"] != "openrouter" || flat["five_hour"] != nil || flat["seven_day"] != nil ||
				flat["usd"] != nil || flat["plan"] != nil || flat["freshness"] == nil ||
				flat["warning"] != "quota not reported: gateway api-call cannot resolve API-key credentials" {
				t.Errorf("flat block = %v", flat)
			}
			if got["claude:alice@example.com"].Quota.Kind != QuotaWindow {
				t.Error("the rest of the list must be unaffected")
			}
		})
	}
}

func TestOpenRouterOtherFailuresAreErrors(t *testing.T) {
	srv := accountstest.New(t)
	// A 400 that is not "credential not found" is a real error, not "cannot resolve".
	srv.Set(func(s *accountstest.State) { s.APICallStatus, s.APICallError = 400, "invalid request body" })
	if got := list(t, newRegistry(srv))["openrouter:account"]; got.Quota.Kind != QuotaUnknown || got.lastError == "" || got.Usable ||
		got.Quota.Reason == "gateway api-call cannot resolve API-key credentials" {
		t.Errorf("a plain 400 must be an error with a reason: %+v", got)
	}

	// OpenRouter itself refusing the credential, inside a 200 api-call.
	srv.Set(func(s *accountstest.State) { s.APICallStatus, s.OpenRouterStatus = 0, 401 })
	got := list(t, newRegistry(srv))["openrouter:account"]
	if got.Quota.Kind != QuotaUnknown || got.lastError == "" || got.Usable || !strings.Contains(got.lastError, "401") || got.Source != "gateway" {
		t.Errorf("an upstream 401 must show as unknown with the status: %+v", got)
	}
}

func TestOpenRouterGatewayListing(t *testing.T) {
	// No openrouter entry: nothing to list, and no api-call.
	srv := accountstest.New(t)
	srv.Set(func(s *accountstest.State) { s.OpenAICompat = nil })
	if _, ok := list(t, newRegistry(srv))["openrouter:account"]; ok {
		t.Error("a gateway without an openrouter entry has no openrouter account")
	}
	if calls := srv.APICalls(); len(calls) != 0 {
		t.Errorf("api-calls = %v, want none", calls)
	}

	// A disabled provider is listed, with the reason, and is not usable.
	srv.Set(func(s *accountstest.State) {
		s.OpenAICompat = []map[string]any{{
			"name": "openrouter", "disabled": true,
			"api-key-entries": []map[string]any{{"api-key": accountstest.UpstreamKey, "auth-index": accountstest.OpenRouterAuthIndex}},
		}}
	})
	or := list(t, newRegistry(srv))["openrouter:account"]
	if !or.Disabled || or.Usable || or.BackAt != "" || or.Warning != "disabled" || or.Quota.Kind != QuotaUnknown || or.Quota.Reason == "" {
		t.Errorf("disabled openrouter = %+v", or)
	}
	if calls := srv.APICalls(); len(calls) != 0 {
		t.Errorf("a disabled provider must not be asked for credits: %v", calls)
	}

	// A second credential gets its own row; the first keeps its id.
	srv.Set(func(s *accountstest.State) {
		s.OpenAICompat = []map[string]any{{
			"name": "OpenRouter", "base-url": "https://or.example/api/v1/",
			"api-key-entries": []map[string]any{
				{"api-key": "k1", "auth-index": accountstest.OpenRouterAuthIndex},
				{"api-key": "k2", "auth-index": "other-index"},
			},
		}}
	})
	got := list(t, newRegistry(srv))
	if got["openrouter:account"].Quota.Kind != QuotaCredits {
		t.Errorf("first credential = %+v", got["openrouter:account"])
	}
	second, ok := got["openrouter:account-2"]
	if !ok || second.Quota.Reason != "gateway api-call cannot resolve API-key credentials" {
		t.Errorf("second credential = %+v, %v", second, ok)
	}
	if calls := srv.APICallsTo("or.example"); len(calls) == 0 || calls[0] != "GET https://or.example/api/v1/credits" {
		t.Errorf("the gateway entry's own base-url must be used: %v", calls)
	}

	// A gateway that has no such endpoint (404) lists no openrouter account and no error.
	srv.Set(func(s *accountstest.State) { s.OpenAICompat = nil })
	r := newRegistry(srv)
	r.GatewayURL = srv.GatewayURL() + "/nosuch" // every path under it is a 404
	if got, _ := r.openRouterAccounts(context.Background()); len(got) != 0 {
		t.Errorf("a 404 listing must give no account: %+v", got)
	}
}

// OpenScale is read through the gateway, like OpenRouter: its credential and
// auth_index come from openai-compatibility and the three reads are api-calls.
func TestOpenScaleAdapter(t *testing.T) {
	srv := accountstest.New(t)
	r := newRegistry(srv)
	r.OpenScaleLanes = 2 // the plan string must win over this
	osc := list(t, r)["openscale:account"]

	p := osc.Quota.Plan
	if osc.Quota.Kind != QuotaPlan || p == nil {
		t.Fatalf("quota = %+v, want plan", osc.Quota)
	}
	if osc.Source != "gateway" || osc.Kind != KindAPIKey {
		t.Errorf("account = %+v, want an api-key account with source gateway", osc)
	}
	if osc.observedAt == "" {
		t.Error("the gateway just asked OpenScale, so the reading has an observed_at")
	}
	if p.Name != "6-agent plan" || p.LanesTotal != 6 {
		t.Errorf(`plan "6 agents": name=%q lanes=%d, want "6-agent plan" and 6`, p.Name, p.LanesTotal)
	}
	if !p.Covered || p.BalanceUSD != 12.5 || p.Spent24hUSD != 1 {
		t.Errorf("plan money = %+v", p)
	}
	if p.Limits == nil || p.Limits.RequestsPerMinute != 100 || p.Limits.TokensPerMinute != 100000 {
		t.Errorf("limits = %+v", p.Limits)
	}
	if p.RateHeadroom == nil || *p.RateHeadroom != 0.9 { // 1 - 10/100, tighter than 1 - 5000/100000
		t.Errorf("headroom = %v, want 0.9", p.RateHeadroom)
	}
	if p.Usage == nil || p.Usage.Requests != 42 || p.Usage.InputTokens != 1000 || len(p.Usage.Models) != 1 {
		t.Errorf("usage = %+v", p.Usage)
	}
	if p.Since != "2026-12-01T00:00:00Z" {
		t.Errorf("since = %q", p.Since)
	}
	// CPAMI reserves no lane, so it reports the plan's lanes and nothing about free ones.
	if osc.Capacity == nil || osc.Capacity.LanesTotal != 6 || osc.Capacity.Concurrency.Known {
		t.Errorf("capacity = %+v", osc.Capacity)
	}
	if !osc.Usable {
		t.Error("a covered plan with rate headroom is usable")
	}

	// The gateway was asked for the three /api/cli reads, at the host its entry names
	// (https://api.openscale.so/v1 gives https://api.openscale.so/api/cli), and nothing else.
	want := []string{
		"GET https://api.openscale.so/api/cli/balance",
		"GET https://api.openscale.so/api/cli/limits",
		"GET https://api.openscale.so/api/cli/usage",
	}
	calls := srv.APICallsTo("openscale")
	sort.Strings(calls) // the three reads run at the same time
	if strings.Join(calls, "|") != strings.Join(want, "|") {
		t.Errorf("api-calls = %v, want %v", calls, want)
	}
	// CPAMI itself dialed no OpenScale path, and the credential's key is nowhere in the model.
	for _, req := range srv.Requests() {
		if strings.Contains(req, "openscale") {
			t.Errorf("CPAMI called %q; OpenScale is read through the gateway only", req)
		}
	}
	b, _ := json.Marshal(osc)
	if strings.Contains(string(b), accountstest.OpenScaleUpstreamKey) {
		t.Errorf("the account holds the upstream key: %s", b)
	}

	// A plan string without a number falls back to the configured lane count.
	srv.Set(func(s *accountstest.State) { s.Plan = "Plus" })
	r.OpenScaleLanes = 3
	if got := list(t, r)["openscale:account"]; got.Quota.Plan.LanesTotal != 3 || got.Quota.Plan.Name != "Plus" {
		t.Errorf("fallback plan = %+v", got.Quota.Plan)
	}

	// Not covered: unusable, with the reason.
	srv.Set(func(s *accountstest.State) { s.PlanCovered = false })
	if got := list(t, r)["openscale:account"]; got.Usable || got.BackAt != "" || got.Warning != "plan not covering; top-up required" {
		t.Errorf("uncovered plan: usable=%v back_at=%q warning=%q", got.Usable, got.BackAt, got.Warning)
	}

	// At the per-minute limit: unusable, with the reason.
	srv.Set(func(s *accountstest.State) { s.PlanCovered, s.PeakRequests = true, 100 })
	if got := list(t, r)["openscale:account"]; got.Usable || got.Warning != "rate limit reached; wait for the minute window" {
		t.Errorf("plan at its limit: usable=%v warning=%q", got.Usable, got.Warning)
	}
}

// The /api/cli base comes from the entry's base-url, and falls back to the
// package default only when the entry names none.
func TestOpenScaleBaseFollowsTheGatewayEntry(t *testing.T) {
	cases := []struct{ name, baseURL, want string }{
		{"the inference base", "https://api.openscale.so/v1", "GET https://api.openscale.so/api/cli/balance"},
		{"a trailing slash", "https://api.openscale.so/v1/", "GET https://api.openscale.so/api/cli/balance"},
		{"another host", "https://os.example/v1", "GET https://os.example/api/cli/balance"},
		{"a path prefix", "https://os.example/gw/v1", "GET https://os.example/gw/api/cli/balance"},
		{"no base-url", "", "GET https://api.openscale.so/api/cli/balance"},
		{"not a URL", "openscale", "GET https://api.openscale.so/api/cli/balance"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := accountstest.New(t)
			srv.Set(func(s *accountstest.State) {
				s.OpenAICompat = []map[string]any{{
					"name": "openscale", "base-url": c.baseURL,
					"api-key-entries": []map[string]any{{"api-key": accountstest.OpenScaleUpstreamKey, "auth-index": accountstest.OpenScaleAuthIndex}},
				}}
			})
			if got := list(t, newRegistry(srv))["openscale:account"]; got.Quota.Kind != QuotaPlan {
				t.Fatalf("quota = %+v, want a plan", got.Quota)
			}
			found := false
			for _, call := range srv.APICalls() {
				found = found || call == c.want
			}
			if !found {
				t.Errorf("api-calls = %v, want one %q", srv.APICalls(), c.want)
			}
		})
	}

	// The package default is where the gateway is told to call when its entry names
	// no base-url; a Registry may point it elsewhere without touching the global.
	srv := accountstest.New(t)
	srv.Set(func(s *accountstest.State) {
		s.OpenAICompat = []map[string]any{{
			"name":            "openscale",
			"api-key-entries": []map[string]any{{"auth-index": accountstest.OpenScaleAuthIndex}},
		}}
	})
	r := newRegistry(srv)
	r.OpenScaleURL = "https://fallback.example/"
	list(t, r)
	calls := srv.APICallsTo("fallback.example")
	sort.Strings(calls)
	if want := "GET https://fallback.example/api/cli/balance|GET https://fallback.example/api/cli/limits|GET https://fallback.example/api/cli/usage"; strings.Join(calls, "|") != want {
		t.Errorf("api-calls = %v, want the three reads at the fallback host", srv.APICalls())
	}
}

// Without a credential the gateway can use, the account stays in the list: unknown,
// never usable, with the reason and the gateway as its source. It is the same
// shape as OpenRouter, and no api-call is made.
func TestOpenScaleWithoutAGatewayCredentialStaysVisible(t *testing.T) {
	const reason = "gateway lists no auth_index for the openscale credential"
	cases := []struct {
		name   string
		compat []map[string]any
	}{
		{"no openscale entry", []map[string]any{{"name": "openrouter", "api-key-entries": []map[string]any{{"auth-index": accountstest.OpenRouterAuthIndex}}}}},
		{"an empty list", nil},
		{"an entry with no credentials", []map[string]any{{"name": "openscale", "base-url": "https://api.openscale.so/v1"}}},
		{"a credential with no auth-index", []map[string]any{{"name": "openscale", "api-key-entries": []map[string]any{{"api-key": accountstest.OpenScaleUpstreamKey}}}}},
		{"the name in another case, with no auth-index", []map[string]any{{"name": "OpenScale", "api-key-entries": []map[string]any{{"api-key": "k"}}}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := accountstest.New(t)
			srv.Set(func(s *accountstest.State) { s.OpenAICompat = c.compat })
			osc, ok := list(t, newRegistry(srv))["openscale:account"]
			if !ok {
				t.Fatal("a missing credential must still be listed")
			}
			if osc.Quota.Kind != QuotaUnknown || osc.Quota.Reason != reason || osc.Source != "gateway" || osc.Kind != KindAPIKey {
				t.Errorf("account = %+v", osc)
			}
			if osc.Usable || osc.Status != StatusUnreported || osc.Warning != "quota not reported: "+reason || osc.BackAt != "" {
				t.Errorf("usable=%v status=%q warning=%q back_at=%q", osc.Usable, osc.Status, osc.Warning, osc.BackAt)
			}
			if calls := srv.APICallsTo("openscale"); len(calls) != 0 {
				t.Errorf("api-calls = %v, want none", calls)
			}
		})
	}

	// A disabled entry is listed, switched off, and not asked.
	srv := accountstest.New(t)
	srv.Set(func(s *accountstest.State) {
		s.OpenAICompat = []map[string]any{{
			"name": "openscale", "disabled": true,
			"api-key-entries": []map[string]any{{"auth-index": accountstest.OpenScaleAuthIndex}},
		}}
	})
	osc := list(t, newRegistry(srv))["openscale:account"]
	if !osc.Disabled || osc.Usable || osc.Status != StatusDisabled || osc.Warning != "disabled" || osc.Quota.Kind != QuotaUnknown {
		t.Errorf("disabled openscale = %+v", osc)
	}
	if calls := srv.APICallsTo("openscale"); len(calls) != 0 {
		t.Errorf("a disabled provider must not be asked: %v", calls)
	}
}

func TestOpenScaleFailuresStayVisible(t *testing.T) {
	// The gateway refuses the auth_index: the same "cannot resolve" reason as OpenRouter,
	// and not a provider error.
	srv := accountstest.New(t)
	srv.Set(func(s *accountstest.State) {
		s.OpenAICompat = []map[string]any{{
			"name":            "openscale",
			"api-key-entries": []map[string]any{{"auth-index": "not-an-index-the-gateway-knows"}},
		}}
	})
	osc := list(t, newRegistry(srv))["openscale:account"]
	if osc.Quota.Kind != QuotaUnknown || osc.Quota.Reason != "gateway api-call cannot resolve API-key credentials" ||
		osc.lastError != "" || osc.Usable || osc.Source != "gateway" {
		t.Errorf("an index the gateway does not know = %+v", osc)
	}

	// OpenScale itself failing, inside a 200 api-call.
	srv = accountstest.New(t)
	srv.Set(func(s *accountstest.State) { s.OpenScaleStatus = 500 })
	osc = list(t, newRegistry(srv))["openscale:account"]
	if osc.Quota.Kind != QuotaUnknown || osc.Usable || osc.Source != "gateway" ||
		!strings.Contains(osc.lastError, "500") || !strings.Contains(osc.lastError, "openscale") {
		t.Errorf("an upstream 500 must show as unknown with the status: %+v", osc)
	}

	// The gateway failing the api-call.
	srv = accountstest.New(t)
	srv.Set(func(s *accountstest.State) { s.APICallStatus, s.APICallError = 502, "bad gateway" })
	got := list(t, newRegistry(srv))
	if osc := got["openscale:account"]; osc.Quota.Kind != QuotaUnknown || osc.Usable || osc.lastError == "" {
		t.Errorf("a failing api-call = %+v", osc)
	}
	if got["claude:alice@example.com"].Quota.Kind != QuotaWindow {
		t.Error("the rest of the list must be unaffected")
	}

	// The gateway failing to list its providers.
	srv = accountstest.New(t)
	srv.Set(func(s *accountstest.State) { s.OpenAICompat = nil })
	r := newRegistry(srv)
	r.GatewayURL = srv.GatewayURL() + "/nosuch" // every path under it is a 404: a gateway without the endpoint
	if got, _ := r.openScaleAccounts(context.Background()); len(got) != 1 || got[0].Quota.Reason != "gateway lists no auth_index for the openscale credential" {
		t.Errorf("a gateway without the endpoint has no openscale entry: %+v", got)
	}
}

// Every adapter sends the management key and nothing else: there is no provider
// key, so a rejected management key leaves OpenRouter and OpenScale as unknown as
// the gateway's own accounts.
func TestAdaptersSendTheirOwnKey(t *testing.T) {
	srv := accountstest.New(t)
	r := newRegistry(srv)
	r.GatewayKey = "wrong"
	got := list(t, r)
	if _, ok := got["gateway:error"]; !ok {
		t.Errorf("a rejected management key must list the gateway error: %v", got)
	}
	for _, id := range []string{"openrouter:account", "openscale:account"} {
		if a := got[id]; a.Quota.Kind != QuotaUnknown || a.Usable || a.lastError == "" || a.Source != "gateway" {
			t.Errorf("%s with a rejected management key = %+v", id, a)
		}
	}
	if calls := srv.APICalls(); len(calls) != 0 {
		t.Errorf("a rejected management key must reach no upstream: %v", calls)
	}
}

func TestMissingKeysSkipAdapters(t *testing.T) {
	srv := accountstest.New(t)
	r := NewRegistry()
	r.GatewayURL = srv.GatewayURL()
	if got := list(t, r); len(got) != 0 {
		t.Errorf("no keys must list nothing, got %v", got)
	}
	if reqs := srv.Requests(); len(reqs) != 0 {
		t.Errorf("no keys must make no requests, got %v", reqs)
	}
}

// flatOf marshals an account the way the API does and returns the object.
func flatOf(t *testing.T, a Account) map[string]any {
	t.Helper()
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestFlatBlock(t *testing.T) {
	srv := accountstest.New(t)
	got := list(t, newRegistry(srv))

	for _, key := range []string{"account", "type", "provider", "usable", "back_at", "warning", "five_hour", "seven_day", "usd", "plan", "freshness", "quota", "id"} {
		for id, a := range got {
			if _, ok := flatOf(t, a)[key]; !ok {
				t.Errorf("%s: key %q missing; every key must always be present", id, key)
			}
		}
	}
	// back_at and warning are null, not missing, when an account has none.
	if alice := flatOf(t, got["claude:alice@example.com"]); alice["back_at"] != nil || alice["warning"] != nil {
		t.Errorf("a usable window account has no back_at or warning: %v / %v", alice["back_at"], alice["warning"])
	}

	claude := flatOf(t, got["claude:alice@example.com"])
	if claude["account"] != "claude:alice@example.com" || claude["account"] != claude["id"] || claude["type"] != "claude" {
		t.Errorf("claude account/type = %v/%v; account is the whole id", claude["account"], claude["type"])
	}
	if claude["five_hour"] != nil {
		t.Errorf("claude five_hour = %v, want null: Claude has no 5-hour window upstream", claude["five_hour"])
	}
	if sd, _ := claude["seven_day"].(map[string]any); sd == nil || sd["used_percentage"] != 42.0 {
		t.Errorf("claude seven_day = %v", claude["seven_day"])
	}
	if claude["usd"] != nil || claude["plan"] != nil {
		t.Errorf("a window account has no usd or plan: %v %v", claude["usd"], claude["plan"])
	}
	fr, _ := claude["freshness"].(map[string]any)
	if fr["source"] != "gateway" || fr["observed_at"] != "2026-12-09T10:00:00Z" || fr["last_error"] != nil {
		t.Errorf("claude freshness = %v", fr)
	}
	if q, _ := claude["quota"].(map[string]any); q == nil || q["kind"] != "window" {
		t.Errorf("the typed quota must stay: %v", claude["quota"])
	}

	// Codex: the gateway names the window "primary"; its 10080 minutes make it
	// seven_day. five_hour stays null (the secondary window is 0 minutes).
	codex := flatOf(t, got["codex:bob@example.com"])
	if codex["five_hour"] != nil {
		t.Errorf("codex five_hour = %v, want null", codex["five_hour"])
	}
	if sd, _ := codex["seven_day"].(map[string]any); sd == nil || sd["name"] != "primary" {
		t.Errorf("codex seven_day = %v", codex["seven_day"])
	}
	if codex["warning"] != nil {
		t.Errorf("a 10080-minute window is seven_day, not a surprise: warning = %v", codex["warning"])
	}

	or := flatOf(t, got["openrouter:account"])
	usd, _ := or["usd"].(map[string]any)
	if usd["balance"] != 15.0 || usd["today"] != 0.5 || usd["week"] != 2.0 {
		t.Errorf("openrouter usd = %v", or["usd"])
	}
	if or["account"] != "openrouter:account" || or["type"] != "openrouter" || or["five_hour"] != nil || or["seven_day"] != nil {
		t.Errorf("openrouter flat = %v", or)
	}
	if fr, _ := or["freshness"].(map[string]any); fr["source"] != "gateway" || fr["observed_at"] == nil {
		t.Errorf("openrouter is read through the gateway, just now: %v", or["freshness"])
	}
	if got["openrouter:account"].Source != "gateway" || got["openscale:account"].Source != "gateway" {
		t.Error("OpenRouter and OpenScale are both read through the gateway")
	}

	osc := flatOf(t, got["openscale:account"])
	plan, _ := osc["plan"].(map[string]any)
	if plan["name"] != "6-agent plan" || plan["lanes_total"] != 6.0 {
		t.Errorf("openscale plan = %v", osc["plan"])
	}
	if osc["usd"] != nil {
		t.Errorf("a plan account has no usd block: %v", osc["usd"])
	}
}

func TestWindowSlots(t *testing.T) {
	win := func(name, minutes string) Account {
		return Account{ID: "x:y", Provider: "x", Quota: Quota{Kind: QuotaWindow, Window: &Window{Name: name, WindowMinutes: minutes}}}
	}
	cases := []struct {
		name, minutes    string
		five, seven, odd bool
	}{
		{"seven_day", "", false, true, false},
		{"five_hour", "", true, false, false},
		{"primary", "10080", false, true, false},
		{"primary", "300", true, false, false},
		{"mystery", "", false, true, true},
		{"mystery", "60", false, true, true},
	}
	for _, c := range cases {
		five, seven, odd := win(c.name, c.minutes).windowSlots()
		if (five != nil) != c.five || (seven != nil) != c.seven || odd != c.odd {
			t.Errorf("window %q/%q: five=%v seven=%v odd=%v, want %v %v %v",
				c.name, c.minutes, five != nil, seven != nil, odd, c.five, c.seven, c.odd)
		}
	}
	if five, seven, odd := (Account{Quota: Quota{Kind: QuotaUnknown}}).windowSlots(); five != nil || seven != nil || odd {
		t.Error("a non-window quota has no slots")
	}
}

func TestUnknownWindowNameWarns(t *testing.T) {
	a := Account{ID: "x:y", Provider: "x", Quota: Quota{Kind: QuotaWindow, Window: &Window{Name: "mystery"}}, Warning: "earlier"}
	derive(&a)
	if !strings.Contains(a.Warning, "earlier") || !strings.Contains(a.Warning, `"mystery"`) {
		t.Errorf("warning = %q, want the old warning kept and the odd name reported", a.Warning)
	}
	if got := flatOf(t, a); got["seven_day"] == nil || got["five_hour"] != nil {
		t.Errorf("an unknown window belongs in seven_day: five=%v seven=%v", got["five_hour"], got["seven_day"])
	}
}

func TestListIsNeverNull(t *testing.T) {
	snap, err := NewRegistry().List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(snap)
	if !strings.Contains(string(b), `"accounts":[]`) {
		t.Errorf("an empty list must be [], got %s", b)
	}
	if got := snap.Select(true, Filter{Provider: "claude"}); got.Accounts == nil {
		t.Error("Select must return an empty slice, not nil")
	}
}

func TestSelect(t *testing.T) {
	srv := accountstest.New(t)
	snap, _ := newRegistry(srv).List(context.Background())
	ids := func(s Snapshot) []string {
		var out []string
		for _, a := range s.Accounts {
			out = append(out, a.ID)
		}
		return out
	}
	if got := ids(snap.Select(false, Filter{Type: "claude"})); len(got) != 2 {
		t.Errorf("type claude = %v, want alice and carol", got)
	}
	if got := ids(snap.Select(true, Filter{Provider: "claude"})); len(got) != 1 || got[0] != "claude:alice@example.com" {
		t.Errorf("usable claude = %v", got)
	}
	if got := ids(snap.Select(true, Filter{})); len(got) != 4 {
		t.Errorf("usable = %v, want 4 (disabled carol excluded)", got)
	}
}

// An unknown quota is never usable, with or without a reason or an error; its
// warning is always "quota not reported: <reason>", with no back_at; and it sorts
// after every usable account. A disabled account says "disabled" instead.
func TestUnknownQuotaIsNeverUsable(t *testing.T) {
	cases := []struct {
		name    string
		a       Account
		warning string
		backAt  string
	}{
		{"with a reason", Account{ID: "x:a", Provider: "x", Quota: Quota{Kind: QuotaUnknown, Reason: "gateway returned no quota signals"}},
			"quota not reported: gateway returned no quota signals", ""},
		{"without a reason", Account{ID: "x:b", Provider: "x", Quota: Quota{Kind: QuotaUnknown}},
			"quota not reported: not reported", ""},
		{"after an error", Account{ID: "x:c", Provider: "x", lastError: "boom", Quota: Quota{Kind: QuotaUnknown, Reason: "boom"}},
			"quota not reported: boom", ""},
		{"an earlier warning is replaced", Account{ID: "x:e", Provider: "x", Warning: "old text", Quota: Quota{Kind: QuotaUnknown, Reason: "r"}},
			"quota not reported: r", ""},
		{"disabled", Account{ID: "x:d", Provider: "x", Disabled: true, Quota: Quota{Kind: QuotaUnknown, Reason: "off"}},
			"disabled", ""},
		{"disabled keeps the gateway's retry time", Account{ID: "x:f", Provider: "x", Disabled: true, BackAt: "2026-12-10T07:00:00Z", Quota: Quota{Kind: QuotaUnknown}},
			"disabled", "2026-12-10T07:00:00Z"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := c.a
			derive(&a)
			if a.Usable || a.Warning != c.warning || a.BackAt != c.backAt {
				t.Errorf("usable=%v warning=%q back_at=%q; want unusable, %q, %q", a.Usable, a.Warning, a.BackAt, c.warning, c.backAt)
			}
		})
	}

	// A known quota carries no such warning, so it disappears once the quota is read.
	ok := Account{ID: "openrouter:account", Provider: "openrouter", Quota: Quota{Kind: QuotaCredits, Credits: &Credits{Remaining: 3}}}
	derive(&ok)
	if !ok.Usable || ok.Warning != "" {
		t.Errorf("credits: usable=%v warning=%q, want usable and no warning", ok.Usable, ok.Warning)
	}

	// In a list, the unknown accounts come after every usable one.
	srv := accountstest.New(t)
	srv.Set(func(s *accountstest.State) {
		s.APICallStatus, s.APICallError = 501, "no quota provider available for credential"
	})
	snap, err := newRegistry(srv).List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	seenUnusable := false
	for _, a := range snap.Accounts {
		if !a.Usable {
			seenUnusable = true
		} else if seenUnusable {
			t.Errorf("usable account %s sorted after an unusable one: %v", a.ID, snap.Accounts)
		}
	}
	if !seenUnusable {
		t.Error("the fixture should include unusable accounts")
	}
}

// usable is quota only, for every kind. Nothing is leased, so a plan's lanes never
// change it: a plan is usable whenever its balance is covered and it has headroom.
func TestUsableIsQuotaOnly(t *testing.T) {
	headroom := func(v float64) *float64 { return &v }
	plan := func(covered bool, h *float64) Account {
		return Account{ID: "openscale:account", Provider: "openscale", Quota: Quota{Kind: QuotaPlan,
			Plan: &Plan{Covered: covered, RateHeadroom: h, LanesTotal: 2}}}
	}

	// back_at is a timestamp or nothing; every reason is the warning.
	window := func(used float64, status, reset string) Account {
		return Account{ID: "claude:a", Provider: "claude", Quota: Quota{Kind: QuotaWindow,
			Window: &Window{Name: "seven_day", UsedPercentage: used, Status: status, ResetAt: reset}}}
	}
	credits := func(remaining float64) Account {
		return Account{ID: "openrouter:account", Provider: "openrouter", Quota: Quota{Kind: QuotaCredits, Credits: &Credits{Remaining: remaining}}}
	}
	cases := []struct {
		name    string
		a       Account
		usable  bool
		backAt  string
		warning string
	}{
		{"covered, headroom", plan(true, headroom(0.5)), true, "", ""},
		{"covered, headroom unreported", plan(true, nil), true, "", ""},
		{"covered, no headroom", plan(true, headroom(0)), false, "", "rate limit reached; wait for the minute window"},
		{"not covered", plan(false, headroom(0.5)), false, "", "plan not covering; top-up required"},

		{"window with room", window(10, "", "2026-12-16T00:00:00Z"), true, "", ""},
		{"window at 100%", window(100, "", "2026-12-16T00:00:00Z"), false, "2026-12-16T00:00:00Z", "out of quota"},
		{"window rejected", window(40, "rejected", "2026-12-16T00:00:00Z"), false, "2026-12-16T00:00:00Z", "out of quota"},
		{"window at 100% with no reset time", window(100, "", ""), false, "", "out of quota"},
		{"window at 100% with a reset that is not a time", window(100, "", "tomorrow-ish"), false, "", "out of quota"},

		{"credits", credits(3), true, "", ""},
		{"credits at zero", credits(0), false, "", "top-up required"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := c.a
			derive(&a)
			if a.Usable != c.usable || a.BackAt != c.backAt || a.Warning != c.warning {
				t.Errorf("usable=%v back_at=%q warning=%q, want usable=%v back_at=%q warning=%q",
					a.Usable, a.BackAt, a.Warning, c.usable, c.backAt, c.warning)
			}
			// A plan reports its lane count and the provider's view of use; it has no
			// leases and no free-lane count, because nothing is reserved.
			if a.Quota.Kind == QuotaPlan {
				if a.Capacity == nil || a.Capacity.LanesTotal != 2 || a.Capacity.Concurrency.Known {
					t.Errorf("capacity = %+v, want 2 lanes and no live count", a.Capacity)
				}
				b, _ := json.Marshal(a.Capacity)
				for _, gone := range []string{"leases", "lanes_free"} {
					if strings.Contains(string(b), gone) {
						t.Errorf("capacity still says %q: %s", gone, b)
					}
				}
			}
			// back_at is null in the JSON unless it is a timestamp.
			if got := flatOf(t, a)["back_at"]; (c.backAt == "") != (got == nil) || (c.backAt != "" && got != c.backAt) {
				t.Errorf("JSON back_at = %v, want %q or null", got, c.backAt)
			}
		})
	}

	// A sentence an adapter left in back_at is moved to the warning, never published.
	odd := credits(5)
	odd.BackAt = "top-up required"
	derive(&odd)
	if odd.BackAt != "" || odd.Warning != "top-up required" {
		t.Errorf("a non-timestamp back_at: back_at=%q warning=%q, want it moved to the warning", odd.BackAt, odd.Warning)
	}
}

func TestHealth(t *testing.T) {
	srv := accountstest.New(t)
	ctx := context.Background()
	if err := newRegistry(srv).Health(ctx); err != nil {
		t.Errorf("healthy gateway: %v", err)
	}
	r := newRegistry(srv)
	r.GatewayKey = "wrong"
	if err := r.Health(ctx); err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("rejected key: err = %v, want HTTP 401", err)
	}
	r.GatewayKey = ""
	if err := r.Health(ctx); err == nil || !strings.Contains(err.Error(), "CPAMI_MANAGEMENT_KEY") {
		t.Errorf("no key: err = %v", err)
	}
	srv.Close()
	if err := newRegistry(srv).Health(ctx); err == nil {
		t.Error("unreachable gateway must be an error")
	}
}

func TestConfigureFromEnv(t *testing.T) {
	env := map[string]string{
		"CPAMI_GATEWAY_URL": "http://gw", "CPAMI_MANAGEMENT_KEY": "m",
		"CPAMI_OPENSCALE_LANES": "5", "CPAMI_OPENSCALE_URL": "http://os",
		// Removed settings: nothing reads them, so a stale environment is harmless.
		"CPAMI_OPENSCALE_KEY": "s", "CPAMI_CLAIM_TTL": "3m", "CPAMI_CLAIMS_FILE": "/x/claims.json",
		"CPAMI_OPENROUTER_KEY": "o", "CPAMI_OPENROUTER_URL": "http://or", "CPAMI_TOKEN": "t",
	}
	r := NewRegistry()
	r.ConfigureFromEnv(func(k string) string { return env[k] })
	if r.GatewayURL != "http://gw" || r.GatewayKey != "m" || r.OpenScaleLanes != 5 || r.OpenScaleURL != "http://os" {
		t.Errorf("registry = %+v", r)
	}
	r = NewRegistry()
	r.ConfigureFromEnv(func(string) string { return "" })
	if r.GatewayURL != "" || r.OpenScaleLanes != 2 {
		t.Errorf("no gateway default (cpami is public), lanes default 2: %+v", r)
	}
	if r.openScaleURL() != OpenScaleURL {
		t.Error("an unset OpenScale URL must fall back to the package default")
	}
}
