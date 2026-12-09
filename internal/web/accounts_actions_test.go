package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"cpami/internal/accounts/accountstest"
)

const (
	alice   = "claude:alice@example.com"
	aliceFn = "claude-alice@example.com.json"
	carol   = "claude:carol@example.com"
)

// send is a write with the management key from a pod address. A body makes it a
// JSON request.
func send(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	return sendWith(h, method, path, body, nil)
}

func sendWith(h http.Handler, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = "192.0.2.7:4000"
	req.Header.Set("Authorization", bearerKey)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// others is every request the gateway saw apart from the reads of the credential
// list, which are how CPAMI resolves an id and reads the account again. What is
// left must be the writes and nothing else: no api-call, no config read, no other
// write.
func others(srv *accountstest.Server) []string {
	var out []string
	for _, r := range srv.Requests() {
		if r != "GET /v0/management/auth-files" {
			out = append(out, r)
		}
	}
	return out
}

func listed(t *testing.T, h http.Handler, id string) bool {
	t.Helper()
	for _, a := range decode(t, get(h, "/api/accounts"))["accounts"].([]any) {
		if a.(map[string]any)["id"] == id {
			return true
		}
	}
	return false
}

// Disable, then enable: the call is the exact v8 route and body, the answer is the
// account as the gateway now lists it, and nothing else is asked of the gateway.
func TestAccountDisableThenEnable(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)

	rec := send(h, http.MethodPatch, "/api/accounts/"+alice, `{"disabled": true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable: %d %s", rec.Code, rec.Body.String())
	}
	a := decode(t, rec)
	if a["id"] != alice || a["disabled"] != true || a["status"] != "disabled" || a["usable"] != false {
		t.Errorf("after disable: id=%v disabled=%v status=%v usable=%v", a["id"], a["disabled"], a["status"], a["usable"])
	}
	if _, ok := a["five_hour"]; !ok {
		t.Errorf("the answer is not the typed account with its flat block: %v", a)
	}

	rec = send(h, http.MethodPatch, "/api/accounts/"+alice, `{"disabled": false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", rec.Code, rec.Body.String())
	}
	a = decode(t, rec)
	if a["disabled"] != false || a["status"] != "ready" || a["usable"] != true {
		t.Errorf("after enable: disabled=%v status=%v usable=%v", a["disabled"], a["status"], a["usable"])
	}

	want := []accountstest.Write{
		{Method: "PATCH", Path: "/v8/management/credentials/status", Body: `{"name":"` + aliceFn + `","disabled":true}`},
		{Method: "PATCH", Path: "/v8/management/credentials/status", Body: `{"name":"` + aliceFn + `","disabled":false}`},
	}
	if got := srv.Writes(); !reflect.DeepEqual(got, want) {
		t.Errorf("gateway writes = %+v\nwant %+v", got, want)
	}
	if got := others(srv); !reflect.DeepEqual(got, []string{"PATCH /v8/management/credentials/status", "PATCH /v8/management/credentials/status"}) {
		t.Errorf("the gateway was asked something besides the two writes: %v", got)
	}
}

func TestAccountRefresh(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)

	rec := send(h, http.MethodPost, "/api/accounts/"+alice+"/refresh", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("refresh: %d %s", rec.Code, rec.Body.String())
	}
	if a := decode(t, rec); a["id"] != alice || a["status"] != "ready" {
		t.Errorf("refresh answer: id=%v status=%v", a["id"], a["status"])
	}
	want := []accountstest.Write{{Method: "POST", Path: "/v8/management/credentials/refresh", Body: `{"name":"` + aliceFn + `"}`}}
	if got := srv.Writes(); !reflect.DeepEqual(got, want) {
		t.Errorf("gateway writes = %+v\nwant %+v", got, want)
	}
	if got := others(srv); !reflect.DeepEqual(got, []string{"POST /v8/management/credentials/refresh"}) {
		t.Errorf("the gateway was asked something besides the refresh: %v", got)
	}
}

// Delete needs ?confirm=<id>, exactly. Without it, or with anything else, it is a
// 400 and the gateway is not asked at all.
func TestAccountDeleteNeedsConfirm(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)
	// Verify the key first, so what follows can be counted from zero.
	get(h, unserved)
	before := len(srv.Requests())

	for _, q := range []string{
		"", "?confirm=", "?confirm=" + alice + "x", "?confirm=x" + alice, "?confirm=" + carol,
		"?confirm=" + strings.ToUpper(alice), "?confirm=" + aliceFn, "?confirm=true", "?confirm=" + alice + "&confirm=" + carol,
	} {
		rec := send(h, http.MethodDelete, "/api/accounts/"+alice+q, "")
		if rec.Code != http.StatusBadRequest {
			t.Errorf("DELETE %q = %d, want 400", q, rec.Code)
		}
	}
	if got := len(srv.Requests()); got != before {
		t.Errorf("a refused delete asked the gateway: %v", srv.Requests()[before:])
	}
	if !listed(t, h, alice) {
		t.Error("the account is gone without a confirmation")
	}
}

