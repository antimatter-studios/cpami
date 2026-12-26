// Package cli is CPAMI's command-line mode: the same account list and
// recommendation as the HTTP API, for a shell script or an agent that does not
// want a server.
//
// Every command except next prints stable JSON on stdout, indented the way the
// HTTP API indents it; next prints the account id, or JSON with -json. Errors go
// to stderr. The management key comes only from the environment
// (CPAMI_MANAGEMENT_KEY) or the local config file, never from a flag, so it never
// shows in a process list. The environment wins over the file.
//
// Nothing here records anything: next reads the accounts and says which to use.
//
// Exit codes: 0 ok, 1 failure, 2 usage error, 3 next found nothing usable.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"runtime"
	"sort"
	"strings"
	"time"

	"cpami/internal/accounts"
	"cpami/internal/config"
)

// Exit codes.
const (
	ExitOK    = 0
	ExitFail  = 1
	ExitUsage = 2
	ExitNone  = 3
)

const usage = `usage: cpami <command> [options]

commands:
  serve    [--dashboard-url URL] [--gateway-url URL] run the dashboard and HTTP API
  account list  [--usable] [--type NAME] [--provider NAME]
                                                   every account, as {as_of, accounts[]}
  account quota <id>                               one account; exit 1 if unknown
  account disable <id> | enable <id>               stop or resume using it; prints the account
  account refresh <id>                             refresh its token; prints {"status":"ok"}
  account delete <id> --confirm <id>               remove its credential file; --confirm must be
                                                   the id, exactly (exit 2 if not)
  next     [--type NAME] [--provider NAME] [--account ID] [--allow-paid]
           [--policy FILE] [--explain] [--lines] [--json]
                                                   the account to use now: its id (--lines a
                                                   one-line summary, --json the account;
                                                   --explain the decision and every reason);
                                                   records nothing; exit 3 if none is usable
                                                   (pick is an alias)
  routing  show | set STRATEGY                 the gateway's native routing strategy:
                                                   fill-first, round-robin or
                                                   weighted-round-robin
  usage    [--account ID] [--machine NAME] [--lines]
                                                   per client key requests and tokens, as
                                                   {as_of, reported, accounts[]}; --lines
                                                   prints account, key, requests, tokens,
                                                   last used; a gateway without the usage
                                                   plugin answers reported:false
  health                                           ok, or the gateway error (exit 1)
  config   path | list [--reveal] | get [KEY] | set [KEY VALUE] | unset KEY
                                                   the local config file; exit 2 on an unknown key

options:
  --gateway-url,   -g URL  the gateway cpami reads (no default; required)
  --dashboard-url, -d URL  where serve runs; it listens on this URL's host and
                           port (default http://127.0.0.1:8099)
  --config-file,   -c PATH config file (default $CPAMI_CONFIG_FILE, else
                           $XDG_CONFIG_HOME/cpami/config.json,
                           else ~/.config/cpami/config.json)
  --version,       -V      print the version and exit 0
  --help,          -h      this text
  --quiet,         -q      print nothing on success; errors still print

every long option takes two dashes; the short form takes one. -v is free.

settings come from, first match wins: the flag, the environment, the config file,
then the built-in default. config keys (exactly three): gateway-url,
management-key, dashboard-url; the environment names are CPAMI_GATEWAY_URL,
CPAMI_MANAGEMENT_KEY, CPAMI_DASHBOARD_URL. gateway-url and management-key have no
default and every command but config and --version needs both. management-key is
the only secret: config get and config list show its first four characters and
stars. config get or config set with no key
prints every key, set or not. the same key is the bearer cpami serve asks of its callers.
every provider is read through the gateway, so there is no provider key.
CPAMI_OPENSCALE_LANES (environment only) is the lane count when the plan names
none. CPAMI_OPENSCALE_SESSION (environment only) is the file that holds the
OpenScale sign-in (default openscale.json beside the config file); the dashboard
writes it, and the live lane count is read with it.

config set takes the value as an argument, which a process list shows; for the
management key, prefer the environment or edit the file (it is kept 0600).

exit codes: 0 ok, 1 failure, 2 usage error, 3 nothing usable (next)
`

// Usage is the help text, so a caller outside this package (main's serve, which
// shares the flags) prints the same words.
const Usage = usage

