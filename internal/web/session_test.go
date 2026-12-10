package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"cpami/internal/accounts/accountstest"
)

const testKey = "management-key-for-session-tests"

var epoch = time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)

// flip returns s with the byte at i changed to a different base64url character.
func flip(s string, i int) string {
	b := []byte(s)
	if b[i] == 'A' {
		b[i] = 'B'
	} else {
		b[i] = 'A'
	}
	return string(b)
}

func TestSessionIssuedNowIsValid(t *testing.T) {
	tok := issueSession(testKey, epoch, time.Hour)
	if !validSession(testKey, tok, epoch) {
		t.Fatalf("a token issued now must be valid: %q", tok)
	}
	if !validSession(testKey, tok, epoch.Add(time.Hour-time.Second)) {
		t.Error("a token must be valid until its expiry")
	}
	if strings.Contains(tok, testKey) {
		t.Error("the token must not contain the key")
	}
}

func TestSessionExpires(t *testing.T) {
	tok := issueSession(testKey, epoch, time.Hour)
	for name, now := range map[string]time.Time{
		"at exp":     epoch.Add(time.Hour),
		"after exp":  epoch.Add(time.Hour + time.Second),
		"long after": epoch.Add(48 * time.Hour),
	} {
		if validSession(testKey, tok, now) {
			t.Errorf("%s: an expired token must be invalid", name)
		}
	}
}

func TestSessionTamperedIsInvalid(t *testing.T) {
	tok := issueSession(testKey, epoch, time.Hour)
	dot := strings.Index(tok, ".")
	for name, bad := range map[string]string{
		"payload first byte": flip(tok, 0),
		"payload last byte":  flip(tok, dot-1),
		"signature first":    flip(tok, dot+1),
		"signature last":     flip(tok, len(tok)-1),
	} {
		if validSession(testKey, bad, epoch) {
			t.Errorf("%s flipped: token must be invalid", name)
		}
	}
	// A forged payload with the original signature.
	forged := issueSession(testKey, epoch, 1000*time.Hour)
	if validSession(testKey, forged[:strings.Index(forged, ".")]+tok[dot:], epoch) {
		t.Error("a longer expiry with the old signature must be invalid")
	}
}

func TestSessionWrongKeyIsInvalid(t *testing.T) {
	tok := issueSession("some-other-key", epoch, time.Hour)
	if validSession(testKey, tok, epoch) {
		t.Error("a token signed with a different key must be invalid")
	}
}

func TestSessionMalformedIsInvalidAndNeverPanics(t *testing.T) {
	good := issueSession(testKey, epoch, time.Hour)
	for _, tok := range []string{"", "a.b.c", ".", "a.", ".b", "a.b", "no-dot", good + ".x", "!!!." + good[strings.Index(good, ".")+1:]} {
		if validSession(testKey, tok, epoch) {
			t.Errorf("%q must be invalid", tok)
		}
	}
	if validSession("", good, epoch) {
		t.Error("an empty key must never validate")
	}
	if validSession("", issueSession("", epoch, time.Hour), epoch) {
		t.Error("a token signed with an empty key must be invalid")
	}
}

// session posts the login form and returns the cookie it set.
func login(t *testing.T, h http.Handler, key string) *http.Cookie {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{"key": {key}}.Encode()))
	req.RemoteAddr = "192.0.2.7:4000"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /login: %d, want 303; body %.200q", rec.Code, rec.Body.String())
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			return c
		}
	}
	t.Fatal("POST /login set no session cookie")
	return nil
}

// withCookie sends one request from a pod address carrying only a cookie.
func withCookie(h http.Handler, method, path string, c *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.RemoteAddr = "192.0.2.7:4000"
	req.Header.Set("Accept", "text/html")
	if c != nil {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestLoginCookieAttributes(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	c := login(t, New(reg), accountstest.ManagementKey)
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.MaxAge != 12*3600 {
		t.Errorf("cookie attributes: %+v", c)
	}
	if c.Secure {
		t.Error("Secure must follow TLS; this request is plain HTTP")
	}
	if !validSession(accountstest.ManagementKey, c.Value, time.Now()) {
		t.Error("the cookie must hold a valid session")
	}
	if strings.Contains(c.Value, accountstest.ManagementKey) {
		t.Error("the cookie must not contain the key")
	}
}

func TestLoginRefusesAWrongKey(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{"key": {"wrong"}}.Encode()))
	req.RemoteAddr = "192.0.2.7:4000"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	New(reg).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("wrong key: %d, want 401", rec.Code)
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Error("a wrong key must set no cookie")
	}
}

func TestLoginPageRenders(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	rec := withCookie(New(reg), http.MethodGet, "/login", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `name="key"`) {
		t.Errorf("GET /login: %d, want the form", rec.Code)
	}
}

