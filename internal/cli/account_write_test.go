package cli

import (
	"reflect"
	"strings"
	"testing"

	"cpami/internal/accounts/accountstest"
)

// These run the four account writes against the fixture gateway. The fixture
// records every write exactly as it arrived, so each test asserts the whole
// write. The fixture is the only server in reach: the harness hands the CLI its
// URL and no test dials another host.

const (
	cliAlice   = "claude:alice@example.com"
	cliAliceFn = "claude-alice@example.com.json"
	cliCarol   = "claude:carol@example.com"
	cliCarolFn = "claude-carol@example.com.json"
)

func writes(h *harness) []accountstest.Write { return h.srv.Writes() }

func TestAccountDisableAndEnable(t *testing.T) {
	h := newHarness(t)

	code, out, errb := h.run("account", "disable", cliAlice)
	if code != ExitOK || errb != "" {
		t.Fatalf("disable: exit %d, stderr %q", code, errb)
	}
	a := h.mustJSON(out)
	if a["id"] != cliAlice || a["disabled"] != true || a["status"] != "disabled" || a["usable"] != false {
		t.Errorf("after disable: id=%v disabled=%v status=%v usable=%v", a["id"], a["disabled"], a["status"], a["usable"])
	}
	if _, ok := a["five_hour"]; !ok {
		t.Errorf("the output is not the typed account with its flat block: %v", a)
	}
	if !strings.HasPrefix(out, "{\n \"") {
		t.Errorf("output must be indented like the other commands, got %.20q", out)
	}

	code, out, errb = h.run("account", "enable", cliAlice)
	if code != ExitOK || errb != "" {
		t.Fatalf("enable: exit %d, stderr %q", code, errb)
	}
	a = h.mustJSON(out)
	if a["id"] != cliAlice || a["disabled"] != false || a["status"] != "ready" || a["usable"] != true {
		t.Errorf("after enable: id=%v disabled=%v status=%v usable=%v", a["id"], a["disabled"], a["status"], a["usable"])
	}

	want := []accountstest.Write{
		{Method: "PATCH", Path: "/v8/management/credentials/status", Body: `{"name":"` + cliAliceFn + `","disabled":true}`},
		{Method: "PATCH", Path: "/v8/management/credentials/status", Body: `{"name":"` + cliAliceFn + `","disabled":false}`},
	}
	if got := writes(h); !reflect.DeepEqual(got, want) {
		t.Errorf("gateway writes = %+v\nwant %+v", got, want)
	}
	// Enable and disable work on a disabled account too: carol starts disabled.
	if code, out, _ := h.run("account", "enable", cliCarol); code != ExitOK || h.mustJSON(out)["disabled"] != false {
		t.Errorf("enable carol: exit %d\n%s", code, out)
	}
}

func TestAccountRefresh(t *testing.T) {
	h := newHarness(t)
	code, out, errb := h.run("account", "refresh", cliAlice)
	if code != ExitOK || errb != "" {
		t.Fatalf("refresh: exit %d, stderr %q", code, errb)
	}
	if m := h.mustJSON(out); !reflect.DeepEqual(m, map[string]any{"status": "ok"}) {
		t.Errorf("refresh printed %s, want {\"status\":\"ok\"}", out)
	}
	want := []accountstest.Write{{Method: "POST", Path: "/v8/management/credentials/refresh", Body: `{"name":"` + cliAliceFn + `"}`}}
	if got := writes(h); !reflect.DeepEqual(got, want) {
		t.Errorf("gateway writes = %+v\nwant %+v", got, want)
	}
}

