package web

import (
	"bytes"
	"encoding/json"
	"html/template"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"cpami/internal/accounts"
	"cpami/internal/accounts/accountstest"
)

// fixtureRegistry reads from the in-process upstream, so nothing here touches the
// network: its client refuses, and fails the test for, any other host.
func fixtureRegistry(t *testing.T) (*accounts.Registry, *accountstest.Server) {
	t.Helper()
	srv := accountstest.New(t)
	reg := accounts.NewRegistry()
	reg.HTTP = srv.Client()
	reg.GatewayURL, reg.GatewayKey = srv.GatewayURL(), accountstest.ManagementKey
	return reg, srv
}

const bearerKey = "Bearer " + accountstest.ManagementKey

// unserved is a path no handler serves. A request for it that passes the gate is a
// 404, and no handler asks the gateway anything for it, so the auth tests can
// count the gateway calls that verified a key and nothing else: 404 means the
// gate let the request through, 401 and 503 mean it did not.
const unserved = "/api/nothing-is-served-here"

const passed = http.StatusNotFound

// request sends one request from a pod address. auth is the whole Authorization
// header, or "" for none.
func request(h http.Handler, method, path, auth string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.RemoteAddr = "192.0.2.7:4000"
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// get is a GET carrying the management key, the way every caller of CPAMI sends it.
func get(h http.Handler, path string) *httptest.ResponseRecorder {
	return request(h, http.MethodGet, path, bearerKey)
}

// TestTemplatesParse is the gate .air.toml runs before a rebuild: New panics on a
// template that does not parse, and the page template must be defined.
func TestTemplatesParse(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	w := New(reg)
	if w.tpl.Lookup("accounts.html") == nil {
		t.Fatalf("templates/accounts.html does not define %q; defined: %s", "accounts.html", w.tpl.DefinedTemplates())
	}
}

// TestTemplatesRender renders the page with every quota shape: a window, a
// disabled account, credits and a plan.
func TestTemplatesRender(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	rec := get(New(reg), "/")
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("content type %q", ct)
	}
	for _, want := range []string{
		"<!doctype html>", "</html>",
		"alice@example.com", "bob@example.com", "carol@example.com", // every account, disabled included
		"openrouter", "openscale",
		"6-agent plan", // the plan string "6 agents", read as words
		"cpami next",   // the page says how to pick; it records nothing
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page does not contain %q", want)
		}
	}
	// The same page is served at /accounts.
	if rec := get(New(reg), "/accounts"); rec.Code != http.StatusOK {
		t.Errorf("/accounts status %d", rec.Code)
	}
	// An OpenRouter account read through the gateway renders as credits, and the
	// page never shows the upstream key the gateway lists.
	for _, secret := range []string{accountstest.UpstreamKey, accountstest.OpenScaleUpstreamKey, accountstest.ManagementKey} {
		if strings.Contains(body, secret) {
			t.Errorf("the page holds %q", secret)
		}
	}
	// Nothing is leased, so the page has no claims to show.
	for _, gone := range []string{"lease", "Lease", "claim", "Claim", "reservation", "Reservation"} {
		if strings.Contains(body, gone) {
			t.Errorf("the page still says %q", gone)
		}
	}
}

// TestTemplatesFragment: /fragment is the two regions the page swaps in place
// every 20 seconds, and nothing else, so a refresh never replaces the document.
func TestTemplatesFragment(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	rec := get(New(reg), "/fragment")
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, body)
	}
	for _, want := range []string{`id="answer"`, `id="board"`, "alice@example.com"} {
		if !strings.Contains(body, want) {
			t.Errorf("fragment does not contain %q", want)
		}
	}
	// It changes every 20 seconds, so nothing may keep a copy of it.
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("content type %q", ct)
	}
	// It is behind the same gate as every other read, and a refused one is no-store-free noise.
	if rec := request(New(reg), http.MethodGet, "/fragment", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("/fragment off loopback with no key: %d, want 401", rec.Code)
	}
	for _, not := range []string{"<html", "<script", "location.reload"} {
		if strings.Contains(body, not) {
			t.Errorf("fragment contains %q", not)
		}
	}
}

