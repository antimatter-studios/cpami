package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestKeysAreExactlyTheFour(t *testing.T) {
	want := []string{"gateway-url", "management-key", "dashboard-url", "base-path"}
	if got := Names(); !reflect.DeepEqual(got, want) {
		t.Errorf("Names = %v, want %v", got, want)
	}
	if k, ok := Lookup("dashboard-url"); !ok || k.Env != "CPAMI_DASHBOARD_URL" || k.Secret || k.Default == "" {
		t.Errorf(`"dashboard-url" must be a plain key backed by CPAMI_DASHBOARD_URL, with a default: %+v, %v`, k, ok)
	}
	// No gateway default: cpami is public, and a default would publish an address.
	if k, _ := Lookup("gateway-url"); k.Default != "" {
		t.Errorf("gateway-url must have no default, got %q", k.Default)
	}
	for _, k := range Keys() {
		if k.Description == "" {
			t.Errorf("%s has no description; config get shows one for every key", k.Name)
		}
	}
	// management-key is the only secret; the other three are plain.
	for _, k := range Keys() {
		if k.Secret != (k.Name == "management-key") {
			t.Errorf("%s: Secret = %v; management-key must be the only secret", k.Name, k.Secret)
		}
	}
	for _, removed := range []string{"token", "openrouter_key", "openscale_key", "openscale_lanes", "claims_file"} {
		if _, ok := Lookup(removed); ok {
			t.Errorf("%q was removed and must not be a config key", removed)
		}
	}
}

// A file that still holds claims_file stops the command like any unknown key,
// naming the line and never the value.
func TestAFileWithTheOldClaimsFileKeyIsRefused(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	write(t, p, "{\n \"gateway-url\": \"http://x\",\n \"claims_file\": \"/SECRET-PATH/claims.json\"\n}\n")
	_, err := Load(p)
	var ce *Error
	if !errors.As(err, &ce) || ce.Line != 3 || !strings.Contains(err.Error(), `unknown key "claims_file"`) || strings.Contains(err.Error(), "SECRET-PATH") {
		t.Errorf("Load = %v; want an unknown-key error on line 3 that does not echo the value", err)
	}
}

func TestDefaultPath(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		goos string
		want string
	}{
		{"xdg wins", map[string]string{"XDG_CONFIG_HOME": "/x", "HOME": "/h"}, "linux", filepath.Join("/x", "cpami", "config.json")},
		{"home default", map[string]string{"HOME": "/h"}, "darwin", filepath.Join("/h", ".config", "cpami", "config.json")},
		{"windows uses USERPROFILE", map[string]string{"USERPROFILE": `C:\Users\me`, "HOME": "/ignored"}, "windows",
			filepath.Join(`C:\Users\me`, ".config", "cpami", "config.json")},
		{"windows without USERPROFILE", map[string]string{"HOME": "/h"}, "windows", ""},
		{"no home", map[string]string{}, "linux", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := DefaultPath(env(c.env), c.goos); got != c.want {
				t.Errorf("DefaultPath = %q, want %q", got, c.want)
			}
		})
	}
}

// A temp USERPROFILE stands in for a Windows home: the path is built from the
// process environment, the way production reads it.
func TestDefaultPathWindowsStyleHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	got := DefaultPath(os.Getenv, "windows")
	want := filepath.Join(os.Getenv("USERPROFILE"), ".config", "cpami", "config.json")
	if got != want || !strings.HasPrefix(got, home) {
		t.Errorf("DefaultPath = %q, want %q", got, want)
	}
	f, err := Load(got)
	if err != nil {
		t.Fatalf("a missing file under a fresh home must load as empty: %v", err)
	}
	if err := f.Set("gateway-url", "http://gw"); err != nil {
		t.Fatal(err)
	}
	if err := f.Save(); err != nil {
		t.Fatalf("Save must create the missing .config/cpami directories: %v", err)
	}
	if !strings.Contains(read(t, got), "http://gw") {
		t.Error("nothing was written")
	}
}