func TestAccountDeleteWithConfirm(t *testing.T) {
	h := newHarness(t)
	code, out, errb := h.run("account", "delete", cliCarol, "--confirm", cliCarol)
	if code != ExitOK || errb != "" {
		t.Fatalf("delete: exit %d, stderr %q", code, errb)
	}
	if m := h.mustJSON(out); !reflect.DeepEqual(m, map[string]any{"id": cliCarol, "deleted": true}) {
		t.Errorf("delete printed %s", out)
	}
	want := []accountstest.Write{{Method: "DELETE", Path: "/v8/management/credentials", Query: "name=claude-carol%40example.com.json"}}
	if got := writes(h); !reflect.DeepEqual(got, want) {
		t.Errorf("gateway writes = %+v\nwant %+v (%s)", got, want, cliCarolFn)
	}
	// The account is gone from the list, and nothing else left with it.
	_, list, _ := h.run("account", "list")
	got := ids(h.mustJSON(list))
	for _, id := range got {
		if id == cliCarol {
			t.Errorf("%s is still listed: %v", cliCarol, got)
		}
	}
	if len(got) != 4 {
		t.Errorf("accounts after the delete = %v, want 4", got)
	}
}

// The confirmation is the id, exactly, in either flag form, and a refusal is a
// usage error that costs the gateway no request at all.
func TestAccountDeleteConfirmMustMatch(t *testing.T) {
	h := newHarness(t)
	for _, args := range [][]string{
		{"account", "delete", cliAlice},
		{"account", "delete", cliAlice, "--confirm"},
		{"account", "delete", cliAlice, "--confirm", ""},
		{"account", "delete", cliAlice, "--confirm", cliAlice + "x"},
		{"account", "delete", cliAlice, "--confirm", "x" + cliAlice},
		{"account", "delete", cliAlice, "--confirm", cliCarol},
		{"account", "delete", cliAlice, "--confirm", strings.ToUpper(cliAlice)},
		{"account", "delete", cliAlice, "--confirm", cliAliceFn},
		{"account", "delete", cliAlice, "--confirm", "true"},
		{"account", "delete", cliAlice, "--confirm=" + cliAlice + " "},
		{"account", "delete", "--confirm", cliCarol, cliAlice},
	} {
		code, out, errb := h.run(args...)
		if code != ExitUsage || out != "" {
			t.Errorf("cpami %q = exit %d, stdout %q; want exit 2 and no output", args, code, out)
		}
		if !strings.Contains(errb, "--confirm") {
			t.Errorf("cpami %q: stderr does not name --confirm: %s", args, errb)
		}
	}
	if got := h.srv.Requests(); len(got) != 0 {
		t.Errorf("a refused delete asked the gateway: %v", got)
	}

	// Both spellings of a match work, and the flag may come before the id.
	for _, args := range [][]string{
		{"account", "delete", cliAlice, "--confirm=" + cliAlice},
		{"account", "delete", "-confirm", cliCarol, cliCarol},
	} {
		if code, _, errb := h.run(args...); code != ExitOK {
			t.Errorf("cpami %q = exit %d: %s", args, code, errb)
		}
	}
	if got := len(writes(h)); got != 2 {
		t.Errorf("writes = %d, want 2 (only the two matching confirmations)", got)
	}
}

func TestAccountWriteUnknownID(t *testing.T) {
	h := newHarness(t)
	for _, args := range [][]string{
		{"account", "disable", "claude:nobody@example.com"},
		{"account", "enable", "claude:nobody@example.com"},
		{"account", "refresh", "claude:nobody@example.com"},
		{"account", "delete", "claude:nobody@example.com", "--confirm", "claude:nobody@example.com"},
		{"account", "disable", "openrouter:account-9"}, // a config provider, but no such account
		{"account", "disable", "nosuch"},
	} {
		code, out, errb := h.run(args...)
		if code != ExitFail || out != "" || !strings.Contains(errb, "unknown account") {
			t.Errorf("cpami %q = exit %d, stdout %q, stderr %q; want exit 1 and \"unknown account\"", args, code, out, errb)
		}
	}
	if got := writes(h); len(got) != 0 {
		t.Errorf("an unknown id caused a write: %+v", got)
	}
}

