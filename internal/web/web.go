// Package web is CPAMI's HTTP surface: a small HTML view for people and a JSON
// API for agents. Both render the same accounts.Snapshot, so the two never drift.
//
// Every path except /healthz needs "Authorization: Bearer <key>", where key is
// the one management key CPAMI is configured with. There is no second token. A
// read from the loopback interface is exempt, so the browser on the same machine
// (and the screenshot history) needs no key; the exemption is decided from
// RemoteAddr, never from a header, it is limited to GET and HEAD, and it does not
// apply behind a proxy, because RemoteAddr is then the proxy's address. See gate.
package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"cpami/internal/accounts"
	"cpami/internal/reauth"
)

//go:embed templates/*.html
var files embed.FS

// Web serves the account list, one account, and the recommendation.
type Web struct {
	reg    *accounts.Registry
	tpl    *template.Template
	gate   gate
	auth   *reauth.Client
	signin *accounts.Login // the OpenScale device sign-in; see openscale.go

	// limit is the per-caller budget on the login form; see ratelimit.go.
	limit *limiter

	// secureCookies marks the session cookie Secure even when the request arrived
	// over plain HTTP, because a TLS proxy in front of CPAMI terminates the TLS
	// and this process only ever sees http.
	secureCookies bool

	// base is the path CPAMI is mounted under, without a trailing slash: "" at
	// the root, "/dashboard" when a proxy sends /dashboard/... to it. Every
	// route is written once, unprefixed, and the pages carry the prefix back, so
	// a mount needs no rewrite at the proxy and no second copy of each route.
	base string

	// getenv and goos locate the routing policy file the same way the CLI does.
	getenv func(string) string
	goos   string
}

// SecureCookies marks the session cookie Secure regardless of the transport. A
// deployment behind a TLS proxy sets it; a plain-HTTP server leaves it off,
// because a browser drops a Secure cookie it received over http.
func (w *Web) SecureCookies(on bool) { w.secureCookies = on }

// BasePath mounts the dashboard under a path, such as /dashboard. It takes the
// value with or without a trailing slash and an empty value is the root.
func (w *Web) BasePath(path string) {
	w.base = "/" + strings.Trim(path, "/")
	if w.base == "/" {
		w.base = ""
	}
}

// sessionCookie is the browser's session: a token signed with the management key
// (see session.go), never the key itself, so a cookie that leaks cannot be used
// against the gateway. It is HttpOnly and SameSite=Strict. It holds its own expiry
// and needs no server state, so it survives a restart.
const sessionCookie = "cpami_session"

// gate decides whether a request carries the management key or a session signed
// with it.
//
// A bearer key must equal the one CPAMI is configured with, and the gateway must
// have accepted that key: CPAMI asks it once (GET /v0/management/auth-files, the
// same call Health makes) and then remembers only the SHA-256 of the verified key,
// in memory. A request is accepted when the hash of its key matches. A failed
// check is not remembered, so the next request asks again. A key that is not the
// configured one is refused without any call to the gateway. A session cookie
// needs none of that: it is accepted when its signature and expiry check out.
// Nothing here logs or returns a key.
type gate struct {
	mu       sync.RWMutex
	verified bool
	hash     [sha256.Size]byte

	ask sync.Mutex // one gateway call at a time while the key is unverified
}

// check returns 200 when the request may proceed, 401 when its key is missing,
// wrong or refused by the gateway, and 503 when the gateway could not be asked.
//
// There is no exemption, not even over loopback: a request without the key or a
// session gets the login form and nothing else, so no account list, no quota and
// no signed-out panel is ever sent to an unauthenticated caller. /healthz and
// /login are the two paths this gate does not cover.
func (g *gate) check(r *http.Request, reg *accounts.Registry) int {
	key, ok := bearer(r)
	if !ok {
		// A browser carries the session cookie the login form set, so the page
		// can write without ever holding the key.
		if signedIn(r, reg.GatewayKey) {
			return http.StatusOK
		}
		return http.StatusUnauthorized
	}
	return g.checkKey(r, reg, key)
}

