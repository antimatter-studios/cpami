package main

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// --- geometry: a fake word list, no image and no tesseract ---------------------

func testMatcher(t *testing.T) matcher {
	t.Helper()
	m, err := newMatcher(defaultNames, "")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// at is a 13 px tall word at x on the line at top.
func at(text string, x, top, width int) word { return word{x, top, width, 13, text} }

func TestPlanSplitAddress(t *testing.T) {
	// "chris.alex.thomas" and "@gmail.com" read as two words with a cell gap
	// between them: one run, one box.
	words := []word{
		at("claude", 20, 40, 44),
		at("chris.alex.thomas", 200, 40, 120),
		at("@gmail.com", 338, 40, 72),
	}
	boxes := plan(words, testMatcher(t))
	want := image.Rect(200-4, 40-1, 410+4, 40+13+4)
	if len(boxes) != 1 || boxes[0] != want {
		t.Fatalf("boxes = %v, want exactly %v", boxes, want)
	}
}

func TestPlanContiguousTail(t *testing.T) {
	// OCR cut "com" off the address. It is two pixels from "@gmail." and reads
	// as nothing the patterns know, but it is the end of the address.
	words := []word{
		at("chris.alex.thomas", 200, 40, 120),
		at("@gmail.", 322, 40, 50),
		at("cxm", 374, 40, 26),
	}
	boxes := plan(words, testMatcher(t))
	want := image.Rect(200-4, 40-1, 400+4, 40+13+4)
	if len(boxes) != 1 || boxes[0] != want {
		t.Fatalf("boxes = %v, want exactly %v", boxes, want)
	}
}

func TestPlanAddressRead_WithoutDots(t *testing.T) {
	// The blind spot: OCR read the address as plain words, no dots and no "@".
	// Each name fragment is private, "gmail" is a mail domain, and "com" is the
	// tail one space further on.
	words := []word{
		at("chris", 200, 40, 36),
		at("alex", 242, 40, 30),
		at("thomas", 278, 40, 44),
		at("gmail", 330, 40, 38),
		at("com", 374, 40, 26),
		at("Usable", 600, 40, 48),
	}
	boxes := plan(words, testMatcher(t))
	want := image.Rect(200-4, 40-1, 400+4, 40+13+4)
	if len(boxes) != 1 || boxes[0] != want {
		t.Fatalf("boxes = %v, want exactly %v", boxes, want)
	}
	// One word with no separator at all.
	boxes = plan([]word{at("chrisalexthomas", 200, 40, 110)}, testMatcher(t))
	if len(boxes) != 1 {
		t.Fatalf("a run with no separators: boxes = %v, want one", boxes)
	}
}

func TestPlanKeepsProviderStatusAndOtherLines(t *testing.T) {
	words := []word{
		// A provider name and a status word right against the address, two
		// pixels away, stay out of the box.
		at("claude", 140, 40, 54),
		at("chris.alex.thomas@gmail.com", 196, 40, 200),
		at("Closed", 398, 40, 48),
		// A provider name a cell away, and a word on the line below, stay.
		at("openrouter", 520, 40, 80),
		at("openscale", 200, 60, 70),
		at("Codex", 20, 40, 36),
		at("14:30", 300, 90, 36),
	}
	boxes := plan(words, testMatcher(t))
	want := image.Rect(196-4, 40-1, 396+4, 40+13+4)
	if len(boxes) != 1 || boxes[0] != want {
		t.Fatalf("boxes = %v, want exactly %v", boxes, want)
	}
}

func TestPlanNothingPrivate(t *testing.T) {
	words := []word{
		at("Claude", 20, 40, 48), at("Closed", 100, 40, 48), at("OpenRouter", 200, 40, 80),
		at("7-day", 300, 40, 40), at("window", 346, 40, 48), at("com", 400, 40, 26),
	}
	if boxes := plan(words, testMatcher(t)); len(boxes) != 0 {
		t.Fatalf("boxes = %v, want none", boxes)
	}
}

func TestPlanTwoAddressesOnOneLineStaySeparate(t *testing.T) {
	words := []word{
		at("a@gmail.com", 20, 40, 80),
		at("Usable", 160, 40, 48),
		at("b@gmail.com", 260, 40, 80),
	}
	if boxes := plan(words, testMatcher(t)); len(boxes) != 2 {
		t.Fatalf("boxes = %v, want two: the word between them must stay", boxes)
	}
}

func TestMatcherPatternAndNames(t *testing.T) {
	m, err := newMatcher("jane,doe", `acct-\d+`)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"jane.doe", "JaneDoe", "acct-42", "ab@cd", "@corp.example", "bob@corp.example"} {
		if !m.isPrivate(at(s, 0, 0, 10)) {
			t.Errorf("%q should be private", s)
		}
	}
	// What tesseract made of status dots, logos and icons in real captures: not
	// an address, so not black.
	for _, s := range []string{"@", "W@", "@PSLCi)", "O@OG™S", "x@y", "Claude", "chris", "OpenRouter", "Closed"} {
		if m.isPrivate(at(s, 0, 0, 10)) {
			t.Errorf("%q should not be private", s)
		}
	}
	if _, err := newMatcher("a", "("); err == nil {
		t.Error("a bad pattern must be an error")
	}
}

