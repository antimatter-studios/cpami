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

// usageEntry keeps the last successful observation across failed refreshes.
type usageEntry struct {
	quota  Quota
	failed string
	next   time.Time
	ready  chan struct{}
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

// providerQuota shares one refresh per credential. Concurrent account and picker
// reads use the same result and do not spend a second request on the provider.
func (r *Registry) providerQuota(ctx context.Context, provider, authIndex string) (Quota, string) {
	endpoint, read := usageResource(provider)
	if endpoint == "" || authIndex == "" || r.GatewayURL == "" {
		return Quota{}, ""
	}

	r.usageMu.Lock()
	r.loadLastKnownLocked()
	previous := r.usage[authIndex]
	if previous.ready != nil {
		r.usageMu.Unlock()
		select {
		case <-previous.ready:
			r.usageMu.Lock()
			result := r.usage[authIndex]
			r.usageMu.Unlock()
			return result.quota, result.failed
		case <-ctx.Done():
			return previous.quota, "provider quota read cancelled"
		}
	}
	if time.Now().Before(previous.next) {
		r.usageMu.Unlock()
		return previous.quota, previous.failed
	}
	if r.usage == nil {
		r.usage = map[string]usageEntry{}
	}
	pending := previous
	pending.ready = make(chan struct{})
	r.usage[authIndex] = pending
	r.usageMu.Unlock()

	quota, failure, retryAt := r.readProviderQuota(ctx, authIndex, endpoint, read)
	if failure != "" {
		quota = previous.quota
	}
	result := usageEntry{quota: quota, failed: failure, next: retryAt}
	r.usageMu.Lock()
	r.usage[authIndex] = result
	save := r.noteLastKnownLocked(authIndex, result.quota, failure)
	close(pending.ready)
	r.usageMu.Unlock()
	writeLastKnown(r.LastKnownFile, save)
	return result.quota, result.failed
}

func (r *Registry) readProviderQuota(ctx context.Context, authIndex, endpoint string, read func([]byte) (Quota, bool)) (Quota, string, time.Time) {
	var out struct {
		StatusCode int         `json:"status_code"`
		Header     http.Header `json:"header"`
		// The provider's JSON is wrapped in a string by the gateway.
		Body string `json:"body"`
	}
	// The gateway substitutes its credential's token. CPAMI never holds it.
	err := r.doJSON(ctx, http.MethodPost,
		strings.TrimRight(r.GatewayURL, "/")+"/v0/management/api-call", r.GatewayKey,
		map[string]any{
			"auth_index": authIndex,
			"method":     http.MethodGet,
			"url":        endpoint,
			"header":     map[string]string{"Authorization": "Bearer $TOKEN$"},
		}, &out)

	now := time.Now()
	next := now.Add(usageTTL)
	switch {
	case ctx.Err() != nil:
		return Quota{}, "provider quota read cancelled", now
	case err != nil:
		return Quota{}, "provider quota request through the gateway failed", next
	case out.StatusCode != http.StatusOK:
		if out.StatusCode == http.StatusTooManyRequests {
			if retryAt := usageRetryAt(out.Header.Get("Retry-After"), now); retryAt.After(next) {
				next = retryAt
			}
		}
		return Quota{}, "provider quota request returned HTTP " + strconv.Itoa(out.StatusCode), next
	default:
		if quota, ok := read([]byte(out.Body)); ok {
			return quota, "", next
		}
		return Quota{}, "provider quota response did not contain a usage window", next
	}
}

func usageRetryAt(value string, now time.Time) time.Time {
	if seconds, err := strconv.ParseUint(value, 10, 32); err == nil {
		return now.Add(time.Duration(seconds) * time.Second)
	}
	stamp, _ := http.ParseTime(value)
	return stamp
}
