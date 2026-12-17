// Package accounts is CPAMI's model of an agent account, independent of any
// one provider's API.
//
// The point of the package is one list: a subscription and an API key are the
// same thing to a caller — an account with a quota it can spend — even though
// the providers disagree about how to describe that quota. So Quota is a tagged
// union (window, credits, plan, unknown) and Usable/BackAt/Capacity are derived
// here, once, instead of in every caller.
package accounts

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Kind says how the account authenticates. It is the only distinction that
// matters to the providers, and it is not a reason to split the UI.
type Kind string

const (
	KindSubscription Kind = "subscription" // OAuth login, refreshed by the gateway
	KindAPIKey       Kind = "api-key"      // static upstream key
)

// QuotaKind is the shape of a provider's quota answer. Providers do not agree:
// Anthropic and OpenAI report windows; OpenRouter reports a balance; OpenScale
// reports a plan with rate limits and lanes; anything else is unknown.
type QuotaKind string

const (
	QuotaWindow  QuotaKind = "window"
	QuotaCredits QuotaKind = "credits"
	QuotaPlan    QuotaKind = "plan"
	QuotaUnknown QuotaKind = "unknown"
)

// Window is a resetting percentage window (Claude 7d, Codex primary/secondary).
type Window struct {
	Name                string  `json:"name"`
	Label               string  `json:"label"` // human name, e.g. "7-day window"
	UsedPercentage      float64 `json:"used_percentage"`
	RemainingPercentage float64 `json:"remaining_percentage"`
	ResetAt             string  `json:"reset_at,omitempty"`
	Status              string  `json:"status,omitempty"`
	WindowMinutes       string  `json:"window_minutes,omitempty"`
	ObservedAt          string  `json:"observed_at,omitempty"` // the provider's last look, not now
}

// Credits is a prepaid balance (OpenRouter, read through the gateway).
type Credits struct {
	Total     float64 `json:"total"`
	Used      float64 `json:"used"`
	Remaining float64 `json:"remaining"`
	Today     float64 `json:"today"`
	Week      float64 `json:"week"`
	Month     float64 `json:"month"`
	Currency  string  `json:"currency"`
}

// Limits is a per-minute rate ceiling.
type Limits struct {
	RequestsPerMinute int64 `json:"requests_per_minute"`
	TokensPerMinute   int64 `json:"tokens_per_minute"`
}

// Peak is the busiest minute the provider has seen in the current period.
type Peak struct {
	Requests int64 `json:"requests"`
	Tokens   int64 `json:"tokens"`
}

// ModelUsage is one model's share of a period's tokens.
type ModelUsage struct {
	Model  string `json:"model"`
	Tokens int64  `json:"tokens"`
}

// Stale reports whether the last refresh failed, so the quota is the last known
// reading and its observed_at says how old it is.
func (a Account) Stale() bool { return a.stale }

// RefreshError is why the last refresh failed, in words, or empty.
func (a Account) RefreshError() string {
	if !a.stale {
		return ""
	}
	return a.lastError
}

// KeyHandle is the gateway's own handle for this account's credential, which is
// what the usage plugin reports per key. It is the credential's file name, and it
// stays out of the JSON: a caller addresses an account by its typed id.
func (a Account) KeyHandle() string { return a.fileName }

// Usage is a period's spend (OpenScale). CostUSD is zero when a plan covers it.
type Usage struct {
	Period       string       `json:"period,omitempty"`
	From         string       `json:"from,omitempty"`
	Requests     int64        `json:"requests"`
	CostUSD      float64      `json:"cost_usd"`
	InputTokens  int64        `json:"input_tokens"`
	CachedTokens int64        `json:"cached_tokens"`
	OutputTokens int64        `json:"output_tokens"`
	Models       []ModelUsage `json:"models,omitempty"`
}

// Plan is a subscription plan's quota: no balance limit, but a rate limit and a
// fixed number of lanes (concurrent requests) that the caller must respect.
type Plan struct {
	Name         string   `json:"name,omitempty"`
	Covered      bool     `json:"covered"`
	BalanceUSD   float64  `json:"balance_usd"`
	Spent24hUSD  float64  `json:"spent_24h_usd"`
	RateHeadroom *float64 `json:"rate_headroom,omitempty"` // 1 - peak/limit, 0..1
	LanesTotal   int      `json:"lanes_total"`
	Limits       *Limits  `json:"limits,omitempty"`
	Peak         *Peak    `json:"peak,omitempty"`
	Usage        *Usage   `json:"usage,omitempty"`
	Since        string   `json:"since,omitempty"`
	Currency     string   `json:"currency,omitempty"`
}