// checkKey is the key path: the key must be the configured one, and the gateway
// must accept it. A success remembers its hash, so the gateway is asked once.
func (g *gate) checkKey(r *http.Request, reg *accounts.Registry, key string) int {
	sum := sha256.Sum256([]byte(key))
	if g.matches(sum) {
		return http.StatusOK
	}

	configured := sha256.Sum256([]byte(reg.GatewayKey))
	if reg.GatewayKey == "" || subtle.ConstantTimeCompare(sum[:], configured[:]) != 1 {
		return http.StatusUnauthorized // not the management key; the gateway is not asked
	}

	g.ask.Lock()
	defer g.ask.Unlock()
	if g.matches(sum) { // another request verified it while this one waited
		return http.StatusOK
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err := reg.Health(ctx); err != nil {
		var he *accounts.HTTPError
		if errors.As(err, &he) && (he.Status == http.StatusUnauthorized || he.Status == http.StatusForbidden) {
			return http.StatusUnauthorized // the gateway does not accept this key
		}
		return http.StatusServiceUnavailable
	}
	g.mu.Lock()
	g.verified, g.hash = true, sum
	g.mu.Unlock()
	return http.StatusOK
}

func (g *gate) matches(sum [sha256.Size]byte) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.verified && subtle.ConstantTimeCompare(sum[:], g.hash[:]) == 1
}

// bearer returns the token of an "Authorization: Bearer <token>" header.
func bearer(r *http.Request) (string, bool) {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	token = strings.TrimSpace(token)
	return token, ok && strings.EqualFold(scheme, "Bearer") && token != ""
}

// readOnly reports whether a method only reads.
func readOnly(method string) bool {
	return method == http.MethodGet || method == http.MethodHead
}

// New builds the handler.
func New(reg *accounts.Registry) *Web {
	w := &Web{
		reg:    reg,
		limit:  newLimiter(loginLimit, loginWindow),
		auth:   &reauth.Client{GatewayURL: reg.GatewayURL, Key: reg.GatewayKey},
		signin: accounts.NewLogin(reg),
		getenv: os.Getenv,
		goos:   runtime.GOOS,
	}
	w.tpl = template.Must(template.New("").Funcs(template.FuncMap{
		// segments turns a percentage into a fixed-width ruler, so a bar
		// compares across rows instead of growing with its container.
		"segments": func(used float64, n int) []bool {
			on := int(math.Round(used / 100 * float64(n)))
			out := make([]bool, n)
			for i := range out {
				out[i] = i < on
			}
			return out
		},
		"lanes": func(total, used int) []bool {
			if total <= 0 {
				total = 2
			}
			out := make([]bool, total)
			for i := range out {
				out[i] = i < used
			}
			return out
		},
		"share": func(part, total float64) float64 {
			if total <= 0 {
				return 0
			}
			return part / total * 100
		},
		"board": newBoard,
		// has tells a joined account from one the plugin did not name: a missing
		// map key indexes to a zero struct, which a template cannot tell from
		// "this account had no traffic".
		// stamp is a timestamp as a person reads it, in UTC, which is the zone
		// every other time on the page is in. An absent or unparsable value is
		// a dash, not "now" and not an empty cell.
		"stamp": func(v string) string {
			if v == "" {
				return "—"
			}
			if t, err := time.Parse(time.RFC3339, v); err == nil {
				return t.UTC().Format("2006-01-02 15:04:05")
			}
			return "—"
		},
		"has": func(m map[string]accounts.AccountKeys, key string) bool {
			_, ok := m[key]
			return ok
		},
		// spark turns one key's hourly counts into a polyline, scaled to the
		// box it is drawn in. An empty series draws nothing, never a flat line
		// at zero, so "no traffic" and "no data" stay different pictures.
		"spark": func(values []int64, width, height float64) string {
			if len(values) == 0 {
				return ""
			}
			var max int64
			for _, v := range values {
				if v > max {
					max = v
				}
			}
			var b strings.Builder
			// A little headroom top and bottom, so a flat series is a line in
			// the middle rather than an edge that reads as a border.
			const pad = 0.08
			for i, v := range values {
				x := 0.0
				if len(values) > 1 {
					x = float64(i) / float64(len(values)-1) * width
				}
				y := height * (1 - pad)
				if max > 0 {
					y = height*(1-pad) - float64(v)/float64(max)*height*(1-2*pad)
				}
				fmt.Fprintf(&b, "%.1f,%.1f ", x, y)
			}
			return strings.TrimSpace(b.String())
		},
		// anchor is a stable fragment id for an account, so a link from
		// the dashboard keeps pointing at the same panel even when the
		// order of the rows changes.
		"anchor": func(id string) string {
			sum := sha256.Sum256([]byte(id))
			return hex.EncodeToString(sum[:4])
		},
		// u prefixes a link or a fetch path with the mount, so a page
		// served under /dashboard sends the browser back under it.
		"u": func(path string) string { return w.base + path },
		"provider": func(id string) string {
			if i := strings.Index(id, ":"); i >= 0 {
				return id[:i]
			}
			return id
		},
		"subject": func(id string) string {
			if i := strings.Index(id, ":"); i >= 0 {
				return id[i+1:]
			}
			return "account"
		},
	}).ParseFS(files, "templates/*.html"))
	return w
}

