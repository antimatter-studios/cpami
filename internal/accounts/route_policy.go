package accounts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// RoutePolicy is CPAMI's declarative recommendation policy. It is not the
// gateway's request dispatcher (that is CLIProxyAPI's native routing.strategy
// and routing.session-affinity); it decides what `cpami next` recommends, and
// explains every criterion it used. It lives in routing-policy.json beside the
// config file so a person can read, edit and validate it without recompiling.
type RoutePolicy struct {
	Version int                  `json:"version"`
	Default RouteRule            `json:"default"`
	Rules   map[string]RouteRule `json:"rules,omitempty"`
}

// RouteRule is one declarative selection rule. Every field is optional; omitted
// fields mean the built-in default. Each rule says what it will and will not
// choose, so a refusal can carry a sentence a person understands.
type RouteRule struct {
	// Model is the model the caller should use when this rule wins. Accounts do
	// not advertise a model list, so this is guidance in the decision, not a
	// filter on credentials.
	Model string `json:"model,omitempty"`
	// AllowProviders narrows to these providers; empty admits every provider.
	AllowProviders []string `json:"allow_providers,omitempty"`
	// DenyProviders removes providers; deny wins over allow.
	DenyProviders []string `json:"deny_providers,omitempty"`
	// PreferProviders orders eligible providers before quota ranking. A provider
	// not named here follows the preferred ones.
	PreferProviders []string `json:"prefer_providers,omitempty"`
	// PaidProviders are providers that spend real money (OpenRouter, for
	// example). When AllowPaid is false they are skipped with a clear reason.
	PaidProviders []string `json:"paid_providers,omitempty"`
	// AllowPaid permits the paid providers above. False is the cost guard.
	AllowPaid bool `json:"allow_paid,omitempty"`
	// Pin chooses one account and no other. It still has to be usable.
	Pin string `json:"pin,omitempty"`
	// ExcludeAccounts removes account ids before ranking.
	ExcludeAccounts []string `json:"exclude_accounts,omitempty"`
	// Rank is "quota" (most remaining quota first, the default) or "priority"
	// (the PreferProviders order first, then quota).
	Rank string `json:"rank,omitempty"`
	// Reason is the human-readable statement of the rule's intent.
	Reason string `json:"reason,omitempty"`
}

// DefaultRoutePolicy is the built-in policy: Claude and Codex use whichever
// subscription account has the most quota left; OpenCode uses OpenScale's free
// deepseek plan and does not fall back to paid OpenRouter unless allowed.
func DefaultRoutePolicy() RoutePolicy {
	return RoutePolicy{
		Version: 1,
		Default: RouteRule{
			Rank:          "quota",
			PaidProviders: []string{"openrouter"},
			AllowPaid:     true,
			Reason:        "use any usable account, preferring the most remaining quota; paid providers are allowed outside OpenCode",
		},
		Rules: map[string]RouteRule{
			"opencode": {
				Model:           "openscale/deepseek-v4.1-flash",
				AllowProviders:  []string{"openscale", "openrouter"},
				PreferProviders: []string{"openscale"},
				PaidProviders:   []string{"openrouter"},
				AllowPaid:       false,
				Rank:            "quota",
				Reason:          "OpenCode uses OpenScale deepseek-v4.1-flash; OpenRouter spends credits, so it is skipped unless allow_paid is true",
			},
		},
	}
}

// PolicyPath is where the routing policy lives: --policy when given, then
// CPAMI_ROUTING_POLICY, then routing-policy.json beside the config file.
func PolicyPath(flagPolicy, flagConfig string, getenv func(string) string, goos string) string {
	if flagPolicy != "" {
		return flagPolicy
	}
	if p := getenv("CPAMI_ROUTING_POLICY"); p != "" {
		return p
	}
	cfg := configPath(flagConfig, getenv, goos)
	if cfg == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(cfg), "routing-policy.json")
}