func TestAccountDeleteWithConfirm(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)

	rec := send(h, http.MethodDelete, "/api/accounts/"+alice+"?confirm="+url.QueryEscape(alice), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}
	if m := decode(t, rec); m["id"] != alice || m["deleted"] != true {
		t.Errorf("delete answer = %v", m)
	}
	want := []accountstest.Write{{Method: "DELETE", Path: "/v8/management/credentials", Query: "name=claude-alice%40example.com.json"}}
	if got := srv.Writes(); !reflect.DeepEqual(got, want) {
		t.Errorf("gateway writes = %+v\nwant %+v", got, want)
	}
	if got := others(srv); !reflect.DeepEqual(got, []string{"DELETE /v8/management/credentials"}) {
		t.Errorf("the gateway was asked something besides the delete: %v", got)
	}
	if listed(t, h, alice) {
		t.Error("the account is still in /api/accounts")
	}
	if rec := get(h, "/api/accounts/"+alice); rec.Code != http.StatusNotFound {
		t.Errorf("GET of the deleted account: %d, want 404", rec.Code)
	}
	if !listed(t, h, carol) {
		t.Error("another account left with it")
	}
}

// The id has a colon and an address, and a browser sends it percent-encoded. Both
// forms name the same account.
func TestAccountIDDecoding(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)
	enc := url.PathEscape(alice) // claude:alice@example.com stays readable; force the full form too
	for _, path := range []string{
		"/api/accounts/" + enc + "/refresh",
		"/api/accounts/claude%3Aalice%40example.com/refresh",
	} {
		if rec := send(h, http.MethodPost, path, ""); rec.Code != http.StatusOK {
			t.Errorf("POST %s = %d %s", path, rec.Code, rec.Body.String())
		}
	}
	for _, w := range srv.Writes() {
		if w.Body != `{"name":"`+aliceFn+`"}` {
			t.Errorf("the gateway got %q for a decoded id", w.Body)
		}
	}
}

// An id is only ever compared with the gateway's list. Nothing the caller writes
// reaches a gateway path, body or query: not a file name, not an auth_index, not a
// path that climbs.
func TestAccountUnknownIDIsNotFound(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)
	for _, id := range []string{
		"claude:nobody@example.com",
		aliceFn,            // the file name is not the id
		"1a2b3c4d5e6f7081", // nor is the auth_index
		"claude:../../etc", // nor a path
		"claude:alice@example.com.json",
		"alice@example.com", // the provider is part of the id
		"gateway:error",
		"openrouter:account-9", // a config provider, but no such account
	} {
		esc := url.PathEscape(id)
		for _, c := range []struct{ method, path, body string }{
			{"PATCH", "/api/accounts/" + esc, `{"disabled": true}`},
			{"POST", "/api/accounts/" + esc + "/refresh", ""},
			{"DELETE", "/api/accounts/" + esc + "?confirm=" + url.QueryEscape(id), ""},
		} {
			if rec := send(h, c.method, c.path, c.body); rec.Code != http.StatusNotFound {
				t.Errorf("%s %s = %d %s, want 404", c.method, c.path, rec.Code, rec.Body.String())
			}
		}
	}
	if got := srv.Writes(); len(got) != 0 {
		t.Errorf("an unknown id reached the gateway: %+v", got)
	}
}

// OpenRouter and OpenScale come from the gateway's config, not an auth file. All
// three writes answer 501 with the reason, and call nothing.
func TestAccountAPIKeyAccountsAreNotImplemented(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)
	for _, id := range []string{"openrouter:account", "openscale:account"} {
		for _, c := range []struct{ method, path, body string }{
			{"PATCH", "/api/accounts/" + id, `{"disabled": true}`},
			{"POST", "/api/accounts/" + id + "/refresh", ""},
			{"DELETE", "/api/accounts/" + id + "?confirm=" + id, ""},
		} {
			rec := send(h, c.method, c.path, c.body)
			if rec.Code != http.StatusNotImplemented {
				t.Errorf("%s %s = %d %s, want 501", c.method, c.path, rec.Code, rec.Body.String())
				continue
			}
			if msg, _ := decode(t, rec)["error"].(string); !strings.Contains(msg, "gateway config") {
				t.Errorf("%s %s: the reason is %q, want one that names the gateway config", c.method, c.path, msg)
			}
		}
	}
	if got := srv.Writes(); len(got) != 0 {
		t.Errorf("an API-key account reached a gateway write: %+v", got)
	}
	// Nothing the gateway lists for the config was written either: no PUT, PATCH or
	// DELETE anywhere.
	for _, r := range srv.Requests() {
		if !strings.HasPrefix(r, "GET ") && r != "POST /v0/management/api-call" {
			t.Errorf("unexpected gateway request %q", r)
		}
	}
}

