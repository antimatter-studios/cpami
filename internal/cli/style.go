package cli

import (
	"io"
	"os"

	"github.com/charmbracelet/lipgloss"
)

// A terminal gets colour, bold keys and dim descriptions. A pipe, a log, --json
// or NO_COLOR gets the same text in plain columns, so `cut`, `awk`, a diff and a
// review still read it.
//
// There is deliberately no interactive TUI: nothing here waits for a keypress or
// takes over the screen. It is the output cpami already printed, styled.

var (
	styleHeading = lipgloss.NewStyle().Bold(true)
	styleKey     = lipgloss.NewStyle().Bold(true)
	styleDim     = lipgloss.NewStyle().Faint(true)
	styleSet     = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	styleUnset   = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
)

// styled reports whether w is a terminal that wants styling. NO_COLOR turns it
// off for everyone, and a writer that is not a file — a buffer in a test, a pipe
// to a log — is never styled.
func (r *runner) styled(w io.Writer) bool {
	if r.getenv("NO_COLOR") != "" {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// paint styles a value once it is already padded, so the escapes sit at its ends
// and the columns still line up.
func paint(on bool, style lipgloss.Style, text string) string {
	if !on {
		return text
	}
	return style.Render(text)
}