// configPath duplicates the small config path rule without importing config,
// keeping accounts independent of the CLI's config file package.
func configPath(flagConfig string, getenv func(string) string, goos string) string {
	if flagConfig != "" {
		return flagConfig
	}
	if p := getenv("CPAMI_CONFIG_FILE"); p != "" {
		return p
	}
	if base := getenv("XDG_CONFIG_HOME"); base != "" {
		return filepath.Join(base, "cpami", "config.json")
	}
	if goos == "windows" {
		if home := getenv("USERPROFILE"); home != "" {
			return filepath.Join(home, ".config", "cpami", "config.json")
		}
	} else if home := getenv("HOME"); home != "" {
		return filepath.Join(home, ".config", "cpami", "config.json")
	}
	return ""
}

// LoadRoutePolicy reads a policy file. A missing file is the built-in default,
// not an error. An invalid file names the path, never account credentials.
func LoadRoutePolicy(path string) (RoutePolicy, error) {
	if path == "" {
		return DefaultRoutePolicy(), nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return DefaultRoutePolicy(), nil
	}
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return RoutePolicy{}, fmt.Errorf("routing policy %s: %v", path, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return DefaultRoutePolicy(), nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var p RoutePolicy
	if err := dec.Decode(&p); err != nil {
		return RoutePolicy{}, fmt.Errorf("routing policy %s: invalid JSON (%v)", path, err)
	}
	if err := p.Validate(); err != nil {
		return RoutePolicy{}, fmt.Errorf("routing policy %s: %v", path, err)
	}
	return p, nil
}

// SaveRoutePolicy writes the policy atomically (0600) beside the config, so a
// failed write leaves the old policy and no temporary file behind.
func SaveRoutePolicy(path string, p RoutePolicy) error {
	if path == "" {
		return errors.New("there is no place to keep the routing policy: set CPAMI_ROUTING_POLICY")
	}
	if err := p.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return errors.New("could not encode the routing policy")
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("routing policy %s: %v", path, err)
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".routing-policy-*.tmp")
	if err != nil {
		return fmt.Errorf("routing policy %s: could not write", path)
	}
	abandon := func(err error) error {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		return abandon(fmt.Errorf("routing policy %s: could not write", path))
	}
	if err := tmp.Sync(); err != nil {
		return abandon(fmt.Errorf("routing policy %s: could not write", path))
	}
	if err := tmp.Close(); err != nil {
		return abandon(fmt.Errorf("routing policy %s: could not write", path))
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return abandon(fmt.Errorf("routing policy %s: %v", path, err))
	}
	return nil
}

// Validate checks the policy's shape and vocabulary before it is used.
func (p RoutePolicy) Validate() error {
	if p.Version != 1 {
		return fmt.Errorf("version must be 1")
	}
	if p.Default.Rank != "" && p.Default.Rank != "quota" && p.Default.Rank != "priority" {
		return fmt.Errorf("default rank must be quota or priority")
	}
	for key, rule := range p.Rules {
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("rule key must not be empty")
		}
		if rule.Rank != "" && rule.Rank != "quota" && rule.Rank != "priority" {
			return fmt.Errorf("rule %q rank must be quota or priority", key)
		}
		if rule.Pin != "" && len(rule.AllowProviders) > 0 {
			// Pinning an account with an allow list is fine, but a pin naming an
			// unknown provider is caught by the explanation as a no-account result.
		}
	}
	return nil
}

// Candidate explains one account's place in a decision.
type Candidate struct {
	ID       string   `json:"id"`
	Provider string   `json:"provider"`
	Eligible bool     `json:"eligible"`
	Chosen   bool     `json:"chosen"`
	Reasons  []string `json:"reasons"`
}