func TestAccountMethodNotAllowed(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)
	for _, c := range []struct{ method, path, allow string }{
		{"PUT", "/api/accounts/" + alice, "GET, HEAD, PATCH, DELETE"},
		{"POST", "/api/accounts/" + alice, "GET, HEAD, PATCH, DELETE"},
		{"OPTIONS", "/api/accounts/" + alice, "GET, HEAD, PATCH, DELETE"},
		{"GET", "/api/accounts/" + alice + "/refresh", "POST"},
		{"PATCH", "/api/accounts/" + alice + "/refresh", "POST"},
		{"DELETE", "/api/accounts/" + alice + "/refresh", "POST"},
		{"PUT", "/api/accounts/" + alice + "/refresh", "POST"},
	} {
		rec := send(h, c.method, c.path, "")
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s = %d, want 405", c.method, c.path, rec.Code)
		}
		if got := rec.Header().Get("Allow"); got != c.allow {
			t.Errorf("%s %s: Allow = %q, want %q", c.method, c.path, got, c.allow)
		}
	}
	if got := srv.Writes(); len(got) != 0 {
		t.Errorf("a refused method reached the gateway: %+v", got)
	}
	// The read that was always there still works.
	if rec := get(h, "/api/accounts/"+alice); rec.Code != http.StatusOK {
		t.Errorf("GET %s = %d", alice, rec.Code)
	}
}

// A write needs the management key or a session, even over loopback. Nothing is
// written when it is missing.
func TestAccountWritesNeedTheKey(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)
	writes := []struct{ method, path, body string }{
		{"PATCH", "/api/accounts/" + alice, `{"disabled": true}`},
		{"POST", "/api/accounts/" + alice + "/refresh", ""},
		{"DELETE", "/api/accounts/" + alice + "?confirm=" + alice, ""},
	}
	for _, addr := range []string{"127.0.0.1:50000", "[::1]:50000", "192.0.2.7:4000"} {
		for _, c := range writes {
			for name, auth := range map[string]string{"no key": "", "wrong key": "Bearer not-the-management-key"} {
				req := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
				req.RemoteAddr = addr
				req.Header.Set("Content-Type", "application/json")
				if auth != "" {
					req.Header.Set("Authorization", auth)
				}
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				if rec.Code != http.StatusUnauthorized {
					t.Errorf("%s from %s, %s %s = %d, want 401", name, addr, c.method, c.path, rec.Code)
				}
			}
		}
	}
	if got := srv.Writes(); len(got) != 0 {
		t.Errorf("an unauthenticated write reached the gateway: %+v", got)
	}
}

// The browser carries the session cookie, not the key, and that is enough.
func TestAccountWriteWithASession(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)
	req := httptest.NewRequest(http.MethodPatch, "/api/accounts/"+alice, strings.NewReader(`{"disabled": true}`))
	req.RemoteAddr = "127.0.0.1:50000"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: issueSession(reg.GatewayKey, time.Now(), time.Hour)})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH with a session = %d %s", rec.Code, rec.Body.String())
	}
	if got := srv.Writes(); len(got) != 1 {
		t.Errorf("writes = %+v, want one", got)
	}
}