// Login flips the page to Sign out on every page; logout flips it back.
func TestLoginAndLogoutShowInThePage(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	h := New(reg)
	c := login(t, h, accountstest.ManagementKey)

	for _, path := range []string{"/", "/accounts"} {
		body := withCookie(h, http.MethodGet, path, c).Body.String()
		if !strings.Contains(body, "Sign out") || strings.Contains(body, ">Sign in<") {
			t.Errorf("GET %s signed in: want Sign out and no Sign in", path)
		}
	}

	rec := withCookie(h, http.MethodPost, "/logout", c)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /logout: %d, want 303", rec.Code)
	}
	var cleared *http.Cookie
	for _, sc := range rec.Result().Cookies() {
		if sc.Name == sessionCookie {
			cleared = sc
		}
	}
	if cleared == nil || cleared.MaxAge >= 0 || cleared.Value != "" {
		t.Fatalf("logout must clear the cookie: %+v", cleared)
	}
	// The browser drops a cleared cookie, so the next request carries none. A
	// loopback-free GET with none reads Sign in on the login page, and with the
	// bearer, whose page has no session, on the dashboard.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "192.0.2.7:4000"
	req.Header.Set("Authorization", bearerKey)
	out := httptest.NewRecorder()
	h.ServeHTTP(out, req)
	if body := out.Body.String(); !strings.Contains(body, ">Sign in<") || strings.Contains(body, "Sign out") {
		t.Errorf("GET / after logout: want Sign in and no Sign out")
	}
}

// The session needs no memory: a brand-new Web accepts a cookie the old one issued.
func TestSessionSurvivesARestart(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	c := login(t, New(reg), accountstest.ManagementKey)

	restarted := New(reg)
	if rec := withCookie(restarted, http.MethodGet, "/", c); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Sign out") {
		t.Errorf("after a restart GET /: %d, want 200 with Sign out", rec.Code)
	}
	if rec := withCookie(restarted, http.MethodPost, unserved, c); rec.Code != passed {
		t.Errorf("after a restart a write with the cookie: %d, want %d", rec.Code, passed)
	}
}

// A write with only a valid cookie passes the gate; a tampered cookie is a 401.
func TestWriteNeedsAValidCookie(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)
	good := &http.Cookie{Name: sessionCookie, Value: issueSession(accountstest.ManagementKey, time.Now(), time.Hour)}
	if rec := withCookie(h, http.MethodPost, unserved, good); rec.Code != passed {
		t.Errorf("valid cookie: %d, want %d (past the gate)", rec.Code, passed)
	}
	tampered := &http.Cookie{Name: sessionCookie, Value: flip(good.Value, len(good.Value)-1)}
	expired := &http.Cookie{Name: sessionCookie, Value: issueSession(accountstest.ManagementKey, time.Now().Add(-2*time.Hour), time.Hour)}
	foreign := &http.Cookie{Name: sessionCookie, Value: issueSession("other-key", time.Now(), time.Hour)}
	for name, c := range map[string]*http.Cookie{"tampered": tampered, "expired": expired, "foreign key": foreign} {
		if rec := withCookie(h, http.MethodPost, unserved, c); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s cookie: %d, want 401", name, rec.Code)
		}
	}
	if reqs := srv.Requests(); len(reqs) != 0 {
		t.Errorf("a cookie must cost no gateway call: %v", reqs)
	}
}

// With no management key configured, no cookie can be valid.
func TestCookieWithoutAConfiguredKey(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	reg.GatewayKey = ""
	c := &http.Cookie{Name: sessionCookie, Value: issueSession("", time.Now(), time.Hour)}
	if rec := withCookie(New(reg), http.MethodPost, unserved, c); rec.Code != http.StatusUnauthorized {
		t.Errorf("no key configured: %d, want 401", rec.Code)
	}
}

// The login form has a per-caller budget: past it the answer is 429 with a
// Retry-After, and another caller is unaffected.
func TestLoginIsRateLimited(t *testing.T) {
	reg, srv := fixtureRegistry(t)
	h := New(reg)
	wrong := func(ip string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("key=wrong"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = ip + ":50000"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	for i := 0; i < loginLimit; i++ {
		if rec := wrong("192.0.2.9"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d, want 401", i+1, rec.Code)
		}
	}
	rec := wrong("192.0.2.9")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("past the budget: %d, want 429", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("429 must say Retry-After")
	}
	// Another caller has its own budget.
	if rec := wrong("198.51.100.7"); rec.Code != http.StatusUnauthorized {
		t.Errorf("another caller: %d, want 401", rec.Code)
	}
	// The limiter never asks the gateway for a wrong key.
	if reqs := srv.Requests(); len(reqs) != 0 {
		t.Errorf("a wrong key called the gateway: %v", reqs)
	}
}

// The limiter frees its window: ten attempts then a wait then one more.
func TestLimiterWindow(t *testing.T) {
	l := newLimiter(2, time.Minute)
	at := time.Unix(1000, 0)
	l.now = func() time.Time { return at }
	if ok, _ := l.allow("a"); !ok {
		t.Fatal("first must pass")
	}
	if ok, _ := l.allow("a"); !ok {
		t.Fatal("second must pass")
	}
	ok, wait := l.allow("a")
	if ok || wait <= 0 || wait > time.Minute {
		t.Errorf("third = %v %v, want a refusal with a wait inside a minute", ok, wait)
	}
	at = at.Add(time.Minute + time.Second)
	if ok, _ := l.allow("a"); !ok {
		t.Error("after the window the caller must pass again")
	}
}
