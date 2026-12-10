// Package config is CPAMI's local config file: the same settings as the
// CPAMI_* environment variables, kept in one JSON file so a laptop does not need
// a shell profile full of keys.
//
// There are exactly three keys: the gateway CPAMI reads (gateway-url,
// management-key) and where CPAMI's own dashboard runs (dashboard-url, whose host
// and port cpami serve listens on). management-key is
// the only secret, and it is also the bearer CPAMI asks of its own callers: there
// is no separate CPAMI token. No provider key lives in the file: every provider
// is read through the gateway. The file adds no endpoint to the gateway.
//
// Precedence, per key: command-line flag > environment > config file > default.
// The file never overrides the environment, so a caller that sets only
// environment variables behaves exactly as it did before the file existed.
//
// The file is $XDG_CONFIG_HOME/cpami/config.json, or ~/.config/cpami/config.json,
// or %USERPROFILE%\.config\cpami\config.json on Windows. The path is built here
// and never with os.UserConfigDir, so macOS and Windows use the same layout as
// Linux. --config-file PATH and CPAMI_CONFIG_FILE override it.
//
// Errors never contain a value from the file. A broken file is reported by path
// and line only, because the line may hold a key.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Key is one setting. Name is the JSON key; Env is the environment variable that
// overrides it. Every value is a string.
type Key struct {
	Name        string
	Env         string
	Secret      bool   // redacted by List unless revealed
	Path        bool   // a file path; a leading ~ means the home directory
	Default     string // what applies when nothing sets it; empty: no default
	Description string // one line, shown by config get
}

// There is deliberately no default gateway: cpami is public, and a built-in
// address would publish where someone's gateway lives.
var keys = []Key{
	{Name: "gateway-url", Env: "CPAMI_GATEWAY_URL", Description: "URL of the CLIProxyAPI gateway cpami reads; required"},
	{Name: "management-key", Env: "CPAMI_MANAGEMENT_KEY", Secret: true, Description: "the gateway's management key; required"},
	{Name: "dashboard-url", Env: "CPAMI_DASHBOARD_URL", Default: "http://127.0.0.1:8099", Description: "where cpami serve runs the dashboard; it listens on this URL's host and port"},
	{Name: "base-path", Env: "CPAMI_BASE_PATH", Description: "the path the dashboard is mounted under, such as /dashboard; empty at the root"},
}

// renamed maps a key cpami no longer accepts to what replaced it, so an old
// file is told what to change instead of only that the key is unknown.
var renamed = map[string]string{
	"gateway":        "gateway-url",
	"management_key": "management-key",
	"addr":           "dashboard-url",
	"dashboard":      "dashboard-url",
}

// Renamed says what an old key is called now.
func Renamed(name string) (string, bool) {
	now, ok := renamed[name]
	return now, ok
}

var (
	byName = map[string]Key{}
	byEnv  = map[string]Key{}
)

func init() {
	for _, k := range keys {
		byName[k.Name] = k
		byEnv[k.Env] = k
	}
}

// Keys returns every known key, in the order List documents them.
func Keys() []Key { return append([]Key(nil), keys...) }

// Names returns the name of every known key.
func Names() []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = k.Name
	}
	return out
}

// Lookup finds a key by name.
func Lookup(name string) (Key, bool) {
	k, ok := byName[name]
	return k, ok
}

// UnknownKeyError names a key that is not a CPAMI setting.
type UnknownKeyError struct{ Name string }

func (e *UnknownKeyError) Error() string {
	if to, ok := renamed[e.Name]; ok {
		return fmt.Sprintf("config key %q is now %q", e.Name, to)
	}
	return fmt.Sprintf("unknown config key %q (known: %s)", e.Name, strings.Join(Names(), ", "))
}

// ValueError says why a value is not allowed for a key. It never holds the value.
type ValueError struct{ Key, Reason string }

func (e *ValueError) Error() string { return fmt.Sprintf("config key %q %s", e.Key, e.Reason) }

// Validate reports whether value may be stored under name. It returns an
// *UnknownKeyError or a *ValueError, and it checks the key before the value.
func Validate(name, value string) error {
	if _, ok := Lookup(name); !ok {
		return &UnknownKeyError{Name: name}
	}
	if value == "" {
		return &ValueError{Key: name, Reason: "needs a value; use config unset to remove it"}
	}
	if strings.ContainsAny(value, "\r\n") {
		return &ValueError{Key: name, Reason: "must be one line"} // config get prints one line
	}
	return nil
}