// A request a browser marks as cross-site is refused even with a key, and writes
// nothing. A page's own request, and a caller that is no browser, go through.
func TestAccountWritesRefuseOtherOrigins(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)
	patch := func(headers map[string]string) int {
		return sendWith(h, http.MethodPatch, "/api/accounts/"+alice, `{"disabled": true}`, headers).Code
	}
	for name, headers := range map[string]map[string]string{
		"cross-site":         {"Sec-Fetch-Site": "cross-site"},
		"same-site":          {"Sec-Fetch-Site": "same-site"},
		"another origin":     {"Origin": "https://evil.example"},
		"a null origin":      {"Origin": "null"},
		"cross-site, origin": {"Sec-Fetch-Site": "cross-site", "Origin": "http://example.com"},
	} {
		if code := patch(headers); code != http.StatusForbidden {
			t.Errorf("%s: %d, want 403", name, code)
		}
	}
	for _, c := range []struct{ method, path string }{
		{"POST", "/api/accounts/" + alice + "/refresh"},
		{"DELETE", "/api/accounts/" + alice + "?confirm=" + alice},
	} {
		rec := sendWith(h, c.method, c.path, "", map[string]string{"Sec-Fetch-Site": "cross-site"})
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s cross-site: %d, want 403", c.method, c.path, rec.Code)
		}
	}
	if got := srv.Writes(); len(got) != 0 {
		t.Fatalf("a cross-origin write reached the gateway: %+v", got)
	}
	for name, headers := range map[string]map[string]string{
		"the page itself":  {"Sec-Fetch-Site": "same-origin"},
		"its own origin":   {"Origin": "http://example.com"},
		"no browser":       {},
		"address bar etc.": {"Sec-Fetch-Site": "none"},
	} {
		if code := patch(headers); code != http.StatusOK {
			t.Errorf("%s: %d, want 200", name, code)
		}
	}
}

// The body is exactly {"disabled": bool}. A caller cannot add a file name.
func TestAccountDisableBodyIsStrict(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)
	for name, body := range map[string]string{
		"empty":            "",
		"not json":         "disabled",
		"no field":         `{}`,
		"a string":         `{"disabled": "yes"}`,
		"null":             `{"disabled": null}`,
		"an extra name":    `{"disabled": true, "name": "other.json"}`,
		"an auth_index":    `{"disabled": true, "auth_index": "x"}`,
		"two documents":    `{"disabled": true} {"disabled": false}`,
		"an array":         `[true]`,
		"a bare boolean":   `true`,
		"upper-case field": `{"Disabled": true, "x": 1}`,
	} {
		req := httptest.NewRequest(http.MethodPatch, "/api/accounts/"+alice, strings.NewReader(body))
		req.RemoteAddr = "192.0.2.7:4000"
		req.Header.Set("Authorization", bearerKey)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", name, rec.Code)
		}
	}
	// A body that is not declared JSON is not read.
	req := httptest.NewRequest(http.MethodPatch, "/api/accounts/"+alice, strings.NewReader(`{"disabled": true}`))
	req.RemoteAddr = "192.0.2.7:4000"
	req.Header.Set("Authorization", bearerKey)
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain: %d, want 415", rec.Code)
	}
	if got := srv.Writes(); len(got) != 0 {
		t.Errorf("a refused body reached the gateway: %+v", got)
	}
}

// The gateway's short message passes through; a refused key is said in words; and
// the management key is never in an answer.
func TestAccountGatewayFailures(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)
	get(h, unserved) // verify the key while the gateway is healthy

	for _, c := range []struct {
		name   string
		status int
		msg    string
		want   string
	}{
		{"a 400 passes its message", 400, "credential file is locked", "credential file is locked"},
		{"a 404 with an error is its answer", 404, "credential not found", "credential not found"},
		{"a 500 passes its message", 500, "disk full", "disk full"},
		{"a 401 says the key was refused", 401, "invalid management key", "management key was refused"},
		{"a 403 says the key was refused", 403, "forbidden", "management key was refused"},
		{"a plain-text 500 names the status", 500, "", "the gateway answered 500"},
	} {
		srv.Set(func(s *accountstest.State) {
			s.WriteStatus, s.WriteError, s.WriteBare = c.status, c.msg, c.msg == ""
		})
		before := len(srv.Writes())
		rec := send(h, http.MethodPatch, "/api/accounts/"+alice, `{"disabled": true}`)
		if rec.Code != http.StatusBadGateway {
			t.Errorf("%s: %d %s, want 502", c.name, rec.Code, rec.Body.String())
			continue
		}
		msg, _ := decode(t, rec)["error"].(string)
		if !strings.Contains(msg, c.want) {
			t.Errorf("%s: error %q, want it to contain %q", c.name, msg, c.want)
		}
		if n := len(srv.Writes()) - before; n != 1 {
			t.Errorf("%s: the gateway got %d writes, want 1 (a 404 with an error is not a missing route)", c.name, n)
		}
	}

	// A gateway that echoes the key in its error never gets it onto the wire.
	srv.Set(func(s *accountstest.State) {
		s.WriteStatus, s.WriteBare = 400, false
		s.WriteError = "bad request from " + accountstest.ManagementKey + " at the gateway"
	})
	rec := send(h, http.MethodPost, "/api/accounts/"+alice+"/refresh", "")
	if strings.Contains(rec.Body.String(), accountstest.ManagementKey) {
		t.Errorf("the management key is in the answer: %s", rec.Body.String())
	}
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "[redacted]") {
		t.Errorf("echoed key: %d %s", rec.Code, rec.Body.String())
	}
}

