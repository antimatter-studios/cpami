package cli

import (
	"encoding/json"
	"testing"
)

// usage prints the same shape as /api/usage, and a gateway without the plugin is
// reported, not invented.
func TestUsageJSON(t *testing.T) {
	h := newHarness(t)
	code, out, errs := h.run("usage")
	if code != ExitOK {
		t.Fatalf("exit %d, stderr %s", code, errs)
	}
	body := h.mustJSON(out)
	if reported, ok := body["reported"].(bool); !ok || reported {
		t.Errorf("reported = %v, want false: the fixture gateway has no usage plugin", body["reported"])
	}
	accounts, ok := body["accounts"].([]any)
	if !ok || len(accounts) == 0 {
		t.Fatalf("accounts = %v, want the fixture's accounts", body["accounts"])
	}
	first, _ := accounts[0].(map[string]any)
	if first["id"] == "" || first["id"] == nil {
		t.Errorf("an account has no id: %v", first)
	}
	if _, ok := body["as_of"].(string); !ok {
		t.Errorf("as_of = %v, want a timestamp", body["as_of"])
	}
}

// --account filters, --lines prints a table, and an unknown id fails rather than
// printing an empty list that reads like "no traffic".
func TestUsageFilters(t *testing.T) {
	h := newHarness(t)
	code, out, _ := h.run("account", "list")
	if code != ExitOK {
		t.Fatalf("account list exit %d", code)
	}
	var list struct {
		Accounts []struct {
			ID string `json:"id"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil || len(list.Accounts) == 0 {
		t.Fatalf("account list: %v %s", err, out)
	}
	id := list.Accounts[0].ID
	if code, _, errs := h.run("usage", "--account", id); code != ExitOK {
		t.Fatalf("usage --account: exit %d, stderr %s", code, errs)
	}
	if code, _, _ := h.run("usage", "--account", "claude:nobody@example.com"); code != ExitFail {
		t.Errorf("an account that does not exist: exit %d, want %d", code, ExitFail)
	}
	if code, out, _ := h.run("usage", "--lines"); code != ExitOK {
		t.Errorf("usage --lines: exit %d", code)
	} else if out == "" {
		t.Error("usage --lines printed nothing")
	}
	if code, _, _ := h.run("usage", "nowhere"); code != ExitUsage {
		t.Errorf("usage with an argument: exit %d, want %d", code, ExitUsage)
	}
}
