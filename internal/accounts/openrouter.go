package accounts

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// openRouterBase is the API the gateway is asked to call for an OpenRouter
// credential, when the gateway's own entry names no base URL. CPAMI never dials
// it: the gateway makes the call with the credential's token, and CPAMI never
// sees the token.
const openRouterBase = "https://openrouter.ai/api/v1"

// openRouterAccounts reads OpenRouter's prepaid balance through the gateway, so
// CPAMI holds no OpenRouter key.
//
// The gateway keeps OpenRouter as an OpenAI-compatible provider, not as an
// auth-file, so the credential and its auth_index come from
// GET /v0/management/openai-compatibility (see compatProviders). The balance then
// comes from POST /v0/management/api-call, which makes the GET for that
// credential with $TOKEN$ replaced by the credential's own token.
//
// It is a credits-shaped quota, not a window: it only goes down, and it does not
// reset on a schedule. When the gateway cannot resolve the credential the
// account stays listed with an unknown quota and the reason.
func (r *Registry) openRouterAccounts(ctx context.Context) ([]Account, error) {
	if r.GatewayURL == "" || r.GatewayKey == "" {
		return nil, nil
	}
	gw := strings.TrimRight(r.GatewayURL, "/") + "/v0/management"

	providers, err := r.compatProviders(ctx, gw)
	if err != nil {
		if isNotFound(err) {
			return nil, nil // a gateway without this endpoint: there is nothing to list
		}
		msg := "gateway did not list its OpenAI-compatible providers: " + err.Error()
		return []Account{openRouterAccount(0, Quota{Kind: QuotaUnknown, Reason: msg}, msg)}, nil
	}

	var out []Account
	for _, p := range providers {
		if !strings.EqualFold(p.Name, "openrouter") {
			continue
		}
		base := strings.TrimRight(firstNonEmpty(p.BaseURL, openRouterBase), "/")
		if len(p.Entries) == 0 {
			msg := "gateway lists no API key for openrouter"
			out = append(out, openRouterAccount(0, Quota{Kind: QuotaUnknown, Reason: msg}, msg))
		}
		for i, e := range p.Entries {
			a := openRouterAccount(i, Quota{}, "")
			a.Disabled = p.Disabled
			switch {
			case p.Disabled:
				a.Quota = Quota{Kind: QuotaUnknown, Reason: "openrouter is disabled in the gateway"}
			case e.AuthIndex == "":
				a.Quota = Quota{Kind: QuotaUnknown, Reason: "gateway lists no auth_index for this credential"}
			default:
				credits, err := r.openRouterCredits(ctx, gw, base, e.AuthIndex)
				switch {
				case err == nil:
					a.Quota = Quota{Kind: QuotaCredits, Credits: credits}
					a.observedAt = time.Now().UTC().Format("2006-01-02T15:04:05Z") // the gateway just asked
				case errors.Is(err, errNoCredential):
					a.Quota = Quota{Kind: QuotaUnknown, Reason: noCredentialReason}
				default:
					a.Quota = Quota{Kind: QuotaUnknown, Reason: err.Error()}
					a.Warning, a.lastError = err.Error(), err.Error()
				}
			}
			out = append(out, a)
		}
	}
	return out, nil
}

// openRouterAccount is one OpenRouter row. The first is "openrouter:account"; a
// second credential is "openrouter:account-2", so the first keeps its id.
func openRouterAccount(i int, q Quota, errText string) Account {
	id := "openrouter:account"
	if i > 0 {
		id = fmt.Sprintf("%s-%d", id, i+1)
	}
	a := Account{ID: id, Provider: "openrouter", Kind: KindAPIKey, Source: "gateway", Quota: q}
	if errText != "" {
		a.Warning, a.lastError = errText, errText
	}
	return a
}

// openRouterCredits asks the gateway for the credential's balance and, best
// effort, its daily, weekly and monthly spend.
func (r *Registry) openRouterCredits(ctx context.Context, gw, base, authIndex string) (*Credits, error) {
	var bal struct {
		Data struct {
			TotalCredits *float64 `json:"total_credits"`
			TotalUsage   *float64 `json:"total_usage"`
		} `json:"data"`
	}
	if err := r.apiCall(ctx, gw, authIndex, base+"/credits", "openrouter", &bal); err != nil {
		return nil, err
	}
	if bal.Data.TotalCredits == nil || bal.Data.TotalUsage == nil {
		return nil, errors.New("openrouter /credits answered without a balance")
	}
	var key struct {
		Data struct {
			UsageDaily   float64 `json:"usage_daily"`
			UsageWeekly  float64 `json:"usage_weekly"`
			UsageMonthly float64 `json:"usage_monthly"`
		} `json:"data"`
	}
	_ = r.apiCall(ctx, gw, authIndex, base+"/key", "openrouter", &key) // the label in this answer is never decoded

	return &Credits{
		Total:     *bal.Data.TotalCredits,
		Used:      *bal.Data.TotalUsage,
		Remaining: *bal.Data.TotalCredits - *bal.Data.TotalUsage,
		Today:     key.Data.UsageDaily,
		Week:      key.Data.UsageWeekly,
		Month:     key.Data.UsageMonthly,
		Currency:  "USD",
	}, nil
}