func TestParseTSV(t *testing.T) {
	const out = "level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext\r\n" +
		"5\t1\t1\t1\t1\t1\t200\t40\t120\t13\t96.5\tchris.alex.thomas\r\n" +
		"4\t1\t1\t1\t1\t0\t200\t40\t120\t13\t-1\t\r\n" +
		"5\t1\t1\t1\t1\t2\t338\t40\t72\t13\t90\t@gmail.com\n"
	got := parseTSV(out)
	want := []word{{200, 40, 120, 13, "chris.alex.thomas"}, {338, 40, 72, 13, "@gmail.com"}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("parseTSV = %v, want %v", got, want)
	}
}

// --- fixtures: two small PNGs drawn here, one light and one dark -------------

const scale = 4

// glyphs is a 5-wide, 9-row bitmap font: rows 0-1 ascenders, 2-6 x-height,
// 7-8 descenders. "#" is ink.
var glyphs = map[rune]string{
	'a': ".....|.....|.###.|....#|.####|#...#|.####|.....|.....",
	'c': ".....|.....|.###.|#...#|#....|#...#|.###.|.....|.....",
	'd': "....#|....#|.####|#...#|#...#|#...#|.####|.....|.....",
	'e': ".....|.....|.###.|#...#|#####|#....|.###.|.....|.....",
	'g': ".....|.....|.####|#...#|#...#|#...#|.####|....#|.###.",
	'h': "#....|#....|####.|#...#|#...#|#...#|#...#|.....|.....",
	'i': "..#..|.....|.##..|..#..|..#..|..#..|.###.|.....|.....",
	'l': ".##..|..#..|..#..|..#..|..#..|..#..|.###.|.....|.....",
	'm': ".....|.....|##.#.|#.#.#|#.#.#|#.#.#|#.#.#|.....|.....",
	'n': ".....|.....|####.|#...#|#...#|#...#|#...#|.....|.....",
	'o': ".....|.....|.###.|#...#|#...#|#...#|.###.|.....|.....",
	'p': ".....|.....|####.|#...#|#...#|#...#|####.|#....|#....",
	'r': ".....|.....|#.##.|##..#|#....|#....|#....|.....|.....",
	's': ".....|.....|.####|#....|.###.|....#|####.|.....|.....",
	't': ".#...|.#...|####.|.#...|.#...|.#..#|..##.|.....|.....",
	'u': ".....|.....|#...#|#...#|#...#|#..##|.##.#|.....|.....",
	'x': ".....|.....|#...#|.#.#.|..#..|.#.#.|#...#|.....|.....",
	'@': ".###.|#...#|#.###|#.#.#|#.###|#....|.###.|.....|.....",
	'.': "..|..|..|..|..|##|##|..|..",
}

const glyphHeight = 9 * scale

// drawText draws s with its top left at (x, y) and returns the word as OCR
// would box it.
func drawText(img *image.RGBA, x, y int, s string, ink color.Color) word {
	x0 := x
	for i, r := range s {
		rows := strings.Split(glyphs[r], "|")
		for ry, row := range rows {
			for rx, c := range row {
				if c == '#' {
					draw.Draw(img, image.Rect(x+rx*scale, y+ry*scale, x+(rx+1)*scale, y+(ry+1)*scale), image.NewUniform(ink), image.Point{}, draw.Src)
				}
			}
		}
		x += len(rows[0]) * scale
		if i < len(s)-1 {
			x += scale
		}
	}
	return word{x0, y, x - x0, glyphHeight, s}
}

