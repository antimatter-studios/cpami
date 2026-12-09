package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"cpami/internal/config"
)

func runMain(args ...string) (code int, stdout, stderr string) {
	var out, errb bytes.Buffer
	code = run(args, &out, &errb, func(string) string { return "" })
	return code, out.String(), errb.String()
}

// The bare command is the landing screen: it must not start a server, must not
// print a secret, and says where the settings come from.
func TestBareCommandPrintsInfo(t *testing.T) {
	stamp(t, "1.2.3", "abc1234", "2026-12-10T00:00:00Z")
	code, out, errb := runMain()
	if code != 0 || errb != "" {
		t.Fatalf("cpami = exit %d, stderr %q", code, errb)
	}
	for _, want := range []string{
		"cpami 1.2.3 (commit abc1234, built 2026-12-10T00:00:00Z)",
		"cpami serve",
		"cpami account list",
		"cpami next",
		"settings:",
		"gateway-url",
		"management-key",
		"not set",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the info screen does not say %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "listening on") {
		t.Errorf("the bare command started the server:\n%s", out)
	}
}

// A key in the environment is shown as "set", never as its value.
func TestBareCommandMasksTheKey(t *testing.T) {
	var out, errb bytes.Buffer
	code := run(nil, &out, &errb, func(k string) string {
		switch k {
		case "CPAMI_MANAGEMENT_KEY":
			return "SECRET-VALUE"
		case "CPAMI_GATEWAY_URL":
			return "http://gw"
		}
		return ""
	})
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if strings.Contains(out.String(), "SECRET-VALUE") {
		t.Errorf("the info screen printed the key:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "management-key") || !strings.Contains(out.String(), "set") {
		t.Errorf("the info screen must say the key is set:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "http://gw") {
		t.Errorf("the info screen must show the gateway URL:\n%s", out.String())
	}
}

func stamp(t *testing.T, v, c, d string) {
	t.Helper()
	ov, oc, od := version, commit, date
	version, commit, date = v, c, d
	t.Cleanup(func() { version, commit, date = ov, oc, od })
}

func TestVersionOutput(t *testing.T) {
	stamp(t, "1.2.3", "abc1234", "2026-12-09T10:00:00Z")
	const want = "cpami 1.2.3 (commit abc1234, built 2026-12-09T10:00:00Z)\n"
	for _, args := range [][]string{{"--version"}, {"version"}, {"serve", "--version"}} {
		if code, out, errb := runMain(args...); code != 0 || out != want || errb != "" {
			t.Errorf("cpami %v: exit %d, stdout %q, stderr %q; want exit 0 and %q", args, code, out, errb, want)
		}
	}
}

func TestVersionDefaultsWithoutLdflags(t *testing.T) {
	if _, out, _ := runMain("--version"); out != "cpami dev (commit none, built unknown)\n" {
		t.Errorf("an unstamped build must say so: %q", out)
	}
}

func TestVersionSubcommandTakesNoArguments(t *testing.T) {
	if code, out, errb := runMain("version", "extra"); code != 2 || out != "" || !strings.Contains(errb, "extra") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errb)
	}
}

func TestServeUsageErrors(t *testing.T) {
	for _, args := range [][]string{{"-nope"}, {"--dashboard-url", "http://127.0.0.1:0"}, {"serve", "stray"}, {"serve", "-nope"}} {
		if code, _, _ := runMain(args...); code != 2 {
			t.Errorf("cpami %v: exit %d, want 2", args, code)
		}
	}
	if code, _, _ := runMain("serve", "-h"); code != 0 {
		t.Errorf("serve -h: exit %d, want 0", code)
	}
}

// serve listens on the dashboard URL's host and port:
// flag > CPAMI_DASHBOARD_URL > the file > http://127.0.0.1:8099.
func TestListenAddrPrecedence(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(`{"dashboard-url": "http://0.0.0.0:8100"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	layered := func(env map[string]string) func(string) string {
		t.Helper()
		conf, err := config.Layered(p, func(k string) string { return env[k] }, runtime.GOOS)
		if err != nil {
			t.Fatal(err)
		}
		return conf
	}
	cases := []struct {
		name, flag string
		env        map[string]string
		want       string
	}{
		{"the file's dashboard-url", "", nil, "0.0.0.0:8100"},
		{"the environment beats the file", "", map[string]string{"CPAMI_DASHBOARD_URL": "http://127.0.0.1:9"}, "127.0.0.1:9"},
		{"the flag beats both", "http://localhost:7", map[string]string{"CPAMI_DASHBOARD_URL": "http://127.0.0.1:9"}, "localhost:7"},
		{"no port: the scheme's", "https://cpami.example", nil, "cpami.example:443"},
	}
	for _, c := range cases {
		if got, err := listenAddr(c.flag, layered(c.env)); err != nil || got != c.want {
			t.Errorf("%s: %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	if got, err := listenAddr("", func(string) string { return "" }); err != nil || got != "127.0.0.1:8099" {
		t.Errorf("default = %q, %v; want 127.0.0.1:8099 (this machine only)", got, err)
	}
	for _, bad := range []string{":8099", "127.0.0.1:8099", "ftp://x:1", "http://"} {
		if _, err := listenAddr(bad, func(string) string { return "" }); err == nil {
			t.Errorf("listenAddr(%q) must be refused: a dashboard-url is an http(s) URL", bad)
		}
	}
}

// An invalid config file stops the server before it listens.
func TestServeRefusesAnInvalidConfig(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte("{\n \"management-key\": SECRET-VALUE\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errb := runMain("serve", "-config", p, "--dashboard-url", "http://127.0.0.1:0")
	if code != 1 || out != "" || !strings.Contains(errb, p) || !strings.Contains(errb, "line 2") || strings.Contains(errb, "SECRET") {
		t.Errorf("exit %d, stdout %q, stderr %q; want exit 1 naming %s and line 2, with no value", code, out, errb, p)
	}
}

// The release builds set the version with -ldflags -X; prove the three variables
// are the ones that flag reaches.
func TestBuildStampsVersion(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go toolchain on PATH")
	}
	exe := filepath.Join(t.TempDir(), "cpami")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	ldflags := "-s -w -X main.version=9.9.9-test -X main.commit=deadbee -X main.date=2026-12-09T00:00:00Z"
	build := exec.Command(goBin, "build", "-trimpath", "-ldflags", ldflags, "-o", exe, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	const want = "cpami 9.9.9-test (commit deadbee, built 2026-12-09T00:00:00Z)\n"
	for _, arg := range []string{"--version", "version"} {
		out, err := exec.Command(exe, arg).Output()
		if err != nil || string(out) != want {
			t.Errorf("cpami %s = %q, %v; want %q", arg, out, err, want)
		}
	}
}

// Run with nothing, cpami lists its commands and does not start a server.
func TestNoArgumentsListsCommandsAndServesNothing(t *testing.T) {
	code, out, errb := runMain()
	if code != 2 || out != "" || !strings.Contains(errb, "cpami needs a command:") || !strings.Contains(errb, "serve") {
		t.Errorf("cpami: exit %d, stdout %q, stderr %q; want exit 2 and the command list", code, out, errb)
	}
	if strings.Contains(errb, "listening") {
		t.Error("cpami with no arguments started a server")
	}
}
