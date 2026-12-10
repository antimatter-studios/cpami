package accounts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// HTTPDoer is the small part of *http.Client the adapters need, so tests can
// substitute a fixture without a server.
type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

func (r *Registry) client() HTTPDoer {
	if r.HTTP != nil {
		return r.HTTP
	}
	return &http.Client{Timeout: 20 * time.Second}
}

// HTTPError is an upstream answer other than 200. Error never holds the request
// or the key; Message is the upstream's own {"error": "..."} text, kept apart so
// a caller can tell "credential not found" from any other 400. Message is
// already redacted (see errorText), so it is safe to print, log or return.
type HTTPError struct {
	URL     string
	Status  int
	Message string
}

func (e *HTTPError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("%s: HTTP %d", e.URL, e.Status)
	}
	return fmt.Sprintf("%s: HTTP %d: %s", e.URL, e.Status, e.Message)
}

// errUnreadable is every decode failure of a 200 answer. encoding/json's own
// message can quote part of the value it choked on, so none of it is kept.
var errUnreadable = errString("the gateway answered with something CPAMI cannot read")

func (r *Registry) getJSON(ctx context.Context, url, bearer string, v any) error {
	return r.doJSON(ctx, http.MethodGet, url, bearer, nil, v)
}

// doJSON sends in (when not nil) as a JSON body and decodes a 200 answer into out.
// Any other status is an *HTTPError.
func (r *Registry) doJSON(ctx context.Context, method, url, bearer string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := r.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &HTTPError{URL: url, Status: resp.StatusCode, Message: errorText(resp.Body, bearer)}
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return errUnreadable
	}
	return nil
}

// errorText reads the "error" field of a small JSON error body, or "". It is the
// only way a gateway's words reach a Warning, an HTTPError or an HTTP answer, so
// it redacts first and cuts second:
//
//   - every string held under a secret key name anywhere in the body (api-key,
//     token, ... or any name ending in -key) is taken out of the text wherever the
//     gateway repeated it, and so is each of secrets (the management key);
//   - a "name: value" pair with a secret name, a bare Bearer token and an "sk-…"
//     key are taken out too;
//   - the rest is cut to 200 bytes.
//
// An "error" that is an object gives its "message" when that is a string, and
// "" otherwise. A body that is not JSON, or is longer than 4 KiB, gives "".
func errorText(body io.Reader, secrets ...string) string {
	dec := json.NewDecoder(io.LimitReader(body, 4<<10))
	dec.UseNumber()
	var v map[string]any
	if err := dec.Decode(&v); err != nil {
		return ""
	}
	text, _ := v["error"].(string)
	if obj, ok := v["error"].(map[string]any); ok {
		text, _ = obj["message"].(string)
	}
	if text == "" {
		return ""
	}
	values := append(SecretValues(v), secrets...)
	// Longest first, so a secret that holds a shorter one is taken out whole.
	sort.Slice(values, func(i, j int) bool { return len(values[i]) > len(values[j]) })
	return cut(RedactText(text, values...), 200)
}

// gatewayAccounts reads the gateway's OAuth credentials. The gateway is the only
// holder of those tokens now, so quota comes from the rate-limit signals it
// records per credential.
func (r *Registry) gatewayAccounts(ctx context.Context) ([]Account, error) {
	if r.GatewayURL == "" || r.GatewayKey == "" {
		return nil, nil
	}
	out, err := r.gatewayList(ctx)
	if err != nil {
		return []Account{{
			ID: "gateway:error", Provider: "gateway", Kind: KindSubscription, Source: "gateway",
			Quota: Quota{Kind: QuotaUnknown, Reason: err.Error()}, Warning: err.Error(),
			lastError: err.Error(),
		}}, nil
	}
	return out, nil
}

