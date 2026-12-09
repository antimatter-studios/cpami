package accounts

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const testToken = "osd-test-token-never-print-me"

func testSession() Session {
	return Session{Token: testToken, AccountID: "acct_1", Email: "owner@example.com", SavedAt: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)}
}

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestSessionPath(t *testing.T) {
	for _, c := range []struct {
		name string
		env  map[string]string
		goos string
		want string
	}{
		{"the override wins", map[string]string{"CPAMI_OPENSCALE_SESSION": "/x/os.json", "XDG_CONFIG_HOME": "/xdg", "HOME": "/h"}, "linux", "/x/os.json"},
		{"beside the config file under XDG", map[string]string{"XDG_CONFIG_HOME": "/xdg", "HOME": "/h"}, "linux", filepath.Join("/xdg", "cpami", "openscale.json")},
		{"beside the config file under HOME", map[string]string{"HOME": "/h"}, "darwin", filepath.Join("/h", ".config", "cpami", "openscale.json")},
		{"Windows uses USERPROFILE", map[string]string{"USERPROFILE": `C:\Users\o`, "HOME": "/ignored"}, "windows", filepath.Join(`C:\Users\o`, ".config", "cpami", "openscale.json")},
		{"no home means no file", map[string]string{}, "linux", ""},
	} {
		if got := SessionPath(env(c.env), c.goos); got != c.want {
			t.Errorf("%s: SessionPath = %q, want %q", c.name, got, c.want)
		}
	}
}

// A new session file is 0600 in a 0700 directory, the JSON has the four keys, and
// it reads back.
func TestSaveSessionWritesAPrivateFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are not meaningful on Windows")
	}
	path := filepath.Join(t.TempDir(), "cpami", "openscale.json")
	if err := saveSession(path, testSession()); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v, want 0600", fi.Mode().Perm())
	}
	di, _ := os.Stat(filepath.Dir(path))
	if di.Mode().Perm() != 0o700 {
		t.Errorf("directory mode %v, want 0700", di.Mode().Perm())
	}
	raw, _ := os.ReadFile(path)
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, raw)
	}
	if len(m) != 4 || m["token"] != testToken || m["account_id"] != "acct_1" || m["email"] != "owner@example.com" || m["saved_at"] != "2026-12-09T12:00:00Z" {
		t.Errorf("file = %v", m)
	}
	got, err := loadSession(path)
	if err != nil || got.Token != testToken || got.AccountID != "acct_1" || !got.SavedAt.Equal(testSession().SavedAt) {
		t.Errorf("load = %+v, %v", got, err)
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("the directory holds %d entries, want only the session file", len(entries))
	}
}

// A save that fails at the last step leaves the old file as it was and no
// temporary file, and its error does not hold either token.
func TestSaveSessionFailureLeavesTheOldFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "openscale.json")
	if err := saveSession(path, testSession()); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)

	renameFile = func(string, string) error { return errors.New("disk on fire") }
	defer func() { renameFile = os.Rename }()
	next := testSession()
	next.Token = "osd-the-replacement-token"
	err := saveSession(path, next)
	if err == nil {
		t.Fatal("the save must fail when the rename fails")
	}
	if strings.Contains(err.Error(), next.Token) || strings.Contains(err.Error(), testToken) {
		t.Errorf("error holds a token: %v", err)
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(before) {
		t.Errorf("the old file changed:\n%s\nwas\n%s", after, before)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 || entries[0].Name() != "openscale.json" {
		names := []string{}
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("a temporary file was left behind: %v", names)
	}
}

// A directory that cannot be made fails the save without touching anything.
func TestSaveSessionFailsWhenTheDirectoryCannotBeMade(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := saveSession(filepath.Join(blocker, "sub", "openscale.json"), testSession())
	if err == nil || strings.Contains(err.Error(), testToken) {
		t.Errorf("err = %v, want a failure that holds no token", err)
	}
	if err := saveSession("", testSession()); err == nil {
		t.Error("a save with no path must fail")
	}
	if err := saveSession(filepath.Join(dir, "x.json"), Session{}); err == nil {
		t.Error("a save with no token must fail")
	}
}

// A symlinked file is written through, so a dotfile manager keeps its link.
func TestSaveSessionWritesThroughASymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	dir := t.TempDir()
	real := filepath.Join(dir, "real.json")
	link := filepath.Join(dir, "openscale.json")
	if err := os.WriteFile(real, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := saveSession(link, testSession()); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the symlink was replaced by a file")
	}
	if got, _ := loadSession(real); got.Token != testToken {
		t.Errorf("the target holds %+v", got)
	}
}