// An API-key account lives in the gateway config, which CPAMI never writes: exit
// 1, the reason on stderr, nothing on stdout, and no write reaches the gateway.
func TestAccountWriteAPIKeyAccount(t *testing.T) {
	h := newHarness(t)
	for _, id := range []string{"openrouter:account", "openscale:account"} {
		for _, verb := range []string{"disable", "enable", "refresh", "delete"} {
			args := []string{"account", verb, id}
			if verb == "delete" {
				args = append(args, "--confirm", id)
			}
			code, out, errb := h.run(args...)
			if code != ExitFail || out != "" {
				t.Errorf("cpami %q = exit %d, stdout %q; want exit 1 and no output", args, code, out)
			}
			if !strings.Contains(errb, "gateway config") || !strings.Contains(errb, "never writes") {
				t.Errorf("cpami %q: stderr lacks the reason: %q", args, errb)
			}
		}
	}
	if got := writes(h); len(got) != 0 {
		t.Errorf("an API-key account caused a write: %+v", got)
	}
}

func TestAccountWriteUsageErrors(t *testing.T) {
	h := newHarness(t)
	for _, args := range [][]string{
		{"account", "disable", cliAlice, cliCarol},
		{"account", "refresh", cliAlice, cliCarol},
		{"account", "disable", cliAlice, "--nope"},
		{"account", "enable", cliAlice, "--confirm", cliAlice}, // only delete takes --confirm
		{"account", "refresh", cliAlice, "--confirm", cliAlice},
	} {
		if code, out, _ := h.run(args...); code != ExitUsage || out != "" {
			t.Errorf("cpami %q = exit %d, stdout %q; want exit 2 and no output", args, code, out)
		}
	}
	if got := h.srv.Requests(); len(got) != 0 {
		t.Errorf("a usage error asked the gateway: %v", got)
	}
}

// A verb with no id lists the ids there are, with their status, instead of the
// whole help; it is still exit 2 with nothing on stdout, and it writes nothing.
func TestAccountVerbWithoutIDListsTheIDs(t *testing.T) {
	h := newHarness(t)
	for _, verb := range []string{"quota", "disable", "enable", "refresh", "delete"} {
		code, out, errb := h.run("account", verb)
		if code != ExitUsage || out != "" {
			t.Errorf("account %s: exit %d, stdout %q; want exit 2 and no output", verb, code, out)
		}
		for _, want := range []string{"account " + verb + " needs an account id", cliAlice, cliCarol, "ready"} {
			if !strings.Contains(errb, want) {
				t.Errorf("account %s: missing %q in:\n%s", verb, want, errb)
			}
		}
		if strings.Contains(errb, "usage: cpami") {
			t.Errorf("account %s printed the whole help:\n%s", verb, errb)
		}
	}
	if got := writes(h); len(got) != 0 {
		t.Errorf("listing the ids wrote: %+v", got)
	}
}

// A failure the gateway reports is exit 1 with its short message, and the
// management key never shows, even when the gateway echoes it.
func TestAccountWriteGatewayFailure(t *testing.T) {
	h := newHarness(t)
	for _, c := range []struct {
		name   string
		status int
		msg    string
		want   string
	}{
		{"a 400 passes its message", 400, "credential file is locked", "credential file is locked"},
		{"a 404 with an error is its answer", 404, "credential not found", "credential not found"},
		{"a 401 says the key was refused", 401, "invalid management key", "management key was refused"},
		{"a plain-text 500 names the status", 500, "", "the gateway answered 500"},
		{"an echoed key is redacted", 400, "bad request from " + accountstest.ManagementKey, "[redacted]"},
	} {
		h.srv.Set(func(s *accountstest.State) {
			s.WriteStatus, s.WriteError, s.WriteBare = c.status, c.msg, c.msg == ""
		})
		// run fails the test if the management key shows in stdout or stderr.
		code, out, errb := h.run("account", "refresh", cliAlice)
		if code != ExitFail || out != "" || !strings.Contains(errb, c.want) {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want exit 1 and %q", c.name, code, out, errb, c.want)
		}
	}

	// A gateway with neither route gives a clear failure, not a hang.
	h.srv.Set(func(s *accountstest.State) { s.WriteStatus, s.NoV8, s.NoV0 = 0, true, true })
	if code, _, errb := h.run("account", "disable", cliAlice); code != ExitFail || !strings.Contains(errb, "no management route") {
		t.Errorf("no route: exit %d, stderr %q", code, errb)
	}

	// A gateway that answers 503 on the read before the write is a failure too.
	h.srv.Set(func(s *accountstest.State) { s.NoV8, s.NoV0, s.GatewayStatus = false, false, 503 })
	if code, out, errb := h.run("account", "disable", cliAlice); code != ExitFail || out != "" || errb == "" {
		t.Errorf("503: exit %d, stdout %q, stderr %q", code, out, errb)
	}
}