// Decision is the answer to "which account should be used now, and why?".
type Decision struct {
	Workload   string      `json:"workload"`
	Model      string      `json:"model,omitempty"`
	Policy     RouteRule   `json:"policy"`
	Selected   *Account    `json:"selected,omitempty"`
	Why        string      `json:"why"`
	Candidates []Candidate `json:"candidates"`
	Considered int         `json:"considered"`
	Eligible   int         `json:"eligible"`
}

// NextOptions are the per-call overrides the CLI/API can add on top of policy.
type NextOptions struct {
	Policy    *RoutePolicy
	AllowPaid *bool
}

// Decide evaluates the declarative route policy and returns the chosen account
// with every account's eligibility and reason. It records nothing.
func (r *Registry) Decide(ctx context.Context, filter Filter, override string, opts NextOptions) (Decision, Snapshot, error) {
	snap, err := r.List(ctx)
	if err != nil {
		return Decision{}, snap, err
	}
	policy := DefaultRoutePolicy()
	if opts.Policy != nil {
		policy = *opts.Policy
	}
	workload := workloadKey(filter)
	rule := policy.Default
	if workload != "" && policy.Rules != nil {
		if own, ok := policy.Rules[workload]; ok {
			rule = own
		}
	}
	if rule.Rank == "" {
		rule.Rank = "quota"
	}
	dec := Decision{Workload: workload, Model: rule.Model, Policy: rule}
	if rule.Reason != "" {
		dec.Why = rule.Reason
	}
	if opts.AllowPaid != nil {
		rule.AllowPaid = *opts.AllowPaid
		dec.Policy.AllowPaid = *opts.AllowPaid
	}
	if override != "" {
		for i := range snap.Accounts {
			if snap.Accounts[i].ID == override {
				a := snap.Accounts[i]
				dec.Selected = &a
				dec.Candidates = []Candidate{{ID: a.ID, Provider: a.Provider, Eligible: true, Chosen: true, Reasons: []string{"explicit --account override"}}}
				dec.Considered, dec.Eligible = 1, 1
				dec.Why = "explicit account override (" + a.ID + ")"
				return dec, snap, nil
			}
		}
		dec.Why = fmt.Sprintf("no account %q in the list", override)
		return dec, snap, ErrNoAccount
	}

	var eligible []Account
	for _, a := range snap.Accounts {
		if !filter.match(a) {
			continue // explanations only name accounts the caller asked about
		}
		c := Candidate{ID: a.ID, Provider: a.Provider, Reasons: []string{}}
		reject := func(reason string) {
			c.Reasons = append(c.Reasons, reason)
		}
		if !a.Usable {
			reason := fmt.Sprintf("unusable: %s", a.Status)
			if a.Warning != "" {
				reason += " (" + a.Warning + ")"
			}
			reject(reason)
		}
		if rule.Pin != "" && a.ID != rule.Pin {
			reject(fmt.Sprintf("rule pins account %q", rule.Pin))
		}
		if contains(rule.ExcludeAccounts, a.ID) {
			reject("excluded by policy")
		}
		if len(rule.AllowProviders) > 0 && !contains(rule.AllowProviders, a.Provider) {
			reject(fmt.Sprintf("provider %s is not allowed by policy", a.Provider))
		}
		if contains(rule.DenyProviders, a.Provider) {
			reject(fmt.Sprintf("provider %s is denied by policy", a.Provider))
		}
		if contains(rule.PaidProviders, a.Provider) && !rule.AllowPaid {
			reject(fmt.Sprintf("provider %s is paid and allow_paid is false", a.Provider))
		}
		if len(c.Reasons) == 0 {
			c.Eligible = true
			eligible = append(eligible, a)
			c.Reasons = append(c.Reasons, "eligible: usable and permitted by policy")
		}
		dec.Candidates = append(dec.Candidates, c)
	}
	dec.Considered = len(dec.Candidates)
	dec.Eligible = countEligible(dec.Candidates)
	if len(eligible) == 0 {
		dec.Why = explainNoAccount(rule, dec.Candidates)
		return dec, snap, ErrNoAccount
	}
	rankWithPolicy(eligible, rule)
	chosen := eligible[0]
	for i := range dec.Candidates {
		if dec.Candidates[i].ID == chosen.ID {
			dec.Candidates[i].Chosen = true
			dec.Candidates[i].Reasons = append(dec.Candidates[i].Reasons, whyChosen(chosen, rule))
		}
	}
	dec.Selected = &chosen
	parts := []string{}
	if rule.Reason != "" {
		parts = append(parts, rule.Reason)
	}
	if rule.Model != "" {
		parts = append(parts, "model "+rule.Model)
	}
	parts = append(parts, whyChosen(chosen, rule))
	dec.Why = strings.Join(parts, "; ")
	return dec, snap, nil
}

