// Command redact blacks out an account address in a screenshot and proves it
// is gone.
//
// Every capture in docs/history has a real address in it, and the repository
// is public, so a capture is redacted before it is committed. Run it from the
// repository root:
//
//	go run ./tools/redact docs/history/<capture>.png…
//
// For each image it reads the words with tesseract (on the image and on an
// inverted copy, because tesseract cannot read light text on a dark page),
// picks the private ones, blacks out the whole run, and reads the image again.
// It repeats until the second read finds nothing, and exits 1 if it cannot get
// there. Exit 0 means every image is clean. A capture is not committed until
// this tool reports clean.
//
// What counts as private: a word with an "@", a mail provider's domain
// (gmail, outlook, …), or a name fragment from -names. Text is compared with
// everything but letters and digits removed, so an address that OCR read
// without its dots ("chris alex thomas gmail com") is still found. A provider
// name (Claude, Codex, OpenRouter, …) or a status word is never blacked out.
//
// Stdlib only; the tesseract binary must be on PATH.
package main

import (
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// defaultNames are the name fragments of the account owner. They are matched
// without dots or spaces, so "chris.alex.thomas", "chris alex thomas" and
// "chrisalexthomas" all match. Override with -names or REDACT_NAMES.
const defaultNames = "chris,alex,thomas"

// maxPasses bounds the black-out and re-read loop for one image.
const maxPasses = 4

// A word is one word tesseract read, with its box in pixels.
type word struct {
	left, top, width, height int
	text                     string
}

func (w word) rect() image.Rectangle {
	return image.Rect(w.left, w.top, w.left+w.width, w.top+w.height)
}

// A matcher decides which words are private and which are never to be touched.
type matcher struct {
	names   []string       // normalised name fragments
	pattern *regexp.Regexp // optional extra pattern on the raw text
}

// mailDomains are the domain labels of mail providers. They are not API
// providers; an address ends in one of them.
var mailDomains = []string{"gmail", "googlemail", "hotmail", "outlook", "icloud", "yahoo", "protonmail"}

// tails are the last label of an address. OCR sometimes reads one as its own
// word, with the dot before it lost.
var tails = map[string]bool{
	"com": true, "net": true, "org": true, "edu": true, "io": true, "dev": true,
	"co": true, "uk": true, "de": true, "me": true, "app": true, "ai": true,
}

// protected words are never blacked out and never joined to a run: the
// providers the page lists and the status words it shows.
var protected = map[string]bool{
	"claude": true, "codex": true, "anthropic": true, "openai": true, "chatgpt": true,
	"openrouter": true, "openscale": true, "gemini": true,
	"usable": true, "closed": true, "open": true, "signed": true, "out": true,
	"waiting": true, "warning": true, "disabled": true, "enabled": true,
}

// norm keeps only lower-case letters and digits.
func norm(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func newMatcher(names, extra string) (matcher, error) {
	m := matcher{}
	for _, n := range strings.Split(names, ",") {
		if n = norm(n); len(n) >= 3 {
			m.names = append(m.names, n)
		}
	}
	if extra != "" {
		re, err := regexp.Compile("(?i)" + extra)
		if err != nil {
			return m, fmt.Errorf("bad pattern: %w", err)
		}
		m.pattern = re
	}
	return m, nil
}

func (m matcher) isProtected(w word) bool { return protected[norm(w.text)] }

// isPrivate reports whether a word on its own gives away an address.
func (m matcher) isPrivate(w word) bool {
	if m.isProtected(w) {
		return false
	}
	if emailLike(w.text) {
		return true
	}
	n := norm(w.text)
	for _, d := range mailDomains {
		if strings.Contains(n, d) {
			return true
		}
	}
	for _, name := range m.names {
		if strings.Contains(n, name) {
			return true
		}
	}
	return m.pattern != nil && m.pattern.MatchString(w.text)
}

// emailLike reports whether s has an "@" that looks like part of an address: at
// least two letters or digits after it, and either two before it or a dot after
// it ("a@b.c", "@corp.example"). Tesseract reads status dots, logos and icons as
// "@", "W@" or "@PSLCi)"; those must not count, or a capture with no address
// in it would be blacked out.
func emailLike(s string) bool {
	count := func(t string) (n int) {
		for _, r := range t {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				n++
			}
		}
		return n
	}
	for i, r := range s {
		if r != '@' {
			continue
		}
		after := s[i+1:]
		if count(after) >= 2 && (count(s[:i]) >= 2 || strings.Contains(after, ".")) {
			return true
		}
	}
	return false
}

func (m matcher) isFragment(w word) bool {
	return strings.ContainsAny(w.text, ".@") || tails[norm(w.text)]
}

// plan returns the boxes to black out for a list of words: each private word
// grown across the words that belong to the same address.
//
// A word joins a run only on the same baseline. Right against the run (a
// contiguous tail such as "com") it joins whatever it reads. A little further
// away (the gap a dropped dot leaves, or the cell between "chris.alex.thomas"
// and "@gmail.com") only a private word or a fragment of an address joins. A
// protected word never joins, so a provider name next to an address stays
// readable.
func plan(words []word, m matcher) []image.Rectangle {
	var runs []word
	for _, w := range words {
		if m.isPrivate(w) {
			runs = append(runs, w)
		}
	}
	for changed := true; changed; {
		changed = false
		for i := range runs {
			for _, w := range words {
				if m.isProtected(w) || !sameBaseline(runs[i], w) {
					continue
				}
				gap := horizontalGap(runs[i], w)
				if gap < 0 || contains(runs[i], w) {
					continue
				}
				h := max(runs[i].height, w.height)
				tight := max(3, h/4)
				loose := max(18, h*3/2)
				if gap <= tight || (gap <= loose && (m.isPrivate(w) || m.isFragment(w))) {
					runs[i] = union(runs[i], w)
					changed = true
				}
			}
		}
		// Runs that now touch are one run.
		for i := 0; i < len(runs); i++ {
			for j := i + 1; j < len(runs); j++ {
				if sameBaseline(runs[i], runs[j]) && horizontalGap(runs[i], runs[j]) <= max(18, runs[i].height*3/2) {
					runs[i] = union(runs[i], runs[j])
					runs = append(runs[:j], runs[j+1:]...)
					j--
					changed = true
				}
			}
		}
	}
	sort.Slice(runs, func(i, j int) bool {
		if runs[i].top != runs[j].top {
			return runs[i].top < runs[j].top
		}
		return runs[i].left < runs[j].left
	})
	boxes := make([]image.Rectangle, 0, len(runs))
	for _, w := range runs {
		// A little padding on each side; more below than above, so a
		// descender goes and the line above is not clipped.
		boxes = append(boxes, image.Rect(w.left-4, w.top-1, w.left+w.width+4, w.top+w.height+4))
	}
	return boxes
}

func sameBaseline(a, b word) bool {
	overlap := min(a.top+a.height, b.top+b.height) - max(a.top, b.top)
	return overlap > 0 && overlap*2 >= min(a.height, b.height)
}

// horizontalGap is the space between two words, or 0 when they overlap.
func horizontalGap(a, b word) int {
	switch {
	case a.left+a.width < b.left:
		return b.left - (a.left + a.width)
	case b.left+b.width < a.left:
		return a.left - (b.left + b.width)
	}
	return 0
}

// contains reports whether a already covers b, so it adds nothing.
func contains(a, b word) bool {
	return b.rect().In(a.rect())
}

func union(a, b word) word {
	x0 := min(a.left, b.left)
	y0 := min(a.top, b.top)
	x1 := max(a.left+a.width, b.left+b.width)
	y1 := max(a.top+a.height, b.top+b.height)
	return word{left: x0, top: y0, width: x1 - x0, height: y1 - y0}
}

// A reader returns the words legible in an image file.
type reader func(path string) ([]word, error)

// errNoTesseract is returned when the tesseract binary is not installed.
var errNoTesseract = errors.New("tesseract not found on PATH: install it (macOS: brew install tesseract; Debian: apt install tesseract-ocr) and run again")

// readWords runs tesseract on the image and on an inverted copy, so a dark page
// is read as well as a light one. A tesseract failure is an error, never "no
// words": an unread image must not look clean.
func readWords(path string) ([]word, error) {
	if _, err := exec.LookPath("tesseract"); err != nil {
		return nil, errNoTesseract
	}
	src, err := decode(path)
	if err != nil {
		return nil, err
	}
	words, err := tsv(path)
	if err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp("", "redact-*.png")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	err = png.Encode(tmp, invert(src))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, err
	}
	more, err := tsv(tmp.Name())
	if err != nil {
		return nil, err
	}
	return append(words, more...), nil
}

