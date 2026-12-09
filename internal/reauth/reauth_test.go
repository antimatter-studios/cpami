package reauth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const testKey = "sekret-mgmt-key-123"

type seen struct {
	Method string
	Path   string
	Query  map[string]string
	Auth   string
	Body   string
}

// gateway is a fake gateway that records requests and answers by path.
type gateway struct {
	t      *testing.T
	mu     sync.Mutex
	reqs   []seen
	routes map[string]func(w http.ResponseWriter, r *http.Request)
	srv    *httptest.Server
}

func newGateway(t *testing.T, routes map[string]func(http.ResponseWriter, *http.Request)) *gateway {
	t.Helper()
	g := &gateway{t: t, routes: routes}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		q := map[string]string{}
		for k, v := range r.URL.Query() {
			q[k] = v[0]
		}
		g.mu.Lock()
		g.reqs = append(g.reqs, seen{r.Method, r.URL.Path, q, r.Header.Get("Authorization"), string(b)})
		g.mu.Unlock()
		h, ok := g.routes[r.Method+" "+r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		h(w, r)
	}))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *gateway) client() *Client { return &Client{GatewayURL: g.srv.URL + "/", Key: testKey} }

func (g *gateway) requests() []seen {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]seen(nil), g.reqs...)
}

func respond(code int, body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}
}

func TestStartParsesURLAndStateAndSendsBearer(t *testing.T) {
	t.Parallel()
	g := newGateway(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /v8/management/oauth/auth-url": respond(200, `{"status":"ok","url":"https://claude.ai/oauth/authorize?x=1&code=true","state":"HVRm"}`),
	})
	s, err := g.client().Start(context.Background(), "claude")
	if err != nil {
		t.Fatal(err)
	}
	if s.URL != "https://claude.ai/oauth/authorize?x=1&code=true" || s.State != "HVRm" || s.Status != Pending || s.Provider != "claude" {
		t.Fatalf("session = %+v", s)
	}
	rs := g.requests()
	if len(rs) != 1 {
		t.Fatalf("requests = %d, want 1", len(rs))
	}
	if rs[0].Auth != "Bearer "+testKey {
		t.Errorf("Authorization = %q", rs[0].Auth)
	}
	if rs[0].Path != "/v8/management/oauth/auth-url" || rs[0].Query["provider"] != "claude" {
		t.Errorf("request = %+v", rs[0])
	}
}

func TestStartCodex(t *testing.T) {
	t.Parallel()
	g := newGateway(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /v8/management/oauth/auth-url": respond(200, `{"status":"ok","url":"https://auth.openai.com/x","state":"S2"}`),
	})
	s, err := g.client().Start(context.Background(), "codex")
	if err != nil {
		t.Fatal(err)
	}
	if s.Provider != "codex" || s.State != "S2" {
		t.Fatalf("session = %+v", s)
	}
	if got := g.requests()[0].Query["provider"]; got != "codex" {
		t.Errorf("provider query = %q", got)
	}
}

func TestStatusMapsWaitOkError(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, body string
		want       Status
		wantErr    string
	}{
		{"wait", `{"status":"wait"}`, Pending, ""},
		{"ok", `{"status":"ok"}`, Done, ""},
		{"error", `{"status":"error","error":"unknown or expired state"}`, Failed, "unknown or expired state"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newGateway(t, map[string]func(http.ResponseWriter, *http.Request){
				"GET /v8/management/oauth/status": respond(200, tc.body),
			})
			s, err := g.client().Status(context.Background(), "st1")
			if err != nil {
				t.Fatal(err)
			}
			if s.Status != tc.want || s.Error != tc.wantErr || s.State != "st1" {
				t.Fatalf("session = %+v", s)
			}
			rs := g.requests()
			if rs[0].Query["state"] != "st1" || rs[0].Auth != "Bearer "+testKey {
				t.Errorf("request = %+v", rs[0])
			}
		})
	}
}

func TestSubmitPostsJSON(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, redirect string
		want           map[string]string
	}{
		{"without redirect", "", map[string]string{"provider": "claude", "state": "st1", "code": "abc#def"}},
		{"with redirect", "http://localhost:1455/cb", map[string]string{"provider": "claude", "state": "st1", "code": "abc#def", "redirect_url": "http://localhost:1455/cb"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var ct string
			g := newGateway(t, map[string]func(http.ResponseWriter, *http.Request){
				"POST /v8/management/oauth/callback": func(w http.ResponseWriter, r *http.Request) {
					ct = r.Header.Get("Content-Type")
					respond(200, `{"status":"ok"}`)(w, r)
				},
			})
			if err := g.client().Submit(context.Background(), "claude", "st1", " abc#def\n", tc.redirect); err != nil {
				t.Fatal(err)
			}
			rs := g.requests()
			if rs[0].Method != http.MethodPost || rs[0].Auth != "Bearer "+testKey {
				t.Fatalf("request = %+v", rs[0])
			}
			if ct != "application/json" {
				t.Errorf("Content-Type = %q", ct)
			}
			var got map[string]string
			if err := json.Unmarshal([]byte(rs[0].Body), &got); err != nil {
				t.Fatalf("body %q: %v", rs[0].Body, err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("body = %v, want %v", got, tc.want)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Errorf("body[%s] = %q, want %q", k, got[k], v)
				}
			}
		})
	}
}