// DefaultPath is where the config file lives when neither --config-file nor
// CPAMI_CONFIG_FILE names one. goos is runtime.GOOS in production. It returns "" when
// there is no home directory to put it in.
func DefaultPath(getenv func(string) string, goos string) string {
	const dir, file = "cpami", "config.json"
	if base := getenv("XDG_CONFIG_HOME"); base != "" {
		return filepath.Join(base, dir, file)
	}
	if home := homeDir(getenv, goos); home != "" {
		return filepath.Join(home, ".config", dir, file)
	}
	return ""
}

// homeDir is the user's home: USERPROFILE on Windows, HOME elsewhere.
func homeDir(getenv func(string) string, goos string) string {
	if goos == "windows" {
		return getenv("USERPROFILE")
	}
	return getenv("HOME")
}

// ResolvePath applies --config-file, then CPAMI_CONFIG_FILE, then DefaultPath.
func ResolvePath(flagPath string, getenv func(string) string, goos string) string {
	if flagPath != "" {
		return flagPath
	}
	if p := getenv("CPAMI_CONFIG_FILE"); p != "" {
		return p
	}
	return DefaultPath(getenv, goos)
}

// Layered loads the config file (a missing file is fine) and returns a getenv
// that answers each CPAMI_* name from the environment first and the file second.
// Every other name passes through to getenv unchanged. With no usable path it
// returns getenv itself.
func Layered(flagPath string, getenv func(string) string, goos string) (func(string) string, error) {
	path := ResolvePath(flagPath, getenv, goos)
	if path == "" {
		return getenv, nil
	}
	f, err := Load(path)
	if err != nil {
		return nil, err
	}
	return f.Getenv(getenv, goos), nil
}

// File is a loaded config file. Path is where Save writes it.
type File struct {
	Path string
	vals map[string]string
}

// Error is a config file that cannot be used. It names the path and the line,
// and never a value.
type Error struct {
	Path string
	Line int // 0 when the problem is not on a line
	Msg  string
}

func (e *Error) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("config %s: line %d: %s", e.Path, e.Line, e.Msg)
	}
	return fmt.Sprintf("config %s: %s", e.Path, e.Msg)
}

// Load reads path. A missing file is an empty config, not an error.
func Load(path string) (*File, error) {
	f := &File{Path: path, vals: map[string]string{}}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return f, nil
	case err != nil:
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return nil, &Error{Path: path, Msg: err.Error()}
	}
	vals, perr := parse(data)
	if perr != nil {
		perr.Path = path
		return nil, perr
	}
	f.vals = vals
	return f, nil
}

// parse reads the JSON object in data. Its errors carry a line and a fixed
// message: encoding/json quotes the offending character, and that character may
// be the first byte of a key.
func parse(data []byte) (map[string]string, *Error) {
	vals := map[string]string{}
	if len(bytes.TrimSpace(data)) == 0 {
		return vals, nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	broken := func(err error) *Error {
		var se *json.SyntaxError
		eof := errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
			// encoding/json's fixed text for a stream that stops mid-object; every
			// other SyntaxError message quotes a byte of the input.
			(errors.As(err, &se) && se.Error() == "unexpected end of JSON input")
		switch {
		case eof:
			return &Error{Line: lineAt(data, int64(len(bytes.TrimRight(data, " \t\r\n")))), Msg: "unexpected end of file"}
		case errors.As(err, &se):
			return &Error{Line: lineAt(data, se.Offset-1), Msg: "invalid JSON"}
		}
		return &Error{Line: lineAt(data, dec.InputOffset()), Msg: "invalid JSON"}
	}

	tok, err := dec.Token()
	if err != nil {
		return nil, broken(err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, &Error{Line: 1, Msg: "must be a JSON object"}
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, broken(err)
		}
		name, _ := tok.(string)
		line := lineAt(data, dec.InputOffset())
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, broken(err)
		}
		if _, ok := Lookup(name); !ok {
			msg := fmt.Sprintf("unknown key %q", name)
			if to, ok := renamed[name]; ok {
				msg = fmt.Sprintf("key %q is now %q", name, to)
			}
			return nil, &Error{Line: line, Msg: msg}
		}
		if string(raw) == "null" {
			continue // null is the same as missing
		}
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, &Error{Line: line, Msg: fmt.Sprintf("%q must be a string", name)}
		}
		vals[name] = s
	}
	if _, err := dec.Token(); err != nil { // the closing brace
		return nil, broken(err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		off := int(dec.InputOffset())
		off += len(data[off:]) - len(bytes.TrimLeft(data[off:], " \t\r\n")) // the first stray byte
		return nil, &Error{Line: lineAt(data, int64(off)), Msg: "unexpected data after the JSON object"}
	}
	return vals, nil
}

