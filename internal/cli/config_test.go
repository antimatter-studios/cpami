package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"cpami/internal/accounts"
	"cpami/internal/accounts/accountstest"
	"cpami/internal/config"
)

const secretValue = "SECRET-DO-NOT-PRINT"

// maskedSecret is what a secret prints as: four characters and four stars,
// whatever its length.
const maskedSecret = "SECR****"

// runConfig runs the CLI with an environment that holds only what the test names,
// so the developer's real config file and variables never leak in.
func runConfig(t *testing.T, env map[string]string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	code = Run(args, &out, &errb, func(k string) string { return env[k] })
	return code, out.String(), errb.String()
}

func cfgPath(t *testing.T) string { return filepath.Join(t.TempDir(), "cpami", "config.json") }

func mustWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func jsonMap(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, s)
	}
	return m
}

func TestConfigPath(t *testing.T) {
	xdg := t.TempDir()
	want := filepath.Join(xdg, "cpami", "config.json")
	code, out, _ := runConfig(t, map[string]string{"XDG_CONFIG_HOME": xdg}, "config", "path")
	if code != ExitOK || out != want+"\n" {
		t.Errorf("default: exit %d, %q, want %q (the file need not exist)", code, out, want)
	}

	home := t.TempDir()
	code, out, _ = runConfig(t, map[string]string{"HOME": home}, "config", "path")
	if want := filepath.Join(home, ".config", "cpami", "config.json"); code != ExitOK || out != want+"\n" {
		t.Errorf("HOME default: exit %d, %q, want %q", code, out, want)
	}

	env := map[string]string{"XDG_CONFIG_HOME": xdg, "CPAMI_CONFIG_FILE": "/from/env.json"}
	if code, out, _ = runConfig(t, env, "config", "path"); code != ExitOK || out != "/from/env.json\n" {
		t.Errorf("CPAMI_CONFIG_FILE: exit %d, %q", code, out)
	}
	if code, out, _ = runConfig(t, env, "config", "path", "--config-file", "/from/flag.json"); code != ExitOK || out != "/from/flag.json\n" {
		t.Errorf("--config-file must beat CPAMI_CONFIG_FILE: exit %d, %q", code, out)
	}

	code, out, errb := runConfig(t, map[string]string{}, "config", "path")
	if code != ExitFail || out != "" || !strings.Contains(errb, "no config path") {
		t.Errorf("no home: exit %d, %q, %q", code, out, errb)
	}
}

// A temp USERPROFILE is a Windows home: the config lands under it, and HOME,
// which Windows does not use, stays untouched.
func TestConfigPathOnWindows(t *testing.T) {
	profile, home := t.TempDir(), t.TempDir()
	env := map[string]string{"USERPROFILE": profile, "HOME": home}
	var out, errb bytes.Buffer
	r := &runner{out: &out, err: &errb, getenv: func(k string) string { return env[k] }, goos: "windows"}

	want := filepath.Join(profile, ".config", "cpami", "config.json")
	if code := r.configCmd([]string{"path"}); code != ExitOK || out.String() != want+"\n" {
		t.Fatalf("path: exit %d, %q, want %q", code, out.String(), want)
	}
	if code := r.configCmd([]string{"set", "gateway-url", "http://win"}); code != ExitOK {
		t.Fatalf("set: exit %d: %s", code, errb.String())
	}
	if !strings.Contains(mustRead(t, want), "http://win") {
		t.Error("set did not write under USERPROFILE")
	}
	if entries, _ := os.ReadDir(home); len(entries) != 0 {
		t.Errorf("HOME must be untouched on Windows: %v", entries)
	}
	out.Reset()
	if code := r.configCmd([]string{"get", "gateway-url"}); code != ExitOK || out.String() != "http://win\n" {
		t.Errorf("get: exit %d, %q", code, out.String())
	}
}

