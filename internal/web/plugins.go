package web

import "net/http"

// GET /api/plugins is read-only: whether plugins are enabled, the ones
// installed, and how many the store offers. CPAMI never changes a plugin.
func (w *Web) plugins(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		methodNotAllowed(rw, "GET, HEAD")
		return
	}
	out, err := w.reg.Plugins(r.Context())
	if err != nil {
		writeJSON(rw, http.StatusBadGateway, map[string]string{"error": safeText(err)})
		return
	}
	writeJSON(rw, http.StatusOK, out)
}
