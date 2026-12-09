package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"cpami/internal/accounts/accountstest"
)

const (
	sessionPath = "/api/openscale/session"
	statusPath  = "/api/openscale/session/status"
)

// signinWeb is a Web over the fixture that keeps its OpenScale sign-in in a new
// directory and polls fast.
func signinWeb(t *testing.T) (*Web, *accountstest.Server, string) {
	t.Helper()
	reg, srv := fixtureRegistry(t)
	reg.SessionFile = filepath.Join(t.TempDir(), "cpami", "openscale.json")
	w := New(reg)
	w.signin.PollInterval = 5 * time.Millisecond
	return w, srv, reg.SessionFile
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("not JSON (%d): %v\n%s", rec.Code, err, rec.Body.String())
	}
	return m
}

// waitState polls the status endpoint until it says one of states.
func waitState(t *testing.T, h http.Handler, states ...string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		rec := get(h, statusPath)
		if rec.Code != http.StatusOK {
			t.Fatalf("status endpoint: %d %s", rec.Code, rec.Body.String())
		}
		m := decode(t, rec)
		for _, s := range states {
			if m["state"] == s {
				return m
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("state stayed %v, want one of %v", m, states)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The page's whole round trip: nothing, start, a second start is refused with the
// same link, the poll turns signed-in, the account carries the live count, and
// DELETE forgets it. No answer holds a secret.
func TestOpenScaleSessionRoundTrip(t *testing.T) {
	h, srv, path := signinWeb(t)
	var seen strings.Builder
	note := func(rec *httptest.ResponseRecorder) *httptest.ResponseRecorder {
		seen.WriteString(rec.Body.String())
		return rec
	}

	if rec := note(get(h, sessionPath)); rec.Code != http.StatusOK || decode(t, rec)["state"] != "none" {
		t.Fatalf("GET session before sign-in: %d %s", rec.Code, rec.Body.String())
	}
	if m := decode(t, note(get(h, statusPath))); m["state"] != "none" {
		t.Errorf("status before sign-in: %v", m)
	}

	rec := note(request(h, http.MethodPost, sessionPath, bearerKey))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST session: %d %s", rec.Code, rec.Body.String())
	}
	start := decode(t, rec)
	if start["state"] != "pending" || start["code"] != "FXBZ-RJDW" || start["url"] != "https://app.openscale.so/cli?code=FXBZ-RJDW" {
		t.Errorf("start = %v", start)
	}
	if exp, err := time.Parse(time.RFC3339, start["expires_at"].(string)); err != nil || time.Until(exp) < 9*time.Minute {
		t.Errorf("expires_at = %v (%v)", start["expires_at"], err)
	}

	// The poll may already have finished; only while it is pending must a second start be refused.
	if m := decode(t, note(get(h, statusPath))); m["state"] == "pending" {
		again := note(request(h, http.MethodPost, sessionPath, bearerKey))
		if again.Code != http.StatusConflict {
			t.Errorf("second POST while pending: %d, want 409", again.Code)
		} else if m := decode(t, again); m["url"] != start["url"] || m["code"] != start["code"] || m["state"] != "pending" {
			t.Errorf("409 body = %v, want the same link and code", m)
		}
	}

	if m := waitState(t, h, "signed-in", "error", "expired"); m["state"] != "signed-in" {
		t.Fatalf("flow ended %v", m)
	}
	if rec := note(get(h, sessionPath)); decode(t, rec)["state"] != "signed-in" {
		t.Errorf("GET session after sign-in: %s", rec.Body.String())
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("session file: %v, %v", fi, err)
		}
	}

	// The account now carries the live count, read with the device token.
	var snap struct {
		Accounts []struct {
			ID       string `json:"id"`
			Capacity struct {
				Concurrency struct {
					Known  bool   `json:"known"`
					InUse  *int   `json:"in_use"`
					Source string `json:"source"`
					Reason string `json:"reason"`
				} `json:"concurrency"`
			} `json:"capacity"`
		} `json:"accounts"`
	}
	acc := note(get(h, "/api/accounts"))
	if err := json.Unmarshal(acc.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range snap.Accounts {
		if a.ID == "openscale:account" {
			found = true
			if c := a.Capacity.Concurrency; !c.Known || c.InUse == nil || *c.InUse != 2 || c.Source != "provider" {
				t.Errorf("concurrency after sign-in = %+v", c)
			}
		}
	}
	if !found {
		t.Fatal("no openscale account")
	}

	// DELETE forgets the token; the next read is none, and so is the count.
	del := note(request(h, http.MethodDelete, sessionPath, bearerKey))
	if del.Code != http.StatusOK || decode(t, del)["state"] != "none" {
		t.Errorf("DELETE: %d %s", del.Code, del.Body.String())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the file survived DELETE: %v", err)
	}
	if rec := note(get(h, sessionPath)); decode(t, rec)["state"] != "none" {
		t.Errorf("GET session after DELETE: %s", rec.Body.String())
	}
	if m := decode(t, note(get(h, statusPath))); m["state"] != "none" {
		t.Errorf("status after DELETE: %v", m)
	}
	acc = note(get(h, "/api/accounts"))
	snap.Accounts = nil
	_ = json.Unmarshal(acc.Body.Bytes(), &snap)
	for _, a := range snap.Accounts {
		if c := a.Capacity.Concurrency; a.ID == "openscale:account" && (c.Known || c.InUse != nil || c.Reason != "sign in to OpenScale to read the plan") {
			t.Errorf("concurrency after DELETE = %+v", c)
		}
	}
	if rec := request(h, http.MethodDelete, sessionPath, bearerKey); rec.Code != http.StatusOK { // a second DELETE is fine
		t.Errorf("second DELETE: %d", rec.Code)
	}

	for _, secret := range []string{accountstest.OpenScaleDeviceToken, accountstest.OpenScalePollToken, accountstest.ManagementKey, accountstest.OpenScaleUpstreamKey} {
		if strings.Contains(seen.String(), secret) {
			t.Errorf("an answer holds %q", secret)
		}
	}
	// Only the gateway was asked, and only for reads and the api-call.
	for _, req := range srv.Requests() {
		if !strings.HasPrefix(req, "GET /v0/management/") && req != "POST /v0/management/api-call" {
			t.Errorf("unexpected request %q", req)
		}
	}
}

// POST and DELETE are writes: they need the key, even from the loopback interface,
// and a refused one starts nothing and touches nothing.
func TestOpenScaleSessionWritesNeedTheKey(t *testing.T) {
	h, srv, path := signinWeb(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"token":"`+accountstest.OpenScaleDeviceToken+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		for name, auth := range map[string]string{"no key": "", "wrong key": "Bearer not-the-key"} {
			if rec := request(h, method, sessionPath, auth); rec.Code != http.StatusUnauthorized {
				t.Errorf("%s %s from a pod with %s: %d, want 401", method, sessionPath, name, rec.Code)
			}
			req := httptest.NewRequest(method, sessionPath, nil)
			req.RemoteAddr = "127.0.0.1:50000" // loopback reads are open; loopback writes are not
			if auth != "" {
				req.Header.Set("Authorization", auth)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s %s over loopback with %s: %d, want 401", method, sessionPath, name, rec.Code)
			}
		}
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("a refused DELETE removed the file: %v", err)
	}
	if len(srv.APICalls()) != 0 {
		t.Errorf("a refused POST asked OpenScale: %v", srv.APICalls())
	}

	// A read needs the key too, from anywhere: there is no loopback exemption.
	req := httptest.NewRequest(http.MethodGet, sessionPath, nil)
	req.RemoteAddr = "127.0.0.1:50000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("loopback GET with no key: %d, want 401", rec.Code)
	}
	if rec := request(h, http.MethodGet, sessionPath, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("GET with no key from a pod: %d, want 401", rec.Code)
	}
	// With the key the answer says signed in and never echoes the token.
	if rec := request(h, http.MethodGet, sessionPath, bearerKey); rec.Code != http.StatusOK ||
		decode(t, rec)["state"] != "signed-in" || strings.Contains(rec.Body.String(), accountstest.OpenScaleDeviceToken) {
		t.Errorf("GET with the key: %d %s", rec.Code, rec.Body.String())
	}
	if rec := request(h, http.MethodGet, statusPath, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("status with no key from a pod: %d, want 401", rec.Code)
	}
}

