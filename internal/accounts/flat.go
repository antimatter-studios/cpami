package accounts

import (
	"encoding/json"
)

// The flat block is a compatibility view of the typed model. Existing readers
// (chore global:agents) expect these names at the top level of an account:
//
//	account    the whole id, "provider:subject", the same as id
//	type       the provider
//	five_hour  a window object, or null
//	seven_day  a window object, or null
//	usd        {balance, today, week} for a credits quota, else null
//	plan       the plan quota for a plan account, else null
//	freshness  {source, observed_at, last_error}
//
// It sits beside the typed quota and never replaces it. Every key is always
// present, so a reader can tell "no window" (null) from "key missing". The typed
// fields a reader of the flat view needs are always present too: id, provider,
// usable, back_at and warning. back_at is a timestamp or null, never a sentence;
// warning is the reason in words, or null.

// USD is a credits balance in the flat block.
type USD struct {
	Balance float64 `json:"balance"`
	Today   float64 `json:"today"`
	Week    float64 `json:"week"`
}

// Freshness says where a reading came from and how old it is. ObservedAt is
// null when the source does not report one, never a made-up time.
type Freshness struct {
	Source     string  `json:"source"`
	ObservedAt *string `json:"observed_at"`
	LastError  *string `json:"last_error"`
	// Stale is true when the last refresh failed: the quota is the last known
	// reading, and ObservedAt says when it was last live.
	Stale    bool    `json:"stale"`
	FailedAt *string `json:"failed_at"`
}

type flatBlock struct {
	Account   string    `json:"account"`
	Type      string    `json:"type"`
	FiveHour  *Window   `json:"five_hour"`
	SevenDay  *Window   `json:"seven_day"`
	USD       *USD      `json:"usd"`
	Plan      *Plan     `json:"plan"`
	Freshness Freshness `json:"freshness"`
}

// MarshalJSON writes the typed account and the flat block as one object.
func (a Account) MarshalJSON() ([]byte, error) {
	type typed Account // drops this method, so the encoder does not recurse
	five, seven, _ := a.windowSlots()
	flat := flatBlock{
		Account:  a.ID,
		Type:     a.Provider,
		FiveHour: five,
		SevenDay: seven,
		Freshness: Freshness{
			Source:     a.Source,
			ObservedAt: nonEmpty(a.observedAt),
			LastError:  nonEmpty(a.lastError),
			Stale:      a.stale,
			FailedAt:   nonEmpty(a.failedAt),
		},
	}
	if c := a.Quota.Credits; a.Quota.Kind == QuotaCredits && c != nil {
		flat.USD = &USD{Balance: c.Remaining, Today: c.Today, Week: c.Week}
	}
	if a.Quota.Kind == QuotaPlan {
		flat.Plan = a.Quota.Plan
	}
	// back_at and warning are typed fields that omit themselves when empty. A
	// reader must tell "none" (null) from "key missing", so the outer struct
	// redeclares both; a field at this depth hides the embedded one of the same name.
	return json.Marshal(struct {
		typed
		flatBlock
		BackAt  *string `json:"back_at"`
		Warning *string `json:"warning"`
	}{typed(a), flat, nonEmpty(a.BackAt), nonEmpty(a.Warning)})
}

// windowSlots files the account's window under five_hour or seven_day.
//
// The name decides: "seven_day" and "five_hour" go where they say. A provider
// may name a window something else (Codex calls its 10080-minute window
// "primary"); the window's own length then decides, so it is still not guessed.
// A window with neither a known name nor a known length goes to seven_day and
// odd is true, so the caller can warn. five_hour stays nil unless a provider
// really reports one: Claude dropped its 5-hour window upstream and Codex's
// secondary window is 0 minutes.
func (a Account) windowSlots() (five, seven *Window, odd bool) {
	w := a.Quota.Window
	if a.Quota.Kind != QuotaWindow || w == nil {
		return nil, nil, false
	}
	switch w.Name {
	case "five_hour":
		return w, nil, false
	case "seven_day":
		return nil, w, false
	}
	switch w.WindowMinutes {
	case "300":
		return w, nil, false
	case "10080":
		return nil, w, false
	}
	return nil, w, true
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func joinWarning(existing, add string) string {
	if existing == "" {
		return add
	}
	return existing + "; " + add
}
