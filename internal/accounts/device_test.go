package accounts

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"cpami/internal/accounts/accountstest"
)

// signInRegistry is a fixture Registry that keeps its sign-in in a new directory.
func signInRegistry(t *testing.T, srv *accountstest.Server) *Registry {
	t.Helper()
	r := newRegistry(srv)
	r.SessionFile = filepath.Join(t.TempDir(), "cpami", "openscale.json")
	return r
}

func fastLogin(r *Registry) *Login {
	l := NewLogin(r)
	l.PollInterval = 5 * time.Millisecond
	return l
}

// waitFor polls Status until it is one of states, or fails the test.
func waitFor(t *testing.T, l *Login, states ...string) LoginStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		st := l.Status()
		for _, want := range states {
			if st.State == want {
				return st
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("status stayed %+v, want one of %v", st, states)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// pollCalls is how many times the gateway was asked to poll for the token.
func pollCalls(srv *accountstest.Server) int {
	n := 0
	for _, c := range srv.APICalls() {
		if strings.HasSuffix(c, "/api/cli/token") {
			n++
		}
	}
	return n
}

// The whole flow: start gives a link and a code; one poll is pending, the next is
// approved; the token is written to a 0600 file in a 0700 directory and appears
// nowhere else.
func TestDeviceFlowWritesTheSession(t *testing.T) {
	srv := accountstest.New(t) // one pending poll, then approval
	r := signInRegistry(t, srv)
	l := fastLogin(r)

	if st := l.Status(); st.State != LoginNone {
		t.Fatalf("before the flow: %+v", st)
	}
	info, err := l.Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.State != LoginPending || info.Code != "FXBZ-RJDW" || info.URL != "https://app.openscale.so/cli?code=FXBZ-RJDW" {
		t.Errorf("info = %+v", info)
	}
	if d := time.Until(info.ExpiresAt); d < 9*time.Minute || d > 10*time.Minute+time.Second {
		t.Errorf("expires_at = %v, want about 10 minutes away", info.ExpiresAt)
	}

	waitFor(t, l, LoginSignedIn)
	if got := pollCalls(srv); got != 2 {
		t.Errorf("polls = %d, want 2: one pending, then the approval", got)
	}

	s, err := loadSession(r.SessionFile)
	if err != nil || s.Token != accountstest.OpenScaleDeviceToken || s.AccountID != accountstest.OpenScaleAccountID || s.SavedAt.IsZero() {
		t.Fatalf("stored session = %+v, %v", s, err)
	}
	if runtime.GOOS != "windows" {
		fi, _ := os.Stat(r.SessionFile)
		di, _ := os.Stat(filepath.Dir(r.SessionFile))
		if fi.Mode().Perm() != 0o600 || di.Mode().Perm() != 0o700 {
			t.Errorf("file %v in directory %v, want 0600 in 0700", fi.Mode().Perm(), di.Mode().Perm())
		}
	}
	// The file holds the token and nothing else secret: not the poll token.
	raw, _ := os.ReadFile(r.SessionFile)
	if strings.Contains(string(raw), accountstest.OpenScalePollToken) {
		t.Errorf("the poll token was written: %s", raw)
	}
	if entries, _ := os.ReadDir(filepath.Dir(r.SessionFile)); len(entries) != 1 {
		t.Errorf("the directory holds %d entries, want only the session file", len(entries))
	}

	// Everything went through the gateway's api-call, with the openscale credential,
	// as the product site's device endpoints, and the first call named CPAMI and its OS.
	reqs := srv.APIRequests()
	if len(reqs) < 3 {
		t.Fatalf("api-calls = %+v", reqs)
	}
	first := reqs[0]
	var body map[string]string
	_ = json.Unmarshal([]byte(first.Data), &body)
	if first.Method != "POST" || first.URL != "https://openscale.so/api/cli/device" || first.AuthIndex != accountstest.OpenScaleAuthIndex ||
		body["name"] != "cpami" || body["os"] != runtime.GOOS {
		t.Errorf("device call = %+v", first)
	}
	for _, c := range reqs {
		if c.Header["Authorization"] != "Bearer $TOKEN$" {
			t.Errorf("%s %s sent a literal credential %q", c.Method, c.URL, c.Header["Authorization"])
		}
		if c.Header["Content-Type"] != "application/json" {
			t.Errorf("%s %s content type %q", c.Method, c.URL, c.Header["Content-Type"])
		}
	}
	var poll map[string]string
	_ = json.Unmarshal([]byte(reqs[1].Data), &poll)
	if reqs[1].URL != "https://openscale.so/api/cli/token" || poll["pollToken"] != accountstest.OpenScalePollToken {
		t.Errorf("token call = %+v", reqs[1])
	}
	for _, req := range srv.Requests() {
		if !strings.HasPrefix(req, "GET /v0/management/") && req != "POST /v0/management/api-call" {
			t.Errorf("CPAMI made request %q; the flow goes through the gateway only", req)
		}
	}

	// The status text and every structure it could be printed in hold no secret.
	b, _ := json.Marshal(struct {
		Info   LoginInfo
		Status LoginStatus
		Sess   Session
	}{info, l.Status(), s})
	for _, secret := range []string{accountstest.OpenScaleDeviceToken, accountstest.OpenScalePollToken, accountstest.ManagementKey} {
		if strings.Contains(string(b), secret) {
			t.Errorf("a status structure holds %q: %s", secret, b)
		}
	}
}

// A second Start while one is pending gives back the same link and code, and
// asks OpenScale for nothing. Forget ends it: polling stops and no file appears.
func TestStartWhilePendingReturnsTheSameLink(t *testing.T) {
	srv := accountstest.New(t)
	srv.Set(func(s *accountstest.State) { s.DevicePending = -1 }) // never approved
	r := signInRegistry(t, srv)
	l := fastLogin(r)

	first, err := l.Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	again, err := l.Start(context.Background())
	if err != ErrLoginPending {
		t.Fatalf("second start: %v, want ErrLoginPending", err)
	}
	if again != first {
		t.Errorf("second start = %+v, want the same %+v", again, first)
	}
	devices := 0
	for _, c := range srv.APICalls() {
		if strings.HasSuffix(c, "/api/cli/device") {
			devices++
		}
	}
	if devices != 1 {
		t.Errorf("OpenScale was asked for %d device codes, want 1", devices)
	}
	if st := l.Status(); st.State != LoginPending {
		t.Errorf("status = %+v", st)
	}

	if err := l.Forget(); err != nil {
		t.Fatal(err)
	}
	if st := l.Status(); st.State != LoginNone {
		t.Errorf("after forget: %+v", st)
	}
	time.Sleep(50 * time.Millisecond)
	settled := pollCalls(srv)
	time.Sleep(100 * time.Millisecond)
	if pollCalls(srv) != settled {
		t.Error("polling went on after the sign-in was forgotten")
	}
	if _, err := os.Stat(r.SessionFile); !os.IsNotExist(err) {
		t.Errorf("a session file exists: %v", err)
	}
	// A new sign-in may start again.
	if _, err := l.Start(context.Background()); err != nil {
		t.Errorf("start after forget: %v", err)
	}
	_ = l.Forget()
}

// A code that is not approved in time expires, polling stops, and nothing is
// written.
func TestDeviceCodeExpires(t *testing.T) {
	srv := accountstest.New(t)
	srv.Set(func(s *accountstest.State) { s.DevicePending, s.DeviceExpiresIn = -1, 0.15 })
	r := signInRegistry(t, srv)
	l := fastLogin(r)
	if _, err := l.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	st := waitFor(t, l, LoginExpired, LoginError)
	if st.State != LoginExpired || !strings.Contains(st.Error, "expired") {
		t.Errorf("status = %+v, want expired", st)
	}
	settled := pollCalls(srv)
	time.Sleep(100 * time.Millisecond)
	if pollCalls(srv) != settled {
		t.Error("polling went on after the code expired")
	}
	if _, err := os.Stat(r.SessionFile); !os.IsNotExist(err) {
		t.Errorf("a session file exists: %v", err)
	}
	// An expired flow is not pending: the owner can start another.
	if _, err := l.Start(context.Background()); err != nil {
		t.Errorf("start after expiry: %v", err)
	}
	_ = l.Forget()
}

// OpenScale ending the sign-in, or refusing the poll token, is an error with words
// and no secret.
func TestDeviceFlowFailures(t *testing.T) {
	t.Run("denied", func(t *testing.T) {
		srv := accountstest.New(t)
		srv.Set(func(s *accountstest.State) { s.TokenStatus = "denied" })
		l := fastLogin(signInRegistry(t, srv))
		if _, err := l.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		st := waitFor(t, l, LoginError)
		if !strings.Contains(st.Error, "denied") {
			t.Errorf("status = %+v", st)
		}
	})
	t.Run("the server forgets the poll token", func(t *testing.T) {
		srv := accountstest.New(t)
		srv.Set(func(s *accountstest.State) { s.DevicePending = -1 })
		l := fastLogin(signInRegistry(t, srv))
		if _, err := l.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		srv.Set(func(s *accountstest.State) { s.DevicePollToken = "another" }) // the next poll is a 404
		st := waitFor(t, l, LoginError)
		if !strings.Contains(st.Error, "404") {
			t.Errorf("status = %+v", st)
		}
		for _, secret := range []string{accountstest.OpenScalePollToken, accountstest.ManagementKey} {
			if strings.Contains(st.Error, secret) {
				t.Errorf("error holds %q", secret)
			}
		}
	})
	t.Run("approved but the token cannot be saved", func(t *testing.T) {
		srv := accountstest.New(t)
		r := newRegistry(srv)
		blocker := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		r.SessionFile = filepath.Join(blocker, "openscale.json") // a directory cannot be made under a file
		l := fastLogin(r)
		if _, err := l.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		st := waitFor(t, l, LoginError)
		if !strings.Contains(st.Error, "could not be saved") || strings.Contains(st.Error, accountstest.OpenScaleDeviceToken) {
			t.Errorf("status = %+v", st)
		}
	})
	t.Run("the device call is refused", func(t *testing.T) {
		srv := accountstest.New(t)
		srv.Set(func(s *accountstest.State) { s.DeviceStatus = 500 })
		l := fastLogin(signInRegistry(t, srv))
		if _, err := l.Start(context.Background()); err == nil || !strings.Contains(err.Error(), "500") {
			t.Errorf("start = %v, want the upstream status", err)
		}
		if st := l.Status(); st.State != LoginNone {
			t.Errorf("a failed start left %+v", st)
		}
	})
	t.Run("an answer with no usable link", func(t *testing.T) {
		for _, link := range []string{"", "javascript:alert(1)", "/relative"} {
			srv := accountstest.New(t)
			srv.Set(func(s *accountstest.State) { s.DeviceVerifyURL = link })
			l := fastLogin(signInRegistry(t, srv))
			if _, err := l.Start(context.Background()); err == nil {
				t.Errorf("verifyUrl %q must be refused", link)
			}
		}
	})
	t.Run("no gateway credential", func(t *testing.T) {
		srv := accountstest.New(t)
		srv.Set(func(s *accountstest.State) { s.OpenAICompat = nil })
		l := fastLogin(signInRegistry(t, srv))
		if _, err := l.Start(context.Background()); err == nil || !strings.Contains(err.Error(), "auth_index") {
			t.Errorf("start = %v", err)
		}
	})
	t.Run("nowhere to keep the token", func(t *testing.T) {
		srv := accountstest.New(t)
		l := fastLogin(newRegistry(srv)) // SessionFile is empty
		if _, err := l.Start(context.Background()); err != ErrNoSessionFile {
			t.Errorf("start = %v, want ErrNoSessionFile", err)
		}
		if len(srv.APICalls()) != 0 {
			t.Error("a sign-in that cannot be kept must not ask OpenScale for a code")
		}
	})
}

// Forget removes the file, and a file that is already gone is not an error.
func TestForgetRemovesTheSession(t *testing.T) {
	srv := accountstest.New(t)
	r := signInRegistry(t, srv)
	if err := saveSession(r.SessionFile, testSession()); err != nil {
		t.Fatal(err)
	}
	l := NewLogin(r)
	if st := l.Status(); st.State != LoginSignedIn {
		t.Fatalf("status = %+v", st)
	}
	if err := l.Forget(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.SessionFile); !os.IsNotExist(err) {
		t.Errorf("the file is still there: %v", err)
	}
	if st := l.Status(); st.State != LoginNone {
		t.Errorf("after forget: %+v", st)
	}
	if err := l.Forget(); err != nil {
		t.Errorf("forgetting twice: %v", err)
	}
}

// gatewayCall's options: the default is a GET with the credential's token; a POST
// sends its data; a header replaces the default whatever its case; only GET and
// POST are made.
func TestGatewayCallOptions(t *testing.T) {
	srv := accountstest.New(t)
	r := newRegistry(srv)
	gw := srv.GatewayURL() + "/v0/management"
	ctx := context.Background()
	var out map[string]any

	if err := r.apiCall(ctx, gw, accountstest.OpenScaleAuthIndex, "https://api.openscale.so/api/cli/balance", "openscale", &out); err != nil {
		t.Fatal(err)
	}
	got := srv.APIRequests()[0]
	if got.Method != "GET" || got.Data != "" || got.Header["Authorization"] != "Bearer $TOKEN$" || got.Header["Accept"] != "application/json" {
		t.Errorf("apiCall sent %+v", got)
	}

	err := r.gatewayCall(ctx, gw, accountstest.OpenScaleAuthIndex, "https://api.openscale.so/api/cli/plan", "openscale",
		callOpts{Header: map[string]string{"authorization": "Bearer literal", "X-Opscale-Account": "a1"}}, &out)
	if err == nil { // the fixture answers 401 to anything but its own device token
		t.Fatal("a literal that is not the device token must be refused by the fixture")
	}
	got = srv.APIRequests()[1]
	if got.Header["Authorization"] != "Bearer literal" || got.Header["X-Opscale-Account"] != "a1" || got.Header["Accept"] != "application/json" || len(got.Header) != 3 {
		t.Errorf("a header option sent %+v, want the literal in place of $TOKEN$", got.Header)
	}

	// GET never sends a body.
	_ = r.gatewayCall(ctx, gw, accountstest.OpenScaleAuthIndex, "https://api.openscale.so/api/cli/balance", "openscale", callOpts{Data: `{"x":1}`}, &out)
	if got := srv.APIRequests()[2]; got.Data != "" || got.Header["Content-Type"] != "" {
		t.Errorf("a GET sent a body: %+v", got)
	}

	if err := r.gatewayCall(ctx, gw, accountstest.OpenScaleAuthIndex, "https://x", "openscale", callOpts{Method: "DELETE"}, &out); err == nil {
		t.Error("DELETE must be refused")
	}
	if n := len(srv.APIRequests()); n != 3 {
		t.Errorf("a refused method still reached the gateway: %d calls", n)
	}
}
