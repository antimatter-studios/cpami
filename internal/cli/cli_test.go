package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"cpami/internal/accounts/accountstest"
)

// harness runs the CLI against the fixture upstream.
type harness struct {
	t   *testing.T
	srv *accountstest.Server
	env map[string]string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	srv := accountstest.New(t)
	return &harness{t: t, srv: srv, env: map[string]string{}}
}

func (h *harness) run(args ...string) (code int, stdout, stderr string) {
	h.t.Helper()
	var out, errb bytes.Buffer
	getenv := h.srv.Env(h.env)
	code = Run(args, &out, &errb, getenv)
	for _, secret := range []string{accountstest.ManagementKey, accountstest.UpstreamKey, accountstest.OpenScaleUpstreamKey} {
		if strings.Contains(out.String(), secret) || strings.Contains(errb.String(), secret) {
			h.t.Errorf("%v leaked a key:\nstdout: %s\nstderr: %s", args, out.String(), errb.String())
		}
	}
	return code, out.String(), errb.String()
}

func (h *harness) mustJSON(stdout string) map[string]any {
	h.t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(stdout), &m); err != nil {
		h.t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	return m
}

func ids(m map[string]any) []string {
	var out []string
	for _, a := range m["accounts"].([]any) {
		out = append(out, a.(map[string]any)["id"].(string))
	}
	return out
}

func TestExitCodes(t *testing.T) {
	h := newHarness(t)
	cases := []struct {
		name string
		args []string
		want int
	}{
		{"no arguments", nil, ExitUsage},
		{"help", []string{"help"}, ExitOK},
		{"unknown command", []string{"frobnicate"}, ExitUsage},
		{"account without subcommand", []string{"account"}, ExitUsage},
		{"unknown account subcommand", []string{"account", "frob"}, ExitUsage},
		{"unknown flag", []string{"account", "list", "-nope"}, ExitUsage},
		{"stray argument", []string{"account", "list", "extra"}, ExitUsage},
		{"quota without an id", []string{"account", "quota"}, ExitUsage},
		{"quota with two ids", []string{"account", "quota", "a", "b"}, ExitUsage},
		{"next with an argument", []string{"next", "x"}, ExitUsage},
		{"next with -lines and -json", []string{"next", "-lines", "-json"}, ExitUsage},
		{"next with an unknown flag", []string{"next", "-nope"}, ExitUsage},
		// Leases are gone, so their commands and flags are too.
		{"claims is gone", []string{"claims"}, ExitUsage},
		{"release is gone", []string{"release", "-workflow", "w"}, ExitUsage},
		{"pick -workflow is gone", []string{"pick", "-workflow", "w"}, ExitUsage},
		{"next -ttl is gone", []string{"next", "-ttl", "1m"}, ExitUsage},
		{"health with an argument", []string{"health", "x"}, ExitUsage},

		{"list", []string{"account", "list"}, ExitOK},
		{"list -h", []string{"account", "list", "-h"}, ExitOK},
		{"quota of a known account", []string{"account", "quota", "claude:alice@example.com"}, ExitOK},
		{"quota of an unknown account", []string{"account", "quota", "claude:nobody@example.com"}, ExitFail},
		{"next", []string{"next"}, ExitOK},
		{"next -h", []string{"next", "-h"}, ExitOK},
		{"pick is next", []string{"pick"}, ExitOK},
		{"next with a provider that does not exist", []string{"next", "-type", "nosuch"}, ExitUsage},
		{"next -account that exists", []string{"next", "-account", "claude:alice@example.com"}, ExitOK},
		{"next -account that is disabled", []string{"next", "-account", "claude:carol@example.com"}, ExitOK},
		{"next -account that does not exist", []string{"next", "-account", "claude:nobody@example.com"}, ExitNone},
		{"health", []string{"health"}, ExitOK},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got, out, errb := h.run(c.args...); got != c.want {
				t.Errorf("cpami %v = exit %d, want %d\nstdout: %s\nstderr: %s", c.args, got, c.want, out, errb)
			}
		})
	}
}

func TestUsageErrorNamesTheProblem(t *testing.T) {
	h := newHarness(t)
	code, out, errb := h.run("next", "-lines", "-json")
	if code != ExitUsage || out != "" || !strings.Contains(errb, "-lines") || !strings.Contains(errb, "-json") {
		t.Errorf("next -lines -json: exit %d, stdout %q, stderr %q", code, out, errb)
	}
}

