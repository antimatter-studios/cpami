package web

import (
	"bytes"
	"net/http"
	"strings"
	"time"
)

// login turns the management key into a session cookie, once per browser.
//
// CPAMI asks the gateway whether it accepts the key (the same auth-files call the
// account list makes) and sets a cookie holding a token signed with the key (see
// session.go). The key itself is never stored, never logged, and never in the
// cookie; a write from then on carries the cookie instead of the key, and the
// cookie keeps working across a restart.
func (w *Web) login(rw http.ResponseWriter, r *http.Request) {
	switch r.Method {
	// HEAD answers like GET: a proxy or a monitor may probe the form.
	case http.MethodGet, http.MethodHead:
		w.loginPage(rw, http.StatusOK, "")
	case http.MethodPost:
		// A caller cannot use the form as a free request pump: past the budget
		// it waits, and the answer says for how long.
		if ok, wait := w.limit.allow(caller(r)); !ok {
			rw.Header().Set("Retry-After", retryAfter(wait))
			w.loginPage(rw, http.StatusTooManyRequests, "Too many attempts. Wait a moment and try again.")
			return
		}
		if err := r.ParseForm(); err != nil {
			w.loginPage(rw, http.StatusBadRequest, "The form could not be read.")
			return
		}
		key := strings.TrimSpace(r.FormValue("key"))
		switch code := w.gate.checkKey(r, w.reg, key); code {
		case http.StatusOK:
			http.SetCookie(rw, &http.Cookie{
				Name:     sessionCookie,
				Value:    issueSession(w.reg.GatewayKey, time.Now(), sessionTTL),
				Path:     "/",
				MaxAge:   int(sessionTTL / time.Second),
				HttpOnly: true,
				Secure:   w.secureCookies || r.TLS != nil,
				SameSite: http.SameSiteStrictMode,
			})
			http.Redirect(rw, r, w.base+"/", http.StatusSeeOther)
		case http.StatusServiceUnavailable:
			w.loginPage(rw, http.StatusServiceUnavailable, "The gateway could not be reached.")
		default:
			w.loginPage(rw, http.StatusUnauthorized, "That is not the management key.")
		}
	default:
		rw.Header().Set("Allow", "GET, POST")
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// logout clears the session cookie. The token is stateless, so a copy of it that
// was kept elsewhere stays valid until it expires.
func (w *Web) logout(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		rw.Header().Set("Allow", "POST")
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	http.SetCookie(rw, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   w.secureCookies || r.TLS != nil,
		SameSite: http.SameSiteStrictMode,
	})
	http.Redirect(rw, r, w.base+"/login", http.StatusSeeOther)
}

// loginPage renders the form, or the plain 401 for a caller that is not a browser.
func (w *Web) loginPage(rw http.ResponseWriter, status int, message string) {
	var body bytes.Buffer
	if err := w.tpl.ExecuteTemplate(&body, "login.html", struct{ Error string }{message}); err != nil {
		http.Error(rw, "unauthorized", http.StatusUnauthorized)
		return
	}
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	rw.Header().Set("Cache-Control", "no-store")
	rw.WriteHeader(status)
	_, _ = body.WriteTo(rw)
}

// unauthorized answers a request the gate refused. A browser asking for the page
// gets the form; every other caller gets the plain 401 it expects.
func (w *Web) unauthorized(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("WWW-Authenticate", `Bearer realm="cpami"`)
	if (r.URL.Path == "/" || r.URL.Path == "/dashboard" || r.URL.Path == "/accounts") && strings.Contains(r.Header.Get("Accept"), "text/html") {
		w.loginPage(rw, http.StatusUnauthorized, "")
		return
	}
	http.Error(rw, "unauthorized", http.StatusUnauthorized)
}
