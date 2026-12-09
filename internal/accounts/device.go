package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"time"
)

// OpenScaleSiteURL is where OpenScale's device sign-in lives. It is the product
// site, not the API host of the plan read, and CPAMI never dials it: the gateway
// does, for the openscale credential.
var OpenScaleSiteURL = "https://openscale.so"

// The device flow, as OpenScale's own CLI does it:
//
//	POST /api/cli/device  {"name":"cpami","os":"<goos>"}
//	  -> {"code","verifyUrl","pollToken","expiresIn","interval"}
//	POST /api/cli/token   {"pollToken":"…"}
//	  -> {"status":"pending"}, then {"token","accountId"} once approved
//
// Both calls go through the gateway's api-call, like every other OpenScale call,
// so CPAMI makes no direct HTTPS and the image needs no CA bundle. The pollToken
// stays in this process's memory and is never written. The owner opens verifyUrl,
// approves, and the token is saved with saveSession.

// Sign-in states, as the page polls them.
const (
	LoginNone     = "none"
	LoginPending  = "pending"
	LoginSignedIn = "signed-in"
	LoginExpired  = "expired"
	LoginError    = "error"
)

const (
	defaultExpiresIn = 600 * time.Second
	defaultInterval  = 3 * time.Second
	// maxPollFailures is how many polls in a row may fail to reach OpenScale
	// (a gateway restart, a 5xx) before the sign-in is given up as an error.
	maxPollFailures = 5
	pollTimeout     = 20 * time.Second
)

// ErrLoginPending means a sign-in is already waiting for the owner's approval.
var ErrLoginPending = errors.New("an OpenScale sign-in is already pending")

// ErrNoSessionFile means there is no place to keep a token, so a sign-in would be
// thrown away.
var ErrNoSessionFile = errors.New("there is no place to keep the OpenScale sign-in: set CPAMI_OPENSCALE_SESSION")

// LoginInfo is what the owner needs to approve a sign-in: a link and its code.
type LoginInfo struct {
	State     string    `json:"state"`
	URL       string    `json:"url"`
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
}