// gatewayList is one read of the gateway's auth-files, as accounts that are not
// derived yet. A failure is returned, not turned into a row, so a write can tell
// "the gateway could not be read" from "no such account".
func (r *Registry) gatewayList(ctx context.Context) ([]Account, error) {
	var body struct {
		Files []struct {
			Name           string `json:"name"`
			AuthIndex      string `json:"auth_index"`
			Provider       string `json:"provider"`
			Email          string `json:"email"`
			Account        string `json:"account"`
			AccountType    string `json:"account_type"`
			Disabled       bool   `json:"disabled"`
			Status         string `json:"status"`
			StatusMessage  string `json:"status_message"`
			NextRetryAfter string `json:"next_retry_after"`
			RecentRequests []struct {
				Time    string `json:"time"`
				Success int    `json:"success"`
				Failed  int    `json:"failed"`
			} `json:"recent_requests"`
			Cooldowns []struct {
				Scope            string `json:"scope"`
				Reason           string `json:"reason"`
				ModelKey         string `json:"model_key"`
				RetryAt          string `json:"retry_at"`
				RemainingSeconds int64  `json:"remaining_seconds"`
				HTTPStatus       int    `json:"http_status"`
			} `json:"cooldowns"`
			Quota struct {
				ObservedAt string            `json:"observed_at"`
				Signals    map[string]string `json:"signals"`
			} `json:"quota"`
		} `json:"files"`
	}
	err := r.getJSON(ctx, strings.TrimRight(r.GatewayURL, "/")+"/v0/management/auth-files", r.GatewayKey, &body)
	if err != nil {
		return nil, err
	}
	var out []Account
	for _, f := range body.Files {
		a := Account{
			ID:          f.Provider + ":" + firstNonEmpty(f.Email, f.Account),
			Provider:    f.Provider,
			Kind:        KindSubscription,
			Source:      "gateway",
			Email:       f.Email,
			AccountType: f.AccountType,
			Disabled:    f.Disabled,
			BackAt:      stamp(f.NextRetryAfter),
			cooldownAt:  credentialCooldown(f.Cooldowns),
			Cooldowns:   cooldownsOf(f.Cooldowns),
			observedAt:  stamp(f.Quota.ObservedAt),
			fileName:    f.Name,
			authIndex:   f.AuthIndex,
			Quota:       Quota{Kind: QuotaUnknown, Reason: "gateway returned no quota signals"},
		}
		a.Requests, a.RequestsWindow = lastBucket(f.RecentRequests)
		// The gateway learns quota from the provider's response headers, so a
		// credential nothing has used since the gateway started has none yet.
		// Say that, rather than a reason that reads like a fault.
		if len(f.Quota.Signals) == 0 && unused(f.RecentRequests) {
			a.Quota.Reason = "no request has used this account since the gateway started; quota shows after the first one"
		}
		// The gateway records the provider's own "usage limit reached"
		// message, which names the window length. It is the only place that
		// says how long the window is, so the label is the provider's.
		fromStatus := statusMessageWindow(f.StatusMessage)
		switch f.Provider {
		case "claude":
			util, uerr := strconv.ParseFloat(f.Quota.Signals["Anthropic-Ratelimit-Unified-7d-Utilization"], 64)
			if uerr == nil {
				used := util * 100
				a.Quota = Quota{Kind: QuotaWindow, Window: &Window{
					Name:                "seven_day",
					Label:               "7-day window",
					UsedPercentage:      used,
					RemainingPercentage: maxf(0, 100-used),
					ResetAt:             epoch(f.Quota.Signals["Anthropic-Ratelimit-Unified-7d-Reset"]),
					WindowMinutes:       fromStatus,
					Status:              f.Quota.Signals["Anthropic-Ratelimit-Unified-7d-Status"],
					ObservedAt:          stamp(f.Quota.ObservedAt),
				}}
			}
		case "codex":
			used, uerr := strconv.ParseFloat(f.Quota.Signals["X-Codex-Primary-Used-Percent"], 64)
			if uerr == nil {
				minutes := firstNonEmpty(f.Quota.Signals["X-Codex-Primary-Window-Minutes"], fromStatus)
				a.Quota = Quota{Kind: QuotaWindow, Window: &Window{
					Name:                "primary",
					Label:               windowLabel(minutes),
					UsedPercentage:      used,
					RemainingPercentage: maxf(0, 100-used),
					ResetAt:             epoch(f.Quota.Signals["X-Codex-Primary-Reset-At"]),
					WindowMinutes:       minutes,
					ObservedAt:          stamp(f.Quota.ObservedAt),
				}}
			}
		}
		// No headers means the gateway has not seen this credential's provider
		// answer yet. Ask the provider for its own usage instead; the gateway
		// makes the call, so CPAMI never holds the token.
		// The provider's usage endpoint is the source, not a fallback: the
		// headers above are a by-product of inference, so a credential that has
		// not been used keeps an old reading, and one that has never been used
		// keeps none. Ask the provider whenever it has such an endpoint, and
		// keep the header only when the ask fails.
		if r.AskProviders {
			if q, ok := r.providerQuota(ctx, f.Provider, f.AuthIndex); ok {
				a.Quota = q
			}
		}
		// A credential the gateway has marked as not active, and that reports
		// no quota at all, has lost its sign-in rather than spent its quota.
		// One that still reports quota is explained by the quota instead.
		a.signedOut = !f.Disabled && f.Status != "" && f.Status != "active" && a.Quota.Kind == QuotaUnknown
		out = append(out, a)
	}
	return out, nil
}

// unused says the gateway has counted no request, good or bad, in any bucket it
// reports.
func unused(buckets []struct {
	Time    string `json:"time"`
	Success int    `json:"success"`
	Failed  int    `json:"failed"`
}) bool {
	for _, b := range buckets {
		if b.Success+b.Failed > 0 {
			return false
		}
	}
	return true
}