func (w *Web) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	// Every answer carries them: a page, a JSON body and an error alike.
	setSecurityHeaders(rw.Header())
	// A mount strips its own prefix: the routes below are written once, at the
	// root, and a request that is not under the prefix is not CPAMI's.
	if w.base != "" {
		if r.URL.Path == w.base {
			http.Redirect(rw, r, w.base+"/", http.StatusMovedPermanently)
			return
		}
		if !strings.HasPrefix(r.URL.Path, w.base+"/") {
			http.NotFound(rw, r)
			return
		}
		mounted := r.Clone(r.Context())
		mounted.URL.Path = strings.TrimPrefix(r.URL.Path, w.base)
		r = mounted
	}
	// /login is the one path that turns a key into a session, so it cannot
	// require a session; it verifies the key itself. /healthz stays open so a
	// probe never needs one.
	if r.URL.Path != "/healthz" && r.URL.Path != "/login" {
		switch w.gate.check(r, w.reg) {
		case http.StatusUnauthorized:
			w.unauthorized(rw, r)
			return
		case http.StatusServiceUnavailable:
			http.Error(rw, "cannot verify the management key with the gateway", http.StatusServiceUnavailable)
			return
		}
	}
	switch {
	case r.URL.Path == "/healthz":
		rw.Header().Set("Content-Type", "text/plain")
		_, _ = rw.Write([]byte("ok\n"))
	case r.URL.Path == "/" || r.URL.Path == "/dashboard":
		w.page(rw, r, "dashboard.html")
	case r.URL.Path == "/accounts":
		w.page(rw, r, "accounts.html")
	case r.URL.Path == "/fragment":
		rw.Header().Set("Cache-Control", "no-store") // the page swaps it every 20 seconds
		// Each page names its own region, so a swap replaces what that page
		// shows rather than a shape it does not have.
		name := "fragment"
		if page := r.URL.Query().Get("page"); page != "" {
			name = "fragment-" + page
		}
		w.page(rw, r, name)
	case r.URL.Path == "/api/accounts":
		w.accounts(rw, r)
	case strings.HasPrefix(r.URL.Path, "/api/accounts/"):
		w.accountRoute(rw, r)
	case r.URL.Path == "/api/plugins":
		w.plugins(rw, r)
	case r.URL.Path == "/api/model-rules":
		w.modelRules(rw, r)
	case r.URL.Path == "/api/version":
		w.version(rw, r)
	case r.URL.Path == "/api/settings":
		w.settings(rw, r)
	case r.URL.Path == "/api/routing":
		w.routing(rw, r)
	case r.URL.Path == "/api/policy":
		w.routePolicy(rw, r)
	case r.URL.Path == "/api/usage":
		w.usage(rw, r)
	case r.URL.Path == "/api/pulse":
		w.pulse(rw, r)
	case r.URL.Path == "/api/pick" || r.URL.Path == "/api/next":
		w.next(rw, r)
	case r.URL.Path == "/api/auth/start":
		w.authStart(rw, r)
	case r.URL.Path == "/api/auth/status":
		w.authStatus(rw, r)
	case r.URL.Path == "/api/auth/callback":
		w.authCallback(rw, r)
	case r.URL.Path == "/api/auth/session":
		w.authCancel(rw, r)
	case r.URL.Path == "/api/openscale/session":
		w.openScaleSession(rw, r)
	case r.URL.Path == "/api/openscale/session/status":
		w.openScaleStatus(rw, r)
	case r.URL.Path == "/login":
		w.login(rw, r)
	case r.URL.Path == "/logout":
		w.logout(rw, r)
	default:
		http.NotFound(rw, r)
	}
}