// Quota is the tagged union. Exactly one of Window, Credits or Plan is set;
// Reason explains a QuotaUnknown rather than leaving an empty answer.
type Quota struct {
	Kind    QuotaKind `json:"kind"`
	Window  *Window   `json:"window,omitempty"`
	Credits *Credits  `json:"credits,omitempty"`
	Plan    *Plan     `json:"plan,omitempty"`
	Reason  string    `json:"reason,omitempty"`
}

// Cooldown is a block the gateway put on a credential, or on one model of it.
// It is the gateway's own record, not a guess: a credential-scope one is why an
// account is waiting, and a model-scope one is why one model fails while the
// rest of the account works.
type Cooldown struct {
	Scope            string `json:"scope"`                       // credential | model
	Reason           string `json:"reason"`                      // quota, rate_limit, ...
	Model            string `json:"model,omitempty"`             // a model-scope cooldown
	RetryAt          string `json:"retry_at"`                    // whole-second UTC
	RemainingSeconds int64  `json:"remaining_seconds,omitempty"` // what the gateway said
	HTTPStatus       int    `json:"http_status,omitempty"`       // the answer that caused it
}

// Capacity is a plan account's lane count.
//
// CPAMI reserves nothing, so it cannot say how many lanes are free: the caller
// queues its own work. LanesTotal is what the plan allows, and Concurrency is
// what the provider reports about use. OpenScale reports it only to a signed-in
// device token (see session.go), so without one Known is false rather than a
// confident zero.
type Capacity struct {
	LanesTotal  int         `json:"lanes_total"`
	Concurrency Concurrency `json:"concurrency"`
}

// Concurrency is the provider's own view, when it has one. Known is false when
// the provider was not asked or did not say, and Reason then says why in words
// ("sign in to OpenScale to read the plan"); InUse is nil, never a zero.
type Concurrency struct {
	Known  bool   `json:"known"`
	InUse  *int   `json:"in_use,omitempty"`
	Source string `json:"source"` // "provider" | "not reported"
	Reason string `json:"reason,omitempty"`

	// tierLanes is the largest prioritySlots among the plan's tiers, 0 when the
	// plan was not read. It feeds LanesTotal and is not part of the output.
	tierLanes int
}

// Status is the one word a reader needs about an account. It is derived here so
// the page and every caller agree, instead of each of them reading Warning text.
//
//	ready       it can take work now
//	closed      no quota left: exhausted, a top-up, or a plan the balance no longer covers
//	waiting     throttled; it returns within the provider's window
//	disabled    switched off in the gateway
//	unreported  the provider did not say how much quota is left
//	signed-out  the credential no longer authenticates; sign in again
//
// Closed is not waiting: a closed account cannot take work until its quota comes
// back, so the page paints it red; a waiting one is throttled for a minute and
// the page paints it amber.
type Status string

const (
	StatusReady      Status = "ready"
	StatusClosed     Status = "closed"
	StatusWaiting    Status = "waiting"
	StatusDisabled   Status = "disabled"
	StatusUnreported Status = "unreported"
	StatusSignedOut  Status = "signed-out"
)

// Account is one credential, whichever backend it came from.
type Account struct {
	// Requests and RequestsWindow are the gateway's own per-10-minute counts:
	// how many requests the account served in its latest bucket, and which
	// bucket that was ("03:30-03:40"). Empty when the gateway reports none.
	Requests       int    `json:"requests,omitempty"`
	RequestsWindow string `json:"requests_window,omitempty"`

	ID          string     `json:"id"`
	Provider    string     `json:"provider"`
	Kind        Kind       `json:"kind"`
	Source      string     `json:"source"` // gateway
	Email       string     `json:"email,omitempty"`
	AccountType string     `json:"account_type,omitempty"`
	Disabled    bool       `json:"disabled"`
	Quota       Quota      `json:"quota"`
	Usable      bool       `json:"usable"`
	Status      Status     `json:"status"`
	BackAt      string     `json:"back_at,omitempty"`
	Capacity    *Capacity  `json:"capacity,omitempty"`
	Cooldowns   []Cooldown `json:"cooldowns,omitempty"`
	Warning     string     `json:"warning,omitempty"`

	// observedAt, lastError, stale and failedAt feed the flat freshness block
	// (see flat.go). stale is set when the last provider refresh failed, so the
	// quota on this row is the last known reading, not a live one.
	observedAt string
	lastError  string
	stale      bool
	failedAt   string

	// concurrency is what an adapter read of the provider's live lane use; derive
	// copies it into Capacity. Nil means the adapter did not ask.
	concurrency *Concurrency

	// signedOut is the gateway's own verdict on the credential (an auth file
	// whose status is not "active"). It is not part of the typed model; Status
	// carries the result.
	signedOut bool

	// cooldownAt is the gateway's own "not before" for the credential. It is
	// not part of the typed model; BackAt and Warning carry it.
	cooldownAt string

	// fileName and authIndex are the gateway's own handles on the credential
	// file behind a subscription account, as its list gives them. They are not
	// part of the typed model: a write resolves an id to them from a fresh read
	// (see manage.go) and never takes one from a caller.
	fileName  string
	authIndex string
}

