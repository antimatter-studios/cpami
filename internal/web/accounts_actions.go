package web

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"cpami/internal/accounts"
)

// The writes on one account. Each is typed, never a passthrough, and each is one
// call on the gateway's management API against a credential file the gateway
// already lists:
//
//	PATCH  /api/accounts/{id}            {"disabled": true|false}   enable or disable
//	POST   /api/accounts/{id}/refresh                               refresh the token
//	DELETE /api/accounts/{id}?confirm={id}                          delete the file
//
// {id} is "provider:subject", so it holds a colon and an address. The segment is
// decoded here and then only compared with the gateway's own list
// (accounts.Registry.SetDisabled and the others do that): no gateway call is
// ever built from it. A success answers with the account as the gateway now
// lists it, so a caller never needs a second request.
//
//	400  the body or the confirmation is wrong; nothing was called
//	403  the request came from another origin
//	404  no such account
//	405  the method does not belong to the path; Allow lists the ones that do
//	415  the body is not JSON
//	501  an API-key account: it lives in the gateway config, which CPAMI never writes
//	502  the gateway refused or could not be asked; the answer carries its short message
//
// Every write needs the management key or a session, even over loopback: the gate
// in ServeHTTP decides that before any handler runs.
func (w *Web) accountRoute(rw http.ResponseWriter, r *http.Request) {
	id, refresh, ok := accountPath(r)
	if !ok {
		writeJSON(rw, http.StatusNotFound, map[string]string{"error": "unknown account"})
		return
	}
	if refresh {
		if r.Method != http.MethodPost {
			methodNotAllowed(rw, "POST")
			return
		}
		w.accountRefresh(rw, r, id)
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		w.account(rw, r, id)
	case http.MethodPatch:
		w.accountDisable(rw, r, id)
	case http.MethodDelete:
		w.accountDelete(rw, r, id)
	default:
		methodNotAllowed(rw, "GET, HEAD, PATCH, DELETE")
	}
}

// accountPath reads the account id out of /api/accounts/{id} and
// /api/accounts/{id}/refresh. It works on the escaped path, so the "/refresh"
// that ends the path is told apart from a slash inside the id, and the id is
// decoded once, here.
func accountPath(r *http.Request) (id string, refresh, ok bool) {
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/api/accounts/")
	if strings.HasSuffix(rest, "/refresh") {
		rest, refresh = strings.TrimSuffix(rest, "/refresh"), true
	}
	id, err := url.PathUnescape(rest)
	return id, refresh, err == nil && id != ""
}

func methodNotAllowed(rw http.ResponseWriter, allow string) {
	rw.Header().Set("Allow", allow)
	writeJSON(rw, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed; use " + allow})
}

func (w *Web) accountDisable(rw http.ResponseWriter, r *http.Request, id string) {
	if !sameOrigin(r) {
		crossOrigin(rw)
		return
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeJSON(rw, http.StatusUnsupportedMediaType, map[string]string{"error": `send a JSON body, {"disabled": true} or {"disabled": false}, with Content-Type: application/json`})
		return
	}
	var body struct {
		Disabled *bool `json:"disabled"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 4<<10))
	dec.DisallowUnknownFields() // the file name is the gateway's to give, never a caller's
	if err := dec.Decode(&body); err != nil || dec.More() || body.Disabled == nil {
		writeJSON(rw, http.StatusBadRequest, map[string]string{"error": `the body must be exactly {"disabled": true} or {"disabled": false}`})
		return
	}
	a, err := w.reg.SetDisabled(r.Context(), id, *body.Disabled)
	if err != nil {
		writeAccountError(rw, err)
		return
	}
	writeJSON(rw, http.StatusOK, a)
}

func (w *Web) accountRefresh(rw http.ResponseWriter, r *http.Request, id string) {
	if !sameOrigin(r) {
		crossOrigin(rw)
		return
	}
	a, err := w.reg.Refresh(r.Context(), id)
	if err != nil {
		writeAccountError(rw, err)
		return
	}
	writeJSON(rw, http.StatusOK, a)
}

// accountDelete refuses unless ?confirm= is the id, exactly. The check comes first
// and calls nothing, so a script that forgot the confirmation costs no gateway
// request. A deleted account has no object left to return, so the answer names it.
func (w *Web) accountDelete(rw http.ResponseWriter, r *http.Request, id string) {
	if !sameOrigin(r) {
		crossOrigin(rw)
		return
	}
	// Exactly one confirm, and it is the id: a repeated parameter is not a
	// confirmation of anything.
	if c := r.URL.Query()["confirm"]; len(c) != 1 || c[0] != id {
		writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "deleting removes the credential file; confirm it with ?confirm=<the account id>, exactly"})
		return
	}
	if err := w.reg.Delete(r.Context(), id); err != nil {
		writeAccountError(rw, err)
		return
	}
	writeJSON(rw, http.StatusOK, map[string]any{"id": id, "deleted": true})
}

// sameOrigin is the cross-site check on a write. The session cookie is
// SameSite=Strict already; this refuses a request a browser marks as coming from
// somewhere else even if a cookie or a key came with it. A browser always sends
// Sec-Fetch-Site; one that does not send it is judged by Origin, which it sends
// on every write. A caller with neither header (curl, an agent) is not a browser
// and is let through: it holds the key, which a page on another origin cannot.
func sameOrigin(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "none":
		return true
	case "":
	default:
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host != "" && u.Host == r.Host
}

func crossOrigin(rw http.ResponseWriter) {
	writeJSON(rw, http.StatusForbidden, map[string]string{"error": "a write must come from this page's own origin"})
}

// writeAccountError maps what a write can fail with to a status the page and an
// agent can act on. The gateway's short message passes through, scrubbed of the
// key by the registry; nothing else from an error is ever written.
func writeAccountError(rw http.ResponseWriter, err error) {
	var gw *accounts.GatewayError
	switch {
	case errors.Is(err, accounts.ErrUnknownAccount):
		writeJSON(rw, http.StatusNotFound, map[string]string{"error": "unknown account"})
	case errors.Is(err, accounts.ErrNotFileBacked):
		writeJSON(rw, http.StatusNotImplemented, map[string]string{"error": safeText(err)})
	case errors.Is(err, accounts.ErrAmbiguous):
		writeJSON(rw, http.StatusConflict, map[string]string{"error": safeText(err)})
	case errors.Is(err, accounts.ErrNoRoute):
		writeJSON(rw, http.StatusBadGateway, map[string]string{"error": safeText(err)})
	case errors.As(err, &gw):
		writeJSON(rw, http.StatusBadGateway, map[string]string{"error": gw.Message})
	default:
		writeJSON(rw, http.StatusBadGateway, map[string]string{"error": "the gateway could not be asked"})
	}
}
