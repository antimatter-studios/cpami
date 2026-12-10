package web

import "net/http"

// GET /api/version is the gateway's version and the newest release, both reads:
// the version from the gateway's own headers, the latest from its route.
func (w *Web) version(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		methodNotAllowed(rw, "GET, HEAD")
		return
	}
	v, err := w.reg.Version(r.Context())
	if err != nil {
		writeJSON(rw, http.StatusBadGateway, map[string]string{"error": safeText(err)})
		return
	}
	writeJSON(rw, http.StatusOK, v)
}
