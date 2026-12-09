package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// sessionTTL is how long a browser session lives, in the token and in the cookie.
const sessionTTL = 12 * time.Hour

// A session is a signed, self-contained token, so it needs no server state and
// survives a restart:
//
//	token   = base64url(payload) "." base64url(HMAC-SHA256(management key, base64url(payload)))
//	payload = {"exp": <unix seconds>}
//
// Only the holder of the management key can make a token. The key is never in the
// token, and changing the key invalidates every session at once.
type sessionPayload struct {
	Exp int64 `json:"exp"`
}

var b64 = base64.RawURLEncoding

// sign is the encoded MAC of an encoded payload.
func sign(key, payload string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(payload))
	return b64.EncodeToString(mac.Sum(nil))
}

// issueSession returns a session token for key that expires ttl after now.
func issueSession(key string, now time.Time, ttl time.Duration) string {
	body, _ := json.Marshal(sessionPayload{Exp: now.Add(ttl).Unix()})
	payload := b64.EncodeToString(body)
	return payload + "." + sign(key, payload)
}

// validSession reports whether token is a session that key signed and that has not
// expired at now. An empty key, an empty or malformed token and an expired one are
// all false. The MAC is compared in constant time, as the encoded strings, so a
// signature that differs only in an unused trailing bit is refused too.
func validSession(key, token string, now time.Time) bool {
	if key == "" || token == "" {
		return false
	}
	payload, sig, ok := strings.Cut(token, ".")
	if !ok || payload == "" || strings.Contains(sig, ".") {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(sig), []byte(sign(key, payload))) != 1 {
		return false
	}
	body, err := b64.DecodeString(payload)
	if err != nil {
		return false
	}
	var p sessionPayload
	if err := json.Unmarshal(body, &p); err != nil || p.Exp == 0 {
		return false
	}
	return now.Before(time.Unix(p.Exp, 0))
}

// signedIn reports whether the request carries a valid session cookie for key.
func signedIn(r *http.Request, key string) bool {
	c, err := r.Cookie(sessionCookie)
	return err == nil && validSession(key, c.Value, time.Now())
}