// The help text says what next does and no longer mentions leases, claims or the
// settings that went with them.
func TestHelpDescribesNext(t *testing.T) {
	h := newHarness(t)
	code, out, _ := h.run("help")
	if code != ExitOK || !strings.Contains(out, "next ") || !strings.Contains(out, "records nothing") {
		t.Fatalf("help: exit %d\n%s", code, out)
	}
	for _, gone := range []string{"claims", "release", "lease", "CPAMI_CLAIMS_FILE", "CPAMI_CLAIM_TTL", "CPAMI_OPENSCALE_KEY", "-workflow", "-ttl", "exactly five"} {
		if strings.Contains(out, gone) {
			t.Errorf("help still says %q", gone)
		}
	}
	for _, key := range []string{"gateway-url", "management-key", "dashboard-url"} {
		if !strings.Contains(out, key) {
			t.Errorf("help must name the %q key:\n%s", key, out)
		}
	}
	if !strings.Contains(out, "exactly three") {
		t.Errorf("help must say there are exactly three keys:\n%s", out)
	}
}

func TestAccountList(t *testing.T) {
	h := newHarness(t)
	code, out, _ := h.run("account", "list")
	if code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	m := h.mustJSON(out)
	if _, ok := m["as_of"].(string); !ok {
		t.Errorf("as_of missing: %s", out)
	}
	if got := ids(m); len(got) != 5 {
		t.Errorf("accounts = %v, want 5 (every account, disabled included)", got)
	}
	// The flat compatibility block rides along with the typed quota.
	first := m["accounts"].([]any)[0].(map[string]any)
	for _, k := range []string{"account", "type", "five_hour", "seven_day", "usd", "plan", "freshness", "quota"} {
		if _, ok := first[k]; !ok {
			t.Errorf("account is missing %q: %v", k, first)
		}
	}
	if !strings.HasPrefix(out, "{\n \"as_of\"") {
		t.Errorf("output must be indented like the HTTP API (one space), got %.40q", out)
	}

	// Stable: the same upstream gives the same bytes.
	_, again, _ := h.run("account", "list")
	// as_of moves, and so does observed_at for OpenRouter and OpenScale: the gateway
	// reads them on every request, so a read that crosses a second boundary differs.
	observed := regexp.MustCompile(`"observed_at": "[^"]*"`)
	strip := func(s string) string {
		i := strings.Index(s, "\"accounts\"")
		return observed.ReplaceAllString(s[i:], `"observed_at": ""`)
	}
	if strip(out) != strip(again) {
		t.Errorf("two reads of an unchanged upstream differ:\n%s\n%s", out, again)
	}
}

