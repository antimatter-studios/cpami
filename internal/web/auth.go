package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"cpami/internal/accounts"
	"cpami/internal/reauth"
)

// The auth handlers are thin: they pass the browser's request to
// internal/reauth, which asks the gateway. CPAMI keeps no session and no token;
// the gateway owns the login and writes the credential.
//
//	GET    /api/auth/start?provider=claude|codex
//	GET    /api/auth/status?state=<state>
//	POST   /api/auth/callback   {"provider","state","code","redirect_url"}
//	DELETE /api/auth/session?state=<state>
func (w *Web) authStart(rw http.ResponseWriter, r *http.Request) {
	provider := r.URL.Query().Get("provider")
	s, err := w.auth.Start(r.Context(), provider)
	if err != nil {
		writeAuthError(rw, err)
		return
	}
	writeJSON(rw, http.StatusOK, map[string]string{
		"provider": provider,
		"url":      s.URL,
		"state":    s.State,
	})
}

func (w *Web) authStatus(rw http.ResponseWriter, r *http.Request) {
	state := r.URL.Query().Get("state")
	if state == "" {
		writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "state is required"})
		return
	}
	s, err := w.auth.Status(r.Context(), state)
	if err != nil {
		writeAuthError(rw, err)
		return
	}
	writeJSON(rw, http.StatusOK, map[string]string{
		"status": sessionStatus(s.Status),
		"error":  accounts.RedactText(s.Error),
	})
}

func (w *Web) authCallback(rw http.ResponseWriter, r *http.Request) {
	var body struct {
		Provider    string `json:"provider"`
		State       string `json:"state"`
		Code        string `json:"code"`
		RedirectURL string `json:"redirect_url"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil {
		writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	if body.State == "" || body.Code == "" {
		writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "state and code are required"})
		return
	}
	if err := w.auth.Submit(r.Context(), body.Provider, body.State, body.Code, body.RedirectURL); err != nil {
		writeAuthError(rw, err)
		return
	}
	writeJSON(rw, http.StatusOK, map[string]string{"status": "ok"})
}

func (w *Web) authCancel(rw http.ResponseWriter, r *http.Request) {
	state := r.URL.Query().Get("state")
	if state == "" {
		writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "state is required"})
		return
	}
	if err := w.auth.Cancel(r.Context(), state); err != nil {
		writeAuthError(rw, err)
		return
	}
	writeJSON(rw, http.StatusOK, map[string]string{"status": "ok"})
}

// sessionStatus is the word the page polls: the gateway says "wait", the page
// says "pending", and both mean the same thing.
func sessionStatus(s reauth.Status) string {
	switch s {
	case reauth.Pending:
		return "pending"
	case reauth.Done:
		return "done"
	}
	return "failed"
}

// writeAuthError maps a reauth failure to a status the page can act on. The
// gateway's message is passed through; the key never is.
func writeAuthError(rw http.ResponseWriter, err error) {
	status := http.StatusBadGateway
	switch {
	case errors.Is(err, reauth.ErrUnknownProvider):
		status = http.StatusBadRequest
	case errors.Is(err, reauth.ErrNoCallback):
		status = http.StatusNotImplemented
	}
	writeJSON(rw, status, map[string]string{"error": safeText(err)})
}
