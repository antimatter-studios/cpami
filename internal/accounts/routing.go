package accounts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// Routing is the gateway's dispatch strategy: how it chooses between the
// credentials that can take a request. It is one field, not a free-form config,
// so CPAMI can show it and set it without ever editing the config file.
type Routing struct {
	Strategy string   `json:"strategy"`
	Allowed  []string `json:"allowed"`
}

// RoutingStrategies are the three the gateway accepts, in the order a person is
// likely to want them. The gateway normalizes a synonym to one of these.
var RoutingStrategies = []string{"fill-first", "round-robin", "weighted-round-robin"}

// Routing reads the gateway's strategy. A gateway without the route answers an
// empty strategy, so a page shows "not reported" rather than a guess.
func (r *Registry) Routing(ctx context.Context) (Routing, error) {
	out := Routing{Allowed: RoutingStrategies}
	if r.GatewayURL == "" || r.GatewayKey == "" {
		return out, fmt.Errorf("the gateway is not configured")
	}
	var body struct {
		Strategy string `json:"strategy"`
	}
	err := r.getJSON(ctx, strings.TrimRight(r.GatewayURL, "/")+"/v0/management/routing/strategy", r.GatewayKey, &body)
	if err != nil {
		var he *HTTPError
		if errors.As(err, &he) && he.Status == http.StatusNotFound {
			return out, nil // an older gateway: no strategy route
		}
		return out, err
	}
	out.Strategy = body.Strategy
	return out, nil
}

// SetRouting writes one of the three strategies. The gateway accepts a synonym,
// but CPAMI sends the canonical name so the list and the answer agree. An
// unknown name is refused here, before any call.
func (r *Registry) SetRouting(ctx context.Context, strategy string) (Routing, error) {
	want := strings.ToLower(strings.TrimSpace(strategy))
	canonical := ""
	for _, s := range RoutingStrategies {
		if want == s {
			canonical = s
		}
	}
	if canonical == "" {
		return Routing{Allowed: RoutingStrategies}, fmt.Errorf("strategy %q is not one of %s", strategy, strings.Join(RoutingStrategies, ", "))
	}
	if r.GatewayURL == "" || r.GatewayKey == "" {
		return Routing{Allowed: RoutingStrategies}, fmt.Errorf("the gateway is not configured")
	}
	var discard struct{}
	err := r.doJSON(ctx, http.MethodPut, strings.TrimRight(r.GatewayURL, "/")+"/v0/management/routing/strategy", r.GatewayKey,
		map[string]string{"value": canonical}, &discard)
	if err != nil {
		return Routing{Allowed: RoutingStrategies}, err
	}
	return r.Routing(ctx)
}
