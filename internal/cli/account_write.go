package cli

import (
	"context"
	"errors"

	"cpami/internal/accounts"
)

// The writes on one account: `account disable|enable|refresh|delete <id>`. Each
// is one call on accounts.Registry, the same call the HTTP routes make, so the
// CLI has no second path to the gateway. It reaches the gateway the way next
// does: the configured gateway URL and the one management key.
//
// Exit codes: 0 done, 1 the write failed (unknown id, an API-key account, a
// gateway that refused or could not be asked), 2 a usage error, which includes a
// delete without a --confirm that equals the id.

// accountWrite is the shared shape of the four verbs: read the flags, take
// exactly one id, check what must be checked before any request, then call do.
func (r *runner) accountWrite(verb string, args []string, do func(cx context.Context, reg *accounts.Registry, c *common, id string) error) int {
	fs, c := r.flags("account " + verb)
	var confirm *string
	if verb == "delete" {
		confirm = fs.String("confirm", "", "the account id again, exactly; delete removes the credential file")
	}
	pos, code, done := r.parse(fs, args)
	if done {
		return code
	}
	if len(pos) == 0 {
		return r.offerAccounts("account "+verb+" needs an account id", c)
	}
	if len(pos) != 1 {
		return r.usageErr("account %s takes one account id, got %d", verb, len(pos))
	}
	id := pos[0]
	// The confirmation is checked first and costs no request, so a script that
	// forgot it never reaches the gateway. A repeated --confirm keeps its last
	// value, as the flag package does for every string flag.
	if confirm != nil && *confirm != id {
		return r.usageErr("account delete removes the credential file: confirm it with --confirm %s, exactly", id)
	}
	reg, err := r.registry(c)
	if err != nil {
		return r.fail("%v", err)
	}
	cx, cancel := ctx()
	defer cancel()
	if err := do(cx, reg, c, id); err != nil {
		return r.fail("%s", writeFailure(err, id))
	}
	return ExitOK
}

func (r *runner) accountDisable(args []string, disabled bool) int {
	verb := "enable"
	if disabled {
		verb = "disable"
	}
	return r.accountWrite(verb, args, func(cx context.Context, reg *accounts.Registry, c *common, id string) error {
		a, err := reg.SetDisabled(cx, id, disabled)
		if err != nil {
			return err
		}
		r.emit(c, a)
		return nil
	})
}

// accountRefresh prints {"status":"ok"}: the token is the gateway's, and the
// answer says only that the gateway took the request.
func (r *runner) accountRefresh(args []string) int {
	return r.accountWrite("refresh", args, func(cx context.Context, reg *accounts.Registry, c *common, id string) error {
		if _, err := reg.Refresh(cx, id); err != nil {
			return err
		}
		r.emit(c, map[string]string{"status": "ok"})
		return nil
	})
}

func (r *runner) accountDelete(args []string) int {
	return r.accountWrite("delete", args, func(cx context.Context, reg *accounts.Registry, c *common, id string) error {
		if err := reg.Delete(cx, id); err != nil {
			return err
		}
		r.emit(c, map[string]any{"id": id, "deleted": true})
		return nil
	})
}

// writeFailure is the text for stderr when a write fails: the same words the HTTP
// routes give. The gateway's own short message passes through (the registry has
// already taken the key out of it); nothing else from an error is printed, since
// a lower-level error can hold a URL.
func writeFailure(err error, id string) string {
	var gw *accounts.GatewayError
	switch {
	case errors.Is(err, accounts.ErrUnknownAccount):
		return "unknown account \"" + id + "\""
	case errors.Is(err, accounts.ErrNotFileBacked), errors.Is(err, accounts.ErrAmbiguous), errors.Is(err, accounts.ErrNoRoute):
		return err.Error()
	case errors.As(err, &gw):
		return gw.Message
	}
	return "the gateway could not be asked"
}
