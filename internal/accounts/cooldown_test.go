package accounts

import (
	"strings"
	"testing"

	"cpami/internal/accounts/accountstest"
)

// A credential-scope cooldown is the gateway's own "not before": an account
// with quota left cannot take work until then, so it waits instead of reading
// ready.
func TestCredentialCooldownMakesAnAccountWait(t *testing.T) {
	srv := accountstest.New(t)
	srv.Set(func(st *accountstest.State) {
		st.AuthFiles[1]["cooldowns"] = []map[string]any{{
			"scope":             "credential",
			"reason":            "rate_limit",
			"retry_at":          "2026-12-09T12:00:00.75Z",
			"remaining_seconds": 120,
		}}
	})
	byID := list(t, newRegistry(srv))
	codex := byID["codex:bob@example.com"]
	if codex.Status != StatusWaiting {
		t.Errorf("status = %q, want %q", codex.Status, StatusWaiting)
	}
	if codex.Usable {
		t.Error("a cooling credential must not be usable")
	}
	if codex.BackAt != "2026-12-09T12:00:00Z" {
		t.Errorf("back_at = %q, want the cooldown's retry time", codex.BackAt)
	}
	if !strings.Contains(codex.Warning, "rate limited; retry at 2026-12-09T12:00:00Z") {
		t.Errorf("warning = %q", codex.Warning)
	}
}

// A model-scope cooldown blocks one model, not the account, and an expired one
// is not a block at all.
func TestAModelCooldownAndAnExpiredOneAreIgnored(t *testing.T) {
	srv := accountstest.New(t)
	srv.Set(func(st *accountstest.State) {
		st.AuthFiles[1]["cooldowns"] = []map[string]any{
			{"scope": "model", "model_key": "gpt-6-luna", "reason": "quota", "retry_at": "2026-12-09T12:00:00Z", "remaining_seconds": 120},
			{"scope": "credential", "reason": "rate_limit", "retry_at": "2026-12-09T11:00:00Z", "remaining_seconds": 0},
		}
	})
	codex := list(t, newRegistry(srv))["codex:bob@example.com"]
	if codex.Status != StatusReady || !codex.Usable {
		t.Errorf("a model cooldown must not block the account: %q usable=%v", codex.Status, codex.Usable)
	}
}

// A cooldown on a credential whose quota is already spent does not change the
// reason: the quota is closed, and the cooldown only pins the time.
func TestCooldownOnASpentQuotaStaysClosed(t *testing.T) {
	srv := accountstest.New(t)
	srv.Set(func(st *accountstest.State) {
		st.AuthFiles[1]["quota"] = map[string]any{
			"observed_at": "2026-12-09T10:01:00Z",
			"signals": map[string]string{
				"X-Codex-Primary-Used-Percent":   "100",
				"X-Codex-Primary-Window-Minutes": "10080",
				"X-Codex-Primary-Reset-At":       "1790100000",
			},
		}
		st.AuthFiles[1]["cooldowns"] = []map[string]any{{
			"scope": "credential", "reason": "credential_quota",
			"retry_at": "2026-12-09T12:00:00Z", "remaining_seconds": 120,
		}}
	})
	codex := list(t, newRegistry(srv))["codex:bob@example.com"]
	if codex.Status != StatusClosed {
		t.Errorf("status = %q, want %q", codex.Status, StatusClosed)
	}
	if codex.Warning != "out of quota" {
		t.Errorf("warning = %q, want the quota's reason", codex.Warning)
	}
}

// The window length comes from the gateway's recorded provider message when the
// signals do not carry one, so the label is the provider's and not a guess.
func TestWindowMinutesFromTheStatusMessage(t *testing.T) {
	srv := accountstest.New(t)
	srv.Set(func(st *accountstest.State) {
		st.AuthFiles[1]["quota"] = map[string]any{
			"observed_at": "2026-12-09T10:01:00Z",
			"signals": map[string]string{
				"X-Codex-Primary-Used-Percent": "40",
			},
		}
		st.AuthFiles[1]["status_message"] = `{"limit_window_minutes":10080}`
	})
	codex := list(t, newRegistry(srv))["codex:bob@example.com"]
	if codex.Quota.Window == nil {
		t.Fatalf("window missing: %+v", codex.Quota)
	}
	if codex.Quota.Window.WindowMinutes != "10080" {
		t.Errorf("window_minutes = %q, want 10080", codex.Quota.Window.WindowMinutes)
	}
	if codex.Quota.Window.Label != "7-day window" {
		t.Errorf("label = %q, want 7-day window", codex.Quota.Window.Label)
	}
}
