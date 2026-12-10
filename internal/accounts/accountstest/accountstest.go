// Package accountstest is an in-process upstream for tests: the gateway behind
// one httptest server, with fixture bodies shaped like the real answers. The
// gateway also answers for OpenRouter and OpenScale, the way the deployed one
// does: each credential is listed under /v0/management/openai-compatibility and
// read with /v0/management/api-call. There is no OpenRouter or OpenScale
// endpoint here, so a test proves CPAMI dials no provider by never finding a
// request for one. Tests use it so no test touches the network, and so the
// adapters, the web page and the CLI all read the same fixtures.
//
// It imports nothing from CPAMI, so a test inside any package can use it.
package accountstest

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// The keys the fixture accepts. They are fake; the server answers 401 to any
// other bearer on the gateway, which is how the tests prove the adapters send
// the management key.
const (
	ManagementKey = "test-management-key"

	// UpstreamKey is the OpenRouter api-key the fixture gateway lists in its
	// openai-compatibility answer, as the real one does. CPAMI must never copy it
	// anywhere: a test searches every output for it.
	UpstreamKey = "sk-or-fixture-upstream-secret"

	// OpenScaleUpstreamKey is the same for the OpenScale credential: listed by
	// the gateway, never read by CPAMI.
	OpenScaleUpstreamKey = "sk-os-fixture-upstream-secret"

	// OpenScaleDeviceToken, OpenScaleAccountID and OpenScalePollToken are what the
	// fixture's device sign-in hands out, all fake. The device token is the secret
	// CPAMI keeps: a test searches every output for it. The poll token is the
	// secret CPAMI keeps only in memory.
	OpenScaleDeviceToken = "osd-fixture-device-token-secret"
	OpenScaleAccountID   = "acct_fixture_1"
	OpenScalePollToken   = "osp-fixture-poll-token-secret"

	// OpenRouterAuthIndex and OpenScaleAuthIndex are the auth-index values of those
	// two credentials, the ones the real gateway uses. The fixture's api-call only
	// answers for these two indices and refuses any other.
	OpenRouterAuthIndex = "c3b3e529f55a454e"
	OpenScaleAuthIndex  = "8464c9c391d74456"
)

// State is what the fixture answers. Change it with Server.Set.
type State struct {
	// Gateway
	GatewayStatus int // 0 means 200; applies to every /v0/management path
	// RoutingStrategy is what /routing/strategy answers; empty means fill-first.
	RoutingStrategy string
	// Settings is the allowlisted single-field settings; nil means the defaults,
	// which are the ones the live gateway answers.
	Settings  map[string]any
	AuthFiles []map[string]any

	// GatewayBody, when set, is the whole JSON body of a GatewayStatus answer
	// instead of {"error": "fixture failure"}, so a test can make the gateway echo a
	// key in its error the way a real one can.
	GatewayBody map[string]any

	// Routes are extra GET answers under the management key, by path, for the reads
	// CPAMI must never make ("/v0/management/config", "/v0/management/api-keys").
	// A test plants secrets here, then asserts CPAMI never asked for them and never
	// printed them. Requests lists every path asked.
	Routes map[string]any

	// OpenAICompat is the gateway's openai-compatibility list. OpenRouter and
	// OpenScale are found here, not in AuthFiles.
	OpenAICompat []map[string]any

	// The three writes on a credential file: PATCH .../status, POST .../refresh and
	// DELETE, each on a v8 and a v0 path (see isCredentialWrite). They change
	// AuthFiles, so a re-read shows the effect, and each is recorded (see Writes).
	//
	// WriteStatus, when not 0, is the gateway's answer to every one of them, with
	// {"error": WriteError}. NoV8 and NoV0 make that generation's paths a plain 404
	// with no JSON body, which is what a gateway without the route answers.
	WriteStatus int
	WriteError  string
	WriteBare   bool // the WriteStatus answer is plain text, with no JSON error
	NoV8, NoV0  bool

	// APICallStatus is the gateway's own answer to POST /api-call: 0 means 200.
	// APICallError is the {"error": ...} text that goes with a non-200 status.
	APICallStatus int
	APICallError  string
	// OpenRouterStatus is what the upstream (OpenRouter, behind the gateway)
	// answers inside a 200 api-call; 0 means 200.
	OpenRouterStatus int
	TotalCredits     float64
	TotalUsage       float64
	UsageDaily       float64
	UsageWeekly      float64

	// OpenScale: /balance, /limits and /usage, read through api-call.
	// OpenScaleStatus is what the upstream answers inside a 200 api-call; 0 means 200.
	OpenScaleStatus int
	BalanceUusd     float64
	Spent24hUusd    float64
	PlanCovered     bool
	Plan            string
	RequestsPerMin  int64
	TokensPerMin    int64
	PeakRequests    int64
	PeakTokens      int64

	// OpenScale device sign-in: POST /api/cli/device, then POST /api/cli/token.
	// DevicePending is how many token polls answer {"status":"pending"} before the
	// approval; a new /device call starts the count again. A negative value never
	// approves. The approved poll answers DeviceToken and DeviceAccountID.
	DeviceStatus    int // what /device answers inside a 200 api-call; 0 means 200
	DeviceCode      string
	DeviceVerifyURL string
	DevicePollToken string
	DeviceExpiresIn float64 // seconds; fractions let a test expire a code quickly
	DeviceInterval  int
	DevicePending   int
	TokenStatus     string // when set, every poll answers {"status": TokenStatus} instead
	DeviceToken     string
	DeviceAccountID string

	// OpenScale /api/cli/plan answers 401 login_required to anything but the device
	// token as a literal bearer (the API key behind $TOKEN$ included), and
	// otherwise the slots below. PlanStatus overrides that with another upstream
	// status.
	PlanStatus        int
	PlanPriority      int
	PlanSide          int
	PlanWaiting       int
	PlanPrioritySlots int
}

