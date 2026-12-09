package accounts

import (
	"context"
	"errors"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"
)

// pulseBuckets is how many 10-minute buckets the pulse reports: the last two hours.
const pulseBuckets = 12

// PulseBucket is the requests the gateway served in one of its 10-minute
// buckets, summed over every credential.
type PulseBucket struct {
	Time    string `json:"time"` // the gateway's own label, "23:30-23:40"
	Success int64  `json:"success"`
	Failed  int64  `json:"failed"`
}

// Pulse is how busy the gateway has been over its most recent 10-minute buckets.
// Error is set, and everything else is zero, when the gateway could not be read;
// the shape never changes, so a caller can keep drawing the last value it had.
type Pulse struct {
	AsOf     time.Time     `json:"as_of"`
	Buckets  []PulseBucket `json:"buckets"` // oldest first, never null
	Success  int64         `json:"success"`
	Failed   int64         `json:"failed"`
	Requests int64         `json:"requests"` // Success + Failed over Buckets
	Error    string        `json:"error,omitempty"`
}

// Pulse reads the gateway's per-credential recent_requests lists in one call to
// GET /v0/management/auth-files and sums them by bucket time.
//
// The gateway has no live counter: its request log is off, and
// /v0/management/api-key-usage holds the upstream provider keys as JSON map keys,
// so it is never called. The auth-files read decodes recent_requests and nothing
// else, so no credential field of any kind is held, and the error text is
// written here without the gateway's address.
func (r *Registry) Pulse(ctx context.Context) Pulse {
	p := Pulse{AsOf: time.Now().UTC().Truncate(time.Second), Buckets: []PulseBucket{}}
	if r.GatewayURL == "" || r.GatewayKey == "" {
		p.Error = "the gateway is not configured"
		return p
	}
	var body struct {
		Files []struct {
			Recent []PulseBucket `json:"recent_requests"`
		} `json:"files"`
	}
	if err := r.getJSON(ctx, strings.TrimRight(r.GatewayURL, "/")+"/v0/management/auth-files", r.GatewayKey, &body); err != nil {
		p.Error = pulseError(err)
		return p
	}

	// Sum by bucket label. first keeps the order labels were met in, which is the
	// fallback order for a label that is not a clock time.
	sums := map[string]*PulseBucket{}
	var first []string
	for _, f := range body.Files {
		for _, b := range f.Recent {
			s, ok := sums[b.Time]
			if !ok {
				s = &PulseBucket{Time: b.Time}
				sums[b.Time] = s
				first = append(first, b.Time)
			}
			s.Success += b.Success
			s.Failed += b.Failed
		}
	}
	for _, label := range inTimeOrder(first) {
		p.Buckets = append(p.Buckets, *sums[label])
	}
	if len(p.Buckets) > pulseBuckets {
		p.Buckets = p.Buckets[len(p.Buckets)-pulseBuckets:]
	}
	for _, b := range p.Buckets {
		p.Success += b.Success
		p.Failed += b.Failed
	}
	p.Requests = p.Success + p.Failed
	return p
}

// pulseError says why the read failed without the gateway's address.
func pulseError(err error) string {
	var he *HTTPError
	var ne net.Error
	switch {
	case errors.As(err, &he):
		return "the gateway answered HTTP " + strconv.Itoa(he.Status)
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return "the gateway did not answer in time"
	case errors.Is(err, context.Canceled):
		return "the read was cancelled"
	}
	return "the gateway could not be read"
}

// inTimeOrder sorts bucket labels oldest first. A label is "HH:MM-HH:MM" on a
// 24-hour clock, so "00:10-00:20" is newer than "23:50-00:00". The buckets cover
// a short stretch of one day, so the stretch starts just after the longest gap
// in the clock between two bucket starts; that gap is the part of the day the
// buckets do not cover. A label that is not a clock time goes last, in the order
// it was met.
func inTimeOrder(labels []string) []string {
	type item struct {
		label string
		start int // minutes past midnight, or -1
	}
	items := make([]item, len(labels))
	var starts []int
	seen := map[int]bool{}
	for i, l := range labels {
		items[i] = item{l, startMinute(l)}
		if m := items[i].start; m >= 0 && !seen[m] {
			seen[m] = true
			starts = append(starts, m)
		}
	}
	sort.Ints(starts)

	origin := 0
	if len(starts) > 0 {
		origin = starts[0]
		widest := starts[0] + 24*60 - starts[len(starts)-1] // the gap across midnight
		for i := 0; i+1 < len(starts); i++ {
			if gap := starts[i+1] - starts[i]; gap > widest {
				widest, origin = gap, starts[i+1]
			}
		}
	}
	rank := func(it item) int {
		if it.start < 0 {
			return 24 * 60
		}
		return (it.start - origin + 24*60) % (24 * 60)
	}
	sort.SliceStable(items, func(i, j int) bool { return rank(items[i]) < rank(items[j]) })
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.label
	}
	return out
}

// startMinute reads the start of an "HH:MM-HH:MM" label as minutes past
// midnight, or -1 when the label is not one.
func startMinute(label string) int {
	from, _, _ := strings.Cut(label, "-")
	h, m, ok := strings.Cut(strings.TrimSpace(from), ":")
	hh, herr := strconv.Atoi(h)
	mm, merr := strconv.Atoi(m)
	if !ok || herr != nil || merr != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return -1
	}
	return hh*60 + mm
}
