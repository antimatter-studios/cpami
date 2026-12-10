package web

import (
	"encoding/json"
	"io"
	"net/http"
)

// /api/routing is the gateway's dispatch strategy: one field, read and written
// with the same management key, never a free-form config edit.
//
//	GET   /api/routing                 -> {"strategy":"fill-first","allowed":[…]}
//	PATCH /api/routing {"strategy":…}   -> the same, after the write
func (w *Web) routing(rw http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		out, err := w.reg.Routing(r.Context())
		if err != nil {
			writeJSON(rw, http.StatusBadGateway, map[string]string{"error": safeText(err)})
			return
		}
		writeJSON(rw, http.StatusOK, out)
	case http.MethodPatch:
		var body struct {
			Strategy string `json:"strategy"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&body); err != nil || body.Strategy == "" {
			writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "a strategy is required"})
			return
		}
		out, err := w.reg.SetRouting(r.Context(), body.Strategy)
		if err != nil {
			writeJSON(rw, http.StatusBadGateway, map[string]string{"error": safeText(err)})
			return
		}
		writeJSON(rw, http.StatusOK, out)
	default:
		methodNotAllowed(rw, "GET, HEAD, PATCH")
	}
}
