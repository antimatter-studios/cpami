package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// SettingKind is the type of one allowlisted setting. CPAMI sets these one at a
// time on the gateway's own single-field routes; it never writes the config file.
type SettingKind string

const (
	SettingBool   SettingKind = "bool"
	SettingInt    SettingKind = "int"
	SettingString SettingKind = "string"
)

// Setting is one key, its type and its value as the gateway answered it.
type Setting struct {
	Key   string          `json:"key"`
	Kind  SettingKind     `json:"kind"`
	Value json.RawMessage `json:"value"`
}

// SettingKeys is the allowlist: the fields CPAMI may show and set. Each is its
// own route on the gateway, so there is no config file to parse and no field
// outside this list can be touched.
var SettingKeys = []struct {
	Key  string
	Kind SettingKind
}{
	{"logging-to-file", SettingBool},
	{"usage-statistics-enabled", SettingBool},
	{"request-log", SettingBool},
	{"request-retry", SettingInt},
	{"max-retry-credentials", SettingInt},
	{"max-retry-interval", SettingInt},
	{"force-model-prefix", SettingBool},
	{"ws-auth", SettingBool},
}

func settingKind(key string) (SettingKind, bool) {
	for _, s := range SettingKeys {
		if s.Key == key {
			return s.Kind, true
		}
	}
	return "", false
}

// Settings reads the allowlist, one GET each. A gateway that does not answer a
// route leaves that setting out rather than inventing a value.
func (r *Registry) Settings(ctx context.Context) ([]Setting, error) {
	if r.GatewayURL == "" || r.GatewayKey == "" {
		return nil, fmt.Errorf("the gateway is not configured")
	}
	base := strings.TrimRight(r.GatewayURL, "/") + "/v0/management/"
	out := make([]Setting, 0, len(SettingKeys))
	for _, s := range SettingKeys {
		var raw map[string]json.RawMessage
		if err := r.getJSON(ctx, base+s.Key, r.GatewayKey, &raw); err != nil {
			var he *HTTPError
			if errors.As(err, &he) && he.Status == http.StatusNotFound {
				continue // an older gateway: no such field
			}
			return out, err
		}
		if v, ok := raw[s.Key]; ok {
			out = append(out, Setting{Key: s.Key, Kind: s.Kind, Value: v})
		}
	}
	return out, nil
}

// SetSetting writes one allowlisted field with the type its kind requires. An
// unknown key, or a value of the wrong type, is refused here before any call.
func (r *Registry) SetSetting(ctx context.Context, key string, value json.RawMessage) (Setting, error) {
	kind, ok := settingKind(key)
	if !ok {
		return Setting{}, fmt.Errorf("%q is not one of the settings CPAMI may set", key)
	}
	if !validSettingValue(kind, value) {
		return Setting{}, fmt.Errorf("%q needs a value of type %s", key, kind)
	}
	if r.GatewayURL == "" || r.GatewayKey == "" {
		return Setting{}, fmt.Errorf("the gateway is not configured")
	}
	body := map[string]json.RawMessage{"value": value}
	var discard map[string]json.RawMessage
	if err := r.doJSON(ctx, http.MethodPut, strings.TrimRight(r.GatewayURL, "/")+"/v0/management/"+key, r.GatewayKey, body, &discard); err != nil {
		return Setting{}, err
	}
	// Read it back, so the answer is the gateway's, not the value that was sent.
	list, err := r.Settings(ctx)
	if err != nil {
		return Setting{}, err
	}
	for _, s := range list {
		if s.Key == key {
			return s, nil
		}
	}
	return Setting{}, fmt.Errorf("the gateway no longer reports %q", key)
}

// ValidSettingValue reports whether key is allowlisted and value has its type.
func ValidSettingValue(key string, value json.RawMessage) bool {
	kind, ok := settingKind(key)
	return ok && validSettingValue(kind, value)
}

// validSettingValue checks the shape without trusting the caller's type.
func validSettingValue(kind SettingKind, value json.RawMessage) bool {
	if len(value) == 0 {
		return false
	}
	var v any
	if err := json.Unmarshal(value, &v); err != nil {
		return false
	}
	switch kind {
	case SettingBool:
		_, ok := v.(bool)
		return ok
	case SettingInt:
		f, ok := v.(float64)
		return ok && f == float64(int64(f))
	case SettingString:
		_, ok := v.(string)
		return ok
	}
	return false
}