// sortByUsage orders accounts by the requests the plugin counted, most first.
// Equal counts, and accounts with no usage, fall back to the typed id, so the
// order is stable across two renders of the same numbers.
func sortByUsage(as []accounts.Account, usage map[string]accounts.AccountKeys) {
	sort.SliceStable(as, func(i, j int) bool {
		ui, uj := usage[as[i].ID].Requests, usage[as[j].ID].Requests
		if ui != uj {
			return ui > uj
		}
		return as[i].ID < as[j].ID
	})
}

// page renders the whole page, or with name "fragment" only the answer and the
// board, which the page swaps in place every 20 seconds instead of reloading.
func (w *Web) page(rw http.ResponseWriter, r *http.Request, name string) {
	snap, err := w.reg.List(r.Context())
	if err != nil {
		http.Error(rw, safeText(err), http.StatusBadGateway)
		return
	}
	// SignedIn picks the top bar's and the footer's action: "Sign out" with a
	// valid session, "Sign in" without one. It reads the cookie alone, so it is
	// right on every page load, whatever the gate let through, and after a restart.
	// The routing control is on the Accounts page only, and its read must not
	// fail the page: a gateway that does not answer it shows "not reported".
	var routing accounts.Routing
	if name == "accounts.html" || name == "fragment-accounts" {
		routing, _ = w.reg.Routing(r.Context())
	}
	// Per key usage is the usage plugin's answer, joined to this page's accounts.
	// It must never fail the page: a gateway without the plugin shows nothing
	// there, which is the same answer as no traffic.
	// The plugin reports per key against the gateway's credential handle, so the
	// page joins that to the account the handle built. An account whose handle
	// the plugin does not name, or a gateway without the plugin, shows nothing
	// there rather than someone else's numbers.
	usage := map[string]accounts.AccountKeys{}
	if byHandle, errUsage := w.reg.KeyUsage(r.Context()); errUsage == nil {
		usage = accounts.JoinUsage(snap, byHandle)
	}
	// The dashboard ranks by what is being spent, so the accounts in use are the
	// ones a person sees first; an account the plugin has no traffic for keeps
	// the readiness order at the end. The Accounts page keeps that order, since
	// its own copy says ready ones come first.
	if name == "dashboard.html" || name == "fragment-dashboard" {
		sortByUsage(snap.Accounts, usage)
	}
	data := struct {
		Snapshot accounts.Snapshot
		SignedIn bool
		Routing  accounts.Routing
		Base     string
		Usage    map[string]accounts.AccountKeys
	}{Snapshot: snap, SignedIn: signedIn(r, w.reg.GatewayKey), Routing: routing, Base: w.base, Usage: usage}
	var body bytes.Buffer
	if err := w.tpl.ExecuteTemplate(&body, name, data); err != nil {
		http.Error(rw, "the page could not be rendered", http.StatusInternalServerError)
		return
	}
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = body.WriteTo(rw)
}