// Every account says where it was read: the gateway, for all of them. There is
// no provider call left.
func TestAccountListSources(t *testing.T) {
	h := newHarness(t)
	_, out, _ := h.run("account", "list")
	source := map[string]string{}
	for _, a := range h.mustJSON(out)["accounts"].([]any) {
		m := a.(map[string]any)
		source[m["id"].(string)] = m["source"].(string)
	}
	want := map[string]string{
		"claude:alice@example.com": "gateway", "codex:bob@example.com": "gateway", "claude:carol@example.com": "gateway",
		"openrouter:account": "gateway", "openscale:account": "gateway",
	}
	for id, src := range want {
		if source[id] != src {
			t.Errorf("%s source = %q, want %q", id, source[id], src)
		}
	}
	if len(source) != len(want) {
		t.Errorf("accounts = %v, want %d", source, len(want))
	}
	// OpenRouter and OpenScale were read by the gateway, and the gateway was the
	// only thing CPAMI dialed for them.
	for _, req := range h.srv.Requests() {
		if strings.Contains(req, "openrouter") || strings.Contains(req, "openscale") {
			t.Errorf("CPAMI called %q; providers are read through the gateway only", req)
		}
	}
	if calls := h.srv.APICallsTo("openrouter"); len(calls) != 2 || !strings.HasPrefix(calls[0], "GET https://openrouter.ai/") {
		t.Errorf("api-calls = %v, want the two OpenRouter reads made by the gateway", calls)
	}
	if calls := h.srv.APICallsTo("openscale"); len(calls) != 3 || !strings.HasPrefix(calls[0], "GET https://api.openscale.so/api/cli/") {
		t.Errorf("api-calls = %v, want the three OpenScale reads made by the gateway", calls)
	}

	// A gateway that cannot resolve the credential keeps openrouter in the list, unknown.
	h.srv.Set(func(s *accountstest.State) {
		s.APICallStatus, s.APICallError = 501, "no quota provider available for credential"
	})
	code, out, _ := h.run("account", "list", "-type", "openrouter")
	m := h.mustJSON(out)
	if got := ids(m); code != ExitOK || len(got) != 1 || got[0] != "openrouter:account" {
		t.Fatalf("exit %d, accounts %v", code, got)
	}
	a := m["accounts"].([]any)[0].(map[string]any)
	q := a["quota"].(map[string]any)
	if a["source"] != "gateway" || q["kind"] != "unknown" || q["reason"] != "gateway api-call cannot resolve API-key credentials" {
		t.Errorf("openrouter = %v", a)
	}
	if a["usable"] != false || a["warning"] != "quota not reported: gateway api-call cannot resolve API-key credentials" {
		t.Errorf("an unknown quota is never usable and says why: usable=%v warning=%v", a["usable"], a["warning"])
	}
	// The flat account is the whole id, and back_at is null because it is not a timestamp.
	if a["id"] != "openrouter:account" || a["account"] != "openrouter:account" || a["back_at"] != nil {
		t.Errorf("id=%v account=%v back_at=%v, want openrouter:account twice and null", a["id"], a["account"], a["back_at"])
	}
	for _, k := range []string{"id", "provider", "usable", "back_at", "warning", "account", "type", "five_hour", "seven_day", "usd", "plan", "freshness"} {
		if _, ok := a[k]; !ok {
			t.Errorf("the flat block must carry %q even for an unknown quota: %v", k, a)
		}
	}
}

func TestAccountListFilters(t *testing.T) {
	h := newHarness(t)

	_, out, _ := h.run("account", "list", "-usable")
	for _, id := range ids(h.mustJSON(out)) {
		if id == "claude:carol@example.com" || id == "gateway:error" {
			t.Errorf("-usable listed %s", id)
		}
	}
	if got := ids(h.mustJSON(out)); len(got) != 4 {
		t.Errorf("-usable = %v, want 4", got)
	}

	_, out, _ = h.run("account", "list", "-type", "claude")
	if got := ids(h.mustJSON(out)); len(got) != 2 {
		t.Errorf("-type claude = %v", got)
	}
	_, out, _ = h.run("account", "list", "-provider", "codex")
	if got := ids(h.mustJSON(out)); len(got) != 1 || got[0] != "codex:bob@example.com" {
		t.Errorf("-provider codex = %v", got)
	}
	_, out, _ = h.run("account", "list", "-usable", "-type", "claude")
	if got := ids(h.mustJSON(out)); len(got) != 1 || got[0] != "claude:alice@example.com" {
		t.Errorf("-usable -type claude = %v", got)
	}
	// Nothing matches (the gateway answered, so it has no error entry): an empty list, not null, and still exit 0.
	code, out, _ := h.run("account", "list", "-type", "gateway")
	if code != ExitOK || !strings.Contains(out, `"accounts": []`) {
		t.Errorf("no match: exit %d, %s", code, out)
	}
	// A provider that does not exist is a usage error that lists the ones that do.
	code, out, errb := h.run("account", "list", "-type", "nosuch")
	if code != ExitUsage || out != "" || !strings.Contains(errb, `--type "nosuch" is not a provider`) || !strings.Contains(errb, "openrouter") {
		t.Errorf("unknown type: exit %d, stdout %q, stderr %q", code, out, errb)
	}
}

func TestAccountQuota(t *testing.T) {
	h := newHarness(t)
	// A flag after the id works, so does one before it.
	for _, args := range [][]string{
		{"account", "quota", "claude:alice@example.com", "--gateway-url", h.srv.GatewayURL()},
		{"account", "quota", "--gateway-url", h.srv.GatewayURL(), "claude:alice@example.com"},
	} {
		code, out, _ := h.run(args...)
		if code != ExitOK {
			t.Fatalf("%v: exit %d", args, code)
		}
		m := h.mustJSON(out)
		if m["id"] != "claude:alice@example.com" || m["account"] != "claude:alice@example.com" || m["five_hour"] != nil {
			t.Errorf("%v: %s", args, out)
		}
	}
	code, out, errb := h.run("account", "quota", "claude:nobody@example.com")
	if code != ExitFail || out != "" || !strings.Contains(errb, "unknown account") {
		t.Errorf("unknown id: exit %d, stdout %q, stderr %q", code, out, errb)
	}
}