// statusMessageWindow reads the window length out of the gateway's recorded
// provider message. It is a JSON string when the provider sent one, and the
// message is kept verbatim, so a broken one is simply no answer.
func statusMessageWindow(msg string) string {
	if msg == "" {
		return ""
	}
	var m struct {
		LimitWindowMinutes int64 `json:"limit_window_minutes"`
	}
	if err := json.Unmarshal([]byte(msg), &m); err != nil || m.LimitWindowMinutes <= 0 {
		return ""
	}
	return strconv.FormatInt(m.LimitWindowMinutes, 10)
}

// lastBucket is the request count of the newest 10-minute bucket the gateway
// reports, with that bucket's label. A gateway that reports none leaves both
// zero, so the page says nothing rather than inventing a count.
func lastBucket(bs []struct {
	Time    string `json:"time"`
	Success int    `json:"success"`
	Failed  int    `json:"failed"`
}) (int, string) {
	if len(bs) == 0 {
		return 0, ""
	}
	b := bs[len(bs)-1]
	return b.Success + b.Failed, b.Time
}

// cooldownsOf keeps every cooldown the gateway recorded, with its reason and its
// time, so a page can say why an account or one of its models is blocked.
func cooldownsOf(cs []struct {
	Scope            string `json:"scope"`
	Reason           string `json:"reason"`
	ModelKey         string `json:"model_key"`
	RetryAt          string `json:"retry_at"`
	RemainingSeconds int64  `json:"remaining_seconds"`
	HTTPStatus       int    `json:"http_status"`
}) []Cooldown {
	var out []Cooldown
	for _, c := range cs {
		if c.Scope == "" {
			continue
		}
		out = append(out, Cooldown{
			Scope:            c.Scope,
			Reason:           c.Reason,
			Model:            c.ModelKey,
			RetryAt:          stamp(c.RetryAt),
			RemainingSeconds: c.RemainingSeconds,
			HTTPStatus:       c.HTTPStatus,
		})
	}
	return out
}

// credentialCooldown returns the gateway's own retry time for the credential,
// from a credential-scope cooldown that has not expired. A model-scope cooldown
// blocks one model, not the account, so it is ignored here.
func credentialCooldown(cs []struct {
	Scope            string `json:"scope"`
	Reason           string `json:"reason"`
	ModelKey         string `json:"model_key"`
	RetryAt          string `json:"retry_at"`
	RemainingSeconds int64  `json:"remaining_seconds"`
	HTTPStatus       int    `json:"http_status"`
}) string {
	for _, c := range cs {
		if c.Scope != "credential" || c.RemainingSeconds <= 0 {
			continue
		}
		if t := stamp(c.RetryAt); t != "" {
			return t
		}
	}
	return ""
}

// ErrNoGateway and ErrNoKey say which required setting is missing and how to set
// it, so the first run on a new machine says what to do.
var (
	ErrNoGateway = errors.New("gateway-url is not set: run `cpami config set gateway-url <url>` or set CPAMI_GATEWAY_URL")
	ErrNoKey     = errors.New("management-key is not set: put it in the config file (`cpami config path`) or set CPAMI_MANAGEMENT_KEY")
)

// Health checks that the gateway answers and accepts the configured management
// key. It is the same call the account list depends on, so "ok" means a list
// would work.
func (r *Registry) Health(ctx context.Context) error {
	if r.GatewayURL == "" {
		return ErrNoGateway
	}
	if r.GatewayKey == "" {
		return ErrNoKey
	}
	return r.Verify(ctx, r.GatewayKey)
}

// Verify asks the gateway whether it accepts key: it reads the same auth-files
// list the account list depends on. It is how a browser session is checked, and
// the key itself is never stored or returned.
func (r *Registry) Verify(ctx context.Context, key string) error {
	if r.GatewayURL == "" {
		return ErrNoGateway
	}
	if key == "" {
		return errors.New("no key to verify")
	}
	var discard json.RawMessage
	return r.getJSON(ctx, strings.TrimRight(r.GatewayURL, "/")+"/v0/management/auth-files", key, &discard)
}

// windowLabel turns a provider's internal window name into the words a person
// reads: 10080 minutes is a 7-day window, not "primary".
func windowLabel(minutes string) string {
	switch minutes {
	case "10080":
		return "7-day window"
	case "300":
		return "5-hour window"
	}
	n, err := strconv.Atoi(minutes)
	if err != nil || n <= 0 {
		return "window"
	}
	if n%1440 == 0 {
		return strconv.Itoa(n/1440) + "-day window"
	}
	if n%60 == 0 {
		return strconv.Itoa(n/60) + "-hour window"
	}
	return strconv.Itoa(n) + "-minute window"
}

// stamp normalises a provider timestamp to UTC whole seconds with a trailing Z.
// The rule is the same for back_at, observed_at, reset_at and since: a caller
// must be able to parse every one of them with one parser.
func stamp(s string) string {
	if s == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC().Format("2006-01-02T15:04:05Z")
	}
	return s
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func maxf(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

// epoch renders a unix-seconds string as RFC3339, or passes it through.
func epoch(s string) string {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n == 0 {
		return s
	}
	return time.Unix(n, 0).UTC().Format(time.RFC3339)
}