// APIRequest is one call the gateway was asked to make, with everything CPAMI
// sent for it. Header holds what CPAMI put in the api-call, so a literal token
// shows here exactly as the gateway would pass it on.
type APIRequest struct {
	AuthIndex string
	Method    string
	URL       string
	Header    map[string]string
	Data      string
}

// Write is one write on a credential file, exactly as the gateway received it:
// the method, the path, the raw query and the body. A test asserts the whole
// value, so a change in what CPAMI sends fails it.
type Write struct {
	Method string
	Path   string
	Query  string
	Body   string
}

// Server is the fixture upstream.
type Server struct {
	*httptest.Server

	t           testing.TB
	mu          sync.Mutex
	state       State
	requests    []string
	apiCalls    []string
	apiRequests []APIRequest
	writes      []Write
	tokenPolls  int
}

// Writes lists every write on a credential file the gateway received, oldest
// first, a refused one and a missing-route one included.
func (s *Server) Writes() []Write {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Write(nil), s.writes...)
}

// New starts the fixture and closes it when the test ends.
func New(t testing.TB) *Server {
	t.Helper()
	s := &Server{state: Default(), t: t}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

// Client is an HTTP client that reaches only this fixture. A request for any
// other host (openrouter.ai, say) fails the test and is not sent, so a test that
// hands it to a Registry proves the Registry dials nothing else.
func (s *Server) Client() *Guard {
	return &Guard{t: s.t, host: strings.TrimPrefix(s.URL, "http://")}
}

// Guard is the client Server.Client returns. It satisfies accounts.HTTPDoer.
type Guard struct {
	t    testing.TB
	host string
}

// Do sends req to the fixture, and fails the test for any other host.
func (g *Guard) Do(req *http.Request) (*http.Response, error) {
	if req.URL.Host != g.host {
		g.t.Errorf("CPAMI dialed %s; it may reach only the gateway and OpenScale fixtures", req.URL.Host)
		return nil, errors.New("accountstest: request to a host the fixture does not serve")
	}
	return http.DefaultClient.Do(req)
}

// GatewayURL is the base the gateway adapter is given.
func (s *Server) GatewayURL() string { return s.URL }

// Set changes the fixture state.
func (s *Server) Set(fn func(*State)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.state)
}

// Requests lists "METHOD /path" for every request seen, oldest first.
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

