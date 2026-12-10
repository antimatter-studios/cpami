package cli

import (
	"fmt"
	"strings"

	"cpami/internal/policy"
)

// policyCmd is `cpami policy`: a filter's effect, asked at the prompt.
func (r *runner) policyCmd(args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return r.offer("policy needs a subcommand:", policyCommands)
	}
	switch args[0] {
	case "check":
		return r.policyCheck(args[1:])
	}
	return r.offer(fmt.Sprintf("%q is not a policy subcommand. Use one of:", args[0]), policyCommands)
}

// policyCheck answers whether one model may be used, with the reason, and exits
// 3 when it may not: a filter is a question with three answers — allowed,
// denied, and "nothing to allow it".
func (r *runner) policyCheck(args []string) int {
	fs, c := r.flags("policy check")
	allow := fs.String("allow", "", "models it may use, comma separated; empty admits everything")
	deny := fs.String("deny", "", "models it may not use, comma separated; deny wins over allow")
	model := fs.String("model", "", "the model the request asks for")
	resolved := fs.String("resolved", "", "the model it resolves to, when an alias changes it")
	asJSON := fs.Bool("json", false, "print the verdict as JSON instead of one line")
	pos, code, done := r.parse(fs, args)
	if done {
		return code
	}
	if len(pos) > 0 {
		return r.usageErr("policy check takes no arguments, got %q", pos[0])
	}
	if strings.TrimSpace(*model) == "" {
		return r.usageErr("policy check needs --model: the model to ask about")
	}
	f := policy.Filter{Allow: splitList(*allow), Deny: splitList(*deny)}
	v := policy.Check(f, *model, *resolved)
	switch {
	case c.quiet:
	case *asJSON:
		r.emit(c, v)
	default:
		fmt.Fprintln(r.out, v.Reason())
	}
	if v.Allowed {
		return ExitOK
	}
	return ExitNone
}

// splitList reads a comma-separated list, dropping blanks, so a flag can hold a
// filter without a second syntax to learn.
func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}