func TestConfigLifecycle(t *testing.T) {
	p := cfgPath(t)
	env := map[string]string{}

	// set creates the file and its directory.
	if code, out, errb := runConfig(t, env, "config", "set", "management-key", secretValue, "--config-file", p); code != ExitOK || out != "" || errb != "" {
		t.Fatalf("set: exit %d, %q, %q", code, out, errb)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("config file must be 0600: %v %v", fi, err)
		}
		if fi, err := os.Stat(filepath.Dir(p)); err != nil || fi.Mode().Perm() != 0o700 {
			t.Errorf("config dir must be 0700: %v %v", fi, err)
		}
	}
	for _, args := range [][]string{
		{"config", "set", "gateway-url", "https://gw.example", "--config-file", p},
		{"config", "set", "dashboard-url", "https://cpami.example", "--config-file", p},
	} {
		if code, _, errb := runConfig(t, env, args...); code != ExitOK {
			t.Fatalf("%v: exit %d: %s", args, code, errb)
		}
	}

	// list redacts the one secret and shows the two plain keys.
	code, out, _ := runConfig(t, env, "config", "list", "--config-file", p)
	if code != ExitOK || strings.Contains(out, secretValue) {
		t.Fatalf("list: exit %d, leaked? %s", code, out)
	}
	m := jsonMap(t, out)
	if m["management-key"] != config.Mask(secretValue) || m["gateway-url"] != "https://gw.example" || m["dashboard-url"] != "https://cpami.example" ||
		len(m) != 3 {
		t.Errorf("list = %s", out)
	}

	// --reveal (and -reveal) is the only way to see a secret.
	for _, flagName := range []string{"--reveal", "-reveal"} {
		code, out, _ = runConfig(t, env, "config", "list", flagName, "--config-file", p)
		if m := jsonMap(t, out); code != ExitOK || m["management-key"] != secretValue || m["dashboard-url"] != "https://cpami.example" {
			t.Errorf("list %s: exit %d, %s", flagName, code, out)
		}
	}
	// A flag after the redacted list still redacts.
	if _, out, _ = runConfig(t, env, "config", "list", "--config-file", p); strings.Contains(out, secretValue) {
		t.Error("list without --reveal leaked the secret")
	}

	// get: one line, no quotes, and a secret is masked until --reveal.
	if code, out, _ = runConfig(t, env, "config", "get", "management-key", "--config-file", p); code != ExitOK || out != maskedSecret+"\n" {
		t.Errorf("get: exit %d, %q", code, out)
	}
	// get takes no --reveal: `config list --reveal` is the only way to print
	// a secret whole, so a one-key read cannot become a second one.
	if code, _, _ = runConfig(t, env, "config", "get", "management-key", "--reveal", "--config-file", p); code != ExitUsage {
		t.Errorf("get --reveal: exit %d, want %d", code, ExitUsage)
	}
	if code, out, _ = runConfig(t, env, "config", "get", "dashboard-url", "--config-file", p); code != ExitOK || out != "https://cpami.example\n" {
		t.Errorf("get dashboard-url: exit %d, %q", code, out)
	}

	// unset removes the key; a second unset is still exit 0.
	if code, out, errb := runConfig(t, env, "config", "unset", "management-key", "--config-file", p); code != ExitOK || out != "" || errb != "" {
		t.Errorf("unset: exit %d, %q, %q", code, out, errb)
	}
	after := mustRead(t, p)
	if strings.Contains(after, secretValue) {
		t.Errorf("unset left the secret in the file:\n%s", after)
	}
	if code, out, errb := runConfig(t, env, "config", "unset", "management-key", "--config-file", p); code != ExitOK || out != "" || errb != "" {
		t.Errorf("unset of an absent key must exit 0: %d, %q, %q", code, out, errb)
	}
	if mustRead(t, p) != after {
		t.Error("unsetting an absent key must not rewrite the file")
	}

	// get on an unset key: exit 1, nothing on stdout, "unset: <key>" on stderr.
	code, out, errb := runConfig(t, env, "config", "get", "management-key", "--config-file", p)
	if code != ExitFail || out != "" || errb != "unset: management-key\n" {
		t.Errorf("get unset: exit %d, stdout %q, stderr %q", code, out, errb)
	}
}

func TestConfigOnAMissingFile(t *testing.T) {
	p := cfgPath(t)
	if code, out, _ := runConfig(t, nil, "config", "list", "--config-file", p); code != ExitOK || strings.TrimSpace(out) != "{}" {
		t.Errorf("list of a missing file: exit %d, %q", code, out)
	}
	if code, _, errb := runConfig(t, nil, "config", "get", "gateway-url", "--config-file", p); code != ExitFail || errb != "unset: gateway-url\n" {
		t.Errorf("get on a missing file: exit %d, %q", code, errb)
	}
	if code, _, _ := runConfig(t, nil, "config", "unset", "gateway-url", "--config-file", p); code != ExitOK {
		t.Errorf("unset on a missing file: exit %d", code)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Errorf("reading or unsetting must not create the file: %v", err)
	}
}