// lineAt is the 1-based line of byte offset off.
func lineAt(data []byte, off int64) int {
	if off < 0 {
		off = 0
	}
	if off > int64(len(data)) {
		off = int64(len(data))
	}
	return bytes.Count(data[:off], []byte{'\n'}) + 1
}

// Get returns the value stored under name as the text an environment variable
// would hold. An empty string counts as unset.
func (f *File) Get(name string) (string, bool) {
	v := f.vals[name]
	return v, v != ""
}

// Set stores value under name. It does not write the file; call Save.
func (f *File) Set(name, value string) error {
	if err := Validate(name, value); err != nil {
		return err
	}
	f.vals[name] = value
	return nil
}

// Unset removes name and reports whether it was there.
func (f *File) Unset(name string) bool {
	_, was := f.Get(name)
	delete(f.vals, name)
	return was
}

// List returns every key that is set. Secrets are masked (see Mask) unless
// reveal is true.
func (f *File) List(reveal bool) map[string]string {
	out := map[string]string{}
	for _, k := range keys {
		v, ok := f.Get(k.Name)
		switch {
		case !ok:
		case k.Secret && !reveal:
			out[k.Name] = Mask(v)
		default:
			out[k.Name] = v
		}
	}
	return out
}

// Setting is one key as Show reports it: its value (masked when secret), or
// Set false when the file does not hold it.
type Setting struct {
	Key   Key
	Value string
	Set   bool
}

// Show returns every key the file can hold, in the fixed order, whether or not
// it is set, so the whole of the config is visible at once. Secrets are masked.
func (f *File) Show() []Setting {
	out := make([]Setting, 0, len(keys))
	for _, k := range keys {
		v, ok := f.Get(k.Name)
		if ok && k.Secret {
			v = Mask(v)
		}
		out = append(out, Setting{Key: k, Value: v, Set: ok})
	}
	return out
}

// maskKeep is how many leading characters of a secret Mask leaves readable:
// enough to tell two keys apart, far too few to use one.
const maskKeep = 4

// maskStars is the fixed run after the readable prefix, so the mask never says
// how long a secret is: one * per remaining character turned a 64-character key
// into sixty stars, which is a length disclosure on a screen anyone can see.
const maskStars = "****"

// Mask hides a secret: its first four characters, then a fixed four stars. A
// secret too short to give away only a small part of (eight characters or
// fewer) is all stars.
func Mask(secret string) string {
	r := []rune(secret)
	if len(r) <= 2*maskKeep {
		return strings.Repeat("*", len(r))
	}
	return string(r[:maskKeep]) + maskStars
}

// Getenv layers the file under getenv: a CPAMI_* name the environment leaves
// empty falls back to the file, with a leading ~ in a path key expanded to the
// home directory. Other names pass through. A nil File is a no-op.
func (f *File) Getenv(getenv func(string) string, goos string) func(string) string {
	if f == nil {
		return getenv
	}
	return func(name string) string {
		if v := getenv(name); v != "" {
			return v
		}
		k, ok := byEnv[name]
		if !ok {
			return ""
		}
		v, _ := f.Get(k.Name)
		if k.Path {
			v = expandHome(v, homeDir(getenv, goos))
		}
		return v
	}
}

// expandHome turns "~" and "~/x" into home and home/x. Without a home it leaves
// the path alone.
func expandHome(path, home string) string {
	if home == "" {
		return path
	}
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		return filepath.Join(home, path[2:])
	}
	return path
}

// rename is os.Rename; a test swaps it to prove a failed save leaves the old file.
var rename = os.Rename

// Save writes the file atomically: a temporary file in the same directory, then a
// rename over the old one, so a failure at any step leaves the old file as it
// was. The file is 0600 and a directory Save creates is 0700. A symlinked file
// is written through, so a dotfile manager keeps its link.
func (f *File) Save() error {
	path := f.Path
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(f.vals); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".config-*.tmp") // 0600
	if err != nil {
		return err
	}
	abandon := func(err error) error {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		return abandon(err)
	}
	if err := tmp.Sync(); err != nil {
		return abandon(err)
	}
	if err := tmp.Close(); err != nil {
		return abandon(err)
	}
	if err := rename(tmp.Name(), path); err != nil {
		return abandon(err)
	}
	return nil
}
