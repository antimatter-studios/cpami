package policy

import "testing"

// TestCheckFollowsThePlugin: allow narrows, deny subtracts, deny wins, matching
// ignores case, and both the requested and the resolved model are checked.
func TestCheckFollowsThePlugin(t *testing.T) {
	tv := Filter{Name: "tv", Allow: []string{"claude-sonnet-*", "claude-haiku-*"}, Deny: []string{"*-preview"}}
	for _, tc := range []struct {
		name                string
		requested, resolved string
		allowed             bool
		rule                string
	}{
		{"an allowed model", "claude-sonnet-4-5", "", true, "allow"},
		{"opus is not in the allow list", "claude-opus-4-5", "", false, "unlisted"},
		{"case does not matter", "CLAUDE-SONNET-4-5", "", true, "allow"},
		{"deny wins over allow", "claude-sonnet-4-5-preview", "", false, "deny"},
		{"an alias resolving to a denied model", "fast", "claude-sonnet-4-5-preview", false, "deny"},
		{"an alias resolving to an allowed model", "fast", "claude-haiku-4-5", true, "allow"},
		{"an alias resolving outside the allow list", "fast", "claude-opus-4-5", false, "unlisted"},
	} {
		got := Check(tv, tc.requested, tc.resolved)
		if got.Allowed != tc.allowed || got.Rule != tc.rule {
			t.Errorf("%s: %+v, want allowed=%v rule=%q", tc.name, got, tc.allowed, tc.rule)
		}
		if got.Reason() == "" {
			t.Errorf("%s: Reason() is empty", tc.name)
		}
	}
}

// TestCheckWithNoAllowList: an empty allow list admits everything, and a deny
// still subtracts from it — which is why a filter worth shipping names its allow
// list: this one fails open on any model nobody listed.
func TestCheckWithNoAllowList(t *testing.T) {
	noOpus := Filter{Name: "no-opus", Deny: []string{"*opus*"}}
	if got := Check(noOpus, "claude-sonnet-4-5", ""); !got.Allowed {
		t.Errorf("sonnet: %+v, want allowed", got)
	}
	if got := Check(noOpus, "claude-opus-4-5", ""); got.Allowed {
		t.Errorf("opus: %+v, want denied", got)
	}
	if got := Check(noOpus, "claude-5", ""); !got.Allowed {
		t.Errorf("an unlisted model must pass: %+v", got)
	}
}

// TestWildcard: the pattern syntax, on its own.
func TestWildcard(t *testing.T) {
	for _, tc := range []struct {
		pattern, name string
		ok            bool
	}{
		{"*", "anything", true},
		{"claude-*", "claude-opus-4-5", true},
		{"*-opus-*", "claude-opus-4-5", true},
		{"claude-?-5", "claude-x-5", true},
		{"claude-*", "gpt-5", false},
		{"", "anything", false},
		{"claude-opus-4-5", "claude-opus-4-5", true},
	} {
		if got := wildcard(tc.pattern, tc.name); got != tc.ok {
			t.Errorf("wildcard(%q, %q) = %v, want %v", tc.pattern, tc.name, got, tc.ok)
		}
	}
}
