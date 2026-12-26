package accounts

import (
	"context"
	"errors"
)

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
	dec, snap, err := r.Decide(ctx, filter, override, NextOptions{})
	if err != nil {
		return Account{}, snap, err
	}
	if dec.Selected == nil {
		return Account{}, snap, ErrNoAccount
	}
	return *dec.Selected, snap, nil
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