func TestSubmitGatewayError(t *testing.T) {
	t.Parallel()
	g := newGateway(t, map[string]func(http.ResponseWriter, *http.Request){
		"POST /v8/management/oauth/callback": respond(400, `{"error":"invalid code"}`),
	})
	err := g.client().Submit(context.Background(), "claude", "st1", "bad", "")
	if err == nil || !strings.Contains(err.Error(), "invalid code") {
		t.Fatalf("err = %v", err)
	}
}

func TestSubmitOkBodyWithErrorStatus(t *testing.T) {
	t.Parallel()
	g := newGateway(t, map[string]func(http.ResponseWriter, *http.Request){
		"POST /v8/management/oauth/callback": respond(200, `{"status":"error","error":"state expired"}`),
	})
	err := g.client().Submit(context.Background(), "codex", "st1", "c", "")
	if err == nil || !strings.Contains(err.Error(), "state expired") {
		t.Fatalf("err = %v", err)
	}
}

func TestCancelSendsDelete(t *testing.T) {
	t.Parallel()
	g := newGateway(t, map[string]func(http.ResponseWriter, *http.Request){
		"DELETE /v8/management/oauth/session": respond(200, `{"status":"ok","cancelled":true}`),
	})
	if err := g.client().Cancel(context.Background(), "st9"); err != nil {
		t.Fatal(err)
	}
	r := g.requests()[0]
	if r.Method != http.MethodDelete || r.Query["state"] != "st9" || r.Auth != "Bearer "+testKey {
		t.Fatalf("request = %+v", r)
	}
}

func TestV8NotFoundFallsBackToV0(t *testing.T) {
	t.Parallel()
	t.Run("start claude", func(t *testing.T) {
		t.Parallel()
		g := newGateway(t, map[string]func(http.ResponseWriter, *http.Request){
			"GET /v0/management/anthropic-auth-url": respond(200, `{"status":"ok","url":"https://claude.ai/a","state":"old1"}`),
		})
		s, err := g.client().Start(context.Background(), "claude")
		if err != nil {
			t.Fatal(err)
		}
		if s.URL != "https://claude.ai/a" || s.State != "old1" {
			t.Fatalf("session = %+v", s)
		}
		rs := g.requests()
		if len(rs) != 2 || rs[0].Path != "/v8/management/oauth/auth-url" || rs[1].Path != "/v0/management/anthropic-auth-url" {
			t.Fatalf("requests = %+v", rs)
		}
		if rs[1].Auth != "Bearer "+testKey {
			t.Errorf("v0 Authorization = %q", rs[1].Auth)
		}
	})
	t.Run("start codex", func(t *testing.T) {
		t.Parallel()
		g := newGateway(t, map[string]func(http.ResponseWriter, *http.Request){
			"GET /v0/management/codex-auth-url": respond(200, `{"url":"https://auth.openai.com/a","state":"old2"}`),
		})
		s, err := g.client().Start(context.Background(), "codex")
		if err != nil {
			t.Fatal(err)
		}
		if s.State != "old2" {
			t.Fatalf("session = %+v", s)
		}
	})
	t.Run("status", func(t *testing.T) {
		t.Parallel()
		g := newGateway(t, map[string]func(http.ResponseWriter, *http.Request){
			"GET /v0/management/get-auth-status": respond(200, `{"status":"error","error":"expired"}`),
		})
		s, err := g.client().Status(context.Background(), "old1")
		if err != nil {
			t.Fatal(err)
		}
		if s.Status != Failed || s.Error != "expired" {
			t.Fatalf("session = %+v", s)
		}
		if q := g.requests()[1].Query["state"]; q != "old1" {
			t.Errorf("v0 state = %q", q)
		}
	})
	t.Run("cancel", func(t *testing.T) {
		t.Parallel()
		g := newGateway(t, map[string]func(http.ResponseWriter, *http.Request){
			"DELETE /v0/management/oauth-session": respond(200, `{"status":"ok"}`),
		})
		if err := g.client().Cancel(context.Background(), "old1"); err != nil {
			t.Fatal(err)
		}
		rs := g.requests()
		if len(rs) != 2 || rs[1].Method != http.MethodDelete || rs[1].Query["state"] != "old1" {
			t.Fatalf("requests = %+v", rs)
		}
	})
	t.Run("submit", func(t *testing.T) {
		t.Parallel()
		g := newGateway(t, nil)
		err := g.client().Submit(context.Background(), "claude", "old1", "code", "")
		if !errors.Is(err, ErrNoCallback) {
			t.Fatalf("err = %v, want ErrNoCallback", err)
		}
		if n := len(g.requests()); n != 1 {
			t.Errorf("requests = %d, want 1 (no v0 submit)", n)
		}
	})
}

