package accounts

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
)

// The writes CPAMI makes on a credential: enable or disable it, refresh its
// token, delete it. Each is one call on the gateway's management API against a
// credential file the gateway already lists, and each follows the same steps:
//
//  1. Read the gateway's list again and find the one file whose id matches. The id
//     is only ever compared with that list. The file name that goes to the gateway
//     is the list's own, never a string a caller sent.
//  2. Make the one call. The v8 route comes first; the v0 route is tried only when
//     v8 answers 404 with no error body, which is a missing route, as in
//     internal/reauth. A 404 that carries an error is the gateway's answer.
//  3. Read the account again, so the answer is what the gateway now says.
//
// CPAMI never writes the gateway's config, a provider key or a token. An API-key
// account (OpenRouter, OpenScale) lives in that config, so it is refused.

var (
	// ErrUnknownAccount means no account has the id.
	ErrUnknownAccount = errors.New("unknown account")
	// ErrAmbiguous means two credential files claim the same id, so CPAMI cannot
	// tell which one the caller means and changes neither.
	ErrAmbiguous = errors.New("more than one credential file has this id")
	// ErrNotFileBacked means the account is not a credential file. The error's own
	// text is the reason, in words.
	ErrNotFileBacked = errors.New("the account is not a credential file")
	// ErrNoRoute means the gateway has neither the v8 route nor the v0 one.
	ErrNoRoute = errors.New("the gateway has no management route for this action")
)

// notFileBacked is ErrNotFileBacked with its reason as the text.
type notFileBacked string

func (e notFileBacked) Error() string        { return string(e) }
func (e notFileBacked) Is(target error) bool { return target == ErrNotFileBacked }

// GatewayError is a write, or the read before it, that the gateway did not
// accept. Message is safe to show: the gateway's own short text with the
// management key taken out, or a fixed sentence. It never holds a URL, so it
// never holds the address in a file name.
type GatewayError struct {
	Status  int // the gateway's HTTP status, 0 when it did not answer
	Message string
}

func (e *GatewayError) Error() string { return e.Message }

// configProviders are the providers the gateway reads from its own config and
// not from an auth file, with the name a person reads.
var configProviders = map[string]string{"openrouter": "OpenRouter", "openscale": "OpenScale"}

// SetDisabled disables the credential behind id, or enables it, and returns the
// account as the gateway now lists it.
func (r *Registry) SetDisabled(ctx context.Context, id string, disabled bool) (Account, error) {
	a, err := r.credential(ctx, id)
	if err != nil {
		return Account{}, err
	}
	err = r.callCredential(ctx, credentialCall{
		method: http.MethodPatch,
		v8:     "/v8/management/credentials/status",
		v0:     "/v0/management/auth-files/status",
		body: struct {
			Name     string `json:"name"`
			Disabled bool   `json:"disabled"`
		}{a.fileName, disabled},
	})
	if err != nil {
		return Account{}, err
	}
	return r.reread(ctx, id)
}

// Refresh asks the gateway to refresh the token of the credential behind id, and
// returns the account as the gateway now lists it. CPAMI never sees the token.
func (r *Registry) Refresh(ctx context.Context, id string) (Account, error) {
	a, err := r.credential(ctx, id)
	if err != nil {
		return Account{}, err
	}
	err = r.callCredential(ctx, credentialCall{
		method: http.MethodPost,
		v8:     "/v8/management/credentials/refresh",
		v0:     "/v0/management/auth-files/refresh",
		body: struct {
			Name string `json:"name"`
		}{a.fileName},
	})
	if err != nil {
		return Account{}, err
	}
	return r.reread(ctx, id)
}

// Delete removes the credential file behind id. The account leaves the list, so
// there is nothing to return. A caller that needs a confirmation step makes it
// before this: Delete does not ask.
func (r *Registry) Delete(ctx context.Context, id string) error {
	a, err := r.credential(ctx, id)
	if err != nil {
		return err
	}
	return r.callCredential(ctx, credentialCall{
		method: http.MethodDelete,
		v8:     "/v8/management/credentials",
		v0:     "/v0/management/auth-files",
		query:  url.Values{"name": {a.fileName}},
	})
}

// Find reads every account and returns the one with id, or ErrUnknownAccount.
func (r *Registry) Find(ctx context.Context, id string) (Account, error) {
	snap, err := r.List(ctx)
	if err != nil {
		return Account{}, err
	}
	for _, a := range snap.Accounts {
		if a.ID == id {
			return a, nil
		}
	}
	return Account{}, ErrUnknownAccount
}

