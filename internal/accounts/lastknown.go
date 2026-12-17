package accounts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// The provider's usage endpoint is the only place a subscription's real quota
// comes from. When it throttles CPAMI (HTTP 429) or CPAMI restarts, the last
// reading that worked is kept here rather than dropping to an older gateway
// header or to "not reported". The reading keeps the time it was last live, so a
// page shows how old it is and never passes it off as a fresh one.

const lastKnownFileName = "quota.json"

const lastKnownVersion = 1

// LastKnownPath is where CPAMI keeps the last good observation per credential:
// $XDG_CACHE_HOME/cpami/quota.json, else ~/.cache/cpami/quota.json, or
// %LOCALAPPDATA%\cpami\quota.json on Windows. CPAMI_CACHE_FILE names another
// path. Empty when there is no home directory to put it in, and then nothing is
// kept. It is derived data, so it sits in the cache directory, not in the OS
// tree and not beside the config file.
func LastKnownPath(getenv func(string) string, goos string) string {
	if p := getenv("CPAMI_CACHE_FILE"); p != "" {
		return p
	}
	if base := getenv("XDG_CACHE_HOME"); base != "" {
		return filepath.Join(base, "cpami", lastKnownFileName)
	}
	if home := cacheHome(getenv, goos); home != "" {
		return filepath.Join(home, "cpami", lastKnownFileName)
	}
	return ""
}

// cacheHome is the user's cache root: LOCALAPPDATA on Windows, else HOME with
// .cache below it, the XDG default.
func cacheHome(getenv func(string) string, goos string) string {
	if goos == "windows" {
		if base := getenv("LOCALAPPDATA"); base != "" {
			return base
		}
		if home := getenv("USERPROFILE"); home != "" {
			return filepath.Join(home, ".cache")
		}
		return ""
	}
	if home := getenv("HOME"); home != "" {
		return filepath.Join(home, ".cache")
	}
	return ""
}

// lastKnown is the file: per gateway credential handle, the last observation
// that worked and the error of the last refresh that failed.
type lastKnown struct {
	Version      int                        `json:"version"`
	Observations map[string]lastObservation `json:"observations"`
}

// lastObservation is one credential's last good quota reading and when it was
// live, plus the error of the last refresh attempt if that failed.
type lastObservation struct {
	Quota      Quota  `json:"quota"`
	ObservedAt string `json:"observed_at"` // when the value was last live
	LastError  string `json:"last_error,omitempty"`
	FailedAt   string `json:"failed_at,omitempty"`
}

// loadLastKnownLocked fills the usage map with every saved observation, so the
// first read after a restart has a last known value to fall back to. Called with
// usageMu held. A missing, unreadable or malformed file is no saved observation,
// never a failed read.
func (r *Registry) loadLastKnownLocked() {
	if r.knownLoaded {
		return
	}
	r.knownLoaded = true
	if r.LastKnownFile == "" {
		return
	}
	raw, errRead := os.ReadFile(r.LastKnownFile)
	if errRead != nil {
		return
	}
	var file lastKnown
	if errUnmarshal := json.Unmarshal(raw, &file); errUnmarshal != nil || file.Version != lastKnownVersion {
		return
	}
	if r.usage == nil {
		r.usage = map[string]usageEntry{}
	}
	for authIndex, obs := range file.Observations {
		if authIndex == "" {
			continue
		}
		if _, ok := r.usage[authIndex]; ok {
			continue
		}
		r.usage[authIndex] = usageEntry{quota: obs.Quota, failed: obs.LastError}
	}
}

// noteLastKnown records one observation under usageMu: a successful refresh
// replaces the reading and clears the error; a failed one keeps the reading and
// its time and records why it failed. Returns the file bytes to write, or nil
// when there is nothing to keep.
func (r *Registry) noteLastKnownLocked(authIndex string, quota Quota, failure string) []byte {
	if r.LastKnownFile == "" || authIndex == "" {
		return nil
	}
	file := lastKnown{Version: lastKnownVersion, Observations: map[string]lastObservation{}}
	if raw, errRead := os.ReadFile(r.LastKnownFile); errRead == nil {
		var old lastKnown
		if errUnmarshal := json.Unmarshal(raw, &old); errUnmarshal == nil && old.Version == lastKnownVersion {
			file = old
		}
	}
	if file.Observations == nil {
		file.Observations = map[string]lastObservation{}
	}
	obs := file.Observations[authIndex]
	now := time.Now().UTC().Format(time.RFC3339)
	if failure == "" {
		observedAt := now
		if quota.Window != nil && quota.Window.ObservedAt != "" {
			observedAt = quota.Window.ObservedAt
		}
		obs = lastObservation{Quota: quota, ObservedAt: observedAt}
	} else {
		obs.LastError = failure
		obs.FailedAt = now
		if obs.ObservedAt == "" {
			obs.ObservedAt = now
		}
	}
	file.Observations[authIndex] = obs
	raw, errMarshal := json.MarshalIndent(file, "", " ")
	if errMarshal != nil {
		return nil
	}
	return raw
}

// writeLastKnown replaces the file atomically, readable by the owner alone: it
// holds quota figures and a credential handle, never a token.
func writeLastKnown(path string, raw []byte) {
	if path == "" || len(raw) == 0 {
		return
	}
	dir := filepath.Dir(path)
	if errMkdir := os.MkdirAll(dir, 0o700); errMkdir != nil {
		return
	}
	tmp := path + ".tmp"
	if errWrite := os.WriteFile(tmp, raw, 0o600); errWrite != nil {
		return
	}
	_ = os.Rename(tmp, path)
}