func TestGatewayFlagOverridesEnv(t *testing.T) {
	h := newHarness(t)
	h.env["CPAMI_GATEWAY_URL"] = "http://127.0.0.1:1" // nothing listens here
	_, out, _ := h.run("account", "list", "-type", "gateway")
	if got := ids(h.mustJSON(out)); len(got) != 1 || got[0] != "gateway:error" {
		t.Fatalf("env gateway is dead, so the list shows the gateway error: %v", got)
	}
	code, out, _ := h.run("account", "list", "-type", "claude", "--gateway-url", h.srv.GatewayURL())
	if code != ExitOK || len(ids(h.mustJSON(out))) != 2 {
		t.Errorf("-gateway must win over CPAMI_GATEWAY_URL: exit %d, %s", code, out)
	}
}

// next prints the id of the account to use. Nothing is recorded, so a second
// ask, from another process, gives the same answer.
func TestNext(t *testing.T) {
	h := newHarness(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"next"}, "codex:bob@example.com"}, // 90% left, like openscale; the id breaks the tie
		{[]string{"next", "-type", "claude"}, "claude:alice@example.com"},
		{[]string{"next", "-provider", "openrouter"}, "openrouter:account"},
		{[]string{"next", "-type", "opencode"}, "openscale:account"},
		{[]string{"next", "-account", "claude:alice@example.com"}, "claude:alice@example.com"},
		{[]string{"pick", "-type", "claude"}, "claude:alice@example.com"}, // the old name
	} {
		code, out, errb := h.run(c.args...)
		if code != ExitOK || out != c.want+"\n" || errb != "" {
			t.Errorf("%v: exit %d, stdout %q, stderr %q; want %q", c.args, code, out, errb, c.want)
		}
		if _, again, _ := h.run(c.args...); again != out {
			t.Errorf("%v: asked twice, answered %q then %q", c.args, out, again)
		}
	}
	// The gateway was only read: nothing but GETs and the api-call that makes one.
	for _, req := range h.srv.Requests() {
		if !strings.HasPrefix(req, "GET /v0/management/") && req != "POST /v0/management/api-call" {
			t.Errorf("unexpected request %q: next must write nothing", req)
		}
	}
}

// opencode is the free plan before the metered balance, and does not spend
// OpenRouter credits unless the policy (or --allow-paid) permits it.
func TestNextOpencodeCostGuard(t *testing.T) {
	h := newHarness(t)
	h.srv.Set(func(s *accountstest.State) { s.PlanCovered = false })
	code, out, errb := h.run("next", "-type", "opencode")
	if code != ExitNone || out != "" || !strings.Contains(errb, "allow_paid is false") || !strings.Contains(errb, "openrouter") {
		t.Errorf("plan closed: exit %d, stdout %q, stderr %q; want cost guard reason", code, out, errb)
	}
	if code, out, _ = h.run("next", "-type", "opencode", "-allow-paid"); code != ExitOK || out != "openrouter:account\n" {
		t.Errorf("--allow-paid with plan closed: exit %d, %q; want the balance", code, out)
	}
	h.srv.Set(func(s *accountstest.State) { s.TotalUsage = s.TotalCredits })
	if code, out, errb := h.run("next", "-type", "opencode"); code != ExitNone || out != "" || !strings.Contains(errb, "no usable account") {
		t.Errorf("both closed: exit %d, stdout %q, stderr %q", code, out, errb)
	}
}