type fixture struct {
	path    string
	words   []word            // what a perfect reader would see
	private image.Rectangle   // the address, in all its parts
	keep    []image.Rectangle // provider, status word and chart
}

// makeFixture writes a capture to a temporary file: a provider name, an
// address split in two with a contiguous tail, a status word and a chart. The
// dark one is light text on a navy page, which tesseract cannot read as it is.
func makeFixture(t *testing.T, dark bool) fixture {
	t.Helper()
	bg, ink, accent := color.RGBA{255, 255, 255, 255}, color.RGBA{30, 30, 30, 255}, color.RGBA{60, 120, 200, 255}
	if dark {
		bg, ink, accent = color.RGBA{12, 20, 44, 255}, color.RGBA{225, 230, 240, 255}, color.RGBA{90, 170, 240, 255}
	}
	img := image.NewRGBA(image.Rect(0, 0, 900, 300))
	draw.Draw(img, img.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)

	f := fixture{}
	provider := drawText(img, 30, 30, "claude", ink)
	// The address: two cells, then a tail two pixels from the second.
	a := drawText(img, 300, 30, "chris.alex.thomas", ink)
	b := drawText(img, a.left+a.width+28, 30, "@gmail.", ink)
	c := drawText(img, b.left+b.width+scale/2, 30, "com", ink)
	f.private = a.rect().Union(b.rect()).Union(c.rect())

	status := drawText(img, 30, 120, "closed", ink)
	other := drawText(img, 300, 120, "openrouter", ink)
	f.words = []word{provider, a, b, c, status, other}

	chart := image.Rect(30, 200, 400, 270)
	for i, h := range []int{20, 45, 30, 60, 38, 52} {
		draw.Draw(img, image.Rect(40+i*58, chart.Max.Y-h, 80+i*58, chart.Max.Y), image.NewUniform(accent), image.Point{}, draw.Src)
	}
	f.keep = []image.Rectangle{provider.rect(), status.rect(), other.rect(), chart}

	f.path = filepath.Join(t.TempDir(), "capture.png")
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return f
}

func load(t *testing.T, path string) image.Image {
	t.Helper()
	img, err := decode(path)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// fakeReader sees the fixture's words, except those whose box has been blacked
// out: it stands in for tesseract, so the redaction loop is tested without it.
func fakeReader(words []word) reader {
	return func(path string) ([]word, error) {
		img, err := decode(path)
		if err != nil {
			return nil, err
		}
		var seen []word
		for _, w := range words {
			c := w.rect().Min.Add(image.Pt(w.width/2, w.height/2))
			if r, g, b, _ := img.At(c.X, c.Y).RGBA(); r|g|b != 0 {
				seen = append(seen, w)
			}
		}
		return seen, nil
	}
}

// assertRedacted checks the pixels: the address is solid black and everything
// that must stay is exactly as it was.
func assertRedacted(t *testing.T, f fixture, before image.Image) {
	t.Helper()
	after := load(t, f.path)
	for y := f.private.Min.Y; y < f.private.Max.Y; y++ {
		for x := f.private.Min.X; x < f.private.Max.X; x++ {
			if r, g, b, _ := after.At(x, y).RGBA(); r|g|b != 0 {
				t.Fatalf("pixel %d,%d of the address is not black", x, y)
			}
		}
	}
	for _, k := range f.keep {
		for y := k.Min.Y; y < k.Max.Y; y++ {
			for x := k.Min.X; x < k.Max.X; x++ {
				if after.At(x, y) != before.At(x, y) {
					t.Fatalf("pixel %d,%d in %v changed: a provider name, status word or chart was touched", x, y, k)
				}
			}
		}
	}
}

func TestProcessFakeReader(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name := map[bool]string{false: "light", true: "dark"}[dark]
		t.Run(name, func(t *testing.T) {
			f := makeFixture(t, dark)
			before := load(t, f.path)
			read := fakeReader(f.words)
			m := testMatcher(t)

			res, err := process(f.path, read, m)
			if err != nil || !res.clean || res.boxes == 0 {
				t.Fatalf("process = %+v, %v; want clean with boxes blacked out", res, err)
			}
			assertRedacted(t, f, before)

			// Idempotent: a second run finds nothing and writes nothing.
			first, _ := os.ReadFile(f.path)
			res, err = process(f.path, read, m)
			if err != nil || !res.clean || res.boxes != 0 {
				t.Fatalf("second run = %+v, %v; want clean with no boxes", res, err)
			}
			if second, _ := os.ReadFile(f.path); !bytes.Equal(first, second) {
				t.Fatal("the second run changed the file")
			}
		})
	}
}

