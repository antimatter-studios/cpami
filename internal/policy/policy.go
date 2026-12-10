// Package policy decides whether a model may be used, the way the gateway's
// plugin decides it. It exists so the dashboard can show the effect of a filter
// before the filter is written anywhere, and so that effect is a tested function
// rather than a guess in a page.
//
// The rules are the plugin's, not invented here:
//
//   - an allow list narrows the set; an empty allow list means "everything";
//   - a deny list subtracts from what survived, and **deny wins** when both match;
//   - matching is case-insensitive and `*` matches any run of characters;
//   - a request is matched on the model it asked for **and** on the model it
//     resolves to, so an alias cannot smuggle a denied model past the filter.
package policy

import (
	"fmt"
	"strings"
)

// Filter is one named pair of lists: what a key or an account may use.
type Filter struct {
	// Name is how a person tells two filters apart.
	Name string
	// Allow is the set the filter admits; empty admits everything, which is why
	// a filter worth shipping always names it.
	Allow []string
	// Deny is what the filter removes from that set, and it wins over Allow.
	Deny []string
}

// Verdict is the answer, with the reason a person can read.
type Verdict struct {
	Allowed bool
	// Rule is what decided it: "allow", "deny", or "unlisted", which is a model
	// the allow list never named. The third one has to be its own value: when it
	// shared "allow", a denied model printed "is allowed by".
	Rule string
	// Pattern is the entry that matched, so a page can show which line did it.
	Pattern string
	// Model is the name that was checked.
	Model string
}

// Reason writes the verdict as one line, the way a page or a CLI shows it.
func (v Verdict) Reason() string {
	switch v.Rule {
	case "deny":
		return fmt.Sprintf("%s is denied by %q", v.Model, v.Pattern)
	case "allow":
		return fmt.Sprintf("%s is allowed by %q", v.Model, v.Pattern)
	default:
		return fmt.Sprintf("%s is not in the allow list", v.Model)
	}
}

// Check decides one request: the model the caller asked for, and the model it
// resolved to (the same name when there is no alias). A deny on either wins, and
// an allow on either is enough, because the plugin matches both.
func Check(f Filter, requested, resolved string) Verdict {
	if resolved == "" {
		resolved = requested
	}
	// Deny first: it wins over any allow, and over either model name.
	for _, m := range []string{requested, resolved} {
		if pattern, ok := matches(f.Deny, m); ok {
			return Verdict{Allowed: false, Rule: "deny", Pattern: pattern, Model: m}
		}
	}
	if len(f.Allow) == 0 {
		return Verdict{Allowed: true, Rule: "allow", Pattern: "", Model: resolved}
	}
	for _, m := range []string{requested, resolved} {
		if pattern, ok := matches(f.Allow, m); ok {
			return Verdict{Allowed: true, Rule: "allow", Pattern: pattern, Model: m}
		}
	}
	return Verdict{Allowed: false, Rule: "unlisted", Pattern: "", Model: resolved}
}

// matches reports the first entry that matches name, and whether one did. `*`
// matches any run of characters, the comparison ignores case, and a pattern that
// is not a valid wildcard expression falls back to a literal comparison rather
// than failing the request.
func matches(patterns []string, name string) (string, bool) {
	for _, p := range patterns {
		if wildcard(p, name) {
			return p, true
		}
	}
	return "", false
}

func wildcard(pattern, name string) bool {
	p, n := strings.ToLower(strings.TrimSpace(pattern)), strings.ToLower(name)
	if p == "" {
		return false
	}
	// Iterative glob: `*` spans anything, every other character is literal.
	pi, ni := 0, 0
	star, mark := -1, 0
	for ni < len(n) {
		switch {
		case pi < len(p) && p[pi] == '*':
			star, mark = pi, ni
			pi++
		case pi < len(p) && (p[pi] == n[ni] || p[pi] == '?'):
			pi++
			ni++
		case star >= 0:
			pi = star + 1
			mark++
			ni = mark
		default:
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}