// Different policies select differently, and --explain names every criterion.
func TestNextRoutingPolicyAndExplain(t *testing.T) {
	h := newHarness(t)
	policy := filepath.Join(t.TempDir(), "policy.json")
	body := `{
  "version": 1,
  "default": {"rank": "quota", "paid_providers": ["openrouter"], "allow_paid": true},
  "rules": {
    "opencode": {"prefer_providers": ["openscale"], "paid_providers": ["openrouter"], "allow_paid": true,
                 "reason": "allow the paid fallback for this test"}
  }
}`
	if err := os.WriteFile(policy, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	h.srv.Set(func(s *accountstest.State) { s.PlanCovered = false })
	code, out, errb := h.run("next", "-type", "opencode", "-policy", policy)
	if code != ExitOK || out != "openrouter:account\n" {
		t.Errorf("policy allowing paid: exit %d, out %q, err %q", code, out, errb)
	}
	code, out, errb = h.run("next", "-type", "opencode", "-explain")
	if code != ExitNone || !strings.Contains(out, `"workload": "opencode"`) || !strings.Contains(out, "allow_paid is false") {
		t.Errorf("explain: exit %d, out %q, err %q", code, out, errb)
	}
	if code, out, _ = h.run("policy", "show", "-policy", policy); code != ExitOK || !strings.Contains(out, "allow the paid fallback") {
		t.Errorf("policy show: exit %d, %q", code, out)
	}
	if code, _, errb = h.run("policy", "validate", policy); code != ExitOK || !strings.Contains(errb, "") {
		t.Errorf("policy validate: exit %d, %q", code, errb)
	}
	broken := filepath.Join(t.TempDir(), "broken.json")
	if err := os.WriteFile(broken, []byte(`{"version":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errb = h.run("policy", "validate", broken); code != ExitFail || !strings.Contains(errb, "version") {
		t.Errorf("invalid policy validate: exit %d, %q", code, errb)
	}
}

func TestNextLinesAndJSON(t *testing.T) {
	h := newHarness(t)
	code, out, _ := h.run("next", "-lines", "-type", "claude")
	if code != ExitOK || out != "claude:alice@example.com  ready  42% used of the 7-day window\n" {
		t.Errorf("-lines: exit %d, %q", code, out)
	}
	if _, out, _ = h.run("next", "-lines", "-type", "openrouter"); out != "openrouter:account  ready  15.00 USD left of 20.00\n" {
		t.Errorf("-lines credits: %q", out)
	}
	code, out, _ = h.run("next", "-lines", "-type", "opencode")
	if code != ExitOK || out != "openscale:account  ready  6-agent plan, 90% rate headroom\n" {
		t.Errorf("-lines plan: exit %d, %q", code, out)
	}
	// An overridden account that cannot take work says so in its line.
	if _, out, _ = h.run("next", "-lines", "-account", "claude:carol@example.com"); !strings.HasPrefix(out, "claude:carol@example.com  disabled  quota not reported  (disabled)") || strings.Count(out, "\n") != 1 {
		t.Errorf("-lines of a disabled account: %q", out)
	}

	code, out, _ = h.run("next", "-json", "-type", "claude")
	m := h.mustJSON(out)
	if code != ExitOK || m["id"] != "claude:alice@example.com" || m["usable"] != true || m["status"] != "ready" {
		t.Errorf("-json: exit %d, %s", code, out)
	}
	if !strings.HasPrefix(out, "{\n \"id\"") {
		t.Errorf("-json must be indented like the HTTP API, got %.30q", out)
	}
	for _, gone := range []string{"workflow", "expires_at", "exclusive", "lane"} {
		if _, ok := m[gone]; ok {
			t.Errorf("-json holds %q: nothing is claimed any more: %s", gone, out)
		}
	}
	// The override is the account whatever the ranking says, usable or not.
	code, out, _ = h.run("next", "-json", "-account", "claude:carol@example.com")
	if m := h.mustJSON(out); code != ExitOK || m["id"] != "claude:carol@example.com" || m["usable"] != false || m["warning"] != "disabled" {
		t.Errorf("-json override: exit %d, %s", code, out)
	}
}

func TestNextNothingUsable(t *testing.T) {
	h := newHarness(t)
	h.srv.Set(func(s *accountstest.State) { s.TotalUsage = s.TotalCredits }) // OpenRouter at zero
	code, out, errb := h.run("next", "-type", "openrouter")
	if code != ExitNone || out != "" {
		t.Fatalf("exit %d, stdout %q; want exit %d and nothing on stdout, so $(cpami next) is empty", code, out, ExitNone)
	}
	if !strings.Contains(errb, "no usable account") || !strings.Contains(errb, "openrouter:account  closed") ||
		!strings.Contains(errb, "top-up required") || strings.Contains(errb, "claude:") {
		t.Errorf("stderr must say why, for the filtered accounts only: %q", errb)
	}

	// -json shows the same accounts as data.
	code, out, _ = h.run("next", "-type", "openrouter", "-json")
	m := h.mustJSON(out)
	got := ids(m)
	if code != ExitNone || len(got) != 1 || got[0] != "openrouter:account" {
		t.Fatalf("-json: exit %d, accounts %v, want only the filtered provider, so the caller sees why", code, got)
	}
	if a := m["accounts"].([]any)[0].(map[string]any); a["usable"] != false || a["back_at"] != nil || a["warning"] != "top-up required" {
		t.Errorf("account = %v", a)
	}

	// -quiet drops the account lines but not the exit code or the error.
	code, out, errb = h.run("next", "-type", "openrouter", "-quiet")
	if code != ExitNone || out != "" || !strings.Contains(errb, "no usable account") || strings.Contains(errb, "openrouter:account") {
		t.Errorf("quiet: exit %d, stdout %q, stderr %q", code, out, errb)
	}

	// An account asked for by name that is not there is the same exit, with its own message.
	code, out, errb = h.run("next", "-account", "claude:nobody@example.com")
	if code != ExitNone || out != "" || !strings.Contains(errb, `no account "claude:nobody@example.com"`) {
		t.Errorf("unknown -account: exit %d, stdout %q, stderr %q", code, out, errb)
	}
}

func TestNextWhenTheGatewayIsDownForThatProvider(t *testing.T) {
	h := newHarness(t)
	h.srv.Set(func(s *accountstest.State) { s.GatewayStatus = 500 })
	// With the gateway down there is no claude account, which is "nothing usable", exit 3.
	code, out, errb := h.run("next", "-type", "claude")
	if code != ExitNone || out != "" {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errb)
	}
	// The unusable gateway:error row is not claude, so the filter hides it; without one it shows.
	if _, _, errb := h.run("next"); !strings.Contains(errb, "gateway:error") {
		t.Errorf("stderr must show the gateway error row: %q", errb)
	}
}

func TestQuiet(t *testing.T) {
	h := newHarness(t)
	for _, args := range [][]string{
		{"account", "list", "-quiet"},
		{"account", "quota", "claude:alice@example.com", "-quiet"},
		{"next", "-quiet"},
		{"next", "-quiet", "-json"},
		{"next", "-quiet", "-lines"},
		{"health", "-quiet"},
	} {
		code, out, errb := h.run(args...)
		if code != ExitOK || out != "" || errb != "" {
			t.Errorf("%v: exit %d, stdout %q, stderr %q; want exit 0 and silence", args, code, out, errb)
		}
	}
	// Errors are never quiet.
	code, _, errb := h.run("account", "quota", "claude:nobody@example.com", "-quiet")
	if code != ExitFail || errb == "" {
		t.Errorf("quiet error: exit %d, stderr %q", code, errb)
	}
}

func TestHealth(t *testing.T) {
	h := newHarness(t)
	code, out, _ := h.run("health")
	if code != ExitOK || out != "ok\n" {
		t.Errorf("healthy: exit %d, %q", code, out)
	}

	h.srv.Set(func(s *accountstest.State) { s.GatewayStatus = 503 })
	code, out, errb := h.run("health")
	if code != ExitFail || out != "" || !strings.Contains(errb, "503") {
		t.Errorf("gateway 503: exit %d, stdout %q, stderr %q", code, out, errb)
	}

	h.env["CPAMI_MANAGEMENT_KEY"] = ""
	h.srv.Set(func(s *accountstest.State) { s.GatewayStatus = 0 })
	code, _, errb = h.run("health")
	if code != ExitFail || !strings.Contains(errb, "CPAMI_MANAGEMENT_KEY") {
		t.Errorf("no key: exit %d, stderr %q", code, errb)
	}
	delete(h.env, "CPAMI_MANAGEMENT_KEY")

	h.srv.Close()
	code, out, errb = h.run("health")
	if code != ExitFail || out != "" || errb == "" {
		t.Errorf("unreachable: exit %d, stdout %q, stderr %q", code, out, errb)
	}
}