// A gateway without the v8 route is asked the v0 one, once; a 404 with an error
// body is never mistaken for a missing route; with neither route the answer is a
// clear 502.
func TestAccountFallsBackToTheV0Routes(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)
	srv.Set(func(s *accountstest.State) { s.NoV8 = true })

	if rec := send(h, http.MethodPatch, "/api/accounts/"+alice, `{"disabled": true}`); rec.Code != http.StatusOK || decode(t, rec)["disabled"] != true {
		t.Fatalf("disable on v0: %d %s", rec.Code, rec.Body.String())
	}
	if rec := send(h, http.MethodPost, "/api/accounts/"+alice+"/refresh", ""); rec.Code != http.StatusOK {
		t.Fatalf("refresh on v0: %d %s", rec.Code, rec.Body.String())
	}
	if rec := send(h, http.MethodDelete, "/api/accounts/"+carol+"?confirm="+carol, ""); rec.Code != http.StatusOK {
		t.Fatalf("delete on v0: %d %s", rec.Code, rec.Body.String())
	}
	want := []accountstest.Write{
		{Method: "PATCH", Path: "/v8/management/credentials/status", Body: `{"name":"` + aliceFn + `","disabled":true}`},
		{Method: "PATCH", Path: "/v0/management/auth-files/status", Body: `{"name":"` + aliceFn + `","disabled":true}`},
		{Method: "POST", Path: "/v8/management/credentials/refresh", Body: `{"name":"` + aliceFn + `"}`},
		{Method: "POST", Path: "/v0/management/auth-files/refresh", Body: `{"name":"` + aliceFn + `"}`},
		{Method: "DELETE", Path: "/v8/management/credentials", Query: "name=claude-carol%40example.com.json"},
		{Method: "DELETE", Path: "/v0/management/auth-files", Query: "name=claude-carol%40example.com.json"},
	}
	if got := srv.Writes(); !reflect.DeepEqual(got, want) {
		t.Errorf("gateway writes = %+v\nwant %+v", got, want)
	}

	srv.Set(func(s *accountstest.State) { s.NoV0 = true })
	before := len(srv.Writes())
	rec := send(h, http.MethodPost, "/api/accounts/"+alice+"/refresh", "")
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "no management route") {
		t.Errorf("neither route: %d %s, want 502 and a reason", rec.Code, rec.Body.String())
	}
	if n := len(srv.Writes()) - before; n != 2 {
		t.Errorf("neither route: %d writes, want one on v8 and one on v0", n)
	}
}

// The page names every control and no secret; the footer says what CPAMI writes.
func TestAccountsPageControls(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	body := get(New(reg), "/accounts").Body.String()
	for _, want := range []string{
		`data-do="add-open"`, "Add an account", `value="claude"`, `value="codex"`,
		`data-do="disable"`, // a ready account can be disabled
		`data-do="enable"`,  // carol is disabled
		`data-do="refresh"`,
		`data-do="delete"`, `data-do="delete-yes"`,
		`data-id="` + alice + `"`,
		"from the gateway config", // the API-key rows say so instead of showing controls
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the accounts page does not contain %q", want)
		}
	}
	// A file-backed account has the strip; an API-key account has none.
	for _, id := range []string{"openrouter:account", "openscale:account"} {
		if strings.Contains(body, `data-id="`+id+`"`) {
			t.Errorf("%s has controls", id)
		}
	}
	if n := strings.Count(body, `data-do="refresh"`); n != 3 {
		t.Errorf("refresh buttons = %d, want one for each of the 3 credential files", n)
	}
	for _, secret := range []string{accountstest.ManagementKey, accountstest.UpstreamKey, accountstest.OpenScaleUpstreamKey, aliceFn, "1a2b3c4d5e6f7081"} {
		if strings.Contains(body, secret) {
			t.Errorf("the page holds %q", secret)
		}
	}
	if strings.Contains(body, "only thing it writes") {
		t.Error("the footer still says sign-in is the only write")
	}
	// The dashboard has no controls: it is the overview.
	if dash := get(New(reg), "/").Body.String(); strings.Contains(dash, `data-do="delete"`) {
		t.Error("the dashboard shows account controls")
	}
}