func TestConfigUnknownKeyIsUsageError(t *testing.T) {
	p := cfgPath(t)
	for _, args := range [][]string{
		{"config", "set", "nope", "x", "--config-file", p},
		{"config", "get", "nope", "--config-file", p},
		{"config", "unset", "nope", "--config-file", p},
		// The keys that were removed: a provider key, the CPAMI token, the lane count and the claims file.
		{"config", "set", "claims_file", "~/.local/state/cpami/claims.json", "--config-file", p},
		{"config", "get", "claims_file", "--config-file", p},
		{"config", "set", "token", "x", "--config-file", p},
		{"config", "set", "openrouter_key", "x", "--config-file", p},
		{"config", "set", "openscale_key", "x", "--config-file", p},
		{"config", "set", "openscale_lanes", "6", "--config-file", p},
		{"config", "get", "token", "--config-file", p},
		{"config", "unset", "openscale_lanes", "--config-file", p},
	} {
		code, out, errb := runConfig(t, nil, args...)
		if code != ExitUsage || out != "" || !strings.Contains(errb, `"`+args[2]+`"`) {
			t.Errorf("%v: exit %d, stdout %q, stderr %q; want exit 2 naming the key", args, code, out, errb)
		}
		for _, key := range []string{"gateway-url", "management-key", "dashboard-url"} {
			if !strings.Contains(errb, key) {
				t.Errorf("%v: the error must list the known key %s: %q", args, key, errb)
			}
		}
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Error("an unknown key must not create the file")
	}
	// addr is a key now.
	if code, _, errb := runConfig(t, nil, "config", "set", "dashboard-url", ":8099", "--config-file", p); code != ExitOK {
		t.Errorf("config set addr: exit %d: %s", code, errb)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}

	// The key is checked before the file, so a typo is exit 2 even over a broken file.
	mustWrite(t, p, "{broken")
	if code, _, _ := runConfig(t, nil, "config", "set", "nope", "x", "--config-file", p); code != ExitUsage {
		t.Errorf("unknown key over a broken file: exit %d, want 2", code)
	}
}

func TestConfigBadValueAndUsage(t *testing.T) {
	p := cfgPath(t)
	for _, args := range [][]string{
		{"config", "set", "gateway-url", "", "--config-file", p},
		{"config", "set", "management-key", "a\nb", "--config-file", p},
		{"config", "set", "dashboard-url", "", "--config-file", p},
		{"config"},
		{"config", "frob"},
		{"config", "set", "gateway-url", "--config-file", p},
		{"config", "get", "extra", "--config-file", p, "more"},
		{"config", "path", "extra"},
		{"config", "list", "extra"},
		{"config", "list", "-nope"},
	} {
		code, out, errb := runConfig(t, nil, args...)
		if code != ExitUsage || out != "" {
			t.Errorf("%q: exit %d, stdout %q, stderr %q; want exit 2", args, code, out, errb)
		}
	}
	if _, _, errb := runConfig(t, nil, "config", "set", "management-key", secretValue+"\nsecond-line", "--config-file", p); strings.Contains(errb, "SECRET") {
		t.Errorf("a value error must not echo the value: %s", errb)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Error("a rejected set must not create the file")
	}
}