// LoginStatus is the state of the sign-in. Error is set for LoginError, and holds
// words only: never the pollToken or the token.
type LoginStatus struct {
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

// Login runs OpenScale's device sign-in for one Registry. It is the only holder of
// a pollToken, in memory, and it polls in the background until the owner approves
// the link, the code expires, or the sign-in is forgotten.
type Login struct {
	reg *Registry

	// PollInterval, when above zero, replaces the interval OpenScale asks for.
	// Tests set it; production leaves it zero.
	PollInterval time.Duration

	now func() time.Time

	starting sync.Mutex // one Start at a time; TryLock, so a second caller does not queue
	mu       sync.Mutex
	cur      *flow
}

// flow is one sign-in attempt. Its fields are guarded by Login.mu.
type flow struct {
	info      LoginInfo
	pollToken string // memory only
	state     string
	err       string
	cancel    context.CancelFunc
}

// NewLogin returns the sign-in runner for reg.
func NewLogin(reg *Registry) *Login { return &Login{reg: reg, now: time.Now} }

// SessionState is what the file says, without any flow: LoginSignedIn when a token
// is stored, LoginNone when it is not, and LoginError (with the reason) when the
// file cannot be read.
func (l *Login) SessionState() LoginStatus {
	s, err := l.reg.loadSession()
	switch {
	case err != nil:
		return LoginStatus{State: LoginError, Error: err.Error()}
	case s.SignedIn():
		return LoginStatus{State: LoginSignedIn}
	}
	return LoginStatus{State: LoginNone}
}

// Status is the state the page polls: the running or last flow when there is one,
// else what the file says. A flow that ended signed-in reads none when the file
// has since been removed.
func (l *Login) Status() LoginStatus {
	l.mu.Lock()
	f := l.cur
	var st LoginStatus
	if f != nil {
		st = LoginStatus{State: f.state, Error: f.err}
	}
	l.mu.Unlock()
	if f == nil {
		return l.SessionState()
	}
	if st.State == LoginSignedIn {
		return l.SessionState()
	}
	return st
}

// Start asks OpenScale for a device code through the gateway and begins polling for
// the owner's approval. With a sign-in already pending it returns that one's link
// and code and ErrLoginPending, and asks OpenScale for nothing.
func (l *Login) Start(ctx context.Context) (LoginInfo, error) {
	if l.reg.SessionFile == "" {
		return LoginInfo{}, ErrNoSessionFile
	}
	if !l.starting.TryLock() {
		if info, ok := l.pending(); ok {
			return info, ErrLoginPending
		}
		return LoginInfo{}, ErrLoginPending
	}
	defer l.starting.Unlock()
	if info, ok := l.pending(); ok {
		return info, ErrLoginPending
	}

	gw, authIndex, err := l.reg.openScaleCredential(ctx)
	if err != nil {
		return LoginInfo{}, err
	}
	body := encode(struct {
		Name string `json:"name"`
		OS   string `json:"os"`
	}{"cpami", runtime.GOOS})
	var dev struct {
		Code      string  `json:"code"`
		VerifyURL string  `json:"verifyUrl"`
		PollToken string  `json:"pollToken"`
		ExpiresIn float64 `json:"expiresIn"`
		Interval  float64 `json:"interval"`
	}
	if err := l.reg.gatewayCall(ctx, gw, authIndex, strings.TrimRight(OpenScaleSiteURL, "/")+"/api/cli/device",
		"openscale", callOpts{Method: "POST", Data: body}, &dev); err != nil {
		return LoginInfo{}, err
	}
	if dev.Code == "" || dev.PollToken == "" || !webURL(dev.VerifyURL) {
		return LoginInfo{}, errors.New("openscale answered the sign-in request without a usable link, code and poll token")
	}
	expiresIn := seconds(dev.ExpiresIn, defaultExpiresIn)
	interval := seconds(dev.Interval, defaultInterval)
	if l.PollInterval > 0 {
		interval = l.PollInterval
	}

	pollCtx, cancel := context.WithDeadline(context.Background(), l.now().Add(expiresIn))
	f := &flow{
		info: LoginInfo{
			State: LoginPending, URL: dev.VerifyURL, Code: dev.Code,
			ExpiresAt: l.now().Add(expiresIn).UTC().Truncate(time.Second),
		},
		pollToken: dev.PollToken,
		state:     LoginPending,
		cancel:    cancel,
	}
	l.mu.Lock()
	if l.cur != nil && l.cur.cancel != nil {
		l.cur.cancel() // an older, finished flow; its goroutine has already ended
	}
	l.cur = f
	l.mu.Unlock()

	go l.poll(pollCtx, f, gw, authIndex, interval)
	return f.info, nil
}

// pending returns the running flow's link and code.
func (l *Login) pending() (LoginInfo, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cur != nil && l.cur.state == LoginPending {
		return l.cur.info, true
	}
	return LoginInfo{}, false
}

// Forget removes the stored token and ends any sign-in in progress. A token that
// is already gone is not an error.
func (l *Login) Forget() error {
	l.mu.Lock()
	if l.cur != nil {
		if l.cur.cancel != nil {
			l.cur.cancel()
		}
		l.cur.pollToken = ""
		l.cur = nil
	}
	l.mu.Unlock()
	return removeSession(l.reg.SessionFile)
}

// poll asks for the token every interval until the flow ends. It owns f.state once
// it has started: every change goes through finish.
func (l *Login) poll(ctx context.Context, f *flow, gw, authIndex string, interval time.Duration) {
	tick := time.NewTimer(interval)
	defer tick.Stop()
	failures := 0
	for {
		select {
		case <-ctx.Done():
			// Forget cancels with l.cur already replaced; the deadline is expiry.
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				l.finish(f, LoginExpired, "the sign-in code expired before it was approved")
			}
			return
		case <-tick.C:
		}
		res, err := l.pollOnce(ctx, f, gw, authIndex)
		if err != nil {
			switch {
			case ctx.Err() != nil:
				continue // the top of the loop reads why: expired, or forgotten
			case fatalPoll(err):
				l.finish(f, LoginError, pollMessage(err))
				return
			}
			if failures++; failures >= maxPollFailures {
				l.finish(f, LoginError, "gave up polling OpenScale: "+pollMessage(err))
				return
			}
			tick.Reset(interval)
			continue
		}
		failures = 0
		switch {
		case res.Token != "":
			l.approve(f, Session{Token: res.Token, AccountID: res.AccountID, Email: res.Email, SavedAt: l.now()})
			return
		case res.Status == "" || res.Status == "pending":
			tick.Reset(interval) // keep waiting
		case res.Status == "expired":
			l.finish(f, LoginExpired, "OpenScale says the sign-in code expired")
			return
		default:
			l.finish(f, LoginError, "OpenScale ended the sign-in: "+word(res.Status))
			return
		}
	}
}