// An empty token file, or a missing one, is "none"; the endpoints never fail for it.
func TestOpenScaleEmptyTokenFileIsNone(t *testing.T) {
	h, _, path := signinWeb(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"zero bytes": "", "empty token": `{"token":"","account_id":"a"}`} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{sessionPath, statusPath} {
			if rec := get(h, p); rec.Code != http.StatusOK || decode(t, rec)["state"] != "none" {
				t.Errorf("%s: GET %s = %d %s, want none", name, p, rec.Code, rec.Body.String())
			}
		}
	}
	_ = os.Remove(path)
	if rec := get(h, sessionPath); rec.Code != http.StatusOK || decode(t, rec)["state"] != "none" {
		t.Errorf("missing file: %d %s", rec.Code, rec.Body.String())
	}

	// A corrupt file says so, without a byte of it.
	if err := os.WriteFile(path, []byte(`{"token":"`+accountstest.OpenScaleDeviceToken+`",`), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := get(h, sessionPath)
	m := decode(t, rec)
	if m["state"] != "error" || strings.Contains(rec.Body.String(), accountstest.OpenScaleDeviceToken) {
		t.Errorf("corrupt file: %d %s", rec.Code, rec.Body.String())
	}
}

// A code that is never approved ends as expired, and the page can start again.
func TestOpenScaleSessionExpires(t *testing.T) {
	h, srv, path := signinWeb(t)
	srv.Set(func(s *accountstest.State) { s.DevicePending, s.DeviceExpiresIn = -1, 0.15 })
	if rec := request(h, http.MethodPost, sessionPath, bearerKey); rec.Code != http.StatusOK {
		t.Fatalf("POST: %d %s", rec.Code, rec.Body.String())
	}
	m := waitState(t, h, "expired", "error")
	if m["state"] != "expired" || m["error"] == "" {
		t.Errorf("status = %v", m)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("a file exists: %v", err)
	}
	srv.Set(func(s *accountstest.State) { s.DevicePending, s.DeviceExpiresIn = 0, 600 })
	if rec := request(h, http.MethodPost, sessionPath, bearerKey); rec.Code != http.StatusOK {
		t.Errorf("POST after expiry: %d %s", rec.Code, rec.Body.String())
	}
	waitState(t, h, "signed-in")
}

