package accounts

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// planLabel reads a plan tier in the words a person expects: "6 agents" is the
// "6-agent plan", and a bare tier such as "Plus" is left alone.
func planLabel(plan string) string {
	if m := regexp.MustCompile(`^(\d+)\s+agents?$`).FindStringSubmatch(plan); len(m) == 2 {
		return m[1] + "-agent plan"
	}
	if plan == "" {
		return "plan"
	}
	return plan
}

// lanesFromPlan is the plan's own size: the larger of the number in the plan
// string ("6 agents") and tier, the largest prioritySlots the plan endpoint
// lists (0 when it was not read). It falls back to the configured value only
// when neither names a number.
// lanesFromPlan is the plan's own size. The plan string is the account's
// subscription ("6 agents"), so it wins over the catalogue's largest tier: the
// tiers list every plan the product sells, and the top one can be far bigger
// than the one this account bought.
func lanesFromPlan(plan string, tier, fallback int) int {
	n := tier
	if m := regexp.MustCompile(`(\d+)\s+agents?`).FindStringSubmatch(plan); len(m) == 2 {
		if v, err := strconv.Atoi(m[1]); err == nil && v > 0 {
			n = v
		}
	}
	if n > 0 {
		return n
	}
	if fallback > 0 {
		return fallback
	}
	return 1
}

// OpenScaleURL is where the gateway is told to call OpenScale when its own
// entry names no base-url. It is the product API host, not the inference API:
// the CLI's /api/cli/* endpoints live under it. CPAMI never dials it; the
// gateway does, with the credential's token.
var OpenScaleURL = "https://api.openscale.so"

// noOpenScaleIndexReason is what the account says when the gateway has no
// openscale credential CPAMI can ask it to use.
const noOpenScaleIndexReason = "gateway lists no auth_index for the openscale credential"

// openScaleCLIBase is the /api/cli base the gateway is asked to call. The
// gateway's entry names the inference base, "https://api.openscale.so/v1", and
// the product API sits beside it, so the /v1 is swapped for /api/cli. An entry
// that names no usable URL falls back to fallback, the package default.
func openScaleCLIBase(entryBase, fallback string) string {
	if u, err := url.Parse(strings.TrimSpace(entryBase)); err == nil && u.Scheme != "" && u.Host != "" {
		path := strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/v1")
		return u.Scheme + "://" + u.Host + path + "/api/cli"
	}
	return strings.TrimRight(fallback, "/") + "/api/cli"
}