func TestProcessReportsWhatIsStillLegible(t *testing.T) {
	f := makeFixture(t, false)
	// A reader that still sees the address after every black-out.
	stubborn := func(string) ([]word, error) { return f.words, nil }
	res, err := process(f.path, stubborn, testMatcher(t))
	if err != nil || res.clean || len(res.left) == 0 {
		t.Fatalf("process = %+v, %v; want not clean and the words that are left", res, err)
	}
}

func TestProcessReaderErrorLeavesFile(t *testing.T) {
	f := makeFixture(t, false)
	before, _ := os.ReadFile(f.path)
	_, err := process(f.path, func(string) ([]word, error) { return nil, errNoTesseract }, testMatcher(t))
	if err == nil {
		t.Fatal("an image that could not be read must not be reported clean")
	}
	if after, _ := os.ReadFile(f.path); !bytes.Equal(before, after) {
		t.Fatal("the file changed although nothing was read")
	}
}

func TestRunUsageAndMissingTesseract(t *testing.T) {
	var out, errb bytes.Buffer
	none := func(string) string { return "" }
	if code := run(nil, &out, &errb, none); code != 2 || !strings.Contains(errb.String(), "usage") {
		t.Errorf("no arguments: exit %d, stderr %q; want 2 and usage", code, errb.String())
	}

	t.Setenv("PATH", t.TempDir()) // no tesseract here
	errb.Reset()
	f := makeFixture(t, false)
	before, _ := os.ReadFile(f.path)
	if code := run([]string{f.path}, &out, &errb, none); code != 2 || !strings.Contains(errb.String(), "tesseract not found") {
		t.Errorf("no tesseract: exit %d, stderr %q; want 2 and a clear error", code, errb.String())
	}
	if after, _ := os.ReadFile(f.path); !bytes.Equal(before, after) {
		t.Error("the file changed without tesseract")
	}
}

// --- the real thing: needs the tesseract binary --------------------------------

func TestTesseractRedactsFixtures(t *testing.T) {
	if _, err := exec.LookPath("tesseract"); err != nil {
		t.Skip("tesseract is not installed")
	}
	for _, dark := range []bool{false, true} {
		name := map[bool]string{false: "light", true: "dark"}[dark]
		t.Run(name, func(t *testing.T) {
			f := makeFixture(t, dark)
			before := load(t, f.path)
			m := testMatcher(t)

			// The fixture must be readable to begin with, or the test proves
			// nothing.
			words, err := readWords(f.path)
			if err != nil {
				t.Fatal(err)
			}
			if len(plan(words, m)) == 0 {
				t.Fatalf("tesseract read no address in the %s fixture: %v", name, words)
			}

			var out, errb bytes.Buffer
			env := func(string) string { return "" }
			if code := run([]string{f.path}, &out, &errb, env); code != 0 {
				t.Fatalf("run exit %d, stdout %q, stderr %q; want 0", code, out.String(), errb.String())
			}
			assertRedacted(t, f, before)

			// Proof, independent of run: read it again.
			words, err = readWords(f.path)
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range words {
				if m.isPrivate(w) {
					t.Errorf("still legible after redaction: %q at %v", w.text, w.rect())
				}
			}

			// Idempotent.
			first, _ := os.ReadFile(f.path)
			out.Reset()
			if code := run([]string{f.path}, &out, &errb, env); code != 0 || !strings.Contains(out.String(), "nothing to redact") {
				t.Fatalf("second run exit %d, stdout %q; want 0 and nothing to redact", code, out.String())
			}
			if second, _ := os.ReadFile(f.path); !bytes.Equal(first, second) {
				t.Fatal("the second run changed the file")
			}
		})
	}
}