// Run executes one command and returns its exit code. args excludes the program
// name. getenv is os.Getenv in production and a map lookup in tests.
func Run(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	r := &runner{out: stdout, err: stderr, getenv: getenv, goos: runtime.GOOS}
	if len(args) == 0 {
		return r.offer("cpami needs a command:", commands)
	}
	switch args[0] {
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stdout, usage)
		return ExitOK
	case "account":
		if len(args) < 2 || strings.HasPrefix(args[1], "-") {
			return r.offer("account needs a subcommand:", accountCommands)
		}
		switch args[1] {
		case "list":
			return r.accountList(args[2:])
		case "quota":
			return r.accountQuota(args[2:])
		case "disable":
			return r.accountDisable(args[2:], true)
		case "enable":
			return r.accountDisable(args[2:], false)
		case "refresh":
			return r.accountRefresh(args[2:])
		case "delete":
			return r.accountDelete(args[2:])
		}
		return r.offer(fmt.Sprintf("%q is not an account subcommand. Use one of:", args[1]), accountCommands)
	case "next", "pick": // pick is the old name
		return r.next(args[1:])
	case "routing":
		return r.routingCmd(args[1:])
	case "usage":
		return r.usageCmd(args[1:])
	case "health":
		return r.health(args[1:])
	case "policy":
		return r.policyCmd(args[1:])
	case "config":
		return r.configCmd(args[1:])
	}
	return r.offer(fmt.Sprintf("%q is not a command. Use one of:", args[0]), commands)
}

type runner struct {
	out, err io.Writer
	getenv   func(string) string
	goos     string // runtime.GOOS; a test sets "windows" to check the Windows paths
}

// common is the flags every command shares.
type common struct {
	gatewayURL string
	config     string
	quiet      bool
}

func (r *runner) flags(name string) (*flag.FlagSet, *common) {
	fs := flag.NewFlagSet("cpami "+name, flag.ContinueOnError)
	fs.SetOutput(r.err)
	c := &common{}
	fs.StringVar(&c.gatewayURL, "gateway-url", "", "gateway URL (default $CPAMI_GATEWAY_URL, then the config file)")
	fs.StringVar(&c.gatewayURL, "g", "", "the same as --gateway-url")
	fs.StringVar(&c.config, "config-file", "", "config file (default $CPAMI_CONFIG_FILE, else the user's cpami/config.json)")
	fs.StringVar(&c.config, "c", "", "the same as --config-file")
	fs.BoolVar(&c.quiet, "quiet", false, "print nothing on success")
	fs.BoolVar(&c.quiet, "q", false, "the same as --quiet")
	fs.Usage = func() { fmt.Fprint(r.err, usage) }
	return fs, c
}

// parse reads flags that may come before or after positional arguments, so
// "account quota ID --gateway-url URL" works as well as "--gateway-url URL ID". done is
// true when the caller should return code (a usage error, or -h).
func (r *runner) parse(fs *flag.FlagSet, args []string) (pos []string, code int, done bool) {
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, ExitOK, true
			}
			return nil, ExitUsage, true // the flag package already printed why
		}
		if fs.NArg() == 0 {
			return pos, 0, false
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

// registry configures a Registry: the flag, then the environment, then the config
// file. A config file that cannot be read is an error; a missing one is not. Every
// command that uses it talks to the gateway, so a missing gateway-url or
// management-key is an error that says how to set it.
func (r *runner) registry(c *common) (*accounts.Registry, error) {
	getenv, err := config.Layered(c.config, r.getenv, r.goos)
	if err != nil {
		return nil, err
	}
	reg := accounts.NewRegistry()
	reg.ConfigureFromEnv(getenv)
	if c.gatewayURL != "" {
		reg.GatewayURL = c.gatewayURL
	}
	if reg.GatewayURL == "" {
		return nil, accounts.ErrNoGateway
	}
	if reg.GatewayKey == "" {
		return nil, accounts.ErrNoKey
	}
	return reg, nil
}

// usageErr says what is wrong in one line and where the full help is, rather
// than printing all of it: the reason is what the reader needs.
func (r *runner) usageErr(format string, a ...any) int {
	fmt.Fprintf(r.err, "cpami: "+format+"\n", a...)
	fmt.Fprintln(r.err, "run `cpami help` for every command and option")
	return ExitUsage
}

func (r *runner) fail(format string, a ...any) int {
	fmt.Fprintf(r.err, "cpami: "+format+"\n", a...)
	return ExitFail
}

// emit prints v as the HTTP API does (one-space indent), unless -quiet.
func (r *runner) emit(c *common, v any) {
	if c.quiet {
		return
	}
	enc := json.NewEncoder(r.out)
	enc.SetIndent("", " ")
	_ = enc.Encode(v)
}

func ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 60*time.Second)
}