func workloadKey(f Filter) string {
	want := firstNonEmpty(f.Type, f.Provider)
	if want == "" {
		return ""
	}
	return want
}

func workloadLabel(f Filter) string {
	if w := workloadKey(f); w != "" {
		return w
	}
	return "all accounts"
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if strings.EqualFold(strings.TrimSpace(item), value) {
			return true
		}
	}
	return false
}

func countEligible(cs []Candidate) int {
	n := 0
	for _, c := range cs {
		if c.Eligible {
			n++
		}
	}
	return n
}

func explainNoAccount(rule RouteRule, cs []Candidate) string {
	reasons := []string{}
	// Surface the cost guard first: it is usually the answer someone needs.
	for _, c := range cs {
		for _, reason := range c.Reasons {
			if strings.Contains(reason, "allow_paid is false") {
				reasons = append(reasons, c.ID+": "+reason)
			}
		}
	}
	if len(reasons) == 0 {
		for _, c := range cs {
			if len(c.Reasons) > 0 {
				reasons = append(reasons, c.ID+": "+c.Reasons[0])
			}
		}
	}
	if len(reasons) == 0 {
		return "no usable account"
	}
	why := "no usable account"
	if rule.Reason != "" {
		why += " (" + rule.Reason + ")"
	}
	return why + "; " + strings.Join(reasons, "; ")
}

func whyChosen(a Account, rule RouteRule) string {
	rank := "most remaining quota"
	if rule.Rank == "priority" {
		rank = "provider priority then most remaining quota"
	}
	pref := ""
	if idx := providerIndex(rule.PreferProviders, a.Provider); idx >= 0 {
		pref = fmt.Sprintf("preferred provider %s (priority %d); ", a.Provider, idx+1)
	}
	return fmt.Sprintf("selected by %s: %squota left %.0f%%", rank, pref, left(a)*100)
}

func providerIndex(prefer []string, provider string) int {
	for i, p := range prefer {
		if strings.EqualFold(strings.TrimSpace(p), provider) {
			return i
		}
	}
	return -1
}

// rankWithPolicy sorts eligible accounts best first: preferred providers in
// their declared order, then the oldest rank (most quota left, larger balance,
// lower id). With rank=priority the preference order is the first criterion;
// with rank=quota it still places the preferred provider ahead of a metered
// provider, which is what an OpenCode rule says.
func rankWithPolicy(accs []Account, rule RouteRule) {
	sort.Slice(accs, func(i, j int) bool {
		a, b := accs[i], accs[j]
		pa, pb := providerIndex(rule.PreferProviders, a.Provider), providerIndex(rule.PreferProviders, b.Provider)
		if pa < 0 {
			pa = len(rule.PreferProviders)
		}
		if pb < 0 {
			pb = len(rule.PreferProviders)
		}
		if pa != pb {
			return pa < pb
		}
		if la, lb := left(a), left(b); la != lb {
			return la > lb
		}
		if ca, cb := balance(a), balance(b); ca != cb {
			return ca > cb
		}
		return a.ID < b.ID
	})
}

func boolPtr(v bool) *bool { return &v }
