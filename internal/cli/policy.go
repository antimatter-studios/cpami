package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"strings"

	"cpami/internal/accounts"
	"cpami/internal/policy"
)

// policyCmd is `cpami policy`: a filter's effect, asked at the prompt, and the
// declarative routing policy that `cpami next` evaluates.
func (r *runner) policyCmd(args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return r.offer("policy needs a subcommand:", policyCommands)
	}
	switch args[0] {
	case "show":
		return r.policyShow(args[1:])
	case "path":
		return r.policyPathCmd(args[1:])
	case "validate":
		return r.policyValidate(args[1:])
	case "check":
		return r.policyCheck(args[1:])
	}
	return r.offer(fmt.Sprintf("%q is not a policy subcommand. Use one of:", args[0]), policyCommands)
}

// policyShow prints the effective routing policy as JSON, so it can be saved
// and edited as the local policy file.
func (r *runner) policyShow(args []string) int {
	fs := flag.NewFlagSet("cpami policy show", flag.ContinueOnError)
	fs.SetOutput(r.err)
	policyFile := fs.String("policy", "", "routing policy JSON file")
	configFile := fs.String("config-file", "", "config file whose directory holds routing-policy.json")
	fs.StringVar(configFile, "c", "", "short for --config-file")
	pos, code, done := r.parse(fs, args)
	if done {
		return code
	}
	if len(pos) > 0 {
		return r.usageErr("policy show takes no arguments, got %q", pos[0])
	}
	path := accounts.PolicyPath(*policyFile, *configFile, r.getenv, r.goos)
	p, err := accounts.LoadRoutePolicy(path)
	if err != nil {
		return r.fail("%v", err)
	}
	out := json.NewEncoder(r.out)
	out.SetIndent("", " ")
	if err := out.Encode(p); err != nil {
		return r.fail("%v", err)
	}
	return ExitOK
}

func (r *runner) policyPathCmd(args []string) int {
	fs := flag.NewFlagSet("cpami policy path", flag.ContinueOnError)
	fs.SetOutput(r.err)
	policyFile := fs.String("policy", "", "routing policy JSON file")
	configFile := fs.String("config-file", "", "config file whose directory holds routing-policy.json")
	fs.StringVar(configFile, "c", "", "short for --config-file")
	pos, code, done := r.parse(fs, args)
	if done {
		return code
	}
	if len(pos) > 0 {
		return r.usageErr("policy path takes no arguments, got %q", pos[0])
	}
	path := accounts.PolicyPath(*policyFile, *configFile, r.getenv, r.goos)
	if path == "" {
		return r.fail("no policy path: set CPAMI_ROUTING_POLICY, CPAMI_CONFIG_FILE, XDG_CONFIG_HOME or HOME")
	}
	fmt.Fprintln(r.out, path)
	return ExitOK
}

func (r *runner) policyValidate(args []string) int {
	fs := flag.NewFlagSet("cpami policy validate", flag.ContinueOnError)
	fs.SetOutput(r.err)
	policyFile := fs.String("policy", "", "routing policy JSON file")
	configFile := fs.String("config-file", "", "config file whose directory holds routing-policy.json")
	fs.StringVar(configFile, "c", "", "short for --config-file")
	asJSON := fs.Bool("json", false, "print the verdict as JSON")
	pos, code, done := r.parse(fs, args)
	if done {
		return code
	}
	if len(pos) > 1 {
		return r.usageErr("policy validate takes at most one file, got %q", pos[0])
	}
	path := *policyFile
	if len(pos) == 1 {
		path = pos[0]
	}
	if path == "" {
		path = accounts.PolicyPath("", *configFile, r.getenv, r.goos)
	}
	if path == "" {
		return r.fail("no policy path: name a file or set CPAMI_ROUTING_POLICY / CPAMI_CONFIG_FILE")
	}
	_, err := accounts.LoadRoutePolicy(path)
	if err != nil {
		if *asJSON {
			r.emit(&common{}, map[string]any{"ok": false, "path": path, "error": err.Error()})
		} else {
			fmt.Fprintf(r.err, "cpami: %v\n", err)
		}
		return ExitFail
	}
	if *asJSON {
		r.emit(&common{}, map[string]any{"ok": true, "path": path})
	} else {
		fmt.Fprintf(r.out, "ok: %s\n", path)
	}
	return ExitOK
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