func (w *Web) accounts(rw http.ResponseWriter, r *http.Request) {
	snap, err := w.reg.List(r.Context())
	if err != nil {
		http.Error(rw, safeText(err), http.StatusBadGateway)
		return
	}
	// The default is every account, unusable and disabled included: an absent
	// account and an account at 0% must not look the same to a caller.
	if v := r.URL.Query().Get("usable"); v != "" {
		want := v == "true" || v == "1"
		filtered := snap.Accounts[:0]
		for _, a := range snap.Accounts {
			if a.Usable == want {
				filtered = append(filtered, a)
			}
		}
		snap.Accounts = filtered
	}
	writeJSON(rw, http.StatusOK, snap)
}

func (w *Web) account(rw http.ResponseWriter, r *http.Request, id string) {
	snap, err := w.reg.List(r.Context())
	if err != nil {
		http.Error(rw, safeText(err), http.StatusBadGateway)
		return
	}
	for _, a := range snap.Accounts {
		if a.ID == id {
			writeJSON(rw, http.StatusOK, a)
			return
		}
	}
	writeJSON(rw, http.StatusNotFound, map[string]string{"error": "unknown account"})
}

// pulse answers how many requests the gateway served over its recent 10-minute
// buckets, for the dashboard's sparkline. It is behind the normal gate and never
// cached, because the page asks again every 5 seconds. A gateway that cannot be
// read answers 502 with the same shape and an "error", so the page keeps the
// last value it drew.
func (w *Web) pulse(rw http.ResponseWriter, r *http.Request) {
	if !readOnly(r.Method) {
		rw.Header().Set("Allow", "GET, HEAD")
		writeJSON(rw, http.StatusMethodNotAllowed, map[string]string{"error": "GET only"})
		return
	}
	// A poll must not outlive the next one, or a slow gateway stacks them up.
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	p := w.reg.Pulse(ctx)
	rw.Header().Set("Cache-Control", "no-store")
	status := http.StatusOK
	if p.Error != "" {
		status = http.StatusBadGateway
	}
	writeJSON(rw, status, p)
}

// next answers which account to use now. It records nothing: the same read, the
// same answer, however often it is asked. ?type= and ?provider= narrow the
// accounts, and ?account=<id> returns that account whatever the ranking says.
// With nothing usable the answer is 409.
func (w *Web) next(rw http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter := accounts.Filter{Type: q.Get("type"), Provider: q.Get("provider")}
	policy, err := accounts.LoadRoutePolicy(accounts.PolicyPath(q.Get("policy"), "", w.getenv, w.goos))
	if err != nil {
		writeJSON(rw, http.StatusBadGateway, map[string]string{"error": safeText(err)})
		return
	}
	opts := accounts.NextOptions{Policy: &policy}
	if q.Get("allow_paid") == "true" || q.Get("allow_paid") == "1" {
		t := true
		opts.AllowPaid = &t
	}
	dec, _, err := w.reg.Decide(r.Context(), filter, q.Get("account"), opts)
	if q.Get("explain") == "true" || q.Get("explain") == "1" {
		if err != nil && !errors.Is(err, accounts.ErrNoAccount) {
			writeJSON(rw, http.StatusBadGateway, map[string]string{"error": safeText(err)})
			return
		}
		status := http.StatusOK
		if errors.Is(err, accounts.ErrNoAccount) {
			status = http.StatusConflict
		}
		writeJSON(rw, status, dec)
		return
	}
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, accounts.ErrNoAccount) {
			status = http.StatusConflict
		}
		writeJSON(rw, status, map[string]string{"error": safeText(err)})
		return
	}
	writeJSON(rw, http.StatusOK, *dec.Selected)
}