func TestResolvePathPrecedence(t *testing.T) {
	e := env(map[string]string{"CPAMI_CONFIG_FILE": "/env.json", "XDG_CONFIG_HOME": "/x"})
	if got := ResolvePath("/flag.json", e, "linux"); got != "/flag.json" {
		t.Errorf("flag must win: %q", got)
	}
	if got := ResolvePath("", e, "linux"); got != "/env.json" {
		t.Errorf("CPAMI_CONFIG_FILE must beat the default: %q", got)
	}
	if got := ResolvePath("", env(map[string]string{"XDG_CONFIG_HOME": "/x"}), "linux"); got != filepath.Join("/x", "cpami", "config.json") {
		t.Errorf("default: %q", got)
	}
}

func TestLoadMissingFileIsEmpty(t *testing.T) {
	f, err := Load(filepath.Join(t.TempDir(), "nope", "config.json"))
	if err != nil {
		t.Fatalf("a missing file is not an error: %v", err)
	}
	if got := f.List(true); len(got) != 0 {
		t.Errorf("List = %v, want empty", got)
	}
	if _, ok := f.Get("gateway-url"); ok {
		t.Error("a missing key must be unset")
	}
}

func TestLoadBlankFileIsEmpty(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	write(t, p, "  \n")
	if _, err := Load(p); err != nil {
		t.Errorf("a blank file is an empty config: %v", err)
	}
}