func TestConfigInvalidFile(t *testing.T) {
	p := cfgPath(t)
	body := "{\n \"gateway-url\": \"http://x\",\n \"management-key\": " + secretValue + "\n}\n"
	mustWrite(t, p, body)

	for _, args := range [][]string{
		{"config", "list", "--config-file", p},
		{"config", "list", "--reveal", "--config-file", p},
		{"config", "get", "gateway-url", "--config-file", p},
		{"config", "set", "gateway-url", "http://y", "--config-file", p},
		{"config", "unset", "gateway-url", "--config-file", p},
		{"account", "list", "--config-file", p},
		{"health", "--config-file", p},
		{"next", "--config-file", p},
		{"pick", "--config-file", p},
		{"account", "quota", "x", "--config-file", p},
	} {
		code, out, errb := runConfig(t, nil, args...)
		if code != ExitFail || out != "" {
			t.Errorf("%v: exit %d, stdout %q; want exit 1 and no stdout", args, code, out)
		}
		if !strings.Contains(errb, p) || !strings.Contains(errb, "line 3") {
			t.Errorf("%v: stderr must name the path and line 3: %q", args, errb)
		}
		if strings.Contains(errb, "SECRET") || strings.Contains(errb, "http://x") {
			t.Errorf("%v: stderr echoed a value: %q", args, errb)
		}
	}
	if mustRead(t, p) != body {
		t.Error("a command must not touch an invalid file")
	}

	// CPAMI_CONFIG_FILE selects the file the same way.
	if code, _, errb := runConfig(t, map[string]string{"CPAMI_CONFIG_FILE": p}, "health"); code != ExitFail || !strings.Contains(errb, p) {
		t.Errorf("CPAMI_CONFIG_FILE: exit %d, %q", code, errb)
	}
	// And a file nobody points at is not read: with no gateway anywhere the
	// command says how to set one instead of guessing an address.
	if code, _, errb := runConfig(t, nil, "account", "list"); code != ExitFail || !strings.Contains(errb, "gateway-url is not set") {
		t.Errorf("no config path, no file: exit %d, %q", code, errb)
	}
}

func TestRegistryPrecedence(t *testing.T) {
	file := cfgPath(t)
	mustWrite(t, file, `{
 "gateway-url": "http://file",
 "management-key": "file-mk",
 "dashboard-url": "http://file-dash:8100"
}`)
	build := func(env map[string]string, c common) *accounts.Registry {
		t.Helper()
		r := &runner{getenv: func(k string) string { return env[k] }, goos: runtime.GOOS}
		reg, err := r.registry(&c)
		if err != nil {
			t.Fatal(err)
		}
		return reg
	}
	type got struct{ gateway, mk string }
	read := func(r *accounts.Registry) got { return got{r.GatewayURL, r.GatewayKey} }

	// No file and no environment: there is no default gateway, and the error says
	// how to set one.
	r := &runner{getenv: func(string) string { return "" }, goos: runtime.GOOS}
	if _, err := r.registry(&common{config: filepath.Join(t.TempDir(), "none.json")}); !errors.Is(err, accounts.ErrNoGateway) {
		t.Errorf("no gateway: %v, want ErrNoGateway", err)
	}
	// file only.
	want := got{"http://file", "file-mk"}
	if g := read(build(map[string]string{"CPAMI_CONFIG_FILE": file}, common{})); g != want {
		t.Errorf("file only: %+v, want %+v", g, want)
	}
	// -config selects the same file.
	if g := read(build(nil, common{config: file})); g != want {
		t.Errorf("-config: %+v, want %+v", g, want)
	}
	// environment beats the file, key by key; the rest still comes from the file.
	// The lane fallback is environment only.
	env := map[string]string{
		"CPAMI_CONFIG_FILE": file, "CPAMI_GATEWAY_URL": "http://env", "CPAMI_MANAGEMENT_KEY": "env-mk",
		"CPAMI_OPENSCALE_LANES": "3",
	}
	want = got{"http://env", "env-mk"}
	if g := read(build(env, common{})); g != want {
		t.Errorf("env over file: %+v, want %+v", g, want)
	}
	if lanes := build(env, common{}).OpenScaleLanes; lanes != 3 {
		t.Errorf("CPAMI_OPENSCALE_LANES = %d, want 3 (still honoured from the environment)", lanes)
	}
	// a flag beats both.
	if g := build(env, common{gatewayURL: "http://flag"}); g.GatewayURL != "http://flag" {
		t.Errorf("flag over env and file: %q", g.GatewayURL)
	}
	if g := build(map[string]string{"CPAMI_CONFIG_FILE": file}, common{gatewayURL: "http://flag"}); g.GatewayURL != "http://flag" {
		t.Errorf("flag over file: %q", g.GatewayURL)
	}
	// an empty variable is unset, so the file shows through.
	if g := build(map[string]string{"CPAMI_CONFIG_FILE": file, "CPAMI_GATEWAY_URL": ""}, common{}); g.GatewayURL != "http://file" {
		t.Errorf("empty env var must fall through to the file: %q", g.GatewayURL)
	}
}

