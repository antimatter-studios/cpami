// Package reauth signs a deauthenticated Claude or Codex credential in again
// through the gateway's management API.
//
// The flow: Start asks the gateway for a login URL, the owner approves it in a
// browser and pastes the code the page shows, and Submit hands that code to the
// gateway, which exchanges it and writes the credential. This package stores
// nothing and never sees a token.
package reauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// maxBody bounds every gateway response.
	maxBody = 1 << 20
	// defaultTimeout is the timeout of the client used when Client.HTTP is nil.
	defaultTimeout = 15 * time.Second

	providerClaude = "claude"
	providerCodex  = "codex"
)

var (
	// ErrKeyRefused means the gateway answered 401 or 403.
	ErrKeyRefused = errors.New("the management key was refused")
	// ErrNoCallback means the gateway has no endpoint that accepts a pasted code.
	ErrNoCallback = errors.New("this gateway cannot accept a pasted code: the gateway must be v8 or newer")
	// ErrUnknownProvider means the provider is neither claude nor codex.
	ErrUnknownProvider = errors.New("unknown provider")
)

// HTTPDoer is the part of *http.Client that Client needs.
type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

// Status is the state of one sign-in session.
type Status string

const (
	Pending Status = "pending"
	Done    Status = "done"
	Failed  Status = "failed"
)

// Session is one sign-in attempt at the gateway.
type Session struct {
	Provider string
	URL      string
	State    string
	Status   Status
	Error    string
}

// Client talks to the gateway's management API. The zero HTTP means a client
// with a 15 s timeout.
type Client struct {
	GatewayURL string // trailing slash optional
	Key        string // the one management key
	HTTP       HTTPDoer
}

// wire is the union of every JSON answer the gateway gives.
type wire struct {
	Status string `json:"status"`
	URL    string `json:"url"`
	State  string `json:"state"`
	Error  string `json:"error"`
}

type reply struct {
	code int
	body wire
}

func validProvider(p string) error {
	if p == providerClaude || p == providerCodex {
		return nil
	}
	return fmt.Errorf("%w %q: use %q or %q", ErrUnknownProvider, p, providerClaude, providerCodex)
}

// Start asks the gateway for a login URL and the state that identifies it.
func (c *Client) Start(ctx context.Context, provider string) (Session, error) {
	if err := validProvider(provider); err != nil {
		return Session{}, err
	}
	v0 := "/v0/management/anthropic-auth-url"
	if provider == providerCodex {
		v0 = "/v0/management/codex-auth-url"
	}
	q := url.Values{"provider": {provider}}
	w, err := c.call(ctx, http.MethodGet, "/v8/management/oauth/auth-url", q, v0, nil, nil)
	if err != nil {
		return Session{}, err
	}
	if w.URL == "" || w.State == "" {
		return Session{}, errors.New("the gateway answered without a login url or state")
	}
	return Session{Provider: provider, URL: w.URL, State: w.State, Status: Pending}, nil
}

// Status polls one session. It is Pending on "wait", Done on "ok" and Failed
// on "error".
func (c *Client) Status(ctx context.Context, state string) (Session, error) {
	if state == "" {
		return Session{}, errors.New("state is empty")
	}
	q := url.Values{"state": {state}}
	// The status endpoint reports a failed session as 200 {"status":"error"}.
	w, err := c.call(ctx, http.MethodGet, "/v8/management/oauth/status", q, "/v0/management/get-auth-status", q, nil)
	if err != nil {
		return Session{}, err
	}
	s := Session{State: state}
	switch w.Status {
	case "wait":
		s.Status = Pending
	case "ok":
		s.Status = Done
	case "error":
		s.Status = Failed
		s.Error = w.Error
		if s.Error == "" {
			s.Error = "the gateway reported an error"
		}
	default:
		return Session{}, fmt.Errorf("the gateway answered an unknown status %q", w.Status)
	}
	return s, nil
}

// Submit hands the pasted code to the gateway. redirectURL is optional. A
// gateway older than v8 has no endpoint for this and gives ErrNoCallback.
func (c *Client) Submit(ctx context.Context, provider, state, code, redirectURL string) error {
	if err := validProvider(provider); err != nil {
		return err
	}
	code = strings.TrimSpace(code)
	if state == "" {
		return errors.New("state is empty")
	}
	if code == "" {
		return errors.New("code is empty")
	}
	payload := struct {
		Provider    string `json:"provider"`
		State       string `json:"state"`
		Code        string `json:"code"`
		RedirectURL string `json:"redirect_url,omitempty"`
	}{provider, state, code, redirectURL}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = c.call(ctx, http.MethodPost, "/v8/management/oauth/callback", nil, "", nil, body)
	return err
}