// writeJSON is the one place CPAMI writes JSON. Every value passed here is a typed
// CPAMI value (an Account, a Snapshot, a fixed map of words), never a gateway
// answer: a handler decodes the gateway into typed structs first, and a gateway
// sentence goes through accounts.RedactText first. As the last line of defence the
// encoded bytes are read back, and a value under a secret key name (api-key,
// token, any name ending -key, ...) stops the response: it is not sent, and the
// caller gets a fixed 500. A handler never echoes a request body either; the
// tests plant a key in each and read the answer for it.
func writeJSON(rw http.ResponseWriter, status int, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", " ")
	if err := enc.Encode(v); err != nil || holdsSecret(buf.Bytes()) {
		buf.Reset()
		status = http.StatusInternalServerError
		buf.WriteString("{\n \"error\": \"the answer was withheld: it held a secret\"\n}\n")
	}
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	_, _ = buf.WriteTo(rw)
}

// holdsSecret reads encoded JSON back and asks accounts.HoldsSecret. JSON that
// cannot be read back is refused too.
func holdsSecret(b []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return true
	}
	return accounts.HoldsSecret(v)
}

// safeText is an error in words that is safe to write: a gateway sentence, or a
// transport message, with every secret taken out.
func safeText(err error) string { return accounts.RedactText(err.Error()) }

// newBoard is the page's view helper, the one template func the board needs
// beyond the formatting above. Every method measures from the snapshot's as_of
// rather than the wall clock, so "back in 18 h" agrees with the "as of" printed
// beside it, and a value that is not a time ("top-up required") is reported as
// such instead of guessed at.
func newBoard(asOf time.Time) boardView { return boardView{now: asOf} }

type boardView struct{ now time.Time }

// share is one bar of a distribution: a label, its value and its percentage.
type share struct {
	Label string
	Value float64
	Pct   float64
}

func (b boardView) at(v any) (time.Time, bool) {
	switch t := v.(type) {
	case time.Time:
		return t, !t.IsZero()
	case string:
		p, err := time.Parse(time.RFC3339, t)
		return p, err == nil
	}
	return time.Time{}, false
}

// IsTime reports whether v is a timestamp rather than a reason.
func (b boardView) IsTime(v any) bool { _, ok := b.at(v); return ok }

// Future reports whether v is a timestamp after as_of.
func (b boardView) Future(v any) bool { t, ok := b.at(v); return ok && t.After(b.now) }

// Rel says how far v is from as_of: "in 17 h 59 min" or "13 h 39 min ago".
func (b boardView) Rel(v any) string {
	t, ok := b.at(v)
	if !ok {
		return ""
	}
	d := t.Sub(b.now)
	switch {
	case d >= time.Minute:
		return "in " + span(d)
	case d > 0:
		return "in under a minute"
	case d > -time.Minute:
		return "just now"
	}
	return span(-d) + " ago"
}

// When says when a time is, in words and on the clock: "in 1 h 24 min
// (Wed 16 Dec, 11:59Z)". A moment already past reads as the distance only.
// The raw RFC3339 stays on the element's title, never in its sentence.
func (b boardView) When(v any) string {
	t, ok := b.at(v)
	if !ok {
		return ""
	}
	if t.After(b.now) {
		return fmt.Sprintf("%s (%s, %s)", b.Rel(v), b.Day(v), b.Clock(v))
	}
	return b.Rel(v)
}

func span(d time.Duration) string {
	h := int(d.Hours())
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 72*time.Hour:
		return fmt.Sprintf("%d h %d min", h, int(d.Minutes())%60)
	}
	return fmt.Sprintf("%d days %d h", h/24, h%24)
}

// Clock is the time of day a person reads at a glance: "07:38Z".
func (b boardView) Clock(v any) string {
	if t, ok := b.at(v); ok {
		return t.UTC().Format("15:04Z")
	}
	return ""
}