// approve stores the token of an approved sign-in and ends f. It holds the lock
// from the check to the write, so a Forget cannot slip between them and have the
// token written back after it was removed: a flow that is no longer current writes
// nothing.
func (l *Login) approve(f *flow, s Session) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f.pollToken = ""
	if l.cur != f {
		return
	}
	if err := saveSession(l.reg.SessionFile, s); err != nil {
		f.state, f.err = LoginError, "approved, but the sign-in could not be saved: "+err.Error()
	} else {
		f.state, f.err = LoginSignedIn, ""
	}
	if f.cancel != nil {
		f.cancel()
	}
}

type pollResult struct {
	Status    string `json:"status"`
	Token     string `json:"token"`
	AccountID string `json:"accountId"`
	Email     string `json:"email"`
}

func (l *Login) pollOnce(ctx context.Context, f *flow, gw, authIndex string) (pollResult, error) {
	l.mu.Lock()
	pollToken := f.pollToken
	l.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, pollTimeout)
	defer cancel()
	var res pollResult
	err := l.reg.gatewayCall(ctx, gw, authIndex, strings.TrimRight(OpenScaleSiteURL, "/")+"/api/cli/token",
		"openscale", callOpts{Method: "POST", Data: encode(struct {
			PollToken string `json:"pollToken"`
		}{pollToken})}, &res)
	return res, err
}

// encode is v as a JSON string. Its inputs are plain structs of strings, so it
// cannot fail.
func encode(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// finish ends f, unless Forget has replaced it. The pollToken is dropped.
func (l *Login) finish(f *flow, state, msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f.pollToken = ""
	if l.cur != f {
		return
	}
	f.state, f.err = state, msg
	if f.cancel != nil {
		f.cancel()
	}
}

// fatalPoll reports whether a failed poll can never succeed on a retry: the
// gateway cannot resolve the credential, or OpenScale refused the request (a 4xx
// other than 429).
func fatalPoll(err error) bool {
	if errors.Is(err, errNoCredential) {
		return true
	}
	var ue *UpstreamError
	return errors.As(err, &ue) && ue.Status >= 400 && ue.Status < 500 && ue.Status != 429
}

// pollMessage is err in words for the page. UpstreamError and HTTPError carry no
// header or body; every other error here is one of this package's own sentences or
// the transport's, which names a URL and never a header.
func pollMessage(err error) string {
	if errors.Is(err, errNoCredential) {
		return noCredentialReason
	}
	return err.Error()
}

// openScaleCredential finds the gateway's openscale credential: the management
// base and the auth_index the api-call needs.
func (r *Registry) openScaleCredential(ctx context.Context) (gw, authIndex string, err error) {
	if r.GatewayURL == "" || r.GatewayKey == "" {
		return "", "", errors.New("the gateway URL and management key are not set")
	}
	gw = strings.TrimRight(r.GatewayURL, "/") + "/v0/management"
	providers, err := r.compatProviders(ctx, gw)
	if err != nil && !isNotFound(err) {
		return "", "", fmt.Errorf("gateway did not list its OpenAI-compatible providers: %w", err)
	}
	for _, p := range providers {
		if !strings.EqualFold(p.Name, "openscale") {
			continue
		}
		if p.Disabled {
			return "", "", errors.New("openscale is disabled in the gateway")
		}
		for _, e := range p.Entries {
			if e.AuthIndex != "" {
				return gw, e.AuthIndex, nil
			}
		}
	}
	return "", "", errors.New(noOpenScaleIndexReason)
}

// seconds reads a duration given in seconds, with a default for zero or less.
func seconds(v float64, fallback time.Duration) time.Duration {
	if v <= 0 {
		return fallback
	}
	return time.Duration(v * float64(time.Second))
}

// webURL reports whether s is an absolute http or https URL: the link is shown to
// the owner and followed, so another scheme (javascript:) is refused.
func webURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

// word keeps an upstream status word short and plain before it is shown.
func word(s string) string {
	if len(s) > 32 {
		s = s[:32]
	}
	var b strings.Builder
	for _, c := range s {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '-' {
			b.WriteRune(c)
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}