// tsv runs tesseract on one file and parses its word rows.
func tsv(path string) ([]word, error) {
	// Leptonica, which tesseract reads images with, rewrites a path that
	// starts with /tmp on macOS and then cannot find the file. Resolving
	// symlinks (/tmp is /private/tmp there) gives it a path it leaves alone.
	if real, err := filepath.EvalSymlinks(path); err == nil {
		if abs, err := filepath.Abs(real); err == nil {
			path = abs
		}
	}
	out, err := exec.Command("tesseract", path, "-", "tsv").Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return nil, fmt.Errorf("tesseract failed on %s: %v: %s", path, err, strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, fmt.Errorf("tesseract failed on %s: %w", path, err)
	}
	return parseTSV(string(out)), nil
}

// parseTSV reads tesseract's tsv output: level, page, block, paragraph, line,
// word, left, top, width, height, confidence, text.
func parseTSV(out string) []word {
	var words []word
	for _, row := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimRight(row, "\r"), "\t")
		if len(f) < 12 || strings.TrimSpace(f[11]) == "" {
			continue
		}
		var n [4]int
		ok := true
		for i := range n {
			v, err := strconv.Atoi(f[6+i])
			if err != nil {
				ok = false
				break
			}
			n[i] = v
		}
		if ok {
			words = append(words, word{n[0], n[1], n[2], n[3], f[11]})
		}
	}
	return words
}

