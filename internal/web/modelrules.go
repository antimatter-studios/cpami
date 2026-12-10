package web

import "net/http"

// GET /api/model-rules is read-only: the models the gateway excludes per
// provider, so a page can say what a provider will not serve.
func (w *Web) modelRules(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		methodNotAllowed(rw, "GET, HEAD")
		return
	}
	out, err := w.reg.ModelRules(r.Context())
	if err != nil {
		writeJSON(rw, http.StatusBadGateway, map[string]string{"error": safeText(err)})
		return
	}
	writeJSON(rw, http.StatusOK, out)
}
