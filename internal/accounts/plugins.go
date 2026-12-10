package accounts

import (
	"context"
	"fmt"
	"strings"
)

// Plugin is one plugin the gateway has, or one it could install.
type Plugin struct {
	ID               string `json:"id"`
	Name             string `json:"name,omitempty"`
	Version          string `json:"version,omitempty"`
	InstalledVersion string `json:"installed_version,omitempty"`
	Installed        bool   `json:"installed"`
	Configured       bool   `json:"configured"`
	Enabled          bool   `json:"enabled"`
	UpdateAvailable  bool   `json:"update_available,omitempty"`
}

// Plugins is the plugin surface, read-only: whether plugins are enabled, the
// ones installed, and how many the official store offers. CPAMI never installs,
// enables or configures a plugin; that stays with the gateway.
type Plugins struct {
	Enabled   bool     `json:"enabled"`
	Dir       string   `json:"dir,omitempty"`
	Installed []Plugin `json:"installed"`
	Available int      `json:"available"`
}

// Plugins reads the plugin list and the store's count. A gateway that has no
// store route leaves Available zero, never a guess.
func (r *Registry) Plugins(ctx context.Context) (Plugins, error) {
	out := Plugins{Installed: []Plugin{}}
	if r.GatewayURL == "" || r.GatewayKey == "" {
		return out, fmt.Errorf("the gateway is not configured")
	}
	base := strings.TrimRight(r.GatewayURL, "/") + "/v0/management/"

	var list struct {
		Enabled bool     `json:"plugins_enabled"`
		Dir     string   `json:"plugins_dir"`
		Plugins []Plugin `json:"plugins"`
	}
	if err := r.getJSON(ctx, base+"plugins", r.GatewayKey, &list); err != nil {
		return out, err
	}
	out.Enabled, out.Dir, out.Installed = list.Enabled, list.Dir, list.Plugins

	var store struct {
		Plugins []Plugin `json:"plugins"`
	}
	if err := r.getJSON(ctx, base+"plugin-store", r.GatewayKey, &store); err == nil {
		out.Available = len(store.Plugins)
		for _, p := range store.Plugins {
			if p.Installed {
				out.Installed = append(out.Installed, p)
			}
		}
	}
	return out, nil
}