// A gateway the CLI is not configured for is a failure, not a request to nowhere.
func TestAccountWriteWithoutAKey(t *testing.T) {
	h := newHarness(t)
	h.env["CPAMI_MANAGEMENT_KEY"] = ""
	h.env["CPAMI_CONFIG_FILE"] = t.TempDir() + "/none.json" // a missing file, so no key from there either
	code, out, errb := h.run("account", "disable", cliAlice)
	if code != ExitFail || out != "" || !strings.Contains(errb, "management-key is not set") {
		t.Errorf("no key: exit %d, stdout %q, stderr %q", code, out, errb)
	}
	if got := h.srv.Requests(); len(got) != 0 {
		t.Errorf("no key, yet the gateway was asked: %v", got)
	}
}

// -gateway, -config and -quiet apply to the writes as they do to the reads.
func TestAccountWriteCommonFlags(t *testing.T) {
	h := newHarness(t)
	// -quiet: success prints nothing, the write is still made.
	for _, args := range [][]string{
		{"account", "disable", cliAlice, "--quiet"},
		{"account", "refresh", "-q", cliAlice},
		{"account", "delete", cliCarol, "-q", "--confirm", cliCarol},
	} {
		if code, out, errb := h.run(args...); code != ExitOK || out != "" || errb != "" {
			t.Errorf("cpami %q = exit %d, stdout %q, stderr %q; want silence", args, code, out, errb)
		}
	}
	if got := len(writes(h)); got != 3 {
		t.Errorf("writes = %d, want 3", got)
	}
	// -quiet does not hide an error.
	if code, _, errb := h.run("account", "disable", "nosuch", "-q"); code != ExitFail || !strings.Contains(errb, "unknown account") {
		t.Errorf("-q hid an error: exit %d, stderr %q", code, errb)
	}

	// -gateway wins over the environment; a dead gateway is a failure.
	h.env["CPAMI_GATEWAY_URL"] = "http://127.0.0.1:1"
	if code, out, _ := h.run("account", "disable", cliAlice, "--gateway-url", h.srv.URL); code != ExitOK || h.mustJSON(out)["id"] != cliAlice {
		t.Errorf("--gateway did not win: exit %d\n%s", code, out)
	}
	if code, _, errb := h.run("account", "disable", cliAlice, "-g", "http://127.0.0.1:1"); code != ExitFail || !strings.Contains(errb, "unreachable") {
		t.Errorf("dead gateway: exit %d, stderr %q", code, errb)
	}

	// --config: a file with no key in it, and the environment key unset, is refused by name.
	h.env["CPAMI_MANAGEMENT_KEY"] = ""
	cfg := t.TempDir() + "/c.json"
	if code, _, errb := h.run("account", "disable", cliAlice, "--config-file", cfg, "-g", h.srv.URL); code != ExitFail || !strings.Contains(errb, "management-key is not set") {
		t.Errorf("--config with no key: exit %d, stderr %q", code, errb)
	}
}

// The help lists one line for each new command, and -h on one prints it.
func TestAccountWriteHelp(t *testing.T) {
	h := newHarness(t)
	code, out, _ := h.run("help")
	if code != ExitOK {
		t.Fatalf("help: exit %d", code)
	}
	for _, want := range []string{"account disable <id>", "enable <id>", "account refresh <id>", "account delete <id> --confirm <id>"} {
		if !strings.Contains(out, want) {
			t.Errorf("help does not list %q:\n%s", want, out)
		}
	}
	for _, verb := range []string{"disable", "enable", "refresh", "delete"} {
		if code, _, errb := h.run("account", verb, "-h"); code != ExitOK || !strings.Contains(errb, verb+" <id>") {
			t.Errorf("account %s -h: exit %d, stderr %.60q", verb, code, errb)
		}
	}
	if got := h.srv.Requests(); len(got) != 0 {
		t.Errorf("help asked the gateway: %v", got)
	}
}