// TestTemplatesRenderWithNoAccounts: an empty registry is a page, not an error.
func TestTemplatesRenderWithNoAccounts(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	srv.Set(func(s *accountstest.State) { s.AuthFiles, s.OpenAICompat = nil, nil })
	rec := get(New(reg), "/")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "</html>") {
		t.Errorf("status %d, body %q", rec.Code, rec.Body.String())
	}
}

// TestTemplatesRenderWhenProvidersFail: a failing provider is still a row. The
// gateway is the one whose failure the page can still verify against, so it is
// asked once, while healthy, and then fails.
func TestTemplatesRenderWhenProvidersFail(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)
	if rec := get(h, unserved); rec.Code != passed { // verifies the key while the gateway is healthy
		t.Fatalf("verify: %d", rec.Code)
	}
	srv.Set(func(s *accountstest.State) { s.GatewayStatus, s.OpenScaleStatus = 500, 500 })
	rec := get(h, "/")
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, body)
	}
	for _, want := range []string{"gateway", "openrouter", "openscale"} {
		if !strings.Contains(body, want) {
			t.Errorf("a failing %s must still be listed", want)
		}
	}
}

// TestTemplatesErrorIsCleanly500: a template that fails midway writes a 500 and
// nothing of the half-rendered page.
func TestTemplatesErrorIsCleanly500(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	w := New(reg)
	w.tpl = template.Must(template.New("").Parse(`{{define "accounts.html"}}<html>half a page{{.NoSuchField.Deeper}}</html>{{end}}`))
	rec := get(w, "/")
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "half a page") {
		t.Errorf("a template error leaked a half-written page: %q", rec.Body.String())
	}
}

