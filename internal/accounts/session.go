package accounts

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"cpami/internal/config"
)

// The OpenScale device sign-in token is the second secret CPAMI keeps, and the
// only one it writes. /api/cli/plan refuses the API key the gateway holds
// (401 login_required), so live concurrency needs a token the owner approves in a
// browser once. It lives in one small file beside the config file:
//
//	{"token": "…", "account_id": "…", "email": "…", "saved_at": "<RFC3339>"}
//
// The file is 0600 in a 0700 directory, replaced atomically, and its path is
// $XDG_CONFIG_HOME/cpami/openscale.json, else ~/.config/cpami/openscale.json, or
// %USERPROFILE%\.config\cpami\openscale.json on Windows. CPAMI_OPENSCALE_SESSION
// names another path. A missing file means "not signed in"; it is not an error.
//
// The token never leaves this file except in the one header of the plan read,
// which goes to the gateway. Nothing here prints it: not an error, not JSON, not
// a format verb.

// sessionFileName sits beside config.json.
const sessionFileName = "openscale.json"

// SessionPath is where the OpenScale sign-in is kept: CPAMI_OPENSCALE_SESSION, else
// openscale.json in the config directory. goos is runtime.GOOS in production. It
// returns "" when there is no home directory to put it in, and then nothing is kept.
func SessionPath(getenv func(string) string, goos string) string {
	if p := getenv("CPAMI_OPENSCALE_SESSION"); p != "" {
		return p
	}
	cfg := config.DefaultPath(getenv, goos)
	if cfg == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(cfg), sessionFileName)
}

// Session is a stored OpenScale sign-in. Token is a secret: every way of printing
// or encoding a Session leaves it out.
type Session struct {
	Token     string
	AccountID string
	Email     string
	SavedAt   time.Time
}

// SignedIn reports whether the session holds a token. A file with an empty token
// is the same as no file.
func (s Session) SignedIn() bool { return s.Token != "" }

// String names the session without its token, so %v, %+v and %s are safe.
func (s Session) String() string {
	if !s.SignedIn() {
		return "openscale session: none"
	}
	return "openscale session: account " + s.AccountID
}

// GoString keeps %#v from printing the token.
func (s Session) GoString() string { return s.String() }

// MarshalJSON writes the session without its token. The file is written by
// saveSession, which owns the one encoding that holds the token.
func (s Session) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		AccountID string `json:"account_id,omitempty"`
		Email     string `json:"email,omitempty"`
		SavedAt   string `json:"saved_at,omitempty"`
		SignedIn  bool   `json:"signed_in"`
	}{s.AccountID, s.Email, stampTime(s.SavedAt), s.SignedIn()})
}

func stampTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// sessionFile is the file's own shape.
type sessionFile struct {
	Token     string `json:"token"`
	AccountID string `json:"account_id"`
	Email     string `json:"email"`
	SavedAt   string `json:"saved_at"`
}

// loadSession reads the stored sign-in. A missing file, an empty file and a file
// with an empty token all give the zero Session and no error: the owner is not
// signed in. A file that is not valid JSON is an error that names the path and
// never a byte of the file, because encoding/json quotes the byte it stops at and
// that byte may be the start of the token.
func loadSession(path string) (Session, error) {
	if path == "" {
		return Session{}, nil
	}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Session{}, nil
	case err != nil:
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return Session{}, fmt.Errorf("openscale session %s: %v", path, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return Session{}, nil
	}
	var f sessionFile
	if err := json.Unmarshal(data, &f); err != nil {
		return Session{}, fmt.Errorf("openscale session %s: not a valid session file", path)
	}
	s := Session{Token: f.Token, AccountID: f.AccountID, Email: f.Email}
	if t, err := time.Parse(time.RFC3339, f.SavedAt); err == nil {
		s.SavedAt = t
	}
	if !s.SignedIn() {
		return Session{}, nil
	}
	return s, nil
}

// renameFile is os.Rename; a test swaps it to prove a failed save leaves the old file.
var renameFile = os.Rename

// saveSession writes the sign-in atomically: a temporary file in the same
// directory (0600), then a rename over the old file, so a failure at any step
// leaves the old file as it was and no temporary file behind. A directory it
// creates is 0700. A symlinked file is written through, so a dotfile manager keeps
// its link. Its errors never hold the token: they come from the file system and
// name the path.
func saveSession(path string, s Session) error {
	if path == "" {
		return errors.New("there is no place to keep the OpenScale sign-in: set CPAMI_OPENSCALE_SESSION")
	}
	if !s.SignedIn() {
		return errors.New("refusing to save a sign-in with no token")
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return stripPath(err)
	}
	saved := s.SavedAt
	if saved.IsZero() {
		saved = time.Now()
	}
	data, err := json.MarshalIndent(sessionFile{
		Token: s.Token, AccountID: s.AccountID, Email: s.Email, SavedAt: stampTime(saved),
	}, "", "  ")
	if err != nil {
		return errors.New("could not encode the OpenScale sign-in")
	}
	tmp, err := os.CreateTemp(dir, ".openscale-*.tmp") // 0600
	if err != nil {
		return stripPath(err)
	}
	abandon := func(err error) error {
		tmp.Close()
		os.Remove(tmp.Name())
		return stripPath(err)
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		return abandon(err)
	}
	if err := tmp.Sync(); err != nil {
		return abandon(err)
	}
	if err := tmp.Close(); err != nil {
		return abandon(err)
	}
	if err := renameFile(tmp.Name(), path); err != nil {
		return abandon(err)
	}
	return nil
}

// removeSession forgets the sign-in. A file that is already gone is fine.
func removeSession(path string) error {
	if path == "" {
		return nil
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return stripPath(err)
	}
	return nil
}

// stripPath passes a file-system error through (a *fs.PathError or *os.LinkError
// names the files, never their content) and replaces any other error with a fixed
// sentence, so no text of unknown origin reaches a message next to the token.
func stripPath(err error) error {
	var pe *fs.PathError
	var le *os.LinkError
	if errors.As(err, &pe) || errors.As(err, &le) {
		return err
	}
	return errors.New("the OpenScale sign-in file could not be written")
}

// loadSession reads this registry's sign-in. A registry with no SessionFile has
// none and keeps none.
func (r *Registry) loadSession() (Session, error) { return loadSession(r.SessionFile) }
