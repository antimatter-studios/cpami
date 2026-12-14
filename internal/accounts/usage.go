package accounts

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// KeyUsage is one client key's share of an account's traffic, as the gateway's
// usage plugin reports it: the machine is the first half of the gateway's
// `machine:secret` token and the rest is a hash, so a key is never stored or
// shown whole.
type KeyUsage struct {
	Key      string  `json:"key"`     // machine:hash
	Machine  string  `json:"machine"` // the first half, which is not a secret
	Requests int64   `json:"requests"`
	Failed   int64   `json:"failed"`
	Input    int64   `json:"input_tokens"`
	Output   int64   `json:"output_tokens"`
	Hourly   []int64 `json:"hourly,omitempty"`    // oldest first, one point per hour
	LastUsed string  `json:"last_used,omitempty"` // RFC3339, the last request this key made on this account
}

// Tokens is what the page shows in the shorter of the two numbers.
func (k KeyUsage) Tokens() int64 { return k.Input + k.Output }

// AccountKeys is one account's per-key traffic over the plugin's window.
type AccountKeys struct {
	Keys     []KeyUsage `json:"keys"`
	Requests int64      `json:"requests"`
	Tokens   int64      `json:"tokens"`
	From     string     `json:"from,omitempty"`
	To       string     `json:"to,omitempty"`
	// LastUsed is the newest request any key made on this account, RFC3339.
	LastUsed string `json:"last_used,omitempty"`
}

// later is the newer of two RFC3339 timestamps, which the plugin writes in UTC,
// so the strings compare in order. An empty value is no timestamp at all.
func later(a, b string) string {
	if b > a {
		return b
	}
	return a
}

// JoinUsage maps the plugin's per-handle tally onto account ids. A credential
// file is named by the handle directly. A config-sourced upstream (OpenRouter,
// OpenScale) is an openai-compatibility entry, and the plugin names its
// credential "openai-compatibility:<entry>:<hash>", so the entry is the match
// and an entry with several keys adds them together.
func JoinUsage(snap Snapshot, byHandle map[string]AccountKeys) map[string]AccountKeys {
	out := map[string]AccountKeys{}
	for _, a := range snap.Accounts {
		if handle := a.KeyHandle(); handle != "" {
			if keys, ok := byHandle[handle]; ok {
				out[a.ID] = keys
				continue
			}
		}
		prefix := "openai-compatibility:" + a.Provider + ":"
		for handle, keys := range byHandle {
			if !strings.HasPrefix(handle, prefix) {
				continue
			}
			merged := out[a.ID]
			merged.Keys = append(merged.Keys, keys.Keys...)
			merged.Requests += keys.Requests
			merged.Tokens += keys.Tokens
			merged.LastUsed = later(merged.LastUsed, keys.LastUsed)
			out[a.ID] = merged
		}
	}
	return out
}

// keyUsageBody is the plugin's answer. by_account is keyed by the gateway's own
// credential handle, which is what joins it to an account.
type keyUsageBody struct {
	Keys map[string]struct {
		Key          string `json:"key"`
		Machine      string `json:"machine"`
		Requests     int64  `json:"requests"`
		Failed       int64  `json:"failed"`
		InputTokens  int64  `json:"input_tokens"`
		OutputTokens int64  `json:"output_tokens"`
		ByAccount    map[string]struct {
			Requests     int64  `json:"requests"`
			InputTokens  int64  `json:"input_tokens"`
			OutputTokens int64  `json:"output_tokens"`
			LastAt       string `json:"last_at"`
			ByHour       map[string]struct {
				Requests     int64 `json:"requests"`
				InputTokens  int64 `json:"input_tokens"`
				OutputTokens int64 `json:"output_tokens"`
			} `json:"by_hour"`
		} `json:"by_account"`
	} `json:"keys"`
}

// KeyUsage reads the usage plugin's tally and groups it by the gateway's
// credential handle. An empty map is a gateway without the plugin, which is
// different from a read that failed.
func (r *Registry) KeyUsage(ctx context.Context) (map[string]AccountKeys, error) {
	out := map[string]AccountKeys{}
	if r.GatewayURL == "" || r.GatewayKey == "" {
		return out, fmt.Errorf("the gateway is not configured")
	}
	var body keyUsageBody
	url := strings.TrimRight(r.GatewayURL, "/") + "/v0/management/cpami-usage"
	if err := r.getJSON(ctx, url, r.GatewayKey, &body); err != nil {
		return out, err
	}
	for _, key := range body.Keys {
		for handle, account := range key.ByAccount {
			names := make([]string, 0, len(account.ByHour))
			for hour := range account.ByHour {
				names = append(names, hour)
			}
			sort.Strings(names)
			hourly := make([]int64, 0, len(names))
			for _, hour := range names {
				hourly = append(hourly, account.ByHour[hour].Requests)
			}
			keys := out[handle]
			keys.Keys = append(keys.Keys, KeyUsage{
				Key:      key.Key,
				Machine:  key.Machine,
				Requests: account.Requests,
				Failed:   key.Failed,
				Input:    account.InputTokens,
				Output:   account.OutputTokens,
				Hourly:   hourly,
				LastUsed: account.LastAt,
			})
			keys.Requests += account.Requests
			keys.Tokens += account.InputTokens + account.OutputTokens
			keys.LastUsed = later(keys.LastUsed, account.LastAt)
			out[handle] = keys
		}
	}
	for handle, keys := range out {
		sort.SliceStable(keys.Keys, func(i, j int) bool {
			if keys.Keys[i].Requests != keys.Keys[j].Requests {
				return keys.Keys[i].Requests > keys.Keys[j].Requests
			}
			return keys.Keys[i].Key < keys.Keys[j].Key
		})
		out[handle] = keys
	}
	return out, nil
}