// reread is the account after a write: one more read of the credential list, the
// same list the account came from, derived the way List derives it. It asks the
// gateway nothing else, so a write costs the read, the call and this read.
func (r *Registry) reread(ctx context.Context, id string) (Account, error) {
	list, err := r.gatewayList(ctx)
	if err != nil {
		return Account{}, &GatewayError{Message: "the change was sent, but the gateway could not be read again"}
	}
	for _, a := range list {
		if a.ID == id {
			derive(&a)
			return a, nil
		}
	}
	return Account{}, &GatewayError{Message: "the change was sent, but the gateway no longer lists this account under its id"}
}

// credential resolves id to the one credential file behind it, from a fresh read
// of the gateway's list. It is the only way a write learns a file name.
func (r *Registry) credential(ctx context.Context, id string) (Account, error) {
	if r.GatewayURL == "" || r.GatewayKey == "" {
		return Account{}, &GatewayError{Message: "the gateway is not configured"}
	}
	list, err := r.gatewayList(ctx)
	if err != nil {
		return Account{}, r.gatewayFailure(err)
	}
	var match []Account
	for _, a := range list {
		if a.ID == id {
			match = append(match, a)
		}
	}
	switch len(match) {
	case 0:
		// Not a credential file. An account that exists under a config provider
		// is refused with its reason; anything else is simply unknown. The full
		// list is read only on this path, because only it needs the answer.
		provider, _, _ := strings.Cut(id, ":")
		name, config := configProviders[provider]
		if !config {
			return Account{}, ErrUnknownAccount
		}
		if _, err := r.Find(ctx, id); err != nil {
			return Account{}, err
		}
		return Account{}, notFileBacked(name + " comes from the gateway config, not a credential file, and CPAMI never writes that config")
	case 1:
	default:
		return Account{}, ErrAmbiguous
	}
	if !match[0].Managed() {
		return Account{}, notFileBacked("the gateway lists no file name for this credential")
	}
	return match[0], nil
}

// credentialCall is one write: the v8 route, the v0 route it falls back to, and
// either a JSON body or a query.
type credentialCall struct {
	method string
	v8, v0 string
	body   any        // sent as JSON when not nil
	query  url.Values // sent in the URL when not nil
}

// callCredential sends c to the v8 route and, when that route is missing, to the
// v0 one, exactly once each.
func (r *Registry) callCredential(ctx context.Context, c credentialCall) error {
	err := r.sendCredential(ctx, c, c.v8)
	if missingRoute(err) {
		err = r.sendCredential(ctx, c, c.v0)
		if missingRoute(err) {
			return ErrNoRoute
		}
	}
	if err != nil {
		return r.gatewayFailure(err)
	}
	return nil
}

// missingRoute reports a 404 that carries no error: the gateway has no such
// route. A 404 with an error is the gateway's own answer and is not masked.
func missingRoute(err error) bool {
	var he *HTTPError
	return errors.As(err, &he) && he.Status == http.StatusNotFound && he.Message == ""
}

// sendCredential makes one request and accepts any 2xx. The HTTPError it returns
// names the path only, never the query, because the query holds a file name.
func (r *Registry) sendCredential(ctx context.Context, c credentialCall, path string) error {
	target := strings.TrimRight(r.GatewayURL, "/") + path
	if c.query != nil {
		target += "?" + c.query.Encode()
	}
	var body io.Reader
	if c.body != nil {
		b, err := json.Marshal(c.body)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, c.method, target, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.GatewayKey)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := r.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &HTTPError{URL: path, Status: resp.StatusCode, Message: errorText(resp.Body, r.GatewayKey)}
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	return nil
}

// gatewayFailure turns what went wrong with the gateway into a GatewayError that
// is safe to show. The gateway's short message passes through, with the key
// removed; a refused key says so; anything else gets a fixed sentence.
func (r *Registry) gatewayFailure(err error) error {
	var he *HTTPError
	if !errors.As(err, &he) {
		return &GatewayError{Message: "the gateway is unreachable"}
	}
	switch {
	case he.Status == http.StatusUnauthorized || he.Status == http.StatusForbidden:
		return &GatewayError{Status: he.Status, Message: "the management key was refused by the gateway"}
	case he.Message != "":
		return &GatewayError{Status: he.Status, Message: r.scrub(he.Message)}
	}
	return &GatewayError{Status: he.Status, Message: fmt.Sprintf("the gateway answered %d", he.Status)}
}

// scrub takes the management key out of a text, in case a gateway echoes it.
func (r *Registry) scrub(s string) string {
	if r.GatewayKey == "" {
		return s
	}
	return strings.ReplaceAll(s, r.GatewayKey, "[redacted]")
}
