package compile

import (
	"bytes"
	"compress/gzip"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadSynctex(t *testing.T, name string) *synctexData {
	t.Helper()
	d, err := parseSynctexFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func tagsFor(d *synctexData, suffix string) map[int]bool {
	tags := map[int]bool{}
	for tag, name := range d.inputs {
		if strings.HasSuffix(name, suffix) {
			tags[tag] = true
		}
	}
	return tags
}

// article.synctex.gz comes from Tectonic 0.17.0 compiling the article template (letter
// paper, 2.5 cm margins) from "/w/sp/my art" through the wrapper main.
func TestSynctexForwardOnTectonicOutput(t *testing.T) {
	d := loadSynctex(t, "article.synctex.gz")
	main := tagsFor(d, "/my art/main.tex")
	if len(main) != 1 {
		t.Fatalf("inputs %v", d.inputs)
	}
	var prevY float64
	for _, line := range []int{22, 25, 32} {
		box, ok := d.forward(main, line)
		if !ok {
			t.Fatalf("line %d: no match", line)
		}
		// Text starts at the 2.5 cm (70.87 bp) margin of a 612x792 bp page.
		if box.Page != 1 || box.X < 70 || box.X > 100 || box.W <= 0 || box.H <= 0 || box.X+box.W > 612-70 || box.Y+box.H > 792 {
			t.Fatalf("line %d: box %+v", line, box)
		}
		if box.Y <= prevY {
			t.Fatalf("line %d at y=%.1f is not below the previous line (%.1f)", line, box.Y, prevY)
		}
		prevY = box.Y
	}
	// Past the last typeset line, the nearest earlier line is used.
	if box, ok := d.forward(main, 500); !ok || box.Page != 1 {
		t.Fatalf("line 500: %+v %v", box, ok)
	}
	if _, ok := d.forward(map[int]bool{999: true}, 1); ok {
		t.Fatal("matched a tag that does not exist")
	}
}

func TestSynctexRoundTrip(t *testing.T) {
	d := loadSynctex(t, "article.synctex.gz")
	main := tagsFor(d, "/my art/main.tex")
	for _, line := range []int{22, 25, 32} {
		box, _ := d.forward(main, line)
		tag, got, ok := d.inverse(main, box.Page, box.X+box.W/4, box.Y+box.H/2)
		if !ok || !main[tag] || got != line {
			t.Fatalf("line %d: inverse gave tag %d line %d (%v)", line, tag, got, ok)
		}
	}
	// A point in the margin still lands on the nearest line.
	box, _ := d.forward(main, 25)
	if _, got, ok := d.inverse(main, 1, 5, box.Y+box.H/2); !ok || got != 25 {
		t.Fatalf("margin click gave line %d", got)
	}
	if _, _, ok := d.inverse(main, 7, 100, 100); ok {
		t.Fatal("matched on a page that does not exist")
	}
}

// errors.synctex.gz has a second input file (chapters/one.tex) opened mid-document.
func TestSynctexIncludedFile(t *testing.T) {
	d := loadSynctex(t, "errors.synctex.gz")
	one := tagsFor(d, "/chapters/one.tex")
	if len(one) != 1 {
		t.Fatalf("inputs %v", d.inputs)
	}
	box, ok := d.forward(one, 2)
	if !ok {
		t.Fatal("no match in chapters/one.tex")
	}
	tag, line, ok := d.inverse(tagsFor(d, ".tex"), box.Page, box.X+1, box.Y+box.H/2)
	if !ok || !one[tag] || line != 2 {
		t.Fatalf("inverse gave %s:%d", d.inputs[tag], line)
	}
}

func TestSynctexRejectsGarbage(t *testing.T) {
	if _, err := parseSynctex(strings.NewReader("not synctex\n")); err == nil {
		t.Fatal("expected an error")
	}
	if _, err := parseSynctex(strings.NewReader("")); err == nil {
		t.Fatal("expected an error for an empty file")
	}
	// Malformed records are skipped, not fatal.
	d, err := parseSynctex(strings.NewReader("SyncTeX Version:1\nInput:1:/a.tex\nContent:\n{1\n(1,x:1,2:3,4,5\n(1,3:65781,65781:65781,0,0\n)\n)\n}1\n"))
	if err != nil {
		t.Fatal(err)
	}
	box, ok := d.forward(map[int]bool{1: true}, 3)
	if !ok || math.Abs(box.X-1) > 1e-3 || math.Abs(box.W-1) > 1e-3 {
		t.Fatalf("box %+v", box)
	}
}

func TestSynctexForwardPrefersFollowingLine(t *testing.T) {
	src := "SyncTeX Version:1|Input:1:/a.tex|Content:|{1|(1,3:0,657817:657817,65781,0|)|(1,7:0,1315635:657817,65781,0|)|}1|"
	d, err := parseSynctex(strings.NewReader(strings.ReplaceAll(src, "|", "\n")))
	if err != nil {
		t.Fatal(err)
	}
	box, ok := d.forward(map[int]bool{1: true}, 5)
	if !ok || math.Round(box.Y) != 19 {
		t.Fatalf("line 5 should map to line 7 (y=19): %+v", box)
	}
}

// rewriteSynctex copies a fixture, replacing the directory Tectonic ran in, so it can be served
// from a temporary project.
func rewriteSynctex(t *testing.T, fixture, from, to, dst string) {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", fixture))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(gz)
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.ReplaceAll(raw, []byte(from), []byte(filepath.ToSlash(to)))
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	w.Write(raw)
	w.Close()
	os.MkdirAll(filepath.Dir(dst), 0o755)
	if err := os.WriteFile(dst, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}