// Env is the environment a CLI test hands to cli.Run.
func (s *Server) Env(extra map[string]string) func(string) string {
	env := map[string]string{
		"CPAMI_GATEWAY_URL":    s.GatewayURL(),
		"CPAMI_MANAGEMENT_KEY": ManagementKey,
	}
	for k, v := range extra {
		env[k] = v
	}
	return func(k string) string { return env[k] }
}

// Default is a healthy upstream: two usable subscriptions, one disabled one, an
// OpenRouter balance and a covered OpenScale "6 agents" plan, both read through
// the gateway.
func Default() State {
	return State{
		OpenAICompat: []map[string]any{
			{
				"name": "openscale", "disabled": false, "base-url": "https://api.openscale.so/v1",
				"api-key-entries": []map[string]any{{"api-key": OpenScaleUpstreamKey, "auth-index": OpenScaleAuthIndex}},
			},
			{
				"name": "openrouter", "disabled": false, "base-url": "https://openrouter.ai/api/v1",
				"models":          []map[string]any{{"name": "anthropic/claude", "alias": "claude"}},
				"api-key-entries": []map[string]any{{"api-key": UpstreamKey, "auth-index": OpenRouterAuthIndex}},
			},
		},
		AuthFiles: []map[string]any{
			{
				"name": "claude-alice@example.com.json", "auth_index": "1a2b3c4d5e6f7081",
				"provider": "claude", "email": "alice@example.com", "account_type": "oauth",
				"quota": map[string]any{
					"observed_at": "2026-12-09T10:00:00.123456Z",
					"signals": map[string]string{
						"Anthropic-Ratelimit-Unified-7d-Utilization": "0.42",
						"Anthropic-Ratelimit-Unified-7d-Reset":       "1790000000",
						"Anthropic-Ratelimit-Unified-7d-Status":      "allowed",
					},
				},
			},
			{
				"name": "codex-bob@example.com.json", "auth_index": "2b3c4d5e6f708192",
				"provider": "codex", "email": "bob@example.com", "account_type": "oauth",
				"quota": map[string]any{
					"observed_at": "2026-12-09T10:01:00Z",
					"signals": map[string]string{
						"X-Codex-Primary-Used-Percent":     "10",
						"X-Codex-Primary-Window-Minutes":   "10080",
						"X-Codex-Primary-Reset-At":         "1790100000",
						"X-Codex-Secondary-Window-Minutes": "0",
					},
				},
			},
			{
				"name": "claude-carol@example.com.json", "auth_index": "3c4d5e6f708192a3",
				"provider": "claude", "email": "carol@example.com", "account_type": "oauth",
				"disabled": true, "next_retry_after": "2026-12-10T08:00:00+01:00",
			},
		},
		TotalCredits: 20, TotalUsage: 5, UsageDaily: 0.5, UsageWeekly: 2,
		BalanceUusd: 12_500_000, Spent24hUusd: 1_000_000, PlanCovered: true, Plan: "6 agents",
		RequestsPerMin: 100, TokensPerMin: 100_000, PeakRequests: 10, PeakTokens: 5_000,

		DeviceCode: "FXBZ-RJDW", DeviceVerifyURL: "https://app.openscale.so/cli?code=FXBZ-RJDW",
		DevicePollToken: OpenScalePollToken, DeviceExpiresIn: 600, DeviceInterval: 3, DevicePending: 1,
		DeviceToken: OpenScaleDeviceToken, DeviceAccountID: OpenScaleAccountID,
		PlanPriority: 1, PlanSide: 1, PlanPrioritySlots: 6,
	}
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	st := s.state
	s.requests = append(s.requests, r.Method+" "+r.URL.Path)
	s.mu.Unlock()

	var key string
	var status int
	var body any
	failure := "fixture failure"
	switch p := r.URL.Path; {
	case p == "/v0/management/plugins":
		key, status = ManagementKey, st.GatewayStatus
		body = map[string]any{"plugins_enabled": false, "plugins_dir": "plugins", "plugins": []any{}}
	case p == "/v0/management/plugin-store":
		key, status = ManagementKey, st.GatewayStatus
		body = map[string]any{"plugins": []map[string]any{
			{"id": "official/a", "name": "A", "version": "1.0.0", "installed": false},
			{"id": "official/b", "name": "B", "version": "2.0.0", "installed": true, "configured": true, "enabled": true, "installed_version": "2.0.0", "update_available": true},
		}}
	case p == "/v0/management/oauth-excluded-models":
		key, status = ManagementKey, st.GatewayStatus
		body = map[string]any{"oauth-excluded-models": map[string][]string{"claude": {"claude-fable-5", "claude-sonnet-5"}}}
	case p == "/v0/management/latest-version":
		key, status = ManagementKey, st.GatewayStatus
		body = map[string]any{"latest-version": "v8.1.20"}
	case strings.HasPrefix(p, "/v0/management/") && isSetting(strings.TrimPrefix(p, "/v0/management/")):
		name := strings.TrimPrefix(p, "/v0/management/")
		key, status = ManagementKey, st.GatewayStatus
		cur := st.SettingsValue(name)
		if r.Method == http.MethodGet {
			body = map[string]any{name: cur}
		} else if r.Method == http.MethodPut || r.Method == http.MethodPatch {
			var in struct {
				Value any `json:"value"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in.Value == nil {
				status = http.StatusBadRequest
				body = map[string]string{"error": "invalid body"}
				break
			}
			s.mu.Lock()
			if s.state.Settings == nil {
				s.state.Settings = map[string]any{}
			}
			s.state.Settings[name] = in.Value
			s.mu.Unlock()
			body = map[string]any{name: in.Value}
		} else {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
	case p == "/v0/management/routing/strategy":
		key, status = ManagementKey, st.GatewayStatus
		strategy := st.RoutingStrategy
		if strategy == "" {
			strategy = "fill-first"
		}
		if r.Method == http.MethodGet {
			body = map[string]any{"strategy": strategy}
		} else if r.Method == http.MethodPut || r.Method == http.MethodPatch {
			var in struct {
				Value string `json:"value"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in.Value == "" {
				status = http.StatusBadRequest
				body = map[string]string{"error": "invalid body"}
				break
			}
			s.mu.Lock()
			s.state.RoutingStrategy = in.Value
			s.mu.Unlock()
			body = map[string]any{"strategy": in.Value}
		} else {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
	case p == "/v0/management/auth-files" && r.Method == http.MethodGet:
		key, status = ManagementKey, st.GatewayStatus
		body = map[string]any{"files": st.AuthFiles}
	case p == "/v0/management/openai-compatibility" && r.Method == http.MethodGet:
		key, status = ManagementKey, st.GatewayStatus
		body = map[string]any{"openai-compatibility": st.OpenAICompat}
	case p == "/v0/management/api-call" && r.Method == http.MethodPost:
		key, status = ManagementKey, firstNonZero(st.GatewayStatus, st.APICallStatus)
		if st.APICallError != "" {
			failure = st.APICallError
		}
	case isCredentialWrite(p, r.Method):
		s.credentialWrite(w, r, st)
		return
	case r.Method == http.MethodGet && st.Routes[p] != nil:
		key, status = ManagementKey, st.GatewayStatus
		body = st.Routes[p]
	default:
		http.NotFound(w, r)
		return
	}
	if strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") != key {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if status != 0 {
		// The gateway names its own build in the headers of every answer.
		w.Header().Set("X-Cpa-Version", "v8.1.17")
		w.Header().Set("X-Cpa-Commit", "b2e9927")
		w.Header().Set("X-Cpa-Build-Date", "2026-12-06T08:24:28Z")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if st.GatewayBody != nil {
			_ = json.NewEncoder(w).Encode(st.GatewayBody)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"error": failure})
		return
	}
	if r.URL.Path == "/v0/management/api-call" {
		status, body = s.apiCall(r, st)
		if status != http.StatusOK {
			// The gateway names its own build in the headers of every answer.
			w.Header().Set("X-Cpa-Version", "v8.1.17")
			w.Header().Set("X-Cpa-Commit", "b2e9927")
			w.Header().Set("X-Cpa-Build-Date", "2026-12-06T08:24:28Z")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(body)
			return
		}
	}
	// The gateway names its own build in the headers of every answer.
	w.Header().Set("X-Cpa-Version", "v8.1.17")
	w.Header().Set("X-Cpa-Commit", "b2e9927")
	w.Header().Set("X-Cpa-Build-Date", "2026-12-06T08:24:28Z")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

// isCredentialWrite reports whether method on p is one of the three writes on a
// credential file, on either generation of the gateway.
func isCredentialWrite(p, method string) bool {
	switch p {
	case "/v8/management/credentials/status", "/v0/management/auth-files/status":
		return method == http.MethodPatch
	case "/v8/management/credentials/refresh", "/v0/management/auth-files/refresh":
		return method == http.MethodPost
	case "/v8/management/credentials", "/v0/management/auth-files":
		return method == http.MethodDelete
	}
	return false
}

// credentialWrite is the gateway's answer to one of those writes. It records the
// call, then changes the file list the way the gateway would: disable and enable
// set "disabled", delete removes the file, refresh changes nothing CPAMI reads.
// A file name the list does not hold is a 404 with an error, which is the
// gateway's own answer and not a missing route.
func (s *Server) credentialWrite(w http.ResponseWriter, r *http.Request, st State) {
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") != ManagementKey {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	s.mu.Lock()
	s.writes = append(s.writes, Write{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: string(raw)})
	s.mu.Unlock()

	reply := func(status int, msg string) {
		// The gateway names its own build in the headers of every answer.
		w.Header().Set("X-Cpa-Version", "v8.1.17")
		w.Header().Set("X-Cpa-Commit", "b2e9927")
		w.Header().Set("X-Cpa-Build-Date", "2026-12-06T08:24:28Z")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
	}
	if (st.NoV8 && strings.HasPrefix(r.URL.Path, "/v8/")) || (st.NoV0 && strings.HasPrefix(r.URL.Path, "/v0/")) {
		http.NotFound(w, r) // text/plain, no JSON error: a route the gateway does not have
		return
	}
	if st.WriteStatus != 0 {
		if st.WriteBare {
			http.Error(w, "upstream trouble", st.WriteStatus)
			return
		}
		reply(st.WriteStatus, firstNonEmpty(st.WriteError, "fixture failure"))
		return
	}

	var in struct {
		Name     string `json:"name"`
		Disabled *bool  `json:"disabled"`
	}
	in.Name = r.URL.Query().Get("name")
	if r.Method != http.MethodDelete && json.Unmarshal(raw, &in) != nil {
		reply(http.StatusBadRequest, "invalid body")
		return
	}
	if r.Method == http.MethodPatch && in.Disabled == nil {
		reply(http.StatusBadRequest, "disabled is required")
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	// Copy on write: a reader holds the old slice and its maps without the lock.
	files := make([]map[string]any, 0, len(s.state.AuthFiles))
	found := false
	for _, f := range s.state.AuthFiles {
		if f["name"] != in.Name || in.Name == "" {
			files = append(files, f)
			continue
		}
		found = true
		switch r.Method {
		case http.MethodDelete:
			continue
		case http.MethodPatch:
			g := make(map[string]any, len(f)+1)
			for k, v := range f {
				g[k] = v
			}
			g["disabled"] = *in.Disabled
			f = g
		}
		files = append(files, f)
	}
	if !found {
		reply(http.StatusNotFound, "credential not found")
		return
	}
	s.state.AuthFiles = files
	// The gateway names its own build in the headers of every answer.
	w.Header().Set("X-Cpa-Version", "v8.1.17")
	w.Header().Set("X-Cpa-Commit", "b2e9927")
	w.Header().Set("X-Cpa-Build-Date", "2026-12-06T08:24:28Z")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func firstNonZero(a, b int) int {
	if a != 0 {
		return a
	}
	return b
}

// isSetting reports whether key is one of the allowlisted settings.
func isSetting(key string) bool {
	switch key {
	case "logging-to-file", "usage-statistics-enabled", "request-log",
		"request-retry", "max-retry-credentials", "max-retry-interval",
		"force-model-prefix", "ws-auth":
		return true
	}
	return false
}

// SettingsValue is the value a setting answers: the state's own, or the default
// the live gateway has.
func (s *State) SettingsValue(key string) any {
	if s.Settings != nil {
		if v, ok := s.Settings[key]; ok {
			return v
		}
	}
	switch key {
	case "logging-to-file", "usage-statistics-enabled", "ws-auth":
		return true
	case "request-retry", "max-retry-credentials", "max-retry-interval":
		return 0 // the gateway answers ints for these
	}
	return false // request-log and force-model-prefix are off
}

// Setting is one allowlisted value the fixture holds, after a write.
func (s *Server) Setting(key string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Settings != nil {
		if v, ok := s.state.Settings[key]; ok {
			return v
		}
	}
	return s.state.SettingsValue(key)
}

// RoutingStrategy is what the fixture holds for /routing/strategy; empty means
// no write has happened, so the GET answers fill-first.
func (s *Server) RoutingStrategy() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.RoutingStrategy
}

// APICalls lists "METHOD url" for every upstream call the gateway was asked to
// make, oldest first: what the real gateway would have sent to OpenRouter and
// OpenScale. The adapters run at the same time, so the order between providers
// is not defined; use APICallsTo to read one provider's calls.
func (s *Server) APICalls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.apiCalls...)
}

