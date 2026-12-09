package accounts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// noCredentialReason is what an account says when the gateway cannot resolve its
// credential for an api-call. The account stays in the list.
const noCredentialReason = "gateway api-call cannot resolve API-key credentials"

var errNoCredential = errors.New(noCredentialReason)

// compatProvider is one entry of the gateway's openai-compatibility list. Only
// name, disabled, base-url and each credential's auth-index are decoded: the
// upstream api-key in that answer is never read, so it cannot reach the model.
type compatProvider struct {
	Name     string `json:"name"`
	Disabled bool   `json:"disabled"`
	BaseURL  string `json:"base-url"`
	Entries  []struct {
		AuthIndex string `json:"auth-index"`
	} `json:"api-key-entries"`
}

// compatProviders lists the gateway's OpenAI-compatible providers. OpenRouter and
// OpenScale are both kept there, not as auth-files, so this is where their
// credentials and auth_index values come from. gw is the /v0/management base.
func (r *Registry) compatProviders(ctx context.Context, gw string) ([]compatProvider, error) {
	var cfg struct {
		Providers []compatProvider `json:"openai-compatibility"`
	}
	if err := r.getJSON(ctx, gw+"/openai-compatibility", r.GatewayKey, &cfg); err != nil {
		return nil, err
	}
	return cfg.Providers, nil
}

// isNotFound reports whether err is a gateway answering 404: a gateway without
// the endpoint.
func isNotFound(err error) bool {
	var he *HTTPError
	return errors.As(err, &he) && he.Status == http.StatusNotFound
}

// UpstreamError is an upstream (OpenRouter, OpenScale) answering something other
// than 200 inside a successful gateway api-call. Error says only who and the
// status; the upstream's own words stay in Code, and nothing else of the body is
// kept, so no token in a body can reach a message.
type UpstreamError struct {
	Who    string
	Status int
	// Code is the short {"error": "..."} text the upstream gave, such as
	// "login_required"; empty when it gave none. It is for deciding, not for showing.
	Code string
}

func (e *UpstreamError) Error() string {
	return fmt.Sprintf("%s answered HTTP %d through the gateway", e.Who, e.Status)
}

// callOpts shapes one api-call beyond the default GET with the credential's own
// token.
type callOpts struct {
	Method string            // GET or POST; empty means GET
	Header map[string]string // merged over the default Accept; a literal token may replace $TOKEN$
	Data   string            // JSON body, sent only on POST
}

// apiCall is one GET made by the gateway for a credential, with the credential's
// own token: gatewayCall with no options.
func (r *Registry) apiCall(ctx context.Context, gw, authIndex, url, who string, out any) error {
	return r.gatewayCall(ctx, gw, authIndex, url, who, callOpts{}, out)
}

// gatewayCall is one call made by the gateway for a credential:
//
//	POST /v0/management/api-call
//	{"auth_index": ..., "method": "GET", "url": ..., "header": {"Authorization": "Bearer $TOKEN$"}}
//
// The default is a GET that carries the credential's own token (the gateway
// swaps $TOKEN$ for it). opt.Method "POST" adds opt.Data as the body, with a JSON
// content type; opt.Header is merged over the default headers, and an
// Authorization of its own replaces $TOKEN$ and reaches the upstream unchanged.
// A header name matches a default's whatever its case, and takes the default's
// spelling.
//
// The gateway answers {"status_code", "header", "body"}, with the upstream body as
// a string. The upstream's headers are ignored. errNoCredential means the gateway
// cannot resolve this credential (400 "credential not found", 404 or 501). An
// upstream status other than 200 is an *UpstreamError. who names the upstream in
// an error, for example "openrouter". No error holds a header or the body sent.
func (r *Registry) gatewayCall(ctx context.Context, gw, authIndex, url, who string, opt callOpts, out any) error {
	method := strings.ToUpper(opt.Method)
	switch method {
	case "":
		method = http.MethodGet
	case http.MethodGet, http.MethodPost:
	default:
		return fmt.Errorf("%s: the gateway call supports GET and POST, not %s", who, method)
	}
	header := map[string]string{"Authorization": "Bearer $TOKEN$", "Accept": "application/json"}
	if method == http.MethodPost && opt.Data != "" {
		header["Content-Type"] = "application/json"
	}
	for k, v := range opt.Header {
		for have := range header {
			if strings.EqualFold(have, k) {
				k = have // keep the default's spelling, so one name is never sent twice
			}
		}
		header[k] = v
	}
	req := struct {
		AuthIndex string            `json:"auth_index"`
		Method    string            `json:"method"`
		URL       string            `json:"url"`
		Header    map[string]string `json:"header"`
		Data      string            `json:"data,omitempty"`
	}{AuthIndex: authIndex, Method: method, URL: url, Header: header}
	if method == http.MethodPost {
		req.Data = opt.Data
	}
	var resp struct {
		StatusCode int             `json:"status_code"`
		Body       json.RawMessage `json:"body"`
	}
	err := r.doJSON(ctx, http.MethodPost, gw+"/api-call", r.GatewayKey, req, &resp)
	var he *HTTPError
	if errors.As(err, &he) {
		switch {
		case he.Status == http.StatusNotFound, he.Status == http.StatusNotImplemented,
			he.Status == http.StatusBadRequest && strings.Contains(strings.ToLower(he.Message), "credential not found"):
			return errNoCredential
		}
	}
	if err != nil {
		return err
	}
	body := []byte(resp.Body)
	var s string
	if json.Unmarshal(body, &s) == nil {
		body = []byte(s)
	}
	if resp.StatusCode != http.StatusOK {
		return &UpstreamError{Who: who, Status: resp.StatusCode, Code: upstreamCode(body)}
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%s answered with something that is not JSON", who)
	}
	return nil
}

// upstreamCode reads the short "error" string of an upstream's error body, or "".
// An error that is an object, or a long text, gives "": only a code is kept.
//
// The code is redacted like any gateway text (see errorText): a body that repeats
// one of its own secret values inside the code gets "[redacted]" there.
func upstreamCode(body []byte) string {
	var v map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if dec.Decode(&v) != nil {
		return ""
	}
	code, ok := v["error"].(string)
	if !ok || len(code) > 64 {
		return ""
	}
	return RedactText(code, SecretValues(v)...)
}