// Managed reports whether CPAMI can change the account: it is a credential file
// the gateway named. An API-key account comes from the gateway config, which
// CPAMI never writes, and the row that stands for an unreadable gateway has no
// file. The page asks this instead of looking at a provider's name.
func (a Account) Managed() bool {
	return a.Kind == KindSubscription && a.fileName != ""
}

// Registry gathers every configured account. It holds no state between reads:
// nothing is leased, claimed or reserved, so two Registries over the same
// gateway always agree.
type Registry struct {
	GatewayURL string
	GatewayKey string // the one management key; it is also what callers of the HTTP API send

	// OpenScaleLanes is the lane count when the plan string names no number.
	OpenScaleLanes int
	HTTP           HTTPDoer

	// OpenScaleURL is the host the gateway is asked to call for OpenScale when
	// its own entry names no base-url; empty means the package default. CPAMI
	// never dials it itself.
	OpenScaleURL string

	// SessionFile is where the OpenScale device sign-in is kept (see
	// SessionPath). Empty means CPAMI keeps none: no sign-in is read or written.
	SessionFile string

	// AskProviders makes a read ask the provider's own usage endpoint through
	// the gateway. serve sets it; a test that asserts which calls happen leaves it off.
	AskProviders bool

	// LastKnownFile is where the last good provider observation is kept, so a
	// throttle or a restart does not erase the last reading. Empty means nothing
	// is kept (a test, or no config file to sit beside).
	LastKnownFile string

	// usageMu guards usage, the provider answers kept for usageTTL, so a page
	// and its fragment do not ask a provider on every load.
	usageMu     sync.Mutex
	usage       map[string]usageEntry
	knownLoaded bool
}

// Snapshot is one read of every account, with the shape a UI or an agent needs.
type Snapshot struct {
	AsOf     time.Time `json:"as_of"`
	Accounts []Account `json:"accounts"`
}

// NewRegistry returns a Registry with sane defaults.
func NewRegistry() *Registry {
	return &Registry{OpenScaleLanes: 2}
}

// List fetches every account concurrently and normalises the result.
func (r *Registry) List(ctx context.Context) (Snapshot, error) {
	type result struct {
		items []Account
		err   error
	}
	adapters := []func(context.Context) ([]Account, error){
		r.gatewayAccounts,    // claude, codex: auth-files
		r.openRouterAccounts, // openrouter: the gateway's api-call
		r.openScaleAccounts,  // openscale: the gateway's api-call
	}
	out := make([]result, len(adapters))
	var wg sync.WaitGroup
	for i, fn := range adapters {
		wg.Add(1)
		go func(i int, fn func(context.Context) ([]Account, error)) {
			defer wg.Done()
			out[i].items, out[i].err = fn(ctx)
		}(i, fn)
	}
	wg.Wait()

	// Never nil: an empty list is "[]" on the wire, not "null".
	all := []Account{}
	for _, res := range out {
		all = append(all, res.items...)
	}
	asOf := time.Now().UTC().Truncate(time.Second)
	for i := range all {
		derive(&all[i])
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Usable != all[j].Usable {
			return all[i].Usable
		}
		return all[i].ID < all[j].ID
	})
	return Snapshot{AsOf: asOf, Accounts: all}, nil
}

// derive fills Usable, BackAt, Warning, Capacity and Status from the quota.
//
// Usable is a statement about quota, for every kind: the account has quota left.
// Lanes are capacity, not quota, and nothing reserves them, so a plan is usable
// whatever its lanes are doing.
//
// BackAt is a timestamp or nothing, never a sentence: the time a window resets, or
// the time the gateway will retry. Every reason an account is not usable is the
// Warning, in fixed words:
//
//	disabled                                       the account is switched off
//	out of quota                                   a window at 100%; BackAt is its reset
//	top-up required                                credits at zero
//	plan not covering; top-up required             a plan the balance no longer covers
//	rate limit reached; wait for the minute window a plan at its per-minute limit
//	quota not reported: <reason>                   kind unknown, "not reported" with no reason
//
// A quota that is not reported (kind unknown) is never usable: nothing says the
// account has quota left. The account stays in the list, sorted after every usable
// one. A disabled account says "disabled", even when its quota is unknown too.
// Status is set last, after every early return, because it is a summary of what
// the rest says.
func derive(a *Account) {
	deriveQuota(a)
	// A credential-scope cooldown is the gateway saying "not before then". It
	// turns a usable account into a waiting one, and pins the time either way;
	// a quota that is already spent keeps its own reason.
	if a.cooldownAt != "" {
		if a.Usable {
			a.Usable = false
			a.Warning = joinWarning(a.Warning, "rate limited; retry at "+a.cooldownAt)
		}
		if a.BackAt == "" {
			a.BackAt = a.cooldownAt
		}
	}
	a.Status = statusFor(*a)
}