// Failures give a status the page can act on, with words and no secret.
func TestOpenScaleSessionStartFailures(t *testing.T) {
	t.Run("OpenScale refuses", func(t *testing.T) {
		h, srv, _ := signinWeb(t)
		srv.Set(func(s *accountstest.State) { s.DeviceStatus = 500 })
		rec := request(h, http.MethodPost, sessionPath, bearerKey)
		if rec.Code != http.StatusBadGateway || !strings.Contains(decode(t, rec)["error"].(string), "500") {
			t.Errorf("POST: %d %s", rec.Code, rec.Body.String())
		}
		if m := decode(t, get(h, statusPath)); m["state"] != "none" {
			t.Errorf("status after a failed start: %v", m)
		}
	})
	t.Run("nowhere to keep the token", func(t *testing.T) {
		reg, srv := fixtureRegistry(t) // SessionFile is empty
		rec := request(New(reg), http.MethodPost, sessionPath, bearerKey)
		if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "CPAMI_OPENSCALE_SESSION") {
			t.Errorf("POST: %d %s", rec.Code, rec.Body.String())
		}
		if len(srv.APICalls()) != 0 {
			t.Error("OpenScale was asked for a code that could not be kept")
		}
	})
	t.Run("the token cannot be saved", func(t *testing.T) {
		reg, _ := fixtureRegistry(t)
		blocker := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		reg.SessionFile = filepath.Join(blocker, "openscale.json")
		h := New(reg)
		h.signin.PollInterval = 5 * time.Millisecond
		if rec := request(h, http.MethodPost, sessionPath, bearerKey); rec.Code != http.StatusOK {
			t.Fatalf("POST: %d %s", rec.Code, rec.Body.String())
		}
		m := waitState(t, h, "error", "signed-in")
		if m["state"] != "error" || !strings.Contains(m["error"].(string), "could not be saved") || strings.Contains(m["error"].(string), accountstest.OpenScaleDeviceToken) {
			t.Errorf("status = %v", m)
		}
	})
}

// Other methods are refused, and the status endpoint only reads.
func TestOpenScaleSessionMethods(t *testing.T) {
	h, _, _ := signinWeb(t)
	if rec := request(h, http.MethodPut, sessionPath, bearerKey); rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") == "" {
		t.Errorf("PUT session: %d", rec.Code)
	}
	for _, method := range []string{http.MethodPost, http.MethodDelete, http.MethodPut} {
		if rec := request(h, method, statusPath, bearerKey); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s status: %d, want 405", method, rec.Code)
		}
	}
	if cc := get(h, statusPath).Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("status Cache-Control = %q, want no-store", cc)
	}
}

// While a sign-in waits for approval, a second start is a 409 that carries the same
// link and code, and asks OpenScale for nothing more. DELETE ends the wait.
func TestOpenScaleSessionConflictWhilePending(t *testing.T) {
	h, srv, _ := signinWeb(t)
	srv.Set(func(s *accountstest.State) { s.DevicePending = -1 }) // never approved
	first := request(h, http.MethodPost, sessionPath, bearerKey)
	if first.Code != http.StatusOK {
		t.Fatalf("POST: %d %s", first.Code, first.Body.String())
	}
	second := request(h, http.MethodPost, sessionPath, bearerKey)
	if second.Code != http.StatusConflict {
		t.Fatalf("second POST: %d %s, want 409", second.Code, second.Body.String())
	}
	a, b := decode(t, first), decode(t, second)
	for _, k := range []string{"state", "url", "code", "expires_at"} {
		if a[k] == nil || a[k] != b[k] {
			t.Errorf("%s: first %v, second %v; want the same", k, a[k], b[k])
		}
	}
	devices := 0
	for _, c := range srv.APICalls() {
		if strings.HasSuffix(c, "/api/cli/device") {
			devices++
		}
	}
	if devices != 1 {
		t.Errorf("OpenScale was asked for %d codes, want 1", devices)
	}
	if m := decode(t, get(h, statusPath)); m["state"] != "pending" {
		t.Errorf("status = %v", m)
	}
	if rec := request(h, http.MethodDelete, sessionPath, bearerKey); rec.Code != http.StatusOK {
		t.Errorf("DELETE: %d", rec.Code)
	}
	if m := decode(t, get(h, statusPath)); m["state"] != "none" {
		t.Errorf("status after DELETE = %v", m)
	}
}
