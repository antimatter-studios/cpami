package cli

import (
	"bytes"
	"strings"
	"testing"
)

// TestPolicyCheckAnswersThreeWays: allowed, denied, and a model the allow list
// never named — which must not read as allowed, the bug this verb had.
func TestPolicyCheckAnswersThreeWays(t *testing.T) {
	for _, tc := range []struct {
		name   string
		args   []string
		code   int
		expect string
	}{
		{"allowed", []string{"policy", "check", "--allow", "claude-sonnet-*", "--model", "claude-sonnet-4-5"}, ExitOK, `allowed by "claude-sonnet-*"`},
		{"denied", []string{"policy", "check", "--allow", "claude-*", "--deny", "*-preview", "--model", "claude-sonnet-4-5-preview"}, ExitNone, `denied by "*-preview"`},
		{"unlisted", []string{"policy", "check", "--allow", "claude-sonnet-*", "--model", "claude-opus-4-5"}, ExitNone, "not in the allow list"},
		{"an alias resolving to a denied model", []string{"policy", "check", "--allow", "claude-*", "--deny", "*-preview", "--model", "fast", "--resolved", "claude-sonnet-4-5-preview"}, ExitNone, "denied"},
	} {
		var out, errb bytes.Buffer
		code := Run(tc.args, &out, &errb, func(string) string { return "" })
		if code != tc.code {
			t.Errorf("%s: exit %d, want %d (%s)", tc.name, code, tc.code, errb.String())
		}
		if !strings.Contains(out.String(), tc.expect) {
			t.Errorf("%s: %q, want it to contain %q", tc.name, out.String(), tc.expect)
		}
	}
	if code, _, errb := run2([]string{"policy", "check"}); code != ExitUsage || !strings.Contains(errb, "--model") {
		t.Errorf("no --model: exit %d, %q", code, errb)
	}
}

// run2 is the same call for the usage case, which needs no stdout.
func run2(args []string) (int, string, string) {
	var out, errb bytes.Buffer
	code := Run(args, &out, &errb, func(string) string { return "" })
	return code, out.String(), errb.String()
}