// Cancel abandons a session.
func (c *Client) Cancel(ctx context.Context, state string) error {
	if state == "" {
		return errors.New("state is empty")
	}
	q := url.Values{"state": {state}}
	_, err := c.call(ctx, http.MethodDelete, "/v8/management/oauth/session", q, "/v0/management/oauth-session", q, nil)
	return err
}

// call sends the v8 request. A 404 with no JSON body is a missing route, which
// triggers the v0 request exactly once; with no v0 path it gives ErrNoCallback.
// A 404 that carries an error is the gateway's own answer (an unknown or expired
// state, for example), and it is returned as such rather than masked by a
// fallback. The result is the decoded answer of a 2xx reply that does not carry
// an error.
func (c *Client) call(ctx context.Context, method, v8Path string, v8Query url.Values, v0Path string, v0Query url.Values, body []byte) (wire, error) {
	r, err := c.send(ctx, method, v8Path, v8Query, body)
	if err != nil {
		return wire{}, err
	}
	if r.code == http.StatusNotFound && r.body.Error == "" {
		if v0Path == "" {
			return wire{}, ErrNoCallback
		}
		r, err = c.send(ctx, method, v0Path, v0Query, body)
		if err != nil {
			return wire{}, err
		}
	}
	return c.finish(r, isStatusPath(v8Path))
}

func isStatusPath(p string) bool { return strings.HasSuffix(p, "/oauth/status") }

// finish turns a reply into a result or an error. keepErrorStatus keeps
// {"status":"error"} as data, for the status endpoint.
func (c *Client) finish(r reply, keepErrorStatus bool) (wire, error) {
	if r.code < 200 || r.code > 299 {
		if r.body.Error != "" {
			return wire{}, c.scrub(fmt.Errorf("the gateway answered %d: %s", r.code, r.body.Error))
		}
		return wire{}, fmt.Errorf("the gateway answered %d", r.code)
	}
	if r.body.Status == "error" && !keepErrorStatus {
		msg := r.body.Error
		if msg == "" {
			msg = "unspecified error"
		}
		return wire{}, c.scrub(fmt.Errorf("the gateway refused the request: %s", msg))
	}
	if r.body.Error != "" && r.body.Status != "error" {
		return wire{}, c.scrub(fmt.Errorf("the gateway refused the request: %s", r.body.Error))
	}
	return r.body, nil
}

// send performs one request. It fails on transport errors, an oversize body
// and 401/403; every other status goes back to the caller.
func (c *Client) send(ctx context.Context, method, path string, q url.Values, body []byte) (reply, error) {
	if strings.TrimSpace(c.Key) == "" {
		return reply{}, errors.New("the management key is not set")
	}
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(c.GatewayURL), "/"))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return reply{}, errors.New("the gateway url is not valid")
	}
	u.Path += path
	u.RawQuery = q.Encode()

	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return reply{}, c.scrub(err)
	}
	req.Header.Set("Authorization", "Bearer "+c.Key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	doer := c.HTTP
	if doer == nil {
		doer = &http.Client{Timeout: defaultTimeout}
	}
	resp, err := doer.Do(req)
	if err != nil {
		return reply{}, c.scrub(fmt.Errorf("the gateway is unreachable: %w", err))
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return reply{}, c.scrub(fmt.Errorf("reading the gateway answer: %w", err))
	}
	if len(raw) > maxBody {
		return reply{}, errors.New("the gateway answer is larger than 1 MiB")
	}

	var w wire
	jsonErr := json.Unmarshal(raw, &w)
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return reply{}, fmt.Errorf("%w (HTTP %d)", ErrKeyRefused, resp.StatusCode)
	}
	if jsonErr != nil {
		// Not JSON (for example an HTML 404 page): no message to carry.
		w = wire{}
		if resp.StatusCode >= 200 && resp.StatusCode <= 299 {
			return reply{}, errors.New("the gateway answer is not valid JSON")
		}
	}
	return reply{code: resp.StatusCode, body: w}, nil
}

// scrub removes the key from an error text, in case a gateway or transport
// echoes it. The returned error does not wrap err.
func (c *Client) scrub(err error) error {
	if err == nil || c.Key == "" {
		return err
	}
	msg := err.Error()
	if !strings.Contains(msg, c.Key) {
		return err
	}
	return errors.New(strings.ReplaceAll(msg, c.Key, "[redacted]"))
}
