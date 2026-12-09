package accounts

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

// Redacted is what a secret becomes. It is the only thing CPAMI ever prints in
// place of a key, a token or a password: never a prefix, a suffix or a length.
const Redacted = "[redacted]"

// The rule in one place: CPAMI's own output never carries a gateway secret, so a
// gateway answer is either decoded into typed fields that cannot hold one (every
// adapter in this package does that) or passed through the helpers below before
// any part of it is shown, returned or logged.
//
// The helpers decide by the NAME of a key, never by the shape of a value. A
// pattern over values would one day match a model id such as "claude-opus-5-5";
// a name is either a secret's or it is not.

// secretNames are the key names that always hold a secret, whatever they hold.
// The comparison is on the lower-case name with "_" read as "-".
var secretNames = map[string]bool{
	"api-key":       true,
	"api-keys":      true,
	"apikey":        true,
	"token":         true,
	"access-token":  true,
	"refresh-token": true,
	"client-secret": true,
	"password":      true,
	"secret":        true,
	"authorization": true,
}

// secretSuffixes end the name of a key that holds a secret: "claude-api-key",
// "x-api-key", "id_token", "private-key", "access-keys".
var secretSuffixes = []string{"-key", "-keys", "-token", "-secret", "-password"}

func canon(name string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(name)), "_", "-")
}

// IsSecretKey reports whether a JSON key name holds a secret: one of the fixed
// names (api-key, token, access-token, refresh-token, client-secret, password,
// secret, authorization, and the plural api-keys), or any name that ends in -key,
// -keys, -token, -secret or -password, with "_" and "-" alike.
//
// It is a rule about the name only. A model id is a value, or the name of a map
// entry, and never ends in one of those words, so "claude-opus-5-5" is not a
// secret anywhere.
func IsSecretKey(name string) bool {
	n := canon(name)
	if secretNames[n] {
		return true
	}
	return hasSecretSuffix(n)
}

func hasSecretSuffix(n string) bool {
	for _, s := range secretSuffixes {
		if strings.HasSuffix(n, s) {
			return true
		}
	}
	return false
}

// blank reports whether the value under name is replaced as a whole. A fixed name
// always is. A name that only ends like a secret's ("model-key") is blanked unless
// its value is an object: an object under such a name is a map of names (model
// names, say) and not a secret, so it is read through and only the secrets inside
// it are blanked.
func blank(name string, v any) bool {
	n := canon(name)
	if secretNames[n] {
		return true
	}
	if !hasSecretSuffix(n) {
		return false
	}
	_, isMap := v.(map[string]any)
	return !isMap
}

// RedactValue returns a copy of a decoded JSON value (map[string]any, []any,
// string, json.Number or float64, bool, nil) in which every value under a secret
// key name is Redacted. The input is not changed.
func RedactValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			if blank(k, e) {
				out[k] = Redacted
				continue
			}
			out[k] = RedactValue(e)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = RedactValue(e)
		}
		return out
	}
	return v
}

// RedactJSON returns raw with every secret value blanked. Numbers keep their
// text, and keys come out sorted. A body that is not JSON is an error and no
// part of it is returned.
func RedactJSON(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, errNotJSON
	}
	return json.Marshal(RedactValue(v))
}

// HoldsSecret reports whether a decoded JSON value still carries a value under a
// secret key name: anything there other than Redacted, an empty string, null or
// false. It is the check at the last step before CPAMI writes JSON, which fails
// closed: a response that holds a secret is not sent.
func HoldsSecret(v any) bool {
	switch t := v.(type) {
	case map[string]any:
		for k, e := range t {
			if blank(k, e) {
				if live(e) {
					return true
				}
				continue
			}
			if HoldsSecret(e) {
				return true
			}
		}
	case []any:
		for _, e := range t {
			if HoldsSecret(e) {
				return true
			}
		}
	}
	return false
}

