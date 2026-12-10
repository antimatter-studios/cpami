package accounts

import (
	"context"
	"fmt"
	"strings"
)

// ModelRules is what the gateway restricts per provider: the models excluded from
// a provider's rotation. There is no per-credential rule on this gateway, and no
// route for the aliases in use, so this is the provider-level answer it has.
type ModelRules struct {
	// Excluded is provider -> the models it will not serve, sorted by provider.
	Excluded map[string][]string `json:"excluded,omitempty"`
}

// ModelRules reads the excluded models per provider. An empty map is a gateway
// that restricts nothing, which is different from a read that failed.
func (r *Registry) ModelRules(ctx context.Context) (ModelRules, error) {
	out := ModelRules{}
	if r.GatewayURL == "" || r.GatewayKey == "" {
		return out, fmt.Errorf("the gateway is not configured")
	}
	var body struct {
		Excluded map[string][]string `json:"oauth-excluded-models"`
	}
	err := r.getJSON(ctx, strings.TrimRight(r.GatewayURL, "/")+"/v0/management/oauth-excluded-models", r.GatewayKey, &body)
	if err != nil {
		return out, err
	}
	out.Excluded = body.Excluded
	return out, nil
}