// The fixture upstream is reached with nothing but a config file: no CPAMI_*
// variable carries the gateway URL or its key.
func TestConfigFileAloneConfiguresTheGateway(t *testing.T) {
	srv := accountstest.New(t)
	p := cfgPath(t)
	body, _ := json.Marshal(map[string]any{"gateway-url": srv.GatewayURL(), "management-key": accountstest.ManagementKey})
	mustWrite(t, p, string(body))
	env := map[string]string{"CPAMI_CONFIG_FILE": p}

	code, out, errb := runConfig(t, env, "account", "list", "-type", "claude")
	if code != ExitOK {
		t.Fatalf("exit %d: %s", code, errb)
	}
	if got := ids(jsonMap(t, out)); len(got) != 2 {
		t.Errorf("claude accounts via the config file = %v, want 2", got)
	}
	if strings.Contains(out+errb, accountstest.ManagementKey) {
		t.Error("the management key leaked")
	}

	// The environment wins: a dead gateway in the env turns the list into the gateway error.
	env["CPAMI_GATEWAY_URL"] = "http://127.0.0.1:1"
	_, out, _ = runConfig(t, env, "account", "list", "-type", "gateway")
	if got := ids(jsonMap(t, out)); len(got) != 1 || got[0] != "gateway:error" {
		t.Errorf("env gateway must beat the file's: %v", got)
	}
	// And the flag wins over both.
	code, out, _ = runConfig(t, env, "account", "list", "-type", "claude", "--gateway-url", srv.GatewayURL())
	if got := ids(jsonMap(t, out)); code != ExitOK || len(got) != 2 {
		t.Errorf("-gateway must beat env and file: exit %d, %v", code, got)
	}
}

// get or set with no key shows every key the file can hold, set or not, with the
// secret masked to its first four characters.
func TestConfigShowEveryKey(t *testing.T) {
	p := cfgPath(t)
	if code, _, errb := runConfig(t, nil, "config", "set", "management-key", secretValue, "--config-file", p); code != ExitOK {
		t.Fatalf("set: exit %d: %s", code, errb)
	}
	if code, _, errb := runConfig(t, nil, "config", "set", "gateway-url", "https://gw.example", "--config-file", p); code != ExitOK {
		t.Fatalf("set: exit %d: %s", code, errb)
	}
	env := map[string]string{"CPAMI_DASHBOARD_URL": "http://127.0.0.1:9000"}
	for _, sub := range []string{"get", "set"} {
		code, out, errb := runConfig(t, env, "config", sub, "--config-file", p)
		if code != ExitOK || errb != "" {
			t.Fatalf("config %s: exit %d, stderr %q", sub, code, errb)
		}
		if strings.Contains(out, secretValue) {
			t.Fatalf("config %s leaked the secret: %s", sub, out)
		}
		for _, want := range []string{
			"config file: " + p,
			"management-key  SECR****",
			"gateway-url     https://gw.example",
			"dashboard-url   http://127.0.0.1:8099 (default)",
			"CPAMI_DASHBOARD_URL is set and overrides this",
			"the gateway's management key; required",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("config %s: missing %q in:\n%s", sub, want, out)
			}
		}
	}
	// A missing file is fine: every key is listed as not set.
	code, out, _ := runConfig(t, nil, "config", "get", "--config-file", filepath.Join(t.TempDir(), "none.json"))
	if code != ExitOK || strings.Count(out, "(not set)") != 3 { // gateway-url, management-key, base-path
		t.Errorf("missing file: exit %d\n%s", code, out)
	}
}

// The global help lists -c for --config; config's own subcommands take it too.
func TestConfigShortConfigFlag(t *testing.T) {
	p := cfgPath(t)
	if code, _, errb := runConfig(t, nil, "config", "set", "dashboard-url", ":9", "-c", p); code != ExitOK {
		t.Fatalf("set -c: exit %d: %s", code, errb)
	}
	if code, out, errb := runConfig(t, nil, "config", "get", "dashboard-url", "-c", p); code != ExitOK || strings.TrimSpace(out) != ":9" {
		t.Errorf("get -c: exit %d, %q, %q", code, out, errb)
	}
}
