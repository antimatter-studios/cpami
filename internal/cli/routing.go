package cli

import (
	"fmt"
	"strings"
)

// routingCmd exposes CLIProxyAPI's native dispatch strategy. Stickiness and
// session-affinity are configured in the gateway config (routing.session-affinity)
// and are not single-field v0 management routes; strategy is.
func (r *runner) routingCmd(args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return r.offer("routing needs a subcommand:", routingCommands)
	}
	fs, c := r.flags("routing " + args[0])
	pos, code, done := r.parse(fs, args[1:])
	if done {
		return code
	}
	reg, err := r.registry(c)
	if err != nil {
		return r.fail("%v", err)
	}
	cx, cancel := ctx()
	defer cancel()
	switch args[0] {
	case "show":
		if len(pos) > 0 {
			return r.usageErr("routing show takes no arguments, got %q", pos[0])
		}
		cur, err := reg.Routing(cx)
		if err != nil {
			return r.fail("%v", err)
		}
		r.emit(c, cur)
		return ExitOK
	case "set":
		if len(pos) != 1 {
			return r.usageErr("routing set needs one strategy (%s)", strings.Join([]string{"fill-first", "round-robin", "weighted-round-robin"}, ", "))
		}
		cur, err := reg.SetRouting(cx, pos[0])
		if err != nil {
			return r.fail("%v", err)
		}
		r.emit(c, cur)
		return ExitOK
	}
	return r.offer(fmt.Sprintf("%q is not a routing subcommand. Use one of:", args[0]), routingCommands)
}