// APICallsTo is APICalls for the upstream URLs that contain host, for example
// "openrouter" or "openscale".
func (s *Server) APICallsTo(host string) []string {
	var out []string
	for _, c := range s.APICalls() {
		if strings.Contains(c, host) {
			out = append(out, c)
		}
	}
	return out
}

// APIRequests is APICalls with the headers and body of each call, oldest first.
func (s *Server) APIRequests() []APIRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]APIRequest, len(s.apiRequests))
	copy(out, s.apiRequests)
	return out
}

// apiCall is the gateway's POST /v0/management/api-call. Like the real one it
// resolves the credential, swaps $TOKEN$ for the credential's own token, makes
// the call, and answers {"status_code", "header", "body"} with the upstream body
// as a string. The fixture only resolves the OpenRouter and OpenScale
// auth-indices, and refuses a request that carries anything but the $TOKEN$
// placeholder as its credential, with one exception: the OpenScale plan read
// carries the owner's device token as a literal bearer, which the real gateway
// passes through unchanged.
func (s *Server) apiCall(r *http.Request, st State) (int, any) {
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	var req struct {
		AuthIndex string            `json:"auth_index"`
		Method    string            `json:"method"`
		URL       string            `json:"url"`
		Header    map[string]string `json:"header"`
		Data      string            `json:"data"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.URL == "" {
		return http.StatusBadRequest, map[string]string{"error": "invalid request body"}
	}
	if req.AuthIndex != OpenRouterAuthIndex && req.AuthIndex != OpenScaleAuthIndex {
		return http.StatusBadRequest, map[string]string{"error": "auth credential not found for auth_index"}
	}
	literalOK := req.AuthIndex == OpenScaleAuthIndex && strings.HasSuffix(req.URL, "/api/cli/plan")
	if req.Header["Authorization"] != "Bearer $TOKEN$" && !literalOK {
		return http.StatusBadRequest, map[string]string{"error": "fixture: the credential must be the $TOKEN$ placeholder"}
	}
	s.mu.Lock()
	s.apiCalls = append(s.apiCalls, req.Method+" "+req.URL)
	hdr := make(map[string]string, len(req.Header))
	for k, v := range req.Header {
		hdr[k] = v
	}
	rec := APIRequest{AuthIndex: req.AuthIndex, Method: req.Method, URL: req.URL, Header: hdr, Data: req.Data}
	s.apiRequests = append(s.apiRequests, rec)
	s.mu.Unlock()

	var upstream int
	var data any
	if req.AuthIndex == OpenScaleAuthIndex {
		upstream, data = s.openScaleAnswer(rec, st)
	} else {
		upstream, data = openRouterAnswer(req.URL, st)
	}
	inner, _ := json.Marshal(data)
	return http.StatusOK, map[string]any{
		"status_code": upstream,
		"header":      map[string][]string{"Content-Type": {"application/json"}},
		"body":        string(inner),
	}
}

// openRouterAnswer is what OpenRouter answers the gateway for url.
func openRouterAnswer(url string, st State) (int, any) {
	upstream := firstNonZero(st.OpenRouterStatus, http.StatusOK)
	switch {
	case strings.HasSuffix(url, "/credits"):
		return upstream, map[string]any{"data": map[string]any{"total_credits": st.TotalCredits, "total_usage": st.TotalUsage}}
	case strings.HasSuffix(url, "/key"):
		// The label is a masked copy of the key, as OpenRouter sends it; CPAMI must not decode it.
		return upstream, map[string]any{"data": map[string]any{
			"label": "sk-or-v1-fix...ure", "usage": 5, "usage_daily": st.UsageDaily, "usage_weekly": st.UsageWeekly, "usage_monthly": 4,
		}}
	}
	return http.StatusNotFound, map[string]any{"error": map[string]any{"message": "not found"}}
}

// openScaleAnswer is what OpenScale answers the gateway for the call: the
// /api/cli endpoints. They are the CLI's product API, so the fixture answers
// nothing else, and only under /api/cli/.
func (s *Server) openScaleAnswer(req APIRequest, st State) (int, any) {
	url := req.URL
	upstream := firstNonZero(st.OpenScaleStatus, http.StatusOK)
	switch {
	case strings.HasSuffix(url, "/api/cli/device"):
		if req.Method != http.MethodPost {
			return http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"}
		}
		var in struct {
			Name string `json:"name"`
			OS   string `json:"os"`
		}
		if json.Unmarshal([]byte(req.Data), &in) != nil || in.Name == "" || in.OS == "" {
			return http.StatusBadRequest, map[string]any{"error": "name and os are required"}
		}
		s.mu.Lock()
		s.tokenPolls = 0
		s.mu.Unlock()
		return firstNonZero(st.DeviceStatus, http.StatusOK), map[string]any{
			"code": st.DeviceCode, "verifyUrl": st.DeviceVerifyURL, "pollToken": st.DevicePollToken,
			"expiresIn": st.DeviceExpiresIn, "interval": st.DeviceInterval,
		}
	case strings.HasSuffix(url, "/api/cli/token"):
		var in struct {
			PollToken string `json:"pollToken"`
		}
		if req.Method != http.MethodPost || json.Unmarshal([]byte(req.Data), &in) != nil || in.PollToken != st.DevicePollToken {
			return http.StatusNotFound, map[string]any{"error": "unknown poll token"}
		}
		s.mu.Lock()
		s.tokenPolls++
		n := s.tokenPolls
		s.mu.Unlock()
		if st.TokenStatus != "" {
			return http.StatusOK, map[string]any{"status": st.TokenStatus}
		}
		if st.DevicePending < 0 || n <= st.DevicePending {
			return http.StatusOK, map[string]any{"status": "pending"}
		}
		return http.StatusOK, map[string]any{"token": st.DeviceToken, "accountId": st.DeviceAccountID}
	case strings.HasSuffix(url, "/api/cli/plan"):
		if st.PlanStatus != 0 {
			return st.PlanStatus, map[string]any{"error": "fixture plan failure"}
		}
		// Only the device token, sent literally with the account, reads the plan;
		// the API key behind $TOKEN$ is refused, as the real endpoint does.
		if req.Header["Authorization"] != "Bearer "+st.DeviceToken || req.Header["X-Opscale-Account"] != st.DeviceAccountID {
			return http.StatusUnauthorized, map[string]any{"error": "login_required"}
		}
		return http.StatusOK, map[string]any{
			"slots":        map[string]any{"priority": st.PlanPriority, "side": st.PlanSide, "waiting": st.PlanWaiting},
			"tiers":        []map[string]any{{"prioritySlots": st.PlanPrioritySlots, "burst": false}},
			"subscription": map[string]any{"currentPeriodEnd": "2027-01-01T00:00:00Z"},
		}
	case strings.HasSuffix(url, "/api/cli/balance"):
		return upstream, map[string]any{"balanceUusd": st.BalanceUusd, "spent24hUusd": st.Spent24hUusd, "planCovered": st.PlanCovered}
	case strings.HasSuffix(url, "/api/cli/limits"):
		return upstream, map[string]any{
			"plan":   st.Plan,
			"limits": map[string]any{"requestsPerMinute": st.RequestsPerMin, "tokensPerMinute": st.TokensPerMin},
			"peak":   map[string]any{"requests": st.PeakRequests, "tokens": st.PeakTokens},
			"since":  "2026-12-01T00:00:00Z",
		}
	case strings.HasSuffix(url, "/api/cli/usage"):
		return upstream, map[string]any{
			"period": "month", "from": "2026-12-01T00:00:00Z", "requests": 42, "costUusd": 0,
			"tokens": map[string]any{"input": 1000, "cached": 500, "output": 250},
			"models": []map[string]any{{"model": "glm-5", "tokens": 1750}},
		}
	}
	return http.StatusNotFound, map[string]any{"error": "not found"}
}

// Secrets is a set of fake secrets for Plant: one per place a real gateway answer
// carries one. They are all made up.
type Secrets struct {
	ClientKey, UpstreamKey, Token, Access, Refresh, ConfigKey, SecretKey string
}

// All lists every secret in the set.
func (s Secrets) All() []string {
	return []string{s.ClientKey, s.UpstreamKey, s.Token, s.Access, s.Refresh, s.ConfigKey, s.SecretKey}
}

var (
	// RealisticSecrets look like keys and tokens (an sk- prefix and so on).
	RealisticSecrets = Secrets{
		ClientKey: "sk-live-client-AAAAAAAAAAAAAAAA", UpstreamKey: "sk-live-upstream-BBBBBBBBBBBB",
		Token: "tok-live-CCCCCCCCCCCC", Access: "acc-live-DDDDDDDDDDDD", Refresh: "ref-live-EEEEEEEEEEEE",
		ConfigKey: "sk-live-config-FFFFFFFFFFFF", SecretKey: "mgmt-live-GGGGGGGGGGGG",
	}
	// FakeSecrets are short plain words. A test that runs a fixture with each set
	// and compares CPAMI's output proves the output does not depend on a secret.
	FakeSecrets = Secrets{
		ClientKey: "fake-1", UpstreamKey: "fake-2", Token: "fake-3", Access: "fake-4", Refresh: "fake-5",
		ConfigKey: "fake-6", SecretKey: "fake-7",
	}
)

// Plant puts secrets into every gateway answer that carries one: tokens and a key
// on each auth-files entry, the api-key of each openai-compatibility entry, the
// client access keys, the whole config, and the key-usage map (keyed by the
// upstream key). The routes CPAMI never reads are served under Routes. A test
// then proves CPAMI's output holds none of them.
func Plant(s *State, k Secrets) {
	for _, f := range s.AuthFiles {
		f["token"], f["access_token"], f["refresh_token"] = k.Token, k.Access, k.Refresh
		f["api-key"] = k.UpstreamKey
	}
	for _, p := range s.OpenAICompat {
		entries, _ := p["api-key-entries"].([]map[string]any)
		out := make([]map[string]any, len(entries))
		for i, e := range entries {
			out[i] = map[string]any{"auth-index": e["auth-index"], "api-key": k.UpstreamKey}
		}
		p["api-key-entries"] = out
	}
	s.Routes = map[string]any{
		"/v0/management/api-keys": []string{k.ClientKey},
		"/v0/management/config": map[string]any{
			"api-keys": []string{k.ClientKey},
			"claude-api-key": []map[string]any{{
				"api-key": k.ConfigKey, "base-url": "https://api.anthropic.com",
				"models": []map[string]any{{"name": "claude-opus-5-5", "alias": "opus"}},
			}},
			"openai-compatibility": s.OpenAICompat,
			"remote-management":    map[string]any{"allow-remote": true, "secret-key": k.SecretKey},
			"oauth-model-alias":    map[string]any{"claude": []map[string]any{{"name": "claude-opus-5-5", "alias": "opus"}}},
		},
		"/v0/management/usage/api-keys": map[string]any{k.UpstreamKey: map[string]any{"requests": 3}},
	}
}