// statusFor turns the derived answer into the one word the page paints.
func statusFor(a Account) Status {
	base := a.Warning
	if i := strings.Index(base, "; "); i >= 0 {
		base = base[:i]
	}
	switch {
	case a.Disabled:
		return StatusDisabled
	case a.Usable:
		return StatusReady
	case base == "rate limit reached", base == "rate limited":
		return StatusWaiting
	case base == "signed out":
		return StatusSignedOut
	case a.Quota.Kind == QuotaUnknown:
		return StatusUnreported
	}
	// Out of quota, a top-up, or a plan the balance no longer covers: closed.
	return StatusClosed
}

func deriveQuota(a *Account) {
	if _, _, odd := a.windowSlots(); odd {
		a.Warning = joinWarning(a.Warning, fmt.Sprintf(
			"window %q is neither five_hour nor seven_day; reported as seven_day", a.Quota.Window.Name))
	}
	if a.BackAt != "" && !isTimestamp(a.BackAt) { // a sentence from an adapter is a warning
		a.Warning = joinWarning(a.Warning, a.BackAt)
		a.BackAt = ""
	}
	if a.Disabled {
		a.Usable = false
		a.Warning = joinWarning(a.Warning, "disabled")
		return
	}
	// A credential the gateway cannot refresh has no quota to report, and no
	// amount of waiting fixes it: it needs a sign-in, so that is the warning.
	if a.signedOut {
		a.Usable = false
		a.Warning = joinWarning(a.Warning, "signed out; sign in again")
		return
	}
	switch a.Quota.Kind {
	case QuotaWindow:
		w := a.Quota.Window
		a.Usable = w != nil && w.UsedPercentage < 100 && w.Status != "rejected"
		if !a.Usable && w != nil {
			if a.BackAt == "" && isTimestamp(w.ResetAt) {
				a.BackAt = w.ResetAt
			}
			a.Warning = joinWarning(a.Warning, "out of quota")
		}
	case QuotaCredits:
		c := a.Quota.Credits
		a.Usable = c != nil && c.Remaining > 0
		if !a.Usable {
			a.Warning = joinWarning(a.Warning, "top-up required")
		}
	case QuotaPlan:
		p := a.Quota.Plan
		if p == nil {
			a.Usable = false
			return
		}
		conc := Concurrency{Known: false, Source: "not reported"}
		if a.concurrency != nil {
			conc = *a.concurrency
		}
		a.Capacity = &Capacity{LanesTotal: p.LanesTotal, Concurrency: conc}
		// A rate headroom the provider did not report is not an exhausted one.
		a.Usable = p.Covered && (p.RateHeadroom == nil || *p.RateHeadroom > 0)
		switch {
		case !p.Covered:
			a.Warning = joinWarning(a.Warning, "plan not covering; top-up required")
		case !a.Usable:
			a.Warning = joinWarning(a.Warning, "rate limit reached; wait for the minute window")
		}
	case QuotaUnknown:
		// Never usable, whether the provider failed to answer (the
		// "gateway:error" row must never be picked) or answered without quota.
		a.Usable = false
		a.Warning = "quota not reported: " + firstNonEmpty(a.Quota.Reason, "not reported")
	}
}

// isTimestamp reports whether s is an RFC 3339 time, the only thing back_at holds.
func isTimestamp(s string) bool {
	_, err := time.Parse(time.RFC3339, s)
	return err == nil
}

// Eligible returns the accounts a caller may use right now.
func (s Snapshot) Eligible() []Account {
	var out []Account
	for _, a := range s.Accounts {
		if a.Usable {
			out = append(out, a)
		}
	}
	return out
}

// Select narrows a snapshot to the usable accounts and/or one provider. It
// never returns a nil slice, so "nothing matches" is "[]" on the wire.
func (s Snapshot) Select(usableOnly bool, f Filter) Snapshot {
	out := Snapshot{AsOf: s.AsOf, Accounts: []Account{}}
	for _, a := range s.Accounts {
		if (usableOnly && !a.Usable) || !f.match(a) {
			continue
		}
		out.Accounts = append(out.Accounts, a)
	}
	return out
}