func (r *runner) accountList(args []string) int {
	fs, c := r.flags("account list")
	usable := fs.Bool("usable", false, "only accounts that can be used now")
	typ := fs.String("type", "", "only this provider (claude, codex, openrouter, openscale)")
	provider := fs.String("provider", "", "only this provider; same as -type")
	lines := fs.Bool("lines", false, "one compact JSON object per account")
	pos, code, done := r.parse(fs, args)
	if done {
		return code
	}
	if len(pos) > 0 {
		return r.usageErr("account list takes no arguments, got %q", pos[0])
	}
	if code, ok := r.checkType("type", *typ); !ok {
		return code
	}
	if code, ok := r.checkType("provider", *provider); !ok {
		return code
	}
	reg, err := r.registry(c)
	if err != nil {
		return r.fail("%v", err)
	}
	cx, cancel := ctx()
	defer cancel()
	snap, err := reg.List(cx)
	if err != nil {
		return r.fail("%v", err)
	}
	selected := snap.Select(*usable, accounts.Filter{Type: *typ, Provider: *provider})
	if *lines {
		enc := json.NewEncoder(r.out)
		for _, a := range selected.Accounts {
			if err := enc.Encode(a); err != nil {
				return r.fail("%v", err)
			}
		}
		return ExitOK
	}
	r.emit(c, selected)
	return ExitOK
}

func (r *runner) accountQuota(args []string) int {
	fs, c := r.flags("account quota")
	pos, code, done := r.parse(fs, args)
	if done {
		return code
	}
	if len(pos) == 0 {
		return r.offerAccounts("account quota needs an account id", c)
	}
	if len(pos) != 1 {
		return r.usageErr("account quota takes one account id, got %d", len(pos))
	}
	reg, err := r.registry(c)
	if err != nil {
		return r.fail("%v", err)
	}
	cx, cancel := ctx()
	defer cancel()
	snap, err := reg.List(cx)
	if err != nil {
		return r.fail("%v", err)
	}
	for _, a := range snap.Accounts {
		if a.ID == pos[0] {
			r.emit(c, a)
			return ExitOK
		}
	}
	return r.fail("unknown account %q", pos[0])
}

