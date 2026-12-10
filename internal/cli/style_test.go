package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// TestPaintIsTheOnlyDifference: a buffer never gets escapes, and a styled value
// keeps its padding inside the escape codes so the columns still line up.
func TestPaintIsTheOnlyDifference(t *testing.T) {
	// lipgloss strips colour when it cannot see a terminal, which a test never
	// has, so the profile is forced for this check only.
	lipgloss.SetColorProfile(termenv.ANSI)
	defer lipgloss.SetColorProfile(termenv.Ascii)
	if got := paint(false, styleKey, "get  "); got != "get  " {
		t.Errorf("plain paint = %q, want the text unchanged", got)
	}
	styled := paint(true, styleKey, "get  ")
	if !strings.Contains(styled, "\x1b[") {
		t.Fatalf("styled paint has no escape: %q", styled)
	}
	if !strings.HasSuffix(styled, "get  \x1b[0m") {
		t.Errorf("the padding must stay inside the style: %q", styled)
	}
}

// TestStyledRefusesABuffer: a test's buffer, a pipe or a log is not a terminal,
// so the bytes are exactly what a person sees minus the colour.
func TestStyledRefusesABuffer(t *testing.T) {
	r := &runner{out: &bytes.Buffer{}, getenv: func(string) string { return "" }}
	if r.styled(r.out) {
		t.Error("a buffer must not be styled")
	}
}
