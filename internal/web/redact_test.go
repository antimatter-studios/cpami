package web

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"cpami/internal/accounts"
	"cpami/internal/accounts/accountstest"
)

// planted is a key a caller or a gateway might carry. No answer may hold it.
const planted = "sk-live-PLANTED-0123456789abcdef"

// keyShapes finds anything that looks like a key in an answer: an sk- key, a
// bearer token, or a value under a secret-looking name.
var keyShapes = regexp.MustCompile(`sk-[A-Za-z0-9_-]{8,}|(?i)bearer\s+[A-Za-z0-9._~+/=-]{8,}|"(api[-_]?key|[a-z_-]*[-_]key|token|[a-z_-]*[-_]token|secret|password|authorization)":\s*"[^"[]`)

func plantedFixture(t *testing.T, k accountstest.Secrets) (*Web, *accountstest.Server) {
	t.Helper()
	reg, srv := fixtureRegistry(t)
	srv.Set(func(s *accountstest.State) { accountstest.Plant(s, k) })
	return New(reg), srv
}

// A fixture whose gateway answers carry secrets everywhere, and the same fixture
// with fake secrets, give byte-identical /api/accounts, and neither holds a secret.
func TestAccountsAnswerIsTheSameWithAndWithoutSecrets(t *testing.T) {
	clock := regexp.MustCompile(`"(as_of|observed_at)":\s*"[^"]*"`)
	body := func(k accountstest.Secrets) string {
		h, _ := plantedFixture(t, k)
		rec := get(h, "/api/accounts")
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		// as_of and the observed_at of a balance the gateway "just asked" are clock
		// readings; everything else is compared byte for byte.
		return clock.ReplaceAllString(rec.Body.String(), `"$1": "T"`)
	}
	withReal, withFake := body(accountstest.RealisticSecrets), body(accountstest.FakeSecrets)
	if withReal != withFake {
		t.Errorf("/api/accounts depends on the gateway's secrets:\n--- real-looking\n%s\n--- fake\n%s", withReal, withFake)
	}
	for _, secret := range append(accountstest.RealisticSecrets.All(), accountstest.FakeSecrets.All()...) {
		if strings.Contains(withReal, secret) || strings.Contains(withFake, secret) {
			t.Errorf("/api/accounts holds %q", secret)
		}
	}
}

// Every JSON answer CPAMI emits, a failing gateway's included, is read for a
// planted key and for anything key-shaped.
func TestEveryAnswerIsFreeOfKeys(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)

	k := accountstest.RealisticSecrets
	echo := map[string]any{
		"error":   "rejected " + k.UpstreamKey + " and " + k.Token + " for claude-opus-5-5",
		"api-key": k.UpstreamKey, "token": k.Token,
	}
	routes := []struct{ method, path, body string }{
		{"GET", "/", ""}, {"GET", "/accounts", ""}, {"GET", "/fragment", ""}, {"GET", "/fragment?page=accounts", ""},
		{"GET", "/api/accounts", ""}, {"GET", "/api/accounts?usable=true", ""},
		{"GET", "/api/accounts/" + alice, ""}, {"GET", "/api/accounts/claude:nobody", ""},
		{"GET", "/api/pulse", ""}, {"GET", "/api/pick", ""}, {"GET", "/api/next?type=claude", ""},
		{"GET", "/api/pick?account=" + planted, ""},
		{"GET", "/api/openscale/session", ""}, {"GET", "/api/openscale/session/status", ""},
		{"GET", "/api/auth/start?provider=claude", ""}, {"GET", "/api/auth/status?state=" + planted, ""},
		{"PATCH", "/api/accounts/" + alice, `{"disabled": true}`},
		{"POST", "/api/accounts/" + alice + "/refresh", ""},
		{"DELETE", "/api/accounts/" + alice + "?confirm=" + planted, ""},
	}
	for _, gatewayUp := range []bool{true, false} {
		h, srv := plantedFixture(t, k)
		if !gatewayUp {
			get(h, "/api/accounts") // the gate remembers a verified key; only then does the gateway fail
			srv.Set(func(s *accountstest.State) { s.GatewayStatus, s.GatewayBody = http.StatusBadRequest, echo })
		}
		for _, rt := range routes {
			rec := send(h, rt.method, rt.path, rt.body)
			text := rec.Body.String() + rec.Header().Get("Location") + rec.Header().Get("Set-Cookie")
			for _, secret := range append(k.All(), planted, accountstest.ManagementKey) {
				if strings.Contains(text, secret) {
					t.Errorf("gateway up=%v %s %s: the answer holds %q:\n%.300s", gatewayUp, rt.method, rt.path, secret, text)
				}
			}
			if strings.Contains(rec.Header().Get("Content-Type"), "json") {
				if m := keyShapes.FindString(text); m != "" {
					t.Errorf("gateway up=%v %s %s: key-shaped text %q in:\n%.300s", gatewayUp, rt.method, rt.path, m, text)
				}
			}
		}
	}
	for _, secret := range append(k.All(), planted, accountstest.ManagementKey) {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("a log line holds %q", secret)
		}
	}
}

