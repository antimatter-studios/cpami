package accounts

import (
	"runtime"
	"strconv"
)

// DefaultGatewayURL is the homelab CLIProxyAPI gateway.
const DefaultGatewayURL = "https://ai.homelab.antimatter-studios.com"

// ConfigureFromEnv reads CPAMI's settings through getenv, so the server and the
// CLI configure a Registry the same way. getenv is os.Getenv, or the lookup that
// config.Layered builds, which answers from the environment first and the local
// config file second. Keys come only from there, never from a command line,
// where they would show in a process list.
//
// CPAMI_MANAGEMENT_KEY is the one secret, and the config file can hold it. Every
// provider is read through the gateway, so CPAMI holds no provider key. The other
// names below (the OpenScale URL, the lane fallback and the sign-in file) are
// environment only: they are not config keys.
func (r *Registry) ConfigureFromEnv(getenv func(string) string) {
	r.GatewayURL = firstNonEmpty(getenv("CPAMI_GATEWAY_URL"), DefaultGatewayURL)
	r.GatewayKey = getenv("CPAMI_MANAGEMENT_KEY")
	r.OpenScaleURL = getenv("CPAMI_OPENSCALE_URL")
	r.SessionFile = SessionPath(getenv, runtime.GOOS)
	if n, err := strconv.Atoi(getenv("CPAMI_OPENSCALE_LANES")); err == nil && n > 0 {
		r.OpenScaleLanes = n
	}
}

func (r *Registry) openScaleURL() string { return firstNonEmpty(r.OpenScaleURL, OpenScaleURL) }
