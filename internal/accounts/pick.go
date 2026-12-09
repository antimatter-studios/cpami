package accounts

import (
	"context"
	"errors"
	"sort"
)

// providerRank orders the two OpenScale/OpenRouter accounts for an agent-type
// request: the free plan before the metered balance.
func providerRank(provider string) int {
	switch provider {
	case "openscale":
		return 0
	case "openrouter":
		return 1
	}
	return 2
}

// ErrNoAccount means no account can be recommended: every one is out of quota,
// or an account asked for by name is not in the list.
var ErrNoAccount = errors.New("no usable account")

// Filter narrows the eligible accounts before they are ranked. An empty field
// matches everything.
type Filter struct {
	Type     string // claude | codex | openrouter | openscale | opencode
	Provider string // same names; Type is an alias kept for callers
}

func (f Filter) match(a Account) bool {
	want := firstNonEmpty(f.Type, f.Provider)
	switch want {
	case "":
		return true
	case "opencode":
		// The agent type, not a provider: the OpenScale plan is free, so it is
		// preferred, and OpenRouter's balance is the fallback.
		return a.Provider == "openscale" || a.Provider == "openrouter"
	default:
		return want == a.Provider
	}
}

// Next returns the account a caller should use now. It records nothing: it
// reads every account, filters, and ranks by the quota left. Override returns
// that account whatever the ranking says, because a caller asked for it by name.
//
// With an override, the account is returned when it is in the list, usable or
// not, so the caller can see why it is not; the filter does not apply. An
// override that names no account is ErrNoAccount.
//
// Without one, only usable accounts that pass the filter compete, and the most
// quota left comes first (see rank). For type opencode the order is OpenScale,
// then OpenRouter. Ties break by id, so the same list always gives the same
// answer. ErrNoAccount means nothing is eligible.
//
// The snapshot is the read the answer came from, returned even with an error so
// a caller that finds nothing can show why without a second round of calls.
func (r *Registry) Next(ctx context.Context, filter Filter, override string) (Account, Snapshot, error) {
	snap, err := r.List(ctx)
	if err != nil {
		return Account{}, snap, err
	}
	if override != "" {
		for _, a := range snap.Accounts {
			if a.ID == override {
				return a, snap, nil
			}
		}
		return Account{}, snap, ErrNoAccount
	}
	var eligible []Account
	for _, a := range snap.Eligible() {
		if filter.match(a) {
			eligible = append(eligible, a)
		}
	}
	if len(eligible) == 0 {
		return Account{}, snap, ErrNoAccount
	}
	// The group filter is a preference order before it is a ranking: one call
	// picks the free plan before the metered balance.
	rank(eligible, firstNonEmpty(filter.Type, filter.Provider) == "opencode")
	return eligible[0], snap, nil
}

// rank sorts accounts in place, best first: the most quota left, then the larger
// balance, then the lower id, so the order never depends on the input order.
// With byProvider, OpenScale comes before OpenRouter before anything else, and
// the quota left only orders accounts of the same provider.
func rank(accs []Account, byProvider bool) {
	sort.Slice(accs, func(i, j int) bool {
		a, b := accs[i], accs[j]
		if byProvider {
			if ra, rb := providerRank(a.Provider), providerRank(b.Provider); ra != rb {
				return ra < rb
			}
		}
		if la, lb := left(a), left(b); la != lb {
			return la > lb
		}
		if ca, cb := balance(a), balance(b); ca != cb {
			return ca > cb
		}
		return a.ID < b.ID
	})
}

// left is the share of an account's quota still available, 0..1, so a window, a
// balance and a plan can be ranked against each other:
//
//	window   1 - used percentage / 100: the lowest used percentage is first
//	credits  remaining / total: the share of the balance left
//	plan     rate headroom (1 - peak/limit); a headroom the provider did not
//	         report is not an exhausted one, so it counts as 1
func left(a Account) float64 {
	switch a.Quota.Kind {
	case QuotaWindow:
		if w := a.Quota.Window; w != nil {
			return clamp01(1 - w.UsedPercentage/100)
		}
	case QuotaCredits:
		if c := a.Quota.Credits; c != nil && c.Total > 0 {
			return clamp01(c.Remaining / c.Total)
		}
	case QuotaPlan:
		if p := a.Quota.Plan; p != nil {
			if p.RateHeadroom == nil {
				return 1
			}
			return clamp01(*p.RateHeadroom)
		}
	}
	return 0
}

// balance is the credits an account has left, so two balances with the same
// share left rank by the larger one. It is 0 for every other quota kind.
func balance(a Account) float64 {
	if a.Quota.Kind == QuotaCredits && a.Quota.Credits != nil {
		return a.Quota.Credits.Remaining
	}
	return 0
}

func clamp01(v float64) float64 {
	switch {
	case v < 0:
		return 0
	case v > 1:
		return 1
	}
	return v
}