func TestLoadInvalidNamesPathAndLineNeverAValue(t *testing.T) {
	const secret = "SECRET-VALUE-XYZ"
	cases := []struct {
		name string
		body string
		line int
		msg  string
	}{
		{"unquoted value", "{\n \"gateway-url\": \"http://x\",\n \"management-key\": " + secret + "\n}\n", 3, "invalid JSON"},
		{"missing value", "{\n \"management-key\": \"" + secret + "\",\n \"gateway-url\":\n}\n", 4, "invalid JSON"},
		{"truncated", "{\n \"management-key\": \"" + secret + "\"\n", 2, "unexpected end of file"},
		{"truncated mid-string", "{\n \"management-key\": \"" + secret, 2, "unexpected end of file"},
		{"not an object", "[\"" + secret + "\"]", 1, "must be a JSON object"},
		{"trailing data", "{}\n" + secret, 2, "unexpected data"},
		{"number for a string", "{\n \"gateway-url\": 5\n}", 2, `"gateway-url" must be a string`},
		{"object for a string", "{\n \"management-key\": {\"a\": \"" + secret + "\"}\n}", 2, `"management-key" must be a string`},
		{"number for addr", "{\n \"dashboard-url\": 8099\n}", 2, `"dashboard-url" must be a string`},
		{"typo in a key", "{\n \"gateway-url\": \"http://x\",\n \"managment_key\": \"" + secret + "\"\n}", 3, `unknown key "managment_key"`},
		{"removed token key", "{\n \"token\": \"" + secret + "\"\n}", 2, `unknown key "token"`},
		{"removed openrouter key", "{\n \"openrouter_key\": \"" + secret + "\"\n}", 2, `unknown key "openrouter_key"`},
		{"removed openscale key", "{\n \"openscale_key\": \"" + secret + "\"\n}", 2, `unknown key "openscale_key"`},
		{"removed lanes key", "{\n \"openscale_lanes\": 2\n}", 2, `unknown key "openscale_lanes"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "config.json")
			write(t, p, c.body)
			_, err := Load(p)
			var ce *Error
			if !errors.As(err, &ce) {
				t.Fatalf("want *Error, got %v", err)
			}
			msg := err.Error()
			if ce.Path != p || !strings.Contains(msg, p) {
				t.Errorf("error must name the path %q: %s", p, msg)
			}
			if ce.Line != c.line {
				t.Errorf("line = %d, want %d: %s", ce.Line, c.line, msg)
			}
			if !strings.Contains(msg, c.msg) {
				t.Errorf("message %q must contain %q", msg, c.msg)
			}
			if strings.Contains(msg, secret) || strings.Contains(msg, "SECRET") {
				t.Errorf("error leaked file content: %s", msg)
			}
		})
	}
}

func TestLoadUnreadablePathIsAnError(t *testing.T) {
	dir := t.TempDir() // a directory is not a config file
	_, err := Load(dir)
	var ce *Error
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), dir) {
		t.Errorf("want an *Error naming %s, got %v", dir, err)
	}
}

func TestNullAndEmptyAreUnset(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	write(t, p, `{"gateway-url": null, "dashboard-url": ""}`)
	f, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.List(true); len(got) != 0 {
		t.Errorf("null and empty must read as unset: %v", got)
	}
}

var allKeys = map[string]string{
	"gateway-url": "https://gw.example/?a=1&b=2", "management-key": "mk",
	"dashboard-url": "http://127.0.0.1:8099",
}

func TestSetGetUnsetRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "cfg", "cpami", "config.json")
	f, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range allKeys {
		if err := f.Set(k, v); err != nil {
			t.Fatalf("Set %s: %v", k, err)
		}
	}
	if err := f.Save(); err != nil {
		t.Fatal(err)
	}
	if body := read(t, p); !strings.Contains(body, "a=1&b=2") || !strings.HasSuffix(body, "}\n") ||
		!strings.Contains(body, `"dashboard-url": "http://127.0.0.1:8099"`) {
		t.Errorf("& must stay literal, every value must be a JSON string and the file end in a newline:\n%s", body)
	}
	g, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range allKeys {
		if v, ok := g.Get(k); !ok || v != want {
			t.Errorf("%s = %q, %v; want %q", k, v, ok, want)
		}
	}
	if !g.Unset("management-key") || g.Unset("management-key") {
		t.Error("Unset must report true once, then false")
	}
	if _, ok := g.Get("management-key"); ok {
		t.Error("management-key still set")
	}
}

func TestSavePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no POSIX modes")
	}
	root := t.TempDir()
	p := filepath.Join(root, "a", "b", "config.json")
	// A loose old file is tightened by the rewrite.
	write(t, p, "{}")
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(p)
	_ = f.Set("gateway-url", "http://gw")
	if err := f.Save(); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode = %v, want 0600", fi.Mode().Perm())
	}

	fresh := filepath.Join(root, "new", "cpami", "config.json")
	g, _ := Load(fresh)
	_ = g.Set("gateway-url", "http://gw")
	if err := g.Save(); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(filepath.Dir(fresh)); fi.Mode().Perm() != 0o700 {
		t.Errorf("dir mode = %v, want 0700", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(fresh); fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode = %v, want 0600", fi.Mode().Perm())
	}
}

func TestSaveFailureLeavesOldFileUntouched(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	const old = "{\n  \"gateway-url\": \"http://old\"\n}\n"
	write(t, p, old)

	f, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Set("gateway-url", "http://new")
	_ = f.Set("management-key", "t")

	real := rename
	defer func() { rename = real }()
	rename = func(string, string) error { return errors.New("injected rename failure") }
	if err := f.Save(); err == nil {
		t.Fatal("Save must report the failure")
	}
	if got := read(t, p); got != old {
		t.Errorf("old file changed:\n%s", got)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "config.json" {
		t.Errorf("a failed save must leave no temp file behind: %v", entries)
	}

	rename = real // and the same Save works once the fault is gone
	if err := f.Save(); err != nil {
		t.Fatal(err)
	}
	if got := read(t, p); !strings.Contains(got, "http://new") {
		t.Errorf("retry did not write: %s", got)
	}
}

func TestSaveIntoUnwritableDirLeavesOldFileUntouched(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX modes and a non-root user")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	const old = "{\"gateway-url\": \"http://old\"}\n"
	write(t, p, old)
	f, _ := Load(p)
	_ = f.Set("gateway-url", "http://new")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	if err := f.Save(); err == nil {
		t.Fatal("Save into a read-only directory must fail")
	}
	if got := read(t, p); got != old {
		t.Errorf("old file changed: %s", got)
	}
}

func TestSaveWritesThroughASymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles", "cpami.json")
	link := filepath.Join(dir, "config.json")
	write(t, target, "{}")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(link)
	_ = f.Set("gateway-url", "http://linked")
	if err := f.Save(); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the symlink must survive a save: %v %v", fi, err)
	}
	if !strings.Contains(read(t, target), "http://linked") {
		t.Error("the link target was not updated")
	}
}

func TestSetValidation(t *testing.T) {
	f, _ := Load(filepath.Join(t.TempDir(), "config.json"))
	var uk *UnknownKeyError
	for _, name := range []string{"nope", "token", "openrouter_key", "openscale_key", "openscale_lanes", "claims_file", "Gateway", ""} {
		if err := f.Set(name, "x"); !errors.As(err, &uk) || uk.Name != name {
			t.Errorf("Set(%q) = %v, want an *UnknownKeyError naming it", name, err)
		}
	}
	if err := f.Set("nope", "x"); !strings.Contains(err.Error(), `"nope"`) {
		t.Errorf("the error must name the key: %v", err)
	}
	if err := f.Set("nope", "x"); !strings.Contains(err.Error(), "(known: gateway-url, management-key, dashboard-url, base-path)") {
		t.Errorf("the error must list every known key: %v", err)
	}
	var ve *ValueError
	if err := f.Set("gateway-url", ""); !errors.As(err, &ve) {
		t.Errorf("an empty value must be rejected: %v", err)
	}
	if err := f.Set("management-key", "line1\nline2"); !errors.As(err, &ve) || strings.Contains(err.Error(), "line1") {
		t.Errorf("a multi-line value must be rejected without echoing it: %v", err)
	}
	if err := f.Set("dashboard-url", ":8099"); err != nil {
		t.Errorf("addr is a valid key: %v", err)
	}
	_ = f.Unset("dashboard-url")
	if len(f.List(true)) != 0 {
		t.Errorf("a rejected Set must change nothing: %v", f.List(true))
	}
}

func TestListRedaction(t *testing.T) {
	f, _ := Load(filepath.Join(t.TempDir(), "config.json"))
	for k, v := range map[string]string{
		"gateway-url": "https://gw", "dashboard-url": "http://d", "management-key": "SECRET-1",
	} {
		_ = f.Set(k, v)
	}
	want := map[string]string{
		"gateway-url": "https://gw", "dashboard-url": "http://d", "management-key": "********",
	}
	if got := f.List(false); !reflect.DeepEqual(got, want) {
		t.Errorf("redacted list:\n got %v\nwant %v", got, want)
	}
	rev := f.List(true)
	if rev["management-key"] != "SECRET-1" || rev["gateway-url"] != "https://gw" || rev["dashboard-url"] != "http://d" || len(rev) != 3 {
		t.Errorf("revealed list: %v", rev)
	}
}

func TestLayeredPrecedence(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	write(t, p, `{"gateway-url": "http://file", "management-key": "file-key", "dashboard-url": "http://file-dash:8100"}`)

	// Environment wins over the file; an empty variable counts as unset.
	got, err := Layered("", env(map[string]string{
		"CPAMI_CONFIG_FILE": p, "CPAMI_GATEWAY_URL": "http://env", "CPAMI_MANAGEMENT_KEY": "",
		"XDG_STATE_HOME": "/s", "HOME": "/home/me", "CPAMI_DASHBOARD_URL": "http://env-dash:9",
	}), "linux")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"CPAMI_GATEWAY_URL":    "http://env",
		"CPAMI_MANAGEMENT_KEY": "file-key",
		"CPAMI_DASHBOARD_URL":  "http://env-dash:9", // the environment beats the file
		"CPAMI_CLAIMS_FILE":    "",                  // removed: nothing reads it from the file
		"XDG_STATE_HOME":       "/s",
		"CPAMI_CONFIG_FILE":    p,
		"CPAMI_TOKEN":          "", // removed: nothing reads it from the file any more
		"CPAMI_OPENSCALE_KEY":  "", // environment only: the file is never asked
	} {
		if v := got(name); v != want {
			t.Errorf("%s = %q, want %q", name, v, want)
		}
	}
	// With no CPAMI_DASHBOARD_URL the file's dashboard-url answers.
	if got, _ := Layered("", env(map[string]string{"CPAMI_CONFIG_FILE": p}), "linux"); got("CPAMI_DASHBOARD_URL") != "http://file-dash:8100" {
		t.Errorf("dashboard-url from the file = %q, want http://file-dash:8100", got("CPAMI_DASHBOARD_URL"))
	}

	// --config-file beats CPAMI_CONFIG_FILE.
	other := filepath.Join(t.TempDir(), "other.json")
	write(t, other, `{"gateway-url": "http://other"}`)
	got, err = Layered(other, env(map[string]string{"CPAMI_CONFIG_FILE": p}), "linux")
	if err != nil || got("CPAMI_GATEWAY_URL") != "http://other" || got("CPAMI_MANAGEMENT_KEY") != "" {
		t.Errorf("--config-file must replace CPAMI_CONFIG_FILE: %v %q", err, got("CPAMI_GATEWAY_URL"))
	}
}

func TestExpandHome(t *testing.T) {
	cases := []struct{ path, home, want string }{
		{"~", "/h", "/h"},
		{"~/a/b", "/h", filepath.Join("/h", "a", "b")},
		{`~\a`, `C:\u`, filepath.Join(`C:\u`, "a")},
		{"~other/a", "/h", "~other/a"},
		{"/abs", "/h", "/abs"},
		{"rel/a", "/h", "rel/a"},
		{"~/a", "", "~/a"}, // no home: leave it
	}
	for _, c := range cases {
		if got := expandHome(c.path, c.home); got != c.want {
			t.Errorf("expandHome(%q, %q) = %q, want %q", c.path, c.home, got, c.want)
		}
	}
}

func TestLayeredWithoutAFileChangesNothing(t *testing.T) {
	base := env(map[string]string{"CPAMI_GATEWAY_URL": "http://env"})
	for name, path := range map[string]string{"no home": "", "missing file": filepath.Join(t.TempDir(), "x.json")} {
		got, err := Layered(path, base, "linux")
		if err != nil || got("CPAMI_GATEWAY_URL") != "http://env" || got("CPAMI_DASHBOARD_URL") != "" {
			t.Errorf("%s: %v %q", name, err, got("CPAMI_GATEWAY_URL"))
		}
	}
	var nilFile *File
	if nilFile.Getenv(base, "linux")("CPAMI_GATEWAY_URL") != "http://env" {
		t.Error("a nil File must pass the environment through")
	}
}

func TestLayeredInvalidFileFails(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	write(t, p, "{nope")
	if _, err := Layered("", env(map[string]string{"CPAMI_CONFIG_FILE": p}), "linux"); err == nil || !strings.Contains(err.Error(), p) {
		t.Errorf("want an error naming %s, got %v", p, err)
	}
}

func TestMask(t *testing.T) {
	for in, want := range map[string]string{
		"":                 "",
		"abc":              "***",
		"12345678":         "********",
		"123456789":        "1234****",
		"0123456789abcdef": "0123****",
	} {
		if got := Mask(in); got != want {
			t.Errorf("Mask(%q) = %q, want %q", in, got, want)
		}
	}
}

// A file written for the old names is told the new name, never the value.
func TestOldKeyNamesSayTheNewName(t *testing.T) {
	for old, now := range map[string]string{"gateway": "gateway-url", "management_key": "management-key", "addr": "dashboard-url", "dashboard": "dashboard-url"} {
		p := filepath.Join(t.TempDir(), "config.json")
		write(t, p, "{\n \""+old+"\": \"SECRET-VALUE\"\n}\n")
		_, err := Load(p)
		if err == nil || !strings.Contains(err.Error(), `"`+now+`"`) || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: Load = %v; want it to name %q and not the value", old, err, now)
		}
		if err := Validate(old, "x"); err == nil || !strings.Contains(err.Error(), `"`+now+`"`) {
			t.Errorf("%s: Validate = %v; want it to name %q", old, err, now)
		}
	}
}

// The mask says which key it is, never how long it is: a 64-character key and a
// 12-character one end in the same four stars.
func TestMaskNeverSaysTheLength(t *testing.T) {
	long := strings.Repeat("a", 64)
	if got := Mask(long); got != "aaaa****" {
		t.Errorf("Mask(64 chars) = %q, want aaaa****", got)
	}
	if got := Mask("SECRET-VALUE"); got != "SECR****" {
		t.Errorf("Mask(12 chars) = %q, want SECR****", got)
	}
	if got := Mask("12345678"); got != "********" {
		t.Errorf("Mask(8 chars) = %q, want all stars", got)
	}
	if got := Mask(""); got != "" {
		t.Errorf("Mask(empty) = %q, want empty", got)
	}
}
