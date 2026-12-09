package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"cpami/internal/accounts/accountstest"
)

type secretSet = accountstest.Secrets

var (
	realish = accountstest.RealisticSecrets
	fakes   = accountstest.FakeSecrets
)

func plant(s *accountstest.State, k secretSet) { accountstest.Plant(s, k) }

// normalise removes the two clock readings that differ between two runs: the
// snapshot's as_of and the observed_at of a balance the gateway "just asked".
var clock = regexp.MustCompile(`"(as_of|observed_at)":\s*"[^"]*"`)

func normalise(b []byte) string { return clock.ReplaceAllString(string(b), `"$1": "T"`) }

func snapshotJSON(t *testing.T, k secretSet) (string, *accountstest.Server) {
	t.Helper()
	srv := accountstest.New(t)
	srv.Set(func(s *accountstest.State) { plant(s, k) })
	snap, err := newRegistry(srv).List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.MarshalIndent(snap, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	return normalise(b), srv
}

func TestIsSecretKey(t *testing.T) {
	for _, name := range []string{
		"api-key", "api_key", "API-KEY", "token", "access-token", "access_token", "refresh-token", "refresh_token",
		"client-secret", "client_secret", "password", "secret", "authorization", "Authorization",
		"claude-api-key", "gemini_api_key", "codex-api-key", "secret-key", "x-api-key", "private_key", "api-keys",
	} {
		if !IsSecretKey(name) {
			t.Errorf("IsSecretKey(%q) = false, want true", name)
		}
	}
	for _, name := range []string{
		"claude-opus-5-5", "claude-opus-4-1", "gpt-5", "glm-5", "name", "alias", "model", "models", "base-url",
		"auth-index", "auth_index", "api-key-entries", "openai-compatibility", "tokens", "input_tokens",
		"total_credits", "keyboard", "monkey", "whiskey",
	} {
		if IsSecretKey(name) {
			t.Errorf("IsSecretKey(%q) = true, want false", name)
		}
	}
}

func TestRedactValueBlanksByNameAndKeepsModelIds(t *testing.T) {
	in := `{
	  "api-keys": ["sk-one", "sk-two"],
	  "claude-api-key": [{"api-key": "sk-three", "models": [{"name": "claude-opus-5-5"}]}],
	  "openai-compatibility": [{"name": "openrouter", "api-key-entries": [{"api-key": "sk-four", "auth-index": "abc"}],
	                            "models": [{"name": "claude-opus-5-5", "alias": "opus"}]}],
	  "model-key": {"claude-opus-5-5": {"requests": 3}, "api-key": "sk-five"},
	  "auth": {"token": "t1", "access_token": "t2", "refresh-token": "t3", "client_secret": "t4", "password": "t5",
	           "secret": "t6", "authorization": "Bearer t7"},
	  "remote-management": {"allow-remote": true, "secret-key": "sk-six"},
	  "debug": true, "port": 8317
	}`
	out, err := RedactJSON([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"sk-one", "sk-two", "sk-three", "sk-four", "sk-five", "sk-six", "t1", "t2", "t3", "t4", "t5", "t6", "t7"} {
		if strings.Contains(string(out), `"`+secret+`"`) || strings.Contains(string(out), secret+`"`) {
			t.Errorf("redacted output still holds %q:\n%s", secret, out)
		}
	}
	// Everything that is not a secret is exactly what it was.
	var got struct {
		OpenAI []struct {
			Name   string
			Models []struct{ Name, Alias string }
		} `json:"openai-compatibility"`
		ModelKey map[string]any `json:"model-key"`
		Remote   map[string]any `json:"remote-management"`
		Port     json.Number    `json:"port"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.OpenAI) != 1 || got.OpenAI[0].Name != "openrouter" || got.OpenAI[0].Models[0].Name != "claude-opus-5-5" || got.OpenAI[0].Models[0].Alias != "opus" {
		t.Errorf("openai-compatibility = %+v", got.OpenAI)
	}
	if _, ok := got.ModelKey["claude-opus-5-5"]; !ok || got.ModelKey["api-key"] != Redacted {
		t.Errorf("a map under a -key name is a map of names; its model entry stays and its api-key goes: %v", got.ModelKey)
	}
	if got.Remote["allow-remote"] != true || got.Remote["secret-key"] != Redacted || got.Port != "8317" {
		t.Errorf("remote-management = %v, port = %v", got.Remote, got.Port)
	}
	if !strings.Contains(string(out), `"api-keys":"[redacted]"`) {
		t.Errorf("a list of keys is blanked as a whole: %s", out)
	}
}

func TestRedactValueDoesNotChangeItsInput(t *testing.T) {
	in := map[string]any{"api-key": "sk-live", "nested": map[string]any{"token": "t"}, "list": []any{map[string]any{"password": "p"}}}
	_ = RedactValue(in)
	if in["api-key"] != "sk-live" || in["nested"].(map[string]any)["token"] != "t" {
		t.Errorf("RedactValue changed its input: %v", in)
	}
}

func TestRedactJSONRefusesWhatIsNotJSON(t *testing.T) {
	out, err := RedactJSON([]byte(`api-key: sk-live-not-json`))
	if err == nil || out != nil || strings.Contains(err.Error(), "sk-live") {
		t.Errorf("out=%q err=%v: a body that is not JSON returns nothing of itself", out, err)
	}
}

func TestRedactTextKeepsModelIdsAndBlanksSecrets(t *testing.T) {
	keep := []string{
		"model claude-opus-5-5 is not available",
		"claude-opus-5-5: not found",
		"unknown model glm-5 for provider openscale",
		"task-runner-abcdefghijklmnopqrstuvwx is idle", // contains "sk-runner-..." and must not match sk-
		"base-url: https://api.anthropic.com/v1",
		"gateway answered HTTP 502",
	}
	for _, s := range keep {
		if got := RedactText(s); got != s {
			t.Errorf("RedactText(%q) = %q, want it unchanged", s, got)
		}
	}
	blank := []struct{ in, want string }{
		{"invalid api-key: sk-live-AAAA1111", "invalid api-key: [redacted]"},
		{`bad {"api_key":"abc12345"} body`, `bad {"api_key":"[redacted]"} body`},
		{"token=abc.def.ghi expired", "token=[redacted] expired"},
		{"Authorization: Bearer abc.def.ghi", "Authorization: [redacted]"},
		{"sent Bearer abcdefgh12345678 upstream", "sent Bearer [redacted] upstream"},
		{"key sk-or-v1-abcdefghijklmnopqrstuv rejected", "key [redacted] rejected"},
	}
	for _, c := range blank {
		if got := RedactText(c.in); got != c.want {
			t.Errorf("RedactText(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if got := RedactText("rejected mykey-123456 for claude-opus-5-5", "mykey-123456"); got != "rejected [redacted] for claude-opus-5-5" {
		t.Errorf("a known value is taken out wherever it is repeated: %q", got)
	}
	if got := RedactText("a b", "a"); got != "a b" {
		t.Errorf("a value shorter than %d characters is not hunted by value: %q", minSecret, got)
	}
}

func TestCutNeverSplitsACharacter(t *testing.T) {
	if got := cut("aé", 2); got != "a" {
		t.Errorf("cut = %q, want a (a cut inside é backs up)", got)
	}
	if got := cut("abc", 5); got != "abc" {
		t.Errorf("cut = %q", got)
	}
}

func TestHoldsSecret(t *testing.T) {
	cases := []struct {
		json string
		want bool
	}{
		{`{"api-key": "sk-live"}`, true},
		{`{"a": [{"claude-api-key": ["x"]}]}`, true},
		{`{"token": 12345}`, true},
		{`{"api-key": "[redacted]"}`, false},
		{`{"token": ""}`, false},
		{`{"token": null, "password": false}`, false},
		{`{"model": "claude-opus-5-5", "usable": true, "input_tokens": 5}`, false},
		{`{"model-key": {"claude-opus-5-5": 1}}`, false},
	}
	for _, c := range cases {
		var v any
		if err := json.Unmarshal([]byte(c.json), &v); err != nil {
			t.Fatal(err)
		}
		if got := HoldsSecret(v); got != c.want {
			t.Errorf("HoldsSecret(%s) = %v, want %v", c.json, got, c.want)
		}
	}
}

// The same fixture with real-looking secrets and with fake ones must produce the
// same /api/accounts bytes, and neither set may appear in them: every adapter
// decodes named fields only, so a secret has nowhere to go.
func TestSecretsPlantedInEveryGatewayAnswerNeverReachTheAccountList(t *testing.T) {
	withReal, srvReal := snapshotJSON(t, realish)
	withFake, _ := snapshotJSON(t, fakes)
	if withReal != withFake {
		t.Errorf("the account list depends on the secrets:\n--- real-looking\n%s\n--- fake\n%s", withReal, withFake)
	}
	for _, secret := range append(realish.All(), fakes.All()...) {
		if strings.Contains(withReal, secret) || strings.Contains(withFake, secret) {
			t.Errorf("the account list holds %q", secret)
		}
	}

	// The secrets really are on the wire: a direct read of each planted route
	// returns them. Without this the test would pass on a fixture that served nothing.
	for _, tc := range []struct {
		srv    *accountstest.Server
		k      secretSet
		path   string
		secret string
	}{
		{srvReal, realish, "/v0/management/api-keys", realish.ClientKey},
		{srvReal, realish, "/v0/management/auth-files", realish.Token},
		{srvReal, realish, "/v0/management/openai-compatibility", realish.UpstreamKey},
		{srvReal, realish, "/v0/management/config", realish.ConfigKey},
	} {
		if body := rawGet(t, tc.srv, tc.path); !strings.Contains(body, tc.secret) {
			t.Fatalf("fixture %s does not carry %q; the test proves nothing", tc.path, tc.secret)
		}
	}

}

func rawGet(t *testing.T, srv *accountstest.Server, path string) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, srv.GatewayURL()+path, nil)
	req.Header.Set("Authorization", "Bearer "+accountstest.ManagementKey)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

// CPAMI's own reads are exactly these: the credential list, the
// openai-compatibility list and the api-call. A List must make no other call.
func TestListReadsOnlyTheRoutesItNeeds(t *testing.T) {
	srv := accountstest.New(t)
	srv.Set(func(s *accountstest.State) { plant(s, realish) })
	list(t, newRegistry(srv))
	allowed := map[string]bool{
		"GET /v0/management/auth-files":           true,
		"GET /v0/management/openai-compatibility": true,
		"POST /v0/management/api-call":            true,
	}
	for _, req := range srv.Requests() {
		if !allowed[req] {
			t.Errorf("List made %q, which is not one of the three reads CPAMI needs", req)
		}
	}
}

// A gateway 400 whose body embeds a key becomes a Warning, a last_error and a
// Reason with "[redacted]" in the place of the key.
func TestGatewayErrorBodyThatEchoesAKeyIsRedactedInTheWarning(t *testing.T) {
	const key = "sk-live-ECHOED-1234567890"
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"the key is also a field of the body", map[string]any{
			"error": "invalid api-key " + key + " for claude-opus-5-5", "api-key": key}},
		{"the key is a pair inside the sentence", map[string]any{
			"error": "upstream said api_key=" + key + " is not valid for claude-opus-5-5"}},
		{"the key has the sk- shape and no field", map[string]any{
			"error": "rejected " + key + " for claude-opus-5-5"}},
		{"the key is in a nested field", map[string]any{
			"error": "rejected " + key + " for claude-opus-5-5", "detail": map[string]any{"client_secret": key}}},
		{"the error is an object with a message", map[string]any{
			"error": map[string]any{"message": "rejected " + key + " for claude-opus-5-5", "api-key": key}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := accountstest.New(t)
			srv.Set(func(s *accountstest.State) { s.GatewayStatus, s.GatewayBody = http.StatusBadRequest, tc.body })
			g, ok := list(t, newRegistry(srv))["gateway:error"]
			if !ok {
				t.Fatal("no gateway:error row")
			}
			b, _ := json.Marshal(g)
			for _, text := range []string{g.Warning, g.lastError, g.Quota.Reason, string(b)} {
				if strings.Contains(text, key) || strings.Contains(text, "ECHOED") {
					t.Errorf("a key reached %q", text)
				}
			}
			if !strings.Contains(g.Warning, Redacted) || !strings.Contains(g.Warning, "HTTP 400") {
				t.Errorf("warning = %q, want the status and %q", g.Warning, Redacted)
			}
			if !strings.Contains(g.Warning, "claude-opus-5-5") {
				t.Errorf("warning = %q: the model id is not a secret and must stay", g.Warning)
			}
		})
	}
}

// The management key is redacted from a gateway's words too, wherever it sits.
func TestGatewayErrorThatEchoesTheManagementKeyIsRedacted(t *testing.T) {
	srv := accountstest.New(t)
	srv.Set(func(s *accountstest.State) {
		s.GatewayStatus = http.StatusBadRequest
		s.GatewayBody = map[string]any{"error": "bad bearer " + accountstest.ManagementKey}
	})
	g := list(t, newRegistry(srv))["gateway:error"]
	if strings.Contains(g.Warning, accountstest.ManagementKey) || !strings.Contains(g.Warning, Redacted) {
		t.Errorf("warning = %q", g.Warning)
	}
}

func TestErrorTextIsRedactedBeforeItIsCut(t *testing.T) {
	// The key starts at byte 190: a cut at 200 first would leave ten bytes of it.
	key := "sk-live-" + strings.Repeat("Z", 30)
	body := `{"error":"` + strings.Repeat("x", 190-len("sk-live-")+8) + " " + key + `","api-key":"` + key + `"}`
	got := errorText(strings.NewReader(body))
	if strings.Contains(got, "sk-live") || strings.Contains(got, "ZZZ") {
		t.Errorf("errorText = %q: a piece of the key survived the cut", got)
	}
	if len(got) > 200 {
		t.Errorf("errorText is %d bytes, want at most 200", len(got))
	}
	if got := errorText(strings.NewReader(`not json: api-key sk-live-AAAAAAAAAAAAAAAA`)); got != "" {
		t.Errorf("a body that is not JSON gives nothing: %q", got)
	}
	if got := errorText(strings.NewReader(`{"error":{"code":1,"api-key":"sk-live-AAAAAAAAAAAAAAAA"}}`)); got != "" {
		t.Errorf("an error object with no message gives nothing: %q", got)
	}
}

// A decode failure of a 200 answer never quotes the body: encoding/json's own
// message can include the offending value.
func TestUndecodableAnswerIsAFixedSentence(t *testing.T) {
	srv := accountstest.New(t)
	srv.Set(func(s *accountstest.State) {
		// "disabled" is a bool in the typed struct; a string there fails the decode.
		s.AuthFiles = []map[string]any{{"name": "x", "provider": "claude", "disabled": "sk-live-NOT-A-BOOL-1234567"}}
	})
	g := list(t, newRegistry(srv))["gateway:error"]
	if strings.Contains(g.Warning, "sk-live") || !strings.Contains(g.Warning, "cannot read") {
		t.Errorf("warning = %q", g.Warning)
	}
}

// A write the gateway refuses, with a key in its words, comes back redacted.
func TestWriteErrorThatEchoesAKeyIsRedacted(t *testing.T) {
	srv := accountstest.New(t)
	const key = "sk-live-WRITE-ECHO-1234567890"
	srv.Set(func(s *accountstest.State) {
		s.WriteStatus, s.WriteError = http.StatusBadRequest, "cannot change credential: api-key: "+key
	})
	_, err := newRegistry(srv).SetDisabled(context.Background(), "claude:alice@example.com", true)
	var ge *GatewayError
	if !errors.As(err, &ge) {
		t.Fatalf("err = %v, want a GatewayError", err)
	}
	if strings.Contains(ge.Message, key) || !strings.Contains(ge.Message, Redacted) {
		t.Errorf("message = %q", ge.Message)
	}
}

// An upstream's error code, read through api-call, is redacted too.
func TestUpstreamCodeIsRedacted(t *testing.T) {
	if got := upstreamCode([]byte(`{"error":"bad sk-live-AAAAAAAAAAAAAAAA","api-key":"sk-live-AAAAAAAAAAAAAAAA"}`)); strings.Contains(got, "sk-live") {
		t.Errorf("code = %q", got)
	}
	if got := upstreamCode([]byte(`{"error":"login_required"}`)); got != "login_required" {
		t.Errorf("code = %q, want login_required", got)
	}
}

// A /config read, the whole of it as the gateway answers, yields no key once it
// goes through the helper: the client keys, the provider keys and the remote
// management secret are all gone, and the model ids stay.
func TestConfigReadCarryingKeysYieldsNoKey(t *testing.T) {
	srv := accountstest.New(t)
	srv.Set(func(s *accountstest.State) { plant(s, realish) })
	raw := rawGet(t, srv, "/v0/management/config")
	if !strings.Contains(raw, realish.ClientKey) || !strings.Contains(raw, realish.ConfigKey) {
		t.Fatal("the fixture config does not carry the planted keys")
	}
	out, err := RedactJSON([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range realish.All() {
		if strings.Contains(string(out), secret) {
			t.Errorf("redacted config still holds %q:\n%s", secret, out)
		}
	}
	for _, id := range []string{"claude-opus-5-5", "https://openrouter.ai/api/v1", "openrouter", "allow-remote"} {
		if !strings.Contains(string(out), id) {
			t.Errorf("redacted config lost %q:\n%s", id, out)
		}
	}
	// The key-usage map is keyed by upstream keys: no value-based rule can see
	// them, which is why CPAMI never calls it (see the source check below).
	usage := rawGet(t, srv, "/v0/management/usage/api-keys")
	if !strings.Contains(usage, realish.UpstreamKey) {
		t.Fatal("the fixture key-usage map is not keyed by the upstream key")
	}
}

func TestHelperKeepsAModelIdUnchanged(t *testing.T) {
	const id = "claude-opus-5-5"
	if IsSecretKey(id) {
		t.Errorf("IsSecretKey(%q)", id)
	}
	if got := RedactText(id); got != id {
		t.Errorf("RedactText(%q) = %q", id, got)
	}
	out, err := RedactJSON([]byte(`{"model":"` + id + `","models":[{"name":"` + id + `"}],"by-model":{"` + id + `":{"tokens":5}}}`))
	if err != nil || !strings.Contains(string(out), `"model":"`+id+`"`) || !strings.Contains(string(out), `"name":"`+id+`"`) || !strings.Contains(string(out), `"`+id+`":{"tokens":5}`) {
		t.Errorf("out = %s, err = %v", out, err)
	}
}

// No source file may call the two routes the issue forbids, or any route that
// returns secrets: the key-usage map is keyed by upstream keys and the queue pops
// events. A comment may name them; code may not.
func TestSourceNeverCallsAForbiddenRoute(t *testing.T) {
	forbidden := []string{
		"usage/api-keys", "usage/queue", "api-key-usage",
		"management/config", "management/api-keys", "/api-keys", "-api-key\"",
	}
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); n == ".git" || n == "accountstest" || n == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(src), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			for _, f := range forbidden {
				if strings.Contains(line, f) {
					t.Errorf("%s:%d names %q: %s", path, i+1, f, strings.TrimSpace(line))
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