// live reports whether a value under a secret name is a real value and not a
// placeholder or an empty one.
func live(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return false
	case string:
		return t != "" && t != Redacted
	}
	return true
}

// SecretValues lists every string held at or under a secret key of a decoded JSON
// value. RedactText uses it to find a secret that a gateway repeated inside a
// sentence, where no key name is left to go by.
func SecretValues(v any) []string {
	var out []string
	var leaves func(any)
	leaves = func(v any) {
		switch t := v.(type) {
		case string:
			out = append(out, t)
		case json.Number:
			out = append(out, t.String())
		case map[string]any:
			for k, e := range t {
				out = append(out, k) // a map of secrets is keyed by them (the key-usage map)
				leaves(e)
			}
		case []any:
			for _, e := range t {
				leaves(e)
			}
		}
	}
	var walk func(any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			for k, e := range t {
				if blank(k, e) {
					leaves(e)
					continue
				}
				walk(e)
			}
		case []any:
			for _, e := range t {
				walk(e)
			}
		}
	}
	walk(v)
	return out
}

// minSecret is the shortest value RedactText looks for by value. A shorter one
// ("a", "1") would blank ordinary words; it is still blanked wherever its key
// name or a "name: value" pair gives it away.
const minSecret = 4

// pairHead is the "name: " or "name=" or `"name":"` that starts a pair inside a
// sentence, and pairValue is the value after it. A value may start with a Bearer
// or Basic scheme, which goes with it. The name is decided by IsSecretKey, so it
// is the same rule as for JSON.
var (
	pairHead  = regexp.MustCompile(`([A-Za-z0-9_-]+)(["']?\s*[:=]\s*["']?)`)
	pairValue = regexp.MustCompile(`^(?:(?i:bearer|basic)\s+)?[^\s"',;}\]]+`)
)

// redactPairs blanks the value of every pair whose name is a secret. It scans
// left to right and moves past a separator only, never past a value it did not
// blank, so "failed: api-key: abc" still finds the api-key pair.
func redactPairs(s string) string {
	var b strings.Builder
	for {
		loc := pairHead.FindStringSubmatchIndex(s)
		if loc == nil {
			b.WriteString(s)
			return b.String()
		}
		end := loc[1]
		b.WriteString(s[:end])
		name := s[loc[2]:loc[3]]
		s = s[end:]
		if !IsSecretKey(name) {
			continue
		}
		if v := pairValue.FindString(s); v != "" {
			b.WriteString(Redacted)
			s = s[len(v):]
		}
	}
}

// bearerToken is a bare "Bearer <token>" with no name before it.
var bearerToken = regexp.MustCompile(`\b(Bearer|Basic)\s+[A-Za-z0-9._~+/=-]{8,}`)

// skKey is the "sk-…" form most upstream keys take. It needs 16 characters after
// "sk-" and a non-word character before it, so a word such as "task-runner" or a
// model id never matches.
var skKey = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}`)

// RedactText blanks the secrets in a sentence: each of values (as long as it has
// minSecret characters), every value whose name before ":" or "=" is a secret
// key name, a bare Bearer token, and an "sk-…" key. It never looks at anything
// else, so a model id passes through unchanged.
func RedactText(s string, values ...string) string {
	for _, v := range values {
		if len(v) >= minSecret {
			s = strings.ReplaceAll(s, v, Redacted)
		}
	}
	s = redactPairs(s)
	s = bearerToken.ReplaceAllString(s, "$1 "+Redacted)
	return skKey.ReplaceAllString(s, Redacted)
}

// cut keeps at most n bytes of s, on a character boundary. It is applied after
// redaction, never before: a cut through the middle of a secret would leave a
// prefix that no longer matches the secret.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !isRuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

var errNotJSON = errString("the gateway answered with something that is not JSON")

// errString is a constant error, so a package value of it cannot be changed.
type errString string

func (e errString) Error() string { return string(e) }
