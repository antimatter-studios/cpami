package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"strings"

	"cpami/internal/config"
)

// configCmd is `cpami config path|list|get|set|unset`: the local config file,
// not the effective settings. get and list show what the file holds, so a value
// the environment overrides still reads as the file has it.
func (r *runner) configCmd(args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return r.offer("config needs a subcommand:", configCommands)
	}
	sub := args[0]
	switch sub {
	case "path", "list", "get", "set", "unset":
	default:
		return r.offer(fmt.Sprintf("%q is not a config subcommand. Use one of:", sub), configCommands)
	}

	fs := flag.NewFlagSet("cpami config "+sub, flag.ContinueOnError)
	fs.SetOutput(r.err)
	flagPath := fs.String("config-file", "", "config file (default $CPAMI_CONFIG_FILE, else the user's cpami/config.json)")
	fs.StringVar(flagPath, "c", "", "short for --config-file") // the global help lists -c
	var reveal bool
	if sub == "list" {
		fs.BoolVar(&reveal, "reveal", false, "show secret values whole instead of masked")
	}
	pos, code, done := r.parse(fs, args[1:])
	if done {
		return code
	}

	// get or set with no key: the config is a fixed set of keys, not a free-form
	// list, so show every one of them, set or not, with the secret masked.
	if (sub == "get" || sub == "set") && len(pos) == 0 {
		return r.configShow(*flagPath)
	}

	if sub == "unset" && len(pos) == 0 {
		return r.offer("config unset needs a key:", configKeys())
	}
	// set KEY with no value: say what the key is for and what it holds now.
	if sub == "set" && len(pos) == 1 {
		key, ok := config.Lookup(pos[0])
		if !ok {
			return r.configArgErr(&config.UnknownKeyError{Name: pos[0]})
		}
		f, err := config.Load(config.ResolvePath(*flagPath, r.getenv, r.goos))
		if err != nil {
			return r.fail("%v", err)
		}
		current, set := f.Get(key.Name)
		return r.offerValue(key, current, set)
	}

	want := map[string]int{"path": 0, "list": 0, "get": 1, "set": 2, "unset": 1}[sub]
	if len(pos) != want {
		return r.usageErr("config %s takes %d argument(s), got %d", sub, want, len(pos))
	}
	// Check the key (and the value) before touching the file, so a typo is a
	// usage error even when the file is also broken.
	if sub == "set" {
		if err := config.Validate(pos[0], pos[1]); err != nil {
			return r.configArgErr(err)
		}
	} else if sub == "get" || sub == "unset" {
		if _, ok := config.Lookup(pos[0]); !ok {
			return r.configArgErr(&config.UnknownKeyError{Name: pos[0]})
		}
	}

	path := config.ResolvePath(*flagPath, r.getenv, r.goos)
	if path == "" {
		return r.fail("no config path: set CPAMI_CONFIG_FILE, XDG_CONFIG_HOME or HOME (USERPROFILE on Windows)")
	}
	if sub == "path" {
		fmt.Fprintln(r.out, path) // whether or not the file exists
		return ExitOK
	}

	f, err := config.Load(path)
	if err != nil {
		return r.fail("%v", err)
	}
	switch sub {
	case "list":
		enc := json.NewEncoder(r.out)
		enc.SetIndent("", " ")
		if err := enc.Encode(f.List(reveal)); err != nil {
			return r.fail("%v", err)
		}
	case "get":
		v, ok := f.Get(pos[0])
		if !ok {
			fmt.Fprintf(r.err, "unset: %s\n", pos[0])
			return ExitFail
		}
		// A secret is masked here too: `config list --reveal` is the one way to
		// print it whole, so reading one key back cannot leak it by accident.
		if k, ok := config.Lookup(pos[0]); ok && k.Secret && !reveal {
			v = config.Mask(v)
		}
		fmt.Fprintln(r.out, v)
	case "set":
		if err := f.Set(pos[0], pos[1]); err != nil {
			return r.configArgErr(err)
		}
		if err := f.Save(); err != nil {
			return r.fail("%v", err)
		}
	case "unset":
		if !f.Unset(pos[0]) {
			return ExitOK // already absent: nothing to write
		}
		if err := f.Save(); err != nil {
			return r.fail("%v", err)
		}
	}
	return ExitOK
}

// configShow prints the file's path and every key it can hold: the value, the
// default when the file does not set it, or "(not set)", then what the key is
// for and the environment variable that overrides it. The management key is
// masked; `config list --reveal` is still the only way to print it.
func (r *runner) configShow(flagPath string) int {
	path := config.ResolvePath(flagPath, r.getenv, r.goos)
	if path == "" {
		return r.fail("no config path: set CPAMI_CONFIG_FILE, XDG_CONFIG_HOME or HOME (USERPROFILE on Windows)")
	}
	f, err := config.Load(path)
	if err != nil {
		return r.fail("%v", err)
	}
	settings := f.Show()
	width := 0
	for _, s := range settings {
		width = max(width, len(s.Key.Name))
	}
	on := r.styled(r.out)
	fmt.Fprintf(r.out, "%s\n\n", paint(on, styleHeading, "config file: "+path))
	for _, s := range settings {
		// The padding is computed on the plain text and the style wraps it, so
		// the escapes never count towards the column width.
		name := paint(on, styleKey, fmt.Sprintf("%-*s", width, s.Key.Name))
		blank := fmt.Sprintf("%-*s", width, "")
		var value string
		switch {
		case s.Set:
			value = paint(on, styleSet, s.Value)
		case s.Key.Default != "":
			value = paint(on, styleDim, s.Key.Default+" (default)")
		default:
			value = paint(on, styleUnset, "(not set)")
		}
		fmt.Fprintf(r.out, "  %s  %s\n", name, value)
		fmt.Fprintf(r.out, "  %s  %s\n", blank, paint(on, styleDim, s.Key.Description))
		if r.getenv(s.Key.Env) != "" {
			fmt.Fprintf(r.out, "  %s  %s\n", blank, paint(on, styleDim, s.Key.Env+" is set and overrides this"))
		}
	}
	fmt.Fprintf(r.out, "\nset one:   cpami config set <key> <value>\nread one:  cpami config get <key>\n")
	return ExitOK
}

// configArgErr reports a key or value the config does not accept: a usage error
// that names the key, never the value. An unknown key is answered with the keys
// there are.
func (r *runner) configArgErr(err error) int {
	var uk *config.UnknownKeyError
	var ve *config.ValueError
	if errors.As(err, &uk) {
		why := fmt.Sprintf("%q is not a config key. Use one of:", uk.Name)
		if now, ok := config.Renamed(uk.Name); ok {
			why = fmt.Sprintf("config key %q is now %q. The keys are:", uk.Name, now)
		}
		return r.offer(why, configKeys())
	}
	if errors.As(err, &ve) {
		fmt.Fprintf(r.err, "cpami: %v\n", err)
		return ExitUsage
	}
	return r.fail("%v", err)
}