// next is `cpami next`: which account to use now. It reads the accounts and
// answers; nothing is recorded, so asking twice gives the same answer for the
// same quota.
func (r *runner) next(args []string) int {
	fs, c := r.flags("next")
	typ := fs.String("type", "", "only this provider (claude, codex, openrouter, openscale; opencode is openscale then openrouter)")
	provider := fs.String("provider", "", "only this provider; same as -type")
	account := fs.String("account", "", "use this account id, whatever the ranking says")
	allowPaid := fs.Bool("allow-paid", false, "permit a policy's paid providers (for example OpenRouter) for this pick")
	policyFile := fs.String("policy", "", "routing policy JSON file (default CPAMI_ROUTING_POLICY, else routing-policy.json beside the config)")
	explain := fs.Bool("explain", false, "print the decision as JSON with the criterion that selected or rejected each account")
	lines := fs.Bool("lines", false, "print a one-line summary instead of the id")
	asJSON := fs.Bool("json", false, "print the account as JSON instead of the id")
	pos, code, done := r.parse(fs, args)
	if done {
		return code
	}
	if len(pos) > 0 {
		return r.usageErr("next takes no arguments, got %q", pos[0])
	}
	if *lines && (*asJSON || *explain) {
		return r.usageErr("next: --lines cannot be used with --json or --explain")
	}
	if code, ok := r.checkType("type", *typ); !ok {
		return code
	}
	if code, ok := r.checkType("provider", *provider); !ok {
		return code
	}
	policy, err := accounts.LoadRoutePolicy(accounts.PolicyPath(*policyFile, c.config, r.getenv, r.goos))
	if err != nil {
		return r.fail("%v", err)
	}
	opts := accounts.NextOptions{Policy: &policy}
	if *allowPaid {
		t := true
		opts.AllowPaid = &t
	}
	filter := accounts.Filter{Type: *typ, Provider: *provider}
	reg, err := r.registry(c)
	if err != nil {
		return r.fail("%v", err)
	}
	cx, cancel := ctx()
	defer cancel()
	dec, snap, err := reg.Decide(cx, filter, *account, opts)
	switch {
	case err == nil:
		a := *dec.Selected
		switch {
		case c.quiet:
		case *explain:
			r.emit(c, dec)
		case *asJSON:
			r.emit(c, a)
		case *lines:
			fmt.Fprintln(r.out, summary(a))
		default:
			fmt.Fprintln(r.out, a.ID)
		}
		return ExitOK
	case errors.Is(err, accounts.ErrNoAccount):
		if *account != "" {
			fmt.Fprintf(r.err, "cpami: no account %q in the list\n", *account)
			return ExitNone
		}
		// Show why: the policy decision names every skipped account and the
		// criterion that skipped it (for example OpenRouter being paid).
		why := snap.Select(false, filter)
		if *explain {
			r.emit(c, dec)
		} else if *asJSON {
			r.emit(c, why)
		}
		fmt.Fprintf(r.err, "cpami: %v\n", err)
		if !*explain {
			if note := policyNote(dec); note != "" {
				fmt.Fprintf(r.err, "cpami: %s\n", note)
			}
			if !c.quiet {
				for _, x := range why.Accounts {
					fmt.Fprintf(r.err, "  %s\n", summary(x))
				}
			}
		}
		return ExitNone
	}
	return r.fail("%v", err)
}

// policyNote says when the cost guard is the reason nothing was chosen, so the
// person knows the one flag that changes the outcome.
func policyNote(dec accounts.Decision) string {
	paid := map[string]bool{}
	for _, c := range dec.Candidates {
		for _, reason := range c.Reasons {
			if strings.Contains(reason, "allow_paid is false") && !paid[c.Provider] {
				paid[c.Provider] = true
			}
		}
	}
	if len(paid) == 0 {
		return ""
	}
	names := make([]string, 0, len(paid))
	for name := range paid {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ") + " is paid and allow_paid is false for " + workloadName(dec.Workload) +
		"; pass --allow-paid to permit it or set allow_paid in the routing policy"
}

func workloadName(w string) string {
	if w == "" {
		return "this pick"
	}
	return w
}

// summary is the one line `next -lines` prints: the id, the status and what is
// left, then the reason when the account cannot take work.
func summary(a accounts.Account) string {
	line := fmt.Sprintf("%s  %s  %s", a.ID, a.Status, left(a))
	if a.Warning != "" {
		line += "  (" + a.Warning + ")"
	}
	return line
}

// left says how much quota an account has, in the unit of its kind.
func left(a accounts.Account) string {
	switch q := a.Quota; q.Kind {
	case accounts.QuotaWindow:
		if q.Window != nil {
			return fmt.Sprintf("%.0f%% used of the %s", q.Window.UsedPercentage, q.Window.Label)
		}
	case accounts.QuotaCredits:
		if q.Credits != nil {
			return fmt.Sprintf("%.2f %s left of %.2f", q.Credits.Remaining, q.Credits.Currency, q.Credits.Total)
		}
	case accounts.QuotaPlan:
		if p := q.Plan; p != nil {
			if p.RateHeadroom != nil {
				return fmt.Sprintf("%s, %.0f%% rate headroom", p.Name, *p.RateHeadroom*100)
			}
			return p.Name
		}
	}
	return "quota not reported"
}

func (r *runner) health(args []string) int {
	fs, c := r.flags("health")
	pos, code, done := r.parse(fs, args)
	if done {
		return code
	}
	if len(pos) > 0 {
		return r.usageErr("health takes no arguments, got %q", pos[0])
	}
	reg, err := r.registry(c)
	if err != nil {
		return r.fail("%v", err)
	}
	cx, cancel := ctx()
	defer cancel()
	if err := reg.Health(cx); err != nil {
		return r.fail("%v", err)
	}
	if !c.quiet {
		fmt.Fprintln(r.out, "ok")
	}
	return ExitOK
}