// openScaleAccounts reads OpenScale's plan balance, its rate limits and its usage
// through the gateway, the same way OpenRouter is read, so CPAMI holds no
// OpenScale key and makes no direct provider call.
//
// The credential and its auth_index come from the gateway's openai-compatibility
// list (only name, disabled, base-url and auth-index are decoded; the upstream
// api-key is never read). The three reads are POST /v0/management/api-call, which
// makes each GET with $TOKEN$ replaced by the credential's own token.
//
// It is plan-shaped: the balance is covered, so the real ceiling is the
// per-minute limit and the number of lanes (concurrent requests). A gateway with
// no openscale entry, or one that gives it no auth_index, leaves the account in
// the list with an unknown quota and the reason.
func (r *Registry) openScaleAccounts(ctx context.Context) ([]Account, error) {
	if r.GatewayURL == "" || r.GatewayKey == "" {
		return nil, nil
	}
	gw := strings.TrimRight(r.GatewayURL, "/") + "/v0/management"
	a := Account{
		ID: "openscale:account", Provider: "openscale", Kind: KindAPIKey, Source: "gateway",
		Quota: Quota{Kind: QuotaUnknown, Reason: noOpenScaleIndexReason},
	}

	providers, err := r.compatProviders(ctx, gw)
	if err != nil && !isNotFound(err) { // a gateway without the endpoint has no entry
		msg := "gateway did not list its OpenAI-compatible providers: " + err.Error()
		a.Quota = Quota{Kind: QuotaUnknown, Reason: msg}
		a.Warning, a.lastError = msg, msg
		return []Account{a}, nil
	}
	var entry *compatProvider
	for i := range providers {
		if strings.EqualFold(providers[i].Name, "openscale") {
			entry = &providers[i]
			break
		}
	}
	if entry == nil {
		return []Account{a}, nil
	}
	if entry.Disabled {
		a.Disabled = true
		a.Quota = Quota{Kind: QuotaUnknown, Reason: "openscale is disabled in the gateway"}
		return []Account{a}, nil
	}
	authIndex := ""
	for _, e := range entry.Entries {
		if e.AuthIndex != "" {
			authIndex = e.AuthIndex
			break
		}
	}
	if authIndex == "" {
		return []Account{a}, nil
	}

	base := openScaleCLIBase(entry.BaseURL, r.openScaleURL())
	var (
		bal struct {
			BalanceMicroUSD float64 `json:"balanceUusd"`
			Spent24hMicro   float64 `json:"spent24hUusd"`
			Covered         bool    `json:"planCovered"`
		}
		lim struct {
			Limits struct {
				RequestsPerMinute int64 `json:"requestsPerMinute"`
				TokensPerMinute   int64 `json:"tokensPerMinute"`
			} `json:"limits"`
			Plan  string `json:"plan"`
			Peak  Peak   `json:"peak"`
			Since string `json:"since"`
		}
		u struct {
			Period   string  `json:"period"`
			From     string  `json:"from"`
			Requests int64   `json:"requests"`
			CostUusd float64 `json:"costUusd"`
			Tokens   struct {
				Input  int64 `json:"input"`
				Cached int64 `json:"cached"`
				Output int64 `json:"output"`
			} `json:"tokens"`
			Models []ModelUsage `json:"models"`
		}
		balErr, usageErr error
	)
	// Three independent reads: the balance decides the account, the limits and
	// the usage only add detail, so a failure of either is not a failure of the
	// account. A fourth, the live lane use, runs only for a signed-in owner and
	// never decides anything about the account either.
	sess, sessErr := r.loadSession()
	var (
		conc    Concurrency
		concErr error
	)
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); balErr = r.apiCall(ctx, gw, authIndex, base+"/balance", "openscale", &bal) }()
	go func() { defer wg.Done(); _ = r.apiCall(ctx, gw, authIndex, base+"/limits", "openscale", &lim) }()
	go func() { defer wg.Done(); usageErr = r.apiCall(ctx, gw, authIndex, base+"/usage", "openscale", &u) }()
	if sess.SignedIn() {
		wg.Add(1)
		go func() { defer wg.Done(); conc, concErr = r.openScaleConcurrency(ctx, gw, authIndex, base, sess) }()
	}
	wg.Wait()

	if balErr != nil {
		if errors.Is(balErr, errNoCredential) {
			a.Quota = Quota{Kind: QuotaUnknown, Reason: noCredentialReason}
			return []Account{a}, nil
		}
		a.Quota = Quota{Kind: QuotaUnknown, Reason: balErr.Error()}
		a.Warning, a.lastError = balErr.Error(), balErr.Error()
		return []Account{a}, nil
	}
	a.observedAt = time.Now().UTC().Format("2006-01-02T15:04:05Z") // the gateway just asked

	p := &Plan{
		Name:        planLabel(lim.Plan),
		Covered:     bal.Covered,
		BalanceUSD:  bal.BalanceMicroUSD / 1e6,
		Spent24hUSD: bal.Spent24hMicro / 1e6,
		LanesTotal:  lanesFromPlan(lim.Plan, conc.tierLanes, r.OpenScaleLanes),
		Since:       stamp(lim.Since),
		Currency:    "USD",
	}
	if lim.Limits.RequestsPerMinute > 0 && lim.Limits.TokensPerMinute > 0 {
		p.Limits = &Limits{RequestsPerMinute: lim.Limits.RequestsPerMinute, TokensPerMinute: lim.Limits.TokensPerMinute}
		p.Peak = &lim.Peak
		headroom := 1 - float64(lim.Peak.Requests)/float64(lim.Limits.RequestsPerMinute)
		if h := 1 - float64(lim.Peak.Tokens)/float64(lim.Limits.TokensPerMinute); h < headroom {
			headroom = h
		}
		p.RateHeadroom = &headroom
	}
	if usageErr == nil {
		p.Usage = &Usage{
			Period:       u.Period,
			From:         u.From,
			Requests:     u.Requests,
			CostUSD:      u.CostUusd / 1e6,
			InputTokens:  u.Tokens.Input,
			CachedTokens: u.Tokens.Cached,
			OutputTokens: u.Tokens.Output,
			Models:       u.Models,
		}
	}
	a.Quota = Quota{Kind: QuotaPlan, Plan: p}
	a.concurrency = concurrencyFor(sess, sessErr, conc, concErr)
	return []Account{a}, nil
}