// A failing gateway whose words include a key reaches the page and the API as a
// Warning with [redacted] in its place.
func TestFailingGatewayWarningIsRedactedOnEverySurface(t *testing.T) {
	k := accountstest.RealisticSecrets
	h, srv := plantedFixture(t, k)
	get(h, "/api/accounts") // the gate remembers a verified key; only then does the gateway fail
	srv.Set(func(s *accountstest.State) {
		s.GatewayStatus = http.StatusBadRequest
		s.GatewayBody = map[string]any{"error": "invalid api-key " + k.UpstreamKey + " for claude-opus-5-5", "api-key": k.UpstreamKey}
	})
	for _, path := range []string{"/api/accounts/gateway:error", "/accounts", "/fragment", "/api/accounts"} {
		rec := get(h, path)
		text := rec.Body.String()
		if strings.Contains(text, k.UpstreamKey) {
			t.Errorf("%s holds the key", path)
		}
		if !strings.Contains(text, "[redacted]") || !strings.Contains(text, "claude-opus-5-5") {
			t.Errorf("%s: want [redacted] and the model id in:\n%.400s", path, text)
		}
	}
}

// writeJSON is the last step: it refuses an answer that holds a value under a
// secret name, whatever put it there, including a raw gateway answer.
func TestWriteJSONRefusesARawGatewayAnswer(t *testing.T) {
	for name, v := range map[string]any{
		"map":      map[string]any{"api-key": planted},
		"nested":   map[string]any{"accounts": []any{map[string]any{"token": planted}}},
		"raw json": json.RawMessage(`{"claude-api-key": [{"api-key": "` + planted + `"}]}`),
		"struct": struct {
			APIKey string `json:"api_key"`
		}{planted},
		"list": []map[string]string{{"x-api-key": planted}},
	} {
		rec := httptest.NewRecorder()
		writeJSON(rec, http.StatusOK, v)
		if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), planted) {
			t.Errorf("%s: status %d, body %s", name, rec.Code, rec.Body)
		}
		var m map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil || m["error"] == "" {
			t.Errorf("%s: the refusal is not a JSON error: %s", name, rec.Body)
		}
	}
	// What CPAMI really writes is not refused: an account, a snapshot, a fixed error.
	for name, v := range map[string]any{
		"account":  accounts.Account{ID: "claude:a@example.com", Provider: "claude"},
		"snapshot": accounts.Snapshot{Accounts: []accounts.Account{{ID: "x"}}},
		"error":    map[string]string{"error": "unknown account"},
		"model":    map[string]any{"model": "claude-opus-5-5", "tokens": 5, "input_tokens": 3},
		"redacted": map[string]string{"api-key": accounts.Redacted},
	} {
		rec := httptest.NewRecorder()
		writeJSON(rec, http.StatusOK, v)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status %d, body %s", name, rec.Code, rec.Body)
		}
	}
}

// No handler echoes a request body, a query or a path segment: each write is sent
// a planted key everywhere a caller can put one, and the answer is read for it.
func TestNoHandlerEchoesARequestBody(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)

	h, _ := plantedFixture(t, accountstest.RealisticSecrets)
	body := `{"disabled": true, "api-key": "` + planted + `", "state": "` + planted + `", "code": "` + planted +
		`", "provider": "` + planted + `", "redirect_url": "https://x/` + planted + `", "token": "` + planted + `"}`
	form := "key=" + planted
	for _, rt := range []struct{ method, path, body string }{
		{"PATCH", "/api/accounts/" + alice, body},
		{"PATCH", "/api/accounts/" + planted, body},
		{"PATCH", "/api/accounts/" + alice, `{"disabled": "` + planted + `"}`},
		{"PATCH", "/api/accounts/" + alice, `{not json ` + planted},
		{"POST", "/api/accounts/" + alice, body},
		{"POST", "/api/accounts/" + planted + "/refresh", body},
		{"DELETE", "/api/accounts/" + alice + "?confirm=" + planted, body},
		{"DELETE", "/api/accounts/" + planted + "?confirm=" + planted, ""},
		{"POST", "/api/auth/callback", body},
		{"POST", "/api/auth/callback", `{"state":"s","code":"` + planted + `","provider":"` + planted + `"}`},
		{"POST", "/api/auth/callback", `{broken ` + planted},
		{"DELETE", "/api/auth/session?state=" + planted, ""},
		{"GET", "/api/auth/start?provider=" + planted, ""},
		{"GET", "/api/auth/status?state=" + planted, ""},
		{"POST", "/api/openscale/session", body},
		{"DELETE", "/api/openscale/session", body},
		{"PUT", "/api/openscale/session", body},
		{"PUT", "/api/pulse", body},
		{"POST", "/api/pick?account=" + planted, body},
		{"GET", "/api/pick?account=" + planted + "&type=" + planted + "&provider=" + planted, ""},
		{"GET", "/api/accounts?usable=" + planted, ""},
		{"GET", "/fragment?page=" + planted, ""},
		{"GET", "/no/such/path/" + planted, ""},
	} {
		rec := send(h, rt.method, rt.path, rt.body)
		if strings.Contains(rec.Body.String(), planted) {
			t.Errorf("%s %s echoed the request:\n%.300s", rt.method, rt.path, rec.Body)
		}
	}
	// The login form takes a key; a wrong one is never shown back.
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "192.0.2.7:4000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), planted) || strings.Contains(rec.Header().Get("Set-Cookie"), planted) {
		t.Errorf("the login form echoed the key:\n%.300s", rec.Body)
	}
	if strings.Contains(logs.String(), planted) {
		t.Errorf("a log line holds the request: %q", logs.String())
	}
}

// A gateway's error text reaches the auth endpoints redacted, not raw.
func TestAuthErrorTextIsRedacted(t *testing.T) {
	if got := safeText(errString("the gateway refused the request: api_key=" + planted)); strings.Contains(got, planted) {
		t.Errorf("safeText = %q", got)
	}
	if got := safeText(errString("the gateway answered 400 for claude-opus-5-5")); got != "the gateway answered 400 for claude-opus-5-5" {
		t.Errorf("safeText changed a plain message: %q", got)
	}
}

type errString string

func (e errString) Error() string { return string(e) }