func TestFallbackHappensOnce(t *testing.T) {
	t.Parallel()
	g := newGateway(t, nil) // everything is 404
	_, err := g.client().Start(context.Background(), "claude")
	if err == nil {
		t.Fatal("want error")
	}
	if n := len(g.requests()); n != 2 {
		t.Fatalf("requests = %d, want 2 (v8 then v0 once)", n)
	}
}

func TestKeyRefused(t *testing.T) {
	t.Parallel()
	for _, code := range []int{401, 403} {
		g := newGateway(t, map[string]func(http.ResponseWriter, *http.Request){
			"GET /v8/management/oauth/auth-url": respond(code, `{"error":"bad key `+testKey+`"}`),
		})
		_, err := g.client().Start(context.Background(), "claude")
		if err == nil {
			t.Fatalf("%d: want error", code)
		}
		if !errors.Is(err, ErrKeyRefused) || !strings.Contains(err.Error(), "key was refused") {
			t.Errorf("%d: err = %v", code, err)
		}
		if strings.Contains(err.Error(), testKey) {
			t.Errorf("%d: error leaks the key: %v", code, err)
		}
		if n := len(g.requests()); n != 1 {
			t.Errorf("%d: requests = %d, want 1 (no fallback)", code, n)
		}
	}
}

func TestErrorTextNeverHoldsKey(t *testing.T) {
	t.Parallel()
	g := newGateway(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /v8/management/oauth/auth-url": respond(500, `{"error":"boom `+testKey+`"}`),
	})
	_, err := g.client().Start(context.Background(), "claude")
	if err == nil || strings.Contains(err.Error(), testKey) || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
}

func TestGatewayMessageReturned(t *testing.T) {
	t.Parallel()
	g := newGateway(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /v8/management/oauth/auth-url": respond(502, `{"error":"upstream down"}`),
	})
	_, err := g.client().Start(context.Background(), "claude")
	if err == nil || !strings.Contains(err.Error(), "upstream down") || !strings.Contains(err.Error(), "502") {
		t.Fatalf("err = %v", err)
	}
}

func TestUnknownProviderRefusedBeforeRequest(t *testing.T) {
	t.Parallel()
	g := newGateway(t, nil)
	c := g.client()
	ctx := context.Background()
	if _, err := c.Start(ctx, "gemini"); !errors.Is(err, ErrUnknownProvider) {
		t.Errorf("Start err = %v", err)
	}
	if err := c.Submit(ctx, "gemini", "s", "c", ""); !errors.Is(err, ErrUnknownProvider) {
		t.Errorf("Submit err = %v", err)
	}
	if _, err := c.Start(ctx, ""); !errors.Is(err, ErrUnknownProvider) {
		t.Errorf("Start empty err = %v", err)
	}
	if n := len(g.requests()); n != 0 {
		t.Fatalf("requests = %d, want 0", n)
	}
}

func TestResponseBodyBounded(t *testing.T) {
	t.Parallel()
	g := newGateway(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /v8/management/oauth/status": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"status":"ok","error":"`+strings.Repeat("a", 2<<20)+`"}`)
		},
	})
	_, err := g.client().Status(context.Background(), "s")
	if err == nil || !strings.Contains(err.Error(), "1 MiB") {
		t.Fatalf("err = %v", err)
	}
}

func TestTwoGatewaysInParallel(t *testing.T) {
	t.Parallel()
	a := newGateway(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /v8/management/oauth/auth-url": respond(200, `{"url":"https://a/","state":"A"}`),
	})
	b := newGateway(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /v8/management/oauth/auth-url": respond(200, `{"url":"https://b/","state":"B"}`),
	})
	var wg sync.WaitGroup
	for want, g := range map[string]*gateway{"A": a, "B": b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := g.client().Start(context.Background(), "claude")
			if err != nil || s.State != want {
				t.Errorf("state = %q, err = %v, want %q", s.State, err, want)
			}
		}()
	}
	wg.Wait()
}

func TestMissingKeyOrURL(t *testing.T) {
	t.Parallel()
	if _, err := (&Client{GatewayURL: "http://x"}).Start(context.Background(), "claude"); err == nil {
		t.Error("empty key: want error")
	}
	if _, err := (&Client{Key: testKey}).Start(context.Background(), "claude"); err == nil {
		t.Error("empty url: want error")
	}
}