// Day names the day of v: "Thu 10 Dec".
func (b boardView) Day(v any) string {
	if t, ok := b.at(v); ok {
		return t.UTC().Format("Mon 2 Jan")
	}
	return ""
}

// Pct is part of total as a percentage, held to 0..100 so a bar never spills.
func (b boardView) Pct(part, total any) float64 {
	t := num(total)
	if t <= 0 {
		return 0
	}
	return math.Max(0, math.Min(100, num(part)/t*100))
}

// Div is a / c, or 0 when c is 0.
func (b boardView) Div(a, c any) float64 {
	if num(c) == 0 {
		return 0
	}
	return num(a) / num(c)
}

// Num writes a count the way a person says it: 24M, 8.4M, 18.4k, 4.37B.
func (b boardView) Num(v any) string {
	f := num(v)
	unit := []struct {
		at     float64
		suffix string
		prec   int
	}{{1e9, "B", 2}, {1e6, "M", 1}, {1e3, "k", 1}}
	for _, u := range unit {
		if math.Abs(f) >= u.at {
			s := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.*f", u.prec, f/u.at), "0"), ".")
			return s + u.suffix
		}
	}
	return fmt.Sprintf("%.0f", f)
}

// windowLength is how long a window runs. The provider says so in
// window_minutes; the gateway leaves it out for Claude's weekly window, whose
// internal name still says the length, so the name is the fallback. The name is
// never shown: the page prints window.label.
func windowLength(w *accounts.Window) time.Duration {
	var minutes float64
	if _, err := fmt.Sscan(w.WindowMinutes, &minutes); err == nil && minutes > 0 {
		return time.Duration(minutes * float64(time.Minute))
	}
	switch w.Name {
	case "seven_day":
		return 7 * 24 * time.Hour
	case "five_hour":
		return 5 * time.Hour
	}
	return 0
}

// Elapsed is how much of a window's time has passed, or -1 when its length or
// reset is unknown.
func (b boardView) Elapsed(w *accounts.Window) float64 {
	if p := b.Pace(w); p != nil {
		return p.Elapsed
	}
	return -1
}

// pace is a window's use against the clock. The window is split into even
// chunks (days for a weekly window, hours for a short one); spent evenly, the
// share used would match the share of time gone, so the gap between the two
// says whether the account is being used too fast or too slowly.
type pace struct {
	Chunks      []string // the start of each chunk, oldest first
	Elapsed     float64  // percent of the window's time gone
	Used        float64  // percent of the quota used
	Delta       float64  // Used - Elapsed, in percentage points
	Gap         float64  // the size of Delta, for "over pace by 9 points"
	Rate        float64  // Used / Elapsed: 1 is an even pace, 2 is twice as fast
	RunsOut     string   // when this pace uses the rest, if before the reset
	Early       string   // how long before the reset that is
	LeftAtReset float64  // percent left at the reset at this pace, when it lasts
	Projected   bool     // false when too little of the window has passed to say
	// EndX and EndY end the projection line on the burn-up chart, both in
	// percent: time through the window, and quota used. The line stops where
	// the quota runs out, or at the reset when it lasts.
	EndX, EndY float64
}

