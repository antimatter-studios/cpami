package accounts

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The gateway records a provider's rate-limit headers as a side effect of
// inference, so a credential nothing has used since the gateway started has no
// quota to show. The provider's own usage endpoint has it anyway, and the
// gateway will call that endpoint on CPAMI's behalf (POST /v0/management/
// api-call): so CPAMI asks, instead of waiting for a request to make the
// headers appear. This is a read, and the only thing it writes is nothing.
//
// The answer is kept for usageTTL, because a page and its fragment ask on every
// load and a provider's usage does not change second by second.

// usageTTL is how long one provider's answer is reused.
const usageTTL = 60 * time.Second

// usageEntry is one cached answer. ok is false when the provider did not answer,
// so a caller keeps its own reason for "no quota" rather than a blank one.
type usageEntry struct {
	quota Quota
	ok    bool
	at    time.Time
}

// usageResource says where a provider publishes its own usage, and how to read it.
// A provider with no entry is one whose quota CPAMI cannot ask for; nothing is
// guessed for it.
func usageResource(provider string) (url string, read func(body []byte) (Quota, bool)) {
	switch provider {
	case "claude":
		return "https://api.anthropic.com/api/oauth/usage", readClaudeUsage
	case "codex":
		return "https://chatgpt.com/backend-api/wham/usage", readCodexUsage
	}
	return "", nil
}

// readClaudeUsage reads {"seven_day": {"utilization": 12.0, "resets_at": …}},
// where utilization is already a percentage.
func readClaudeUsage(body []byte) (Quota, bool) {
	var out struct {
		SevenDay *struct {
			Utilization *float64 `json:"utilization"`
			ResetsAt    string   `json:"resets_at"`
		} `json:"seven_day"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.SevenDay == nil || out.SevenDay.Utilization == nil {
		return Quota{}, false
	}
	used := *out.SevenDay.Utilization
	return Quota{Kind: QuotaWindow, Window: &Window{
		Name:                "seven_day",
		Label:               "7-day window",
		UsedPercentage:      used,
		RemainingPercentage: maxf(0, 100-used),
		ResetAt:             out.SevenDay.ResetsAt,
		ObservedAt:          time.Now().UTC().Format(time.RFC3339),
	}}, true
}

// readCodexUsage reads {"rate_limit": {"primary_window": {"used_percent": 0,
// "limit_window_seconds": 604800, "reset_at": 1797495226}}}.
func readCodexUsage(body []byte) (Quota, bool) {
	var out struct {
		RateLimit *struct {
			Primary *struct {
				UsedPercent       *float64 `json:"used_percent"`
				LimitWindowSecond int64    `json:"limit_window_seconds"`
				ResetAt           int64    `json:"reset_at"`
			} `json:"primary_window"`
		} `json:"rate_limit"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.RateLimit == nil || out.RateLimit.Primary == nil || out.RateLimit.Primary.UsedPercent == nil {
		return Quota{}, false
	}
	p := out.RateLimit.Primary
	minutes := ""
	if p.LimitWindowSecond > 0 {
		minutes = strconv.FormatInt(p.LimitWindowSecond/60, 10)
	}
	reset := ""
	if p.ResetAt > 0 {
		reset = time.Unix(p.ResetAt, 0).UTC().Format(time.RFC3339)
	}
	used := *p.UsedPercent
	return Quota{Kind: QuotaWindow, Window: &Window{
		Name:                "primary",
		Label:               windowLabel(minutes),
		UsedPercentage:      used,
		RemainingPercentage: maxf(0, 100-used),
		ResetAt:             reset,
		WindowMinutes:       minutes,
		ObservedAt:          time.Now().UTC().Format(time.RFC3339),
	}}, true
}

// providerQuota asks the gateway to call the provider's usage endpoint, and keeps
// the answer for usageTTL. It is only asked for a credential the gateway holds
// an index for, and its second result is false when there is nothing to show.
func (r *Registry) providerQuota(ctx context.Context, provider, authIndex string) (Quota, bool) {
	endpoint, read := usageResource(provider)
	if endpoint == "" || authIndex == "" || r.GatewayURL == "" {
		return Quota{}, false
	}
	r.usageMu.Lock()
	if e, ok := r.usage[authIndex]; ok && time.Since(e.at) < usageTTL {
		r.usageMu.Unlock()
		return e.quota, e.ok
	}
	r.usageMu.Unlock()

	var out struct {
		StatusCode int `json:"status_code"`
		// Body is the provider's answer as a JSON string, so it is decoded
		// once more rather than treated as JSON in the gateway's own document.
		Body string `json:"body"`
	}
	// $TOKEN$ is the gateway's placeholder: it puts the credential's own token
	// in the header, so CPAMI never holds it.
	err := r.doJSON(ctx, http.MethodPost,
		strings.TrimRight(r.GatewayURL, "/")+"/v0/management/api-call", r.GatewayKey,
		map[string]any{
			"auth_index": authIndex,
			"method":     http.MethodGet,
			"url":        endpoint,
			"header":     map[string]string{"Authorization": "Bearer $TOKEN$"},
		}, &out)

	quota, ok := Quota{}, false
	if err == nil && out.StatusCode == http.StatusOK {
		quota, ok = read([]byte(out.Body))
	}
	r.usageMu.Lock()
	if r.usage == nil {
		r.usage = map[string]usageEntry{}
	}
	r.usage[authIndex] = usageEntry{quota: quota, ok: ok, at: time.Now()}
	r.usageMu.Unlock()
	return quota, ok
}