func decode(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return img, nil
}

// invert returns the image with every colour inverted, light on dark becoming
// dark on light.
func invert(src image.Image) *image.RGBA {
	b := src.Bounds()
	dst := image.NewRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, _ := src.At(x, y).RGBA()
			dst.Set(x, y, color.RGBA{uint8(255 - r>>8), uint8(255 - g>>8), uint8(255 - bl>>8), 255})
		}
	}
	return dst
}

// blackout fills the boxes with black and writes the image back to path. The
// write goes to a temporary file first, so an interrupted run never leaves a
// half-written capture.
func blackout(path string, boxes []image.Rectangle) error {
	src, err := decode(path)
	if err != nil {
		return err
	}
	dst := image.NewRGBA(src.Bounds())
	draw.Draw(dst, dst.Bounds(), src, src.Bounds().Min, draw.Src)
	black := image.NewUniform(color.Black)
	for _, b := range boxes {
		draw.Draw(dst, b.Intersect(dst.Bounds()), black, image.Point{}, draw.Src)
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".redact-*.png")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = png.Encode(tmp, dst)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), info.Mode().Perm())
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	return err
}

// result is what happened to one image.
type result struct {
	boxes int // boxes blacked out, over every pass
	clean bool
	left  []word // private words still legible when clean is false
}

// process redacts one image until the reader finds nothing private in it. An
// image with nothing to redact is not rewritten, so a second run changes
// nothing.
func process(path string, read reader, m matcher) (result, error) {
	var res result
	for pass := 0; ; pass++ {
		words, err := read(path)
		if err != nil {
			return res, err
		}
		boxes := plan(words, m)
		if len(boxes) == 0 {
			res.clean = true
			return res, nil
		}
		if pass == maxPasses {
			// Out of passes with a private word still legible.
			for _, w := range words {
				if m.isPrivate(w) {
					res.left = append(res.left, w)
				}
			}
			return res, nil
		}
		if err := blackout(path, boxes); err != nil {
			return res, err
		}
		res.boxes += len(boxes)
	}
}

func run(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("redact", flag.ContinueOnError)
	fs.SetOutput(stderr)
	names := fs.String("names", firstNonEmpty(getenv("REDACT_NAMES"), defaultNames),
		"comma-separated name fragments to black out (env REDACT_NAMES)")
	extra := fs.String("pattern", getenv("REDACT_PATTERN"),
		"extra regular expression for private text (env REDACT_PATTERN)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: redact [-names a,b,c] [-pattern regexp] <image.png>…")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() == 0 {
		fs.Usage()
		return 2
	}
	m, err := newMatcher(*names, *extra)
	if err != nil {
		fmt.Fprintf(stderr, "redact: %v\n", err)
		return 2
	}
	if _, err := exec.LookPath("tesseract"); err != nil {
		fmt.Fprintf(stderr, "redact: %v\n", errNoTesseract)
		return 2
	}
	bad := 0
	for _, path := range fs.Args() {
		res, err := process(path, readWords, m)
		switch {
		case err != nil:
			fmt.Fprintf(stderr, "%s: %v\n", path, err)
			bad++
		case !res.clean:
			fmt.Fprintf(stderr, "%s: NOT CLEAN: still legible after %d box(es): %s\n", path, res.boxes, describe(res.left))
			bad++
		case res.boxes == 0:
			fmt.Fprintf(stdout, "%s: clean, nothing to redact\n", path)
		default:
			fmt.Fprintf(stdout, "%s: clean, redacted %d box(es)\n", path, res.boxes)
		}
	}
	if bad > 0 {
		return 1
	}
	return 0
}

func describe(words []word) string {
	parts := make([]string, len(words))
	for i, w := range words {
		parts[i] = fmt.Sprintf("at %d,%d (%dx%d)", w.left, w.top, w.width, w.height)
	}
	return strings.Join(parts, "; ")
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv))
}
