package web

import (
	"errors"
	"net/http"

	"cpami/internal/accounts"
)

// The OpenScale sign-in endpoints. Live lane use needs a device token the owner
// approves in a browser once; the page starts that here and polls for the result.
// The token is kept in a file by internal/accounts, and no answer below ever holds
// it, the poll token, or the management key.
//
//	GET    /api/openscale/session          {"state":"none"|"signed-in"}
//	POST   /api/openscale/session          start: {"state":"pending","url","code","expires_at"}
//	DELETE /api/openscale/session          forget the token: {"state":"none"}
//	GET    /api/openscale/session/status   {"state":"none"|"pending"|"signed-in"|"expired"|"error","error"}
//
// POST and DELETE are writes, so the gate asks them for the management key even
// from the loopback interface; the two GETs are reads and follow the usual rule.
func (w *Web) openScaleSession(rw http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		st := w.signin.SessionState()
		writeJSON(rw, http.StatusOK, st)
	case http.MethodPost:
		info, err := w.signin.Start(r.Context())
		switch {
		case errors.Is(err, accounts.ErrLoginPending):
			if info.URL == "" { // another start is still asking OpenScale for its code
				writeJSON(rw, http.StatusConflict, map[string]string{"state": accounts.LoginPending, "error": safeText(err)})
				return
			}
			writeJSON(rw, http.StatusConflict, info) // the same link and code, so the page can show them again
		case errors.Is(err, accounts.ErrNoSessionFile):
			writeJSON(rw, http.StatusInternalServerError, map[string]string{"error": safeText(err)})
		case err != nil:
			writeJSON(rw, http.StatusBadGateway, map[string]string{"error": safeText(err)})
		default:
			writeJSON(rw, http.StatusOK, info)
		}
	case http.MethodDelete:
		if err := w.signin.Forget(); err != nil {
			writeJSON(rw, http.StatusInternalServerError, map[string]string{"error": safeText(err)})
			return
		}
		writeJSON(rw, http.StatusOK, accounts.LoginStatus{State: accounts.LoginNone})
	default:
		rw.Header().Set("Allow", "GET, HEAD, POST, DELETE")
		writeJSON(rw, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}
}

func (w *Web) openScaleStatus(rw http.ResponseWriter, r *http.Request) {
	if !readOnly(r.Method) {
		rw.Header().Set("Allow", "GET, HEAD")
		writeJSON(rw, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	rw.Header().Set("Cache-Control", "no-store") // the page polls it
	writeJSON(rw, http.StatusOK, w.signin.Status())
}
