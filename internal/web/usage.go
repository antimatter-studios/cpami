package web

import (
	"net/http"
	"sort"

	"cpami/internal/accounts"
)

// GET /api/usage is the per-key usage the page draws, joined to the accounts.
// Every account appears, ready ones and empty ones alike, and "reported" says
// whether the gateway answered at all: an empty list of keys and a gateway
// without the plugin must not read the same to a consumer.
//
//	{"as_of":"…","reported":true,"accounts":[{"id":"claude:…","requests":145,
//	  "tokens":142100,"keys":[{"key":"jonmc","machine":"jonmc","requests":145,
//	  "input_tokens":1,"output_tokens":2,"hourly":[0,0,…]}]}]}
func (w *Web) usage(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		methodNotAllowed(rw, "GET, HEAD")
		return
	}
	snap, err := w.reg.List(r.Context())
	if err != nil {
		writeJSON(rw, http.StatusBadGateway, map[string]string{"error": safeText(err)})
		return
	}
	type accountUsage struct {
		ID       string              `json:"id"`
		Requests int64               `json:"requests"`
		Tokens   int64               `json:"tokens"`
		LastUsed string              `json:"last_used,omitempty"`
		Keys     []accounts.KeyUsage `json:"keys"`
	}
	out := struct {
		AsOf     string         `json:"as_of"`
		Reported bool           `json:"reported"`
		Accounts []accountUsage `json:"accounts"`
	}{AsOf: snap.AsOf.UTC().Format("2006-01-02T15:04:05Z")}
	if byHandle, errUsage := w.reg.KeyUsage(r.Context()); errUsage == nil {
		out.Reported = true
		joined := accounts.JoinUsage(snap, byHandle)
		for _, a := range snap.Accounts {
			entry := accountUsage{ID: a.ID, Keys: []accounts.KeyUsage{}}
			if keys, ok := joined[a.ID]; ok {
				entry.Requests = keys.Requests
				entry.Tokens = keys.Tokens
				entry.LastUsed = keys.LastUsed
				if keys.Keys != nil {
					entry.Keys = keys.Keys
				}
			}
			out.Accounts = append(out.Accounts, entry)
		}
	} else {
		for _, a := range snap.Accounts {
			out.Accounts = append(out.Accounts, accountUsage{ID: a.ID, Keys: []accounts.KeyUsage{}})
		}
	}
	// The same ranking the page uses, so a consumer and the page see one order.
	sort.SliceStable(out.Accounts, func(i, j int) bool {
		if out.Accounts[i].Requests != out.Accounts[j].Requests {
			return out.Accounts[i].Requests > out.Accounts[j].Requests
		}
		return out.Accounts[i].ID < out.Accounts[j].ID
	})
	writeJSON(rw, http.StatusOK, out)
}
