// Command smoke exercises every route of a running CPAMI and says whether the
// contract holds. It is the check a deployment runs after a rollout, and the one
// the plan uses to prove the public host once it is routed.
//
//	go run ./tools/smoke                       # http://127.0.0.1:8099
//	go run ./tools/smoke -base https://…        # any deployment
//
// The key comes from CPAMI_MANAGEMENT_KEY, never from an argument, so it is not
// in a process list. It exits 1 if any check fails, 2 on a bad invocation, and
// it prints each check with its answer.
package main

import (
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"time"
)

func main() {
	base := flag.String("base", "http://127.0.0.1:8099", "the CPAMI base URL")
	insecure := flag.Bool("insecure", false, "skip certificate verification, for a self-signed deployment")
	flag.Parse()
	key := strings.TrimSpace(os.Getenv("CPAMI_MANAGEMENT_KEY"))
	if key == "" {
		fmt.Fprintln(os.Stderr, "CPAMI_MANAGEMENT_KEY is not set")
		os.Exit(2)
	}
	if _, err := url.Parse(*base); err != nil {
		fmt.Fprintf(os.Stderr, "bad -base: %v\n", err)
		os.Exit(2)
	}

	s := &smoke{base: strings.TrimRight(*base, "/"), key: key, insecure: *insecure}
	s.run()
	fmt.Printf("\n%d checks, %d failed\n", s.checks, s.fails)
	if s.fails > 0 {
		os.Exit(1)
	}
}

type smoke struct {
	base     string
	key      string
	insecure bool
	checks   int
	fails    int
	client   *http.Client
}

// transport is the client's transport: a self-signed deployment is checked with
// -insecure, which is why the flag exists rather than a silent skip.
func (s *smoke) transport() *http.Transport {
	t := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}
	if s.insecure {
		t.TLSClientConfig.InsecureSkipVerify = true //nolint:gosec // the flag is explicit
	}
	return t
}

func (s *smoke) run() {
	// The two open paths answer without a key.
	s.anon("GET", "/healthz", 200)
	s.anon("GET", "/login", 200)

	// Everything else refuses a caller with no key, a front end too.
	for _, p := range []string{
		"/", "/accounts", "/fragment?page=dashboard", "/fragment?page=accounts",
		"/api/accounts", "/api/accounts/x", "/api/next", "/api/pick",
		"/api/pulse", "/api/version", "/api/settings", "/api/routing",
		"/api/model-rules", "/api/plugins",
		"/api/auth/start?provider=codex", "/api/auth/status?state=x",
		"/api/auth/session?state=x", "/api/openscale/session",
		"/api/openscale/session/status",
	} {
		s.anon("GET", p, 401)
	}
	s.anon("POST", "/api/auth/callback", 401)
	s.anon("PATCH", "/api/accounts/x", 401)
	// A forged session cookie is not a session.
	s.anonCookie("GET", "/api/accounts", "eyJleHAiOjk5OTk5OTk5OTl9.bogus", 401)
	// A header cannot claim to be loopback.
	s.anonHeader("GET", "/api/accounts", "X-Forwarded-For", "127.0.0.1", 401)

	// A wrong key is refused, and the form still answers.
	s.anonPostForm("/login", "wrong-key", 401)

	// Log in with the key and keep the cookie.
	jar, _ := cookiejar.New(nil)
	s.client = &http.Client{Jar: jar, Timeout: 30 * time.Second, Transport: s.transport()}
	rec := s.do("POST", "/login", "", "application/x-www-form-urlencoded", "key="+url.QueryEscape(s.key))
	s.expect("POST /login with the key", rec.StatusCode, 200, 303)
	if len(jar.Cookies(mustURL(s.base))) == 0 {
		s.fail("POST /login set no cookie")
	}

	// The pages, the fragments and every read answer with the session.
	for _, p := range []string{
		"/", "/accounts", "/fragment?page=dashboard", "/fragment?page=accounts",
		"/api/accounts", "/api/pulse", "/api/version", "/api/settings",
		"/api/routing", "/api/model-rules", "/api/plugins", "/api/openscale/session",
	} {
		rec := s.do("GET", p, "", "", "")
		s.expect("GET "+p, rec.StatusCode, 200)
	}

	// The shapes a reader depends on.
	s.shape("/api/accounts", func(body []byte) error {
		var v struct {
			AsOf     string           `json:"as_of"`
			Accounts []map[string]any `json:"accounts"`
		}
		if err := json.Unmarshal(body, &v); err != nil {
			return err
		}
		if v.AsOf == "" {
			return fmt.Errorf("no as_of")
		}
		if len(v.Accounts) == 0 {
			return fmt.Errorf("no accounts")
		}
		for _, a := range v.Accounts {
			for _, k := range []string{"id", "provider", "source", "quota", "usable", "status"} {
				if _, ok := a[k]; !ok {
					return fmt.Errorf("an account has no %s", k)
				}
			}
		}
		return nil
	})
	s.shape("/api/pulse", func(body []byte) error {
		var v struct {
			Buckets  []any `json:"buckets"`
			Requests int   `json:"requests"`
		}
		if err := json.Unmarshal(body, &v); err != nil {
			return err
		}
		if v.Buckets == nil {
			return fmt.Errorf("buckets is null, want a list")
		}
		return nil
	})

	// The security headers on a page and an error.
	for _, p := range []string{"/", "/api/accounts"} {
		rec := s.do("GET", p, "", "", "")
		for name, want := range map[string]string{
			"Content-Security-Policy": "default-src 'none'",
			"X-Content-Type-Options":  "nosniff",
			"X-Frame-Options":         "DENY",
			"Referrer-Policy":         "no-referrer",
		} {
			if got := rec.Header.Get(name); !strings.Contains(got, want) {
				s.fail(fmt.Sprintf("%s: %s = %q, want %q", p, name, got, want))
			}
		}
	}
}

