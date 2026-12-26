package cli

import (
	"fmt"
	"strings"

	"cpami/internal/config"
)

// A missing or unknown value is answered with the values that would work, not
// with the whole help text: the next command is one copy away. Every one of these
// is still a usage error (exit 2), so a script that leaves a value out still
// fails, and the choices go to stderr so stdout stays empty.

// choice is one value a command accepts, with what it is or what it means.
type choice struct{ value, about string }

var commands = []choice{
	{"account", "the accounts: list, quota, disable, enable, refresh, delete"},
	{"next", "the account to use now, and why (pick is the same)"},
	{"routing", "the gateway's native dispatch strategy: show or set"},
	{"usage", "requests per client key and per account, from the usage plugin"},
	{"health", "check the gateway URL and management key"},
	{"policy", "routing policy show/path/validate, and a model filter's effect"},
	{"config", "the local config file: path, get, set, unset, list"},
	{"serve", "run the dashboard and HTTP API"},
	{"help", "every command and option"},
}

var policyCommands = []choice{
	{"show", "the effective routing policy, as JSON"},
	{"path", "where the routing policy file lives"},
	{"validate", "check a routing policy file without using it"},
	{"check", "whether one model may be used, and the rule that decided it"},
}

var routingCommands = []choice{
	{"show", "the gateway's routing strategy and allowed values"},
	{"set", "set fill-first, round-robin or weighted-round-robin"},
}

var accountCommands = []choice{
	{"list", "every account, as JSON"},
	{"quota", "one account's quota"},
	{"disable", "stop the gateway using an account"},
	{"enable", "let the gateway use an account again"},
	{"refresh", "ask the gateway to refresh an account's token"},
	{"delete", "remove an account's credential file (needs --confirm)"},
}

var configCommands = []choice{
	{"get", "every setting, or one setting's value"},
	{"set", "set one setting"},
	{"unset", "remove one setting from the file"},
	{"path", "where the config file is"},
	{"list", "what the file holds, as JSON"},
}

// providerTypes are the values --type and --provider accept.
var providerTypes = []choice{
	{"claude", "Claude subscriptions"},
	{"codex", "Codex (ChatGPT) subscriptions"},
	{"openrouter", "OpenRouter"},
	{"openscale", "OpenScale"},
	{"opencode", "routing policy: OpenScale first, paid OpenRouter only when allowed"},
}

// offer prints why the command stopped and the values it would take, aligned,
// then exits with ExitUsage.
func (r *runner) offer(why string, choices []choice) int {
	fmt.Fprintf(r.err, "cpami: %s\n\n", why)
	width := 0
	for _, c := range choices {
		width = max(width, len(c.value))
	}
	on := r.styled(r.err)
	for _, c := range choices {
		if c.about == "" {
			fmt.Fprintf(r.err, "  %s\n", paint(on, styleKey, c.value))
			continue
		}
		fmt.Fprintf(r.err, "  %s  %s\n", paint(on, styleKey, fmt.Sprintf("%-*s", width, c.value)), paint(on, styleDim, c.about))
	}
	return ExitUsage
}

// offerAccounts answers a command that needs an account id with the ids there
// are, and each one's status. Reading them needs the gateway: when that is not
// configured or cannot be reached, the reason is the answer instead.
func (r *runner) offerAccounts(why string, c *common) int {
	reg, err := r.registry(c)
	if err != nil {
		return r.fail("%s; and %v", why, err)
	}
	cx, cancel := ctx()
	defer cancel()
	snap, err := reg.List(cx)
	if err != nil {
		return r.fail("%s; and the accounts could not be read: %v", why, err)
	}
	if len(snap.Accounts) == 0 {
		return r.fail("%s, and the gateway has no accounts", why)
	}
	choices := make([]choice, 0, len(snap.Accounts))
	for _, a := range snap.Accounts {
		// The gateway's own failure rides in the list as an account so the
		// dashboard can show it; it is not an id anything can act on.
		if a.ID == "gateway:error" {
			return r.fail("%s; and the gateway could not be read: %s", why, a.Warning)
		}
		about := string(a.Status)
		if a.Warning != "" && !a.Usable {
			about += ": " + short(a.Warning, 60)
		}
		choices = append(choices, choice{a.ID, about})
	}
	return r.offer(why+". The accounts are:", choices)
}

// checkType refuses a --type or --provider the accounts cannot have, with the
// ones they can. An empty value means no filter.
func (r *runner) checkType(flagName, value string) (int, bool) {
	// "gateway" still filters to the gateway's own error row, for scripts
	// that look for it, but it is not a provider, so it is not offered.
	if value == "" || value == "gateway" {
		return 0, true
	}
	for _, c := range providerTypes {
		if c.value == value {
			return 0, true
		}
	}
	return r.offer(fmt.Sprintf("--%s %q is not a provider. Use one of:", flagName, value), providerTypes), false
}

// configKeys lists the config keys with what each is for.
func configKeys() []choice {
	out := []choice{}
	for _, k := range config.Keys() {
		out = append(out, choice{k.Name, k.Description})
	}
	return out
}

// offerValue answers `config set KEY` with no value: what the key is for, what it
// holds now, and the command to set it.
func (r *runner) offerValue(key config.Key, current string, set bool) int {
	fmt.Fprintf(r.err, "cpami: config set %s needs a value.\n\n", key.Name)
	fmt.Fprintf(r.err, "  %s: %s\n", key.Name, key.Description)
	switch {
	case set && key.Secret:
		fmt.Fprintf(r.err, "  now: %s\n", config.Mask(current))
	case set:
		fmt.Fprintf(r.err, "  now: %s\n", current)
	case key.Default != "":
		fmt.Fprintf(r.err, "  now: %s (default)\n", key.Default)
	default:
		fmt.Fprintf(r.err, "  now: not set\n")
	}
	if key.Secret {
		fmt.Fprintf(r.err, "\n  a secret on the command line shows in the process list: put it in the file\n  (cpami config path) or set %s instead.\n", key.Env)
	} else {
		placeholder := "<value>"
		if strings.HasSuffix(key.Name, "-url") {
			placeholder = "<url>"
		}
		fmt.Fprintf(r.err, "\n  cpami config set %s %s\n", key.Name, placeholder)
	}
	return ExitUsage
}

// short cuts s to n runes with an ellipsis, for one line of a choice list.
func short(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
