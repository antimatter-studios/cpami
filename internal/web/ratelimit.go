package web

import (
	"math"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// loginLimit is how many wrong keys one caller may try before the login form
// answers 429. The key is 64 hex characters, so guessing is hopeless anyway;
// the limit is there so a caller cannot use the form as a free request pump, and
// so a stolen machine cannot hammer the gateway through it.
const (
	loginLimit  = 10
	loginWindow = time.Minute
)

// limiter is a per-caller token bucket over a sliding window, in memory only.
// Keying it by the socket address (never X-Forwarded-For, which a caller
// controls) is enough: a deployment behind a proxy sees the proxy's address, so
// every caller shares one budget there, which is the safe direction.
type limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	now    func() time.Time
	hits   map[string][]time.Time
}

func newLimiter(max int, window time.Duration) *limiter {
	return &limiter{max: max, window: window, now: time.Now, hits: map[string][]time.Time{}}
}

// allow records one attempt and says whether it fits. A refusal carries the time
// until the next attempt fits, so the caller can be told to wait.
func (l *limiter) allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	cut := now.Add(-l.window)

	kept := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	l.hits[key] = kept

	if len(kept) >= l.max {
		wait := kept[0].Add(l.window).Sub(now)
		if wait < 0 {
			wait = 0
		}
		return false, wait
	}
	l.hits[key] = append(l.hits[key], now)
	// A map that only grows with distinct callers is a small leak; drop the
	// empty entries whenever it gets large.
	if len(l.hits) > 1024 {
		for k, v := range l.hits {
			if len(v) == 0 {
				delete(l.hits, k)
			}
		}
	}
	return true, 0
}

// caller is the socket address of the request, without its port. A request with
// no address is its own bucket, so a malformed RemoteAddr cannot share one with
// a real caller.
func caller(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || host == "" {
		return r.RemoteAddr
	}
	return host
}

// retryAfter is the header value for a 429, in whole seconds, at least one.
func retryAfter(d time.Duration) string {
	s := int(math.Ceil(d.Seconds()))
	if s < 1 {
		s = 1
	}
	return strconv.Itoa(s)
}