// A missing file, an empty file and an empty token are all "not signed in", and
// none of them is an error.
func TestMissingOrEmptySessionIsNotSignedIn(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]*string{"missing": nil, "zero bytes": ptr(""), "blank": ptr("  \n"), "empty token": ptr(`{"token":"","account_id":"a"}`)} {
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".json")
		if content != nil {
			if err := os.WriteFile(path, []byte(*content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		got, err := loadSession(path)
		if err != nil || got.SignedIn() {
			t.Errorf("%s: load = %+v, %v; want not signed in and no error", name, got, err)
		}
	}
	if got, err := loadSession(""); err != nil || got.SignedIn() {
		t.Errorf("no path: %+v, %v", got, err)
	}
	if err := removeSession(filepath.Join(dir, "never-existed.json")); err != nil {
		t.Errorf("removing a missing file: %v", err)
	}
}

func ptr(s string) *string { return &s }

// A file that is not valid JSON is an error that names the path and no byte of the
// file: encoding/json quotes the byte it stops at, which may be the token's.
func TestCorruptSessionErrorHoldsNoContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "openscale.json")
	for _, content := range []string{`{"token":"` + testToken + `",`, `{"token": ` + testToken + `}`, `[` + testToken + `]`, testToken} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := loadSession(path)
		if err == nil {
			t.Errorf("%q: want an error", content)
			continue
		}
		if strings.Contains(err.Error(), testToken) || strings.Contains(err.Error(), "osd-") {
			t.Errorf("%q: error holds the content: %v", content, err)
		}
		if !strings.Contains(err.Error(), path) {
			t.Errorf("error does not name the path: %v", err)
		}
	}
}

// Every way of printing or encoding a Session leaves the token out.
func TestSessionNeverPrintsItsToken(t *testing.T) {
	s := testSession()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	outputs := []string{
		string(b), s.String(), s.GoString(),
		fmt.Sprintf("%v", s), fmt.Sprintf("%+v", s), fmt.Sprintf("%#v", s), fmt.Sprintf("%s", s),
		fmt.Sprintf("%v", &s), fmt.Sprintf("%+v", []Session{s}), fmt.Sprint(map[string]Session{"k": s}),
	}
	for _, out := range outputs {
		if strings.Contains(out, testToken) {
			t.Errorf("a printed Session holds the token: %s", out)
		}
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m["signed_in"] != true || m["account_id"] != "acct_1" {
		t.Errorf("session JSON = %v", m)
	}
}

// ConfigureFromEnv points the Registry at the sign-in file, the same way the server
// and the CLI do, and an environment with no home keeps none.
func TestConfigureFromEnvSetsTheSessionFile(t *testing.T) {
	r := NewRegistry()
	r.ConfigureFromEnv(env(map[string]string{"CPAMI_OPENSCALE_SESSION": "/tmp/os.json"}))
	if r.SessionFile != "/tmp/os.json" {
		t.Errorf("SessionFile = %q", r.SessionFile)
	}
	r = NewRegistry()
	r.ConfigureFromEnv(env(map[string]string{"XDG_CONFIG_HOME": "/xdg"}))
	if r.SessionFile != filepath.Join("/xdg", "cpami", "openscale.json") {
		t.Errorf("SessionFile = %q", r.SessionFile)
	}
	r = NewRegistry()
	r.ConfigureFromEnv(env(nil))
	if r.SessionFile != "" {
		t.Errorf("no home must keep no file, got %q", r.SessionFile)
	}
	if NewRegistry().SessionFile != "" {
		t.Error("a new Registry must read no file until it is configured")
	}
}
