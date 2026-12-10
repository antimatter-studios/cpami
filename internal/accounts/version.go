package accounts

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

// GatewayVersion is what the gateway says about itself, and what the newest
// release is. Both are reads: the version is in the gateway's own answer headers
// (x-cpa-version, x-cpa-commit, x-cpa-build-date), and the latest is a route.
type GatewayVersion struct {
	Version string `json:"version,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Built   string `json:"built,omitempty"`
	Latest  string `json:"latest,omitempty"`
}

// Version reads the gateway's version from the headers of one management read,
// and the newest release from `GET /v0/management/latest-version`. A gateway
// without that route leaves Latest empty, never a guess.
func (r *Registry) Version(ctx context.Context) (GatewayVersion, error) {
	var out GatewayVersion
	if r.GatewayURL == "" || r.GatewayKey == "" {
		return out, fmt.Errorf("the gateway is not configured")
	}
	base := strings.TrimRight(r.GatewayURL, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v0/management/auth-files", nil)
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+r.GatewayKey)
	req.Header.Set("Accept", "application/json")
	resp, err := r.client().Do(req)
	if err != nil {
		return out, err
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return out, fmt.Errorf("the management key was refused")
	}
	out.Version = resp.Header.Get("X-Cpa-Version")
	out.Commit = resp.Header.Get("X-Cpa-Commit")
	out.Built = resp.Header.Get("X-Cpa-Build-Date")

	var latest struct {
		Latest string `json:"latest-version"`
	}
	if err := r.getJSON(ctx, base+"/v0/management/latest-version", r.GatewayKey, &latest); err == nil {
		out.Latest = latest.Latest
	}
	return out, nil
}