func TestAPIAccountsHasFlatBlock(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	h := New(reg)
	rec := get(h, "/api/accounts")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	var snap struct {
		AsOf     string           `json:"as_of"`
		Accounts []map[string]any `json:"accounts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if snap.AsOf == "" || len(snap.Accounts) != 5 {
		t.Fatalf("as_of=%q accounts=%d", snap.AsOf, len(snap.Accounts))
	}
	for _, a := range snap.Accounts {
		for _, k := range []string{"id", "quota", "usable", "account", "type", "five_hour", "seven_day", "usd", "plan", "freshness"} {
			if _, ok := a[k]; !ok {
				t.Errorf("%v: key %q missing", a["id"], k)
			}
		}
	}

	// OpenRouter is read through the gateway and says so.
	for _, a := range snap.Accounts {
		if a["id"] == "openrouter:account" && (a["source"] != "gateway" || a["usable"] != true) {
			t.Errorf("openrouter = %v, want a usable account with source gateway", a)
		}
		if a["id"] == "openscale:account" && (a["source"] != "gateway" || a["usable"] != true) {
			t.Errorf("openscale = %v, want a usable account with source gateway", a)
		}
	}

	rec = get(h, "/api/accounts/claude:alice@example.com")
	var one map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &one)
	if rec.Code != http.StatusOK || one["type"] != "claude" || one["five_hour"] != nil {
		t.Errorf("one account: %d %s", rec.Code, rec.Body.String())
	}
	if rec := get(h, "/api/accounts/claude:nobody"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown account status %d, want 404", rec.Code)
	}
}

// /api/pick (and its alias /api/next) answers which account to use now, and
// records nothing.
func TestNextRoutes(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)

	id := func(path string) (int, map[string]any) {
		t.Helper()
		rec := get(h, path)
		var m map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatalf("%s: not JSON: %v\n%s", path, err, rec.Body.String())
		}
		return rec.Code, m
	}
	for _, c := range []struct{ path, want string }{
		{"/api/pick", "codex:bob@example.com"}, // 90% left, like openscale; the id breaks the tie
		{"/api/next", "codex:bob@example.com"},
		{"/api/pick?type=claude", "claude:alice@example.com"},
		{"/api/next?type=claude", "claude:alice@example.com"},
		{"/api/pick?provider=openrouter", "openrouter:account"},
		{"/api/pick?type=opencode", "openscale:account"},
		{"/api/pick?account=claude:alice@example.com", "claude:alice@example.com"}, // the override wins over the ranking
		{"/api/pick?type=codex&account=openrouter:account", "openrouter:account"},
		// workflow and ttl belonged to leases; they are ignored now.
		{"/api/pick?workflow=wf-http&ttl=10m&type=claude", "claude:alice@example.com"},
	} {
		code, m := id(c.path)
		if code != http.StatusOK || m["id"] != c.want || m["usable"] != true {
			t.Errorf("GET %s = %d, %v; want 200 and %s", c.path, code, m["id"], c.want)
		}
		for _, gone := range []string{"workflow", "expires_at", "exclusive", "lane", "claimed_at"} {
			if _, ok := m[gone]; ok {
				t.Errorf("GET %s answers %q: nothing is claimed any more", c.path, gone)
			}
		}
		// The answer is the account itself, with its flat block.
		for _, k := range []string{"id", "provider", "quota", "usable", "status", "account", "type", "freshness"} {
			if _, ok := m[k]; !ok {
				t.Errorf("GET %s: key %q missing from %v", c.path, k, m)
			}
		}
	}

	// An account asked for by name is returned even when it cannot take work, so the caller sees why.
	code, m := id("/api/pick?account=claude:carol@example.com")
	if code != http.StatusOK || m["id"] != "claude:carol@example.com" || m["usable"] != false || m["warning"] != "disabled" {
		t.Errorf("override of a disabled account = %d, %v", code, m)
	}

	// Nothing usable, or no such account: 409 and the same words.
	for _, path := range []string{"/api/pick?type=nosuch", "/api/next?type=nosuch", "/api/pick?account=claude:nobody@example.com"} {
		rec := get(h, path)
		if rec.Code != http.StatusConflict || strings.TrimSpace(rec.Body.String()) != `{
 "error": "no usable account"
}` {
			t.Errorf("GET %s = %d %q, want 409 and {\"error\": \"no usable account\"}", path, rec.Code, rec.Body.String())
		}
	}
	srv.Set(func(s *accountstest.State) { s.TotalUsage = s.TotalCredits })
	if rec := get(h, "/api/pick?type=openrouter"); rec.Code != http.StatusConflict {
		t.Errorf("a closed account is not recommended: %d, want 409", rec.Code)
	}

	// Leases are gone, so their routes are too: authenticated, they are simply not found.
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/claims"}, {"GET", "/api/claims/wf"}, {"DELETE", "/api/claims/wf"}, {"POST", "/api/claims/wf"},
	} {
		if rec := request(h, c.method, c.path, bearerKey); rec.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d, want 404", c.method, c.path, rec.Code)
		}
	}
	// Reading is all the gateway was asked to do.
	for _, req := range srv.Requests() {
		if !strings.HasPrefix(req, "GET /v0/management/") && req != "POST /v0/management/api-call" {
			t.Errorf("unexpected request %q: next must write nothing", req)
		}
	}
}

// verifications counts the calls that checked a key against the gateway: the
// GET of auth-files. The unserved path makes none of its own, so a test that sends only
// requests for it sees exactly the verification calls.
func verifications(srv *accountstest.Server) int {
	n := 0
	for _, r := range srv.Requests() {
		if r == "GET /v0/management/auth-files" {
			n++
		}
	}
	return n
}

// Every path except /healthz needs the management key as a bearer.
func TestAuthAcceptsTheManagementKey(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	h := New(reg)
	for _, auth := range []string{bearerKey, "bearer " + accountstest.ManagementKey, "BEARER " + accountstest.ManagementKey} {
		if rec := request(h, http.MethodGet, unserved, auth); rec.Code != passed {
			t.Errorf("%.12q...: status %d, want %d (past the gate)", auth, rec.Code, passed)
		}
	}
	for _, path := range []string{"/", "/accounts", "/fragment", "/api/accounts", "/api/accounts/claude:alice@example.com", "/api/pick", "/api/next"} {
		if rec := get(h, path); rec.Code != http.StatusOK {
			t.Errorf("GET %s with the key: %d, want 200", path, rec.Code)
		}
	}
}

// The gateway is asked once, then the key's hash is remembered.
func TestAuthAsksTheGatewayOnce(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if rec := request(h, http.MethodGet, unserved, bearerKey); rec.Code != passed {
				t.Errorf("status %d, want %d", rec.Code, passed)
			}
		}()
	}
	wg.Wait()
	for i := 0; i < 5; i++ {
		request(h, http.MethodGet, unserved, bearerKey)
	}
	if n := verifications(srv); n != 1 {
		t.Errorf("the gateway was asked %d times, want exactly once (GET /v0/management/auth-files)", n)
	}
}

func TestAuthRefusesAnythingElse(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)
	paths := []struct{ method, path string }{
		{"GET", "/"}, {"GET", "/accounts"}, {"GET", "/api/accounts"}, {"GET", "/api/accounts/claude:alice@example.com"},
		{"GET", "/fragment"},
		{"GET", "/api/pick"}, {"GET", "/api/pick?type=claude"}, {"GET", "/api/pick?account=claude:alice@example.com"},
		{"GET", "/api/next"}, {"POST", "/api/pick"}, {"POST", "/api/next"},
		{"GET", "/nosuch"}, // an unknown path is a 401, not a 404, to a caller with no key
	}
	auths := map[string]string{
		"no key":                 "",
		"wrong key":              "Bearer not-the-management-key",
		"the key without scheme": accountstest.ManagementKey,
		"basic scheme":           "Basic " + accountstest.ManagementKey,
		"empty bearer":           "Bearer ",
		"the key plus a suffix":  bearerKey + "x",
		"the key with a prefix":  "Bearer x" + accountstest.ManagementKey,
		"the key upper-cased":    "Bearer " + strings.ToUpper(accountstest.ManagementKey),
	}
	for name, auth := range auths {
		for _, p := range paths {
			rec := request(h, p.method, p.path, auth)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s: %s %s = %d, want 401", name, p.method, p.path, rec.Code)
			}
			if rec.Header().Get("WWW-Authenticate") == "" {
				t.Errorf("%s: %s %s: a 401 must say Bearer is wanted", name, p.method, p.path)
			}
		}
	}
	// A key in the query string is not a key.
	if rec := request(h, "GET", "/api/accounts?key="+accountstest.ManagementKey, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("key in the query: %d, want 401", rec.Code)
	}
	// A key that is not the management key never reaches the gateway.
	if reqs := srv.Requests(); len(reqs) != 0 {
		t.Errorf("refused requests must make no gateway call, got %v", reqs)
	}
}

// Nothing is exempt, not even loopback: a request with no key or session gets
// 401 and the login form, so no account data reaches an unauthenticated caller.
func TestNothingIsExempt(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)
	for _, m := range []struct{ method, path, addr string }{
		{"GET", "/", "127.0.0.1:50000"},
		{"GET", "/accounts", "[::1]:50000"},
		{"GET", "/fragment?page=dashboard", "127.0.0.1:50000"},
		{"GET", "/api/accounts", "127.0.0.1:50000"},
		{"GET", "/api/accounts/claude:alice@example.com", "127.0.0.1:50000"},
		{"POST", "/api/pick", "127.0.0.1:50000"},
		{"POST", "/api/next", "127.0.0.1:50000"},
		{"POST", "/fragment", "127.0.0.1:50000"},
		{"PATCH", "/api/accounts/claude:alice@example.com", "127.0.0.1:50000"},
		{"DELETE", "/api/accounts/claude:alice@example.com", "127.0.0.1:50000"},
	} {
		req := httptest.NewRequest(m.method, m.path, nil)
		req.RemoteAddr = m.addr
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s from %s with no key: %d, want 401", m.method, m.path, m.addr, rec.Code)
		}
	}
	// The page answers with the login form, not the dashboard.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "127.0.0.1:50000"
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	body := rec.Body.String()
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("the page with no session: %d, want 401", rec.Code)
	}
	if !strings.Contains(body, `name="key"`) {
		t.Errorf("the page with no session must be the login form:\n%s", body)
	}
	for _, gone := range []string{"Dashboard", "Accounts<", "assets-locked"} {
		if strings.Contains(body, gone) {
			t.Errorf("the login answer must not carry %q", gone)
		}
	}
	if reqs := srv.Requests(); len(reqs) != 0 {
		t.Errorf("a refused request must not ask the gateway: %v", reqs)
	}
}

// A deployment behind a TLS proxy sets SecureCookies, because this process only
// sees http; the cookie must still say Secure.
func TestSecureCookies(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	for _, on := range []bool{false, true} {
		h := New(reg)
		h.SecureCookies(on)
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("key="+accountstest.ManagementKey))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		c := rec.Result().Cookies()
		if len(c) != 1 || c[0].Name != sessionCookie {
			t.Fatalf("secure=%v: cookies = %v", on, c)
		}
		if c[0].Secure != on {
			t.Errorf("secure=%v: cookie Secure = %v", on, c[0].Secure)
		}
		if !c[0].HttpOnly || c[0].SameSite != http.SameSiteStrictMode {
			t.Errorf("secure=%v: HttpOnly=%v SameSite=%v", on, c[0].HttpOnly, c[0].SameSite)
		}
	}
}

// /healthz is the one open path, so a probe or a restarting page never needs the key.
func TestHealthzIsOpen(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)
	for _, auth := range []string{"", "Bearer wrong", bearerKey} {
		rec := request(h, http.MethodGet, "/healthz", auth)
		if rec.Code != http.StatusOK || rec.Body.String() != "ok\n" {
			t.Errorf("/healthz with %.14q: %d %q, want 200 ok", auth, rec.Code, rec.Body.String())
		}
	}
	if reqs := srv.Requests(); len(reqs) != 0 {
		t.Errorf("/healthz must not call the gateway: %v", reqs)
	}
}

// Once the key is verified, a different key is still a 401, and it still costs no gateway call.
func TestAuthWrongKeyAfterVerification(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)
	if rec := request(h, http.MethodGet, unserved, bearerKey); rec.Code != passed {
		t.Fatalf("verify: %d", rec.Code)
	}
	before := len(srv.Requests())
	if rec := request(h, http.MethodGet, unserved, "Bearer other-valid-looking-key"); rec.Code != http.StatusUnauthorized {
		t.Errorf("a different key: %d, want 401", rec.Code)
	}
	if rec := request(h, http.MethodGet, unserved, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("no key: %d, want 401", rec.Code)
	}
	if rec := request(h, http.MethodGet, unserved, bearerKey); rec.Code != passed {
		t.Errorf("the verified key must keep working: %d", rec.Code)
	}
	if got := len(srv.Requests()); got != before {
		t.Errorf("a refused or cached key must make no gateway call: %d calls, was %d", got, before)
	}
}

// The configured key must be one the gateway accepts: a stale key is refused,
// even by a caller that sends exactly that key.
func TestAuthRefusesAKeyTheGatewayRefuses(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	reg.GatewayKey = "stale-key"
	h := New(reg)
	if rec := request(h, http.MethodGet, unserved, "Bearer stale-key"); rec.Code != http.StatusUnauthorized {
		t.Errorf("a key the gateway rejects: %d, want 401", rec.Code)
	}
	if rec := request(h, http.MethodGet, unserved, bearerKey); rec.Code != http.StatusUnauthorized {
		t.Errorf("the gateway's real key is not the configured one: %d, want 401", rec.Code)
	}
}

// With the gateway down CPAMI cannot verify the key: 503, not remembered, so the
// next request asks again. A key that was verified earlier keeps working.
func TestAuthWhenTheGatewayIsDown(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)
	srv.Set(func(s *accountstest.State) { s.GatewayStatus = 502 })
	if rec := request(h, http.MethodGet, unserved, bearerKey); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("gateway down, key unverified: %d, want 503", rec.Code)
	}
	if rec := request(h, http.MethodGet, "/healthz", ""); rec.Code != http.StatusOK {
		t.Errorf("/healthz must stay up when the gateway is down: %d", rec.Code)
	}
	srv.Set(func(s *accountstest.State) { s.GatewayStatus = 0 })
	if rec := request(h, http.MethodGet, unserved, bearerKey); rec.Code != passed {
		t.Errorf("gateway back: %d, want %d (a failure is not remembered)", rec.Code, passed)
	}
	srv.Set(func(s *accountstest.State) { s.GatewayStatus = 502 })
	if rec := request(h, http.MethodGet, unserved, bearerKey); rec.Code != passed {
		t.Errorf("verified key, gateway down: %d, want %d (the hash is remembered)", rec.Code, passed)
	}
}

// No management key configured: nobody can be verified, so everything but
// /healthz is refused, and the gateway is never asked.
func TestAuthWithoutAConfiguredKey(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	reg.GatewayKey = ""
	h := New(reg)
	for _, auth := range []string{"", "Bearer ", "Bearer anything", bearerKey} {
		if rec := request(h, http.MethodGet, "/api/accounts", auth); rec.Code != http.StatusUnauthorized {
			t.Errorf("%.14q with no key configured: %d, want 401", auth, rec.Code)
		}
	}
	if rec := request(h, http.MethodGet, "/healthz", ""); rec.Code != http.StatusOK {
		t.Errorf("/healthz: %d, want 200", rec.Code)
	}
	if reqs := srv.Requests(); len(reqs) != 0 {
		t.Errorf("gateway calls = %v, want none", reqs)
	}
}

// The key is never logged and never written to a response.
func TestAuthNeverEchoesTheKey(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)

	reg, srv := fixtureRegistry(t)
	h := New(reg)
	var bodies []string
	for _, auth := range []string{bearerKey, "Bearer wrong-" + accountstest.ManagementKey, ""} {
		for _, path := range []string{"/", "/fragment", "/api/accounts", "/api/pick", "/healthz"} {
			rec := request(h, http.MethodGet, path, auth)
			bodies = append(bodies, rec.Body.String(), rec.Header().Get("WWW-Authenticate"))
		}
	}
	srv.Set(func(s *accountstest.State) { s.GatewayStatus = 502 })
	h2 := New(reg)
	bodies = append(bodies, request(h2, http.MethodGet, "/api/accounts", bearerKey).Body.String())

	for _, text := range append(bodies, logs.String()) {
		for _, secret := range []string{accountstest.ManagementKey, accountstest.UpstreamKey, accountstest.OpenScaleUpstreamKey} {
			if strings.Contains(text, secret) {
				t.Errorf("a key leaked: %.80q", text)
			}
		}
	}
}

// Every answer carries the security headers, a page, a JSON body and an error
// alike, and the login form answers HEAD like GET.
func TestSecurityHeaders(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	h := New(reg)
	for _, c := range []struct{ method, path, auth string }{
		{"GET", "/", ""},                    // the login form
		{"GET", "/healthz", ""},             // the open probe
		{"GET", "/api/accounts", ""},        // a 401
		{"GET", "/api/accounts", bearerKey}, // a JSON body
		{"HEAD", "/login", ""},              // a probe of the form
	} {
		rec := request(h, c.method, c.path, c.auth)
		for name, want := range map[string]string{
			"Content-Security-Policy": "default-src 'none'",
			"X-Content-Type-Options":  "nosniff",
			"X-Frame-Options":         "DENY",
			"Referrer-Policy":         "no-referrer",
		} {
			if got := rec.Header().Get(name); !strings.Contains(got, want) {
				t.Errorf("%s %s: %s = %q, want %q", c.method, c.path, name, got, want)
			}
		}
	}
	if rec := request(h, "HEAD", "/login", ""); rec.Code != http.StatusOK {
		t.Errorf("HEAD /login = %d, want 200", rec.Code)
	}
}

// The Accounts page shows the cooldowns the gateway recorded: which model or the
// credential, why, and until when.
func TestPageShowsCooldowns(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	srv.Set(func(st *accountstest.State) {
		st.AuthFiles[1]["cooldowns"] = []map[string]any{
			{"scope": "credential", "reason": "credential_quota", "retry_at": "2026-12-10T07:38:47.5Z", "remaining_seconds": 48490, "http_status": 429},
			{"scope": "model", "model_key": "gpt-6-luna", "reason": "quota", "retry_at": "2026-12-10T07:38:47Z", "remaining_seconds": 48490, "http_status": 429},
		}
	})
	h := New(reg)
	body := get(h, "/accounts").Body.String()
	for _, want := range []string{"gpt-6-luna", "quota", "until 2026-12-10T07:38:47Z", "credential_quota"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page does not show %q", want)
		}
	}
}