// anon is a request with no key and no cookie.
func (s *smoke) anon(method, path string, want int) {
	s.expect(method+" "+path, s.do(method, path, "", "", "").StatusCode, want)
}

func (s *smoke) anonCookie(method, path, cookie string, want int) {
	req := s.request(method, path, "", "")
	req.AddCookie(&http.Cookie{Name: "cpami_session", Value: cookie})
	s.expect(method+" "+path+" with a forged cookie", s.send(req).StatusCode, want)
}

func (s *smoke) anonHeader(method, path, name, value string, want int) {
	req := s.request(method, path, "", "")
	req.Header.Set(name, value)
	s.expect(method+" "+path+" with "+name, s.send(req).StatusCode, want)
}

func (s *smoke) anonPostForm(path, body string, want int) {
	s.expect("POST "+path+" with a wrong key", s.do("POST", path, "", "application/x-www-form-urlencoded", body).StatusCode, want)
}

func (s *smoke) shape(path string, check func([]byte) error) {
	rec := s.do("GET", path, "", "", "")
	body, _ := io.ReadAll(rec.Body)
	if rec.StatusCode != 200 {
		s.fail(fmt.Sprintf("GET %s: %d", path, rec.StatusCode))
		return
	}
	if err := check(body); err != nil {
		s.fail(fmt.Sprintf("GET %s: %v", path, err))
		return
	}
	s.pass("GET " + path + " shape")
}

func (s *smoke) expect(name string, got int, want ...int) {
	for _, w := range want {
		if got == w {
			s.pass(fmt.Sprintf("%s -> %d", name, got))
			return
		}
	}
	s.fail(fmt.Sprintf("%s -> %d, want %v", name, got, want))
}

func (s *smoke) pass(msg string) {
	s.checks++
	fmt.Printf("ok   %s\n", msg)
}

func (s *smoke) fail(msg string) {
	s.checks++
	s.fails++
	fmt.Printf("FAIL %s\n", msg)
}

func (s *smoke) request(method, path, contentType, body string) *http.Request {
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, s.base+path, r)
	req.Header.Set("Accept", "text/html,application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return req
}

func (s *smoke) do(method, path, _, contentType, body string) *http.Response {
	return s.send(s.request(method, path, contentType, body))
}

func (s *smoke) send(req *http.Request) *http.Response {
	client := s.client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second, Transport: s.transport()}
	}
	resp, err := client.Do(req)
	if err != nil {
		return &http.Response{StatusCode: 0, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}
	}
	return resp
}

func mustURL(base string) *url.URL {
	u, _ := url.Parse(base)
	return u
}