// Pace measures a window against the clock, or returns nil when the window's
// length or reset is unknown.
func (b boardView) Pace(w *accounts.Window) *pace {
	if w == nil {
		return nil
	}
	length := windowLength(w)
	reset, ok := b.at(w.ResetAt)
	if length <= 0 || !ok {
		return nil
	}
	start := reset.Add(-length)
	gone := b.now.Sub(start)
	p := &pace{
		Elapsed: math.Max(0, math.Min(100, gone.Seconds()/length.Seconds()*100)),
		Used:    math.Max(0, math.Min(100, w.UsedPercentage)),
	}
	p.Delta = p.Used - p.Elapsed
	p.Gap = math.Abs(p.Delta)
	if p.Elapsed > 0 {
		p.Rate = p.Used / p.Elapsed
	}

	step, format := time.Hour, "15:04"
	if length >= 48*time.Hour {
		step, format = 24*time.Hour, "Mon 2"
	}
	if n := int(math.Round(float64(length) / float64(step))); n >= 2 && n <= 14 {
		for i := 0; i < n; i++ {
			p.Chunks = append(p.Chunks, start.Add(time.Duration(i)*step).UTC().Format(format))
		}
	}

	// A projection from the first minutes of a window is noise, so wait for 1%.
	if p.Elapsed < 1 || p.Used <= 0 || p.Used >= 100 {
		p.Projected = p.Used <= 0 && p.Elapsed >= 1
		if p.Projected {
			p.LeftAtReset = 100
		}
		return p
	}
	p.Projected = true
	perSecond := p.Used / gone.Seconds()
	full := b.now.Add(time.Duration((100 - p.Used) / perSecond * float64(time.Second)))
	if full.Before(reset) {
		p.RunsOut = full.UTC().Format(time.RFC3339)
		p.Early = span(reset.Sub(full))
		p.EndX, p.EndY = math.Min(100, full.Sub(start).Seconds()/length.Seconds()*100), 100
	} else {
		p.LeftAtReset = math.Max(0, 100-perSecond*length.Seconds())
		p.EndX, p.EndY = 100, 100-p.LeftAtReset
	}
	return p
}

// Ready counts the accounts whose status is ready.
func (b boardView) Ready(as []accounts.Account) int {
	n := 0
	for _, a := range as {
		if a.Status == accounts.StatusReady {
			n++
		}
	}
	return n
}

// Lanes is one mark per lane, filled for the lanes the provider reports in use.
// Without a live count every mark stays empty.
func (b boardView) Lanes(c *accounts.Capacity) []bool {
	if c == nil || c.LanesTotal <= 0 {
		return nil
	}
	out := make([]bool, c.LanesTotal)
	if c.Concurrency.Known && c.Concurrency.InUse != nil {
		for i := range out {
			out[i] = i < *c.Concurrency.InUse
		}
	}
	return out
}

// Runway says how long a balance lasts at the daily rate of this UTC week's
// spend. OpenRouter's weekly figure runs Monday to Sunday UTC, so dividing by
// seven would understate the rate early in the week.
func (b boardView) Runway(remaining, week any) string {
	rate := b.DayRate(week)
	if rate <= 0 {
		return ""
	}
	return span(time.Duration(num(remaining) / rate * float64(24*time.Hour)))
}

// DayRate is this UTC week's spend per day so far.
func (b boardView) DayRate(week any) float64 {
	t := b.now.UTC()
	monday := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -((int(t.Weekday()) + 6) % 7))
	days := t.Sub(monday).Hours() / 24
	if days < 1 {
		days = 1
	}
	return num(week) / days
}

// Mix is a period's tokens by model, largest first.
func (b boardView) Mix(u *accounts.Usage) []share {
	if u == nil {
		return nil
	}
	var total float64
	for _, m := range u.Models {
		total += float64(m.Tokens)
	}
	out := make([]share, 0, len(u.Models))
	for _, m := range u.Models {
		out = append(out, share{Label: m.Model, Value: float64(m.Tokens), Pct: b.Pct(m.Tokens, total)})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Value > out[j].Value })
	return out
}

// Split is a period's tokens by what they were: cache reads, fresh input, output.
func (b boardView) Split(u *accounts.Usage) []share {
	if u == nil {
		return nil
	}
	parts := []share{
		{Label: "cache reads", Value: float64(u.CachedTokens)},
		{Label: "fresh input", Value: float64(u.InputTokens)},
		{Label: "output", Value: float64(u.OutputTokens)},
	}
	var total float64
	for _, p := range parts {
		total += p.Value
	}
	for i := range parts {
		parts[i].Pct = b.Pct(parts[i].Value, total)
	}
	return parts
}

func num(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case *float64:
		if n != nil {
			return *n
		}
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case int32:
		return float64(n)
	}
	return 0
}
