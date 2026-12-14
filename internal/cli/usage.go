package cli

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"cpami/internal/accounts"
)

// usageCmd is `cpami usage`: the requests the gateway's usage plugin counted,
// per client key and per account. JSON is the default, like every command but
// next, so a script reads the same fields the dashboard and /api/usage carry.
func (r *runner) usageCmd(args []string) int {
	fs, c := r.flags("usage")
	account := fs.String("account", "", "only this account id")
	machine := fs.String("machine", "", "only this client key's machine name")
	lines := fs.Bool("lines", false, "one line per key instead of JSON")
	pos, code, done := r.parse(fs, args)
	if done {
		return code
	}
	if len(pos) > 0 {
		return r.usageErr("usage takes no arguments, got %q", pos[0])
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
	byHandle, errUsage := reg.KeyUsage(cx)
	reported := errUsage == nil
	if errUsage != nil {
		byHandle = map[string]accounts.AccountKeys{}
	}
	joined := accounts.JoinUsage(snap, byHandle)

	type keyLine struct {
		Machine  string  `json:"machine"`
		Key      string  `json:"key"`
		Requests int64   `json:"requests"`
		Failed   int64   `json:"failed"`
		Input    int64   `json:"input_tokens"`
		Output   int64   `json:"output_tokens"`
		LastUsed string  `json:"last_used,omitempty"`
		Hourly   []int64 `json:"hourly,omitempty"`
	}
	type accountLine struct {
		ID       string    `json:"id"`
		Requests int64     `json:"requests"`
		Tokens   int64     `json:"tokens"`
		LastUsed string    `json:"last_used,omitempty"`
		Keys     []keyLine `json:"keys"`
	}
	out := struct {
		AsOf     string        `json:"as_of"`
		Reported bool          `json:"reported"`
		Accounts []accountLine `json:"accounts"`
	}{
		AsOf:     snap.AsOf.UTC().Format(time.RFC3339),
		Reported: reported,
		Accounts: []accountLine{},
	}
	for _, a := range snap.Accounts {
		if *account != "" && a.ID != *account {
			continue
		}
		entry := accountLine{ID: a.ID, Keys: []keyLine{}}
		if keys, ok := joined[a.ID]; ok {
			entry.Requests, entry.Tokens, entry.LastUsed = keys.Requests, keys.Tokens, keys.LastUsed
			for _, k := range keys.Keys {
				if *machine != "" && k.Machine != *machine {
					continue
				}
				entry.Keys = append(entry.Keys, keyLine{
					Machine: k.Machine, Key: k.Key, Requests: k.Requests, Failed: k.Failed,
					Input: k.Input, Output: k.Output, LastUsed: k.LastUsed, Hourly: k.Hourly,
				})
			}
		}
		if *machine != "" && len(entry.Keys) == 0 {
			continue
		}
		out.Accounts = append(out.Accounts, entry)
	}
	// Most traffic first, then the typed id, so two reads of the same numbers
	// print the same order.
	sort.SliceStable(out.Accounts, func(i, j int) bool {
		if out.Accounts[i].Requests != out.Accounts[j].Requests {
			return out.Accounts[i].Requests > out.Accounts[j].Requests
		}
		return out.Accounts[i].ID < out.Accounts[j].ID
	})
	if len(out.Accounts) == 0 {
		if *account != "" || *machine != "" {
			return r.fail("no account matched that filter")
		}
	}
	if !*lines {
		r.emit(c, out)
		return ExitOK
	}
	if c.quiet {
		return ExitOK
	}
	for _, a := range out.Accounts {
		if len(a.Keys) == 0 {
			fmt.Fprintf(r.out, "%s\t-\t%s\t-\t-\n", a.ID, "no traffic in the window")
			continue
		}
		for _, k := range a.Keys {
			fmt.Fprintf(r.out, "%s\t%s\t%d\t%s\t%s\n", a.ID, k.Machine, k.Requests, humanTokens(k.Input+k.Output), stampOrDash(k.LastUsed))
		}
	}
	return ExitOK
}

// humanTokens keeps a token count short in a terminal, where the exact figure is
// in the JSON: a table of nine-digit numbers is not more readable.
func humanTokens(n int64) string {
	switch {
	case n >= 1000000000:
		return fmt.Sprintf("%.1fB", float64(n)/1e9)
	case n >= 1000000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// stampOrDash formats a timestamp the way the page does, in UTC, and a dash when
// there is none.
func stampOrDash(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "-"
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.UTC().Format("2006-01-02 15:04:05")
	}
	return v
}
