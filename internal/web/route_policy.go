package web

import (
	"encoding/json"
	"io"
	"net/http"

	"cpami/internal/accounts"
)

// /api/policy reads or replaces the local routing policy that cpami next uses.
// It is a JSON file beside the config; this route is the dashboard's view and
// validated write surface, not a gateway config editor.
//
//	GET   /api/policy              -> the effective policy
//	PUT   /api/policy {"version":1,...} -> the saved policy, after validation
func (w *Web) routePolicy(rw http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		p, err := accounts.LoadRoutePolicy(accounts.PolicyPath("", "", w.getenv, w.goos))
		if err != nil {
			writeJSON(rw, http.StatusBadGateway, map[string]string{"error": safeText(err)})
			return
		}
		writeJSON(rw, http.StatusOK, p)
	case http.MethodPut:
		var p accounts.RoutePolicy
		dec := json.NewDecoder(io.LimitReader(r.Body, 64<<10))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "invalid routing policy JSON"})
			return
		}
		if err := p.Validate(); err != nil {
			writeJSON(rw, http.StatusBadRequest, map[string]string{"error": safeText(err)})
			return
		}
		path := accounts.PolicyPath("", "", w.getenv, w.goos)
		if err := accounts.SaveRoutePolicy(path, p); err != nil {
			writeJSON(rw, http.StatusBadGateway, map[string]string{"error": safeText(err)})
			return
		}
		writeJSON(rw, http.StatusOK, p)
	default:
		methodNotAllowed(rw, "GET, HEAD, PUT")
	}
}
