package web

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

// When is the sentence a person reads: how long from now and the clock time.
// The raw RFC3339 belongs in the title, never in the sentence.
func TestWhenInWords(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 35, 29, 0, time.UTC)
	b := boardView{now: now}
	got := b.When("2026-12-16T11:59:59.728380+00:00")
	want := "in 1 h 24 min (Wed 16 Dec, 11:59Z)"
	if got != want {
		t.Errorf("When = %q, want %q", got, want)
	}
	if got := b.When("2026-12-16T10:00:00Z"); got != "35 min ago" {
		t.Errorf("a past reset = %q, want %q", got, "35 min ago")
	}
	if got := b.When(""); got != "" {
		t.Errorf("no time = %q, want empty", got)
	}
}

// The window reading speaks in words: "97% used of 7-day window, resets in …
// (Wed 16 Dec, 11:59Z), as of just now", with the timestamp only on title.
func TestReadingHasNoRawTimestamp(t *testing.T) {
	reg, _ := fixtureRegistry(t)
	rec := get(New(reg), "/")
	body := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	start := strings.Index(body, `<p class="reading"><b>42%</b> used of 7-day window`)
	if start < 0 {
		t.Fatalf("the reading line is missing:\n%s", body[:min(len(body), 2000)])
	}
	line := body[start : start+strings.Index(body[start:], "</p>")]
	// The timestamp may sit in a title, never in the text a person reads.
	text := stripTags(line)
	for _, raw := range []string{"T10:", "T09:", "+00:00", "2026-"} {
		if strings.Contains(text, raw) {
			t.Errorf("the reading still shows a raw timestamp %q: %s", raw, text)
		}
	}
	for _, want := range []string{"resets ", "as of "} {
		if !strings.Contains(text, want) {
			t.Errorf("the reading does not say %q: %s", want, text)
		}
	}
	if !strings.Contains(line, `title="`) {
		t.Errorf("the exact timestamp is not kept on the title: %s", line)
	}
}

// stripTags leaves the text a person reads, without the attributes.
func stripTags(s string) string {
	tag := regexp.MustCompile(`<[^>]*>`)
	return tag.ReplaceAllString(s, "")
}