// signInReason is why the live lane count is unknown to an owner who has not
// signed in, or whose sign-in OpenScale no longer accepts.
const signInReason = "sign in to OpenScale to read the plan"

// planSlots is the part of /api/cli/plan the lane count comes from:
//
//	{"slots": {"priority": n, "side": n, "waiting": n},
//	 "tiers": [{"prioritySlots": 6, "burst": false}],
//	 "subscription": {"currentPeriodEnd": "…"}}
//
// Numbers are decoded as floats, so a count written 2.0 still reads.
type planSlots struct {
	Slots *struct {
		Priority float64 `json:"priority"`
		Side     float64 `json:"side"`
		Waiting  float64 `json:"waiting"`
	} `json:"slots"`
	Tiers []struct {
		PrioritySlots float64 `json:"prioritySlots"`
		Burst         bool    `json:"burst"`
	} `json:"tiers"`
}

// concurrencyOf is the lanes in use: priority plus side slots, the agents running.
// It is not clamped to a tier: tiers are plan sizes, and a plan can run more than
// its first tier. Waiting is a queue, not a lane. A negative count is zero. The
// largest tier prioritySlots rides along in tierLanes for the plan's lane total.
// ok is false when the plan answered without slots, which is not a zero.
func concurrencyOf(p planSlots) (c Concurrency, ok bool) {
	if p.Slots == nil {
		return Concurrency{}, false
	}
	inUse := int(max(p.Slots.Priority, 0) + max(p.Slots.Side, 0))
	tier := 0
	for _, t := range p.Tiers {
		tier = max(tier, int(t.PrioritySlots))
	}
	return Concurrency{Known: true, InUse: &inUse, Source: "provider", tierLanes: tier}, true
}

// openScaleConcurrency reads the plan with the owner's device token and turns it
// into the lanes in use. The header is a literal: $TOKEN$ would be the API key,
// which this endpoint refuses (401 login_required). The token goes to the gateway
// in the api-call body and nowhere else, and no error here holds it.
func (r *Registry) openScaleConcurrency(ctx context.Context, gw, authIndex, base string, s Session) (Concurrency, error) {
	header := map[string]string{"Authorization": "Bearer " + s.Token}
	if s.AccountID != "" {
		header["X-Opscale-Account"] = s.AccountID
	}
	var plan planSlots
	if err := r.gatewayCall(ctx, gw, authIndex, base+"/plan", "openscale", callOpts{Header: header}, &plan); err != nil {
		return Concurrency{}, err
	}
	c, ok := concurrencyOf(plan)
	if !ok {
		return Concurrency{}, errors.New("openscale answered the plan without its slots")
	}
	return c, nil
}

// concurrencyFor decides what the account says about live use. Every failure is
// "not known, and why", never a zero, and none of them touches the account's
// warning or usability: the plan read is detail, like the limits and the usage.
//
//	no token                 not known; sign in to read the plan
//	a token that is refused  not known; sign in to read the plan (401, however worded)
//	any other failure        not known; the plan could not be read
func concurrencyFor(s Session, sessErr error, c Concurrency, err error) *Concurrency {
	unknown := func(reason string) *Concurrency {
		return &Concurrency{Known: false, Source: "not reported", Reason: reason}
	}
	var ue *UpstreamError
	switch {
	case sessErr != nil:
		return unknown("the OpenScale sign-in file cannot be read; sign in to OpenScale again")
	case !s.SignedIn():
		return unknown(signInReason)
	case errors.As(err, &ue) && ue.Status == http.StatusUnauthorized:
		return unknown(signInReason)
	case errors.Is(err, errNoCredential):
		return unknown(noCredentialReason)
	case err != nil:
		return unknown("the OpenScale plan could not be read: " + err.Error())
	}
	return &c
}
