package compile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func readFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// find returns the first entry whose message contains msg.
func find(entries []LogEntry, msg string) (LogEntry, bool) {
	for _, e := range entries {
		if strings.Contains(e.Message, msg) {
			return e, true
		}
	}
	return LogEntry{}, false
}

func expect(t *testing.T, entries []LogEntry, msg, level, file string, line int) {
	t.Helper()
	e, ok := find(entries, msg)
	if !ok {
		t.Fatalf("no entry containing %q in %+v", msg, entries)
	}
	if e.Level != level || e.File != file || e.Line != line {
		t.Fatalf("entry %q: got %s %s:%d, want %s %s:%d", msg, e.Level, e.File, e.Line, level, file, line)
	}
}

// tectonic-errors.log is a real Tectonic 0.17.0 log of testdata-like sources compiled
// through the wrapper main.
func TestParseTectonicLog(t *testing.T) {
	entries := parseTeXLog(readFixture(t, "tectonic-errors.log"), nil)
	expect(t, entries, "Reference `sec:missing' on page 1 undefined", levelWarning, "main.tex", 5)
	expect(t, entries, "Citation `nobody2020' on page 1 undefined", levelWarning, "main.tex", 5)
	expect(t, entries, `LaTeX Error: \begin{itemize} on input line 3 ended by \end{itemiz}`, levelError, "chapters/one", 5)
	expect(t, entries, `Overfull \hbox (201.0545pt too wide) detected at line 7`, levelWarning, "main.tex", 7)
	// The stack must be back at main.tex after chapters/one closed, despite the error text.
	expect(t, entries, "Undefined control sequence", levelError, "main.tex", 8)
	expect(t, entries, "There were undefined references", levelWarning, "main.tex", 0)
	c := countEntries(entries)
	if c.Errors != 2 || c.Warnings != 5 {
		t.Fatalf("counts %+v in %+v", c, entries)
	}
}

func TestParseTectonicCleanLog(t *testing.T) {
	entries := parseTeXLog(readFixture(t, "tectonic-article.log"), nil)
	if c := countEntries(entries); c.Errors != 0 {
		t.Fatalf("errors in a clean build: %+v", entries)
	}
	expect(t, entries, "inputenc package ignored with utf8 based engines", levelWarning, "inputenc.sty", 0)
}

func TestParseLatexmkLog(t *testing.T) {
	entries := parseTeXLog(readFixture(t, "latexmk-pdflatex.log"), nil)
	expect(t, entries, "LaTeX Error: File `missing.sty' not found", levelError, "./chapters/intro.tex", 3)
	expect(t, entries, "Emergency stop", levelError, "./chapters/intro.tex", 3)
	expect(t, entries, "Underfull \\hbox (badness 10000) in paragraph at lines 20--21", levelInfo, "./chapters/intro.tex", 20)
	// Wrapped at 79 columns in the log, joined again.
	expect(t, entries, "Citation `smith2020' on page 2 undefined on input line 40.", levelWarning, "./chapters/intro.tex", 40)
	expect(t, entries, "Undefined control sequence", levelError, "./main.tex", 12)
	expect(t, entries, "Overfull \\hbox (12.3pt too wide) in paragraph at lines 30--32", levelWarning, "./main.tex", 30)
	expect(t, entries, "Token not allowed in a PDF string (Unicode): removing `math shift' on input line 33.", levelWarning, "./main.tex", 33)
	expect(t, entries, "Font shape `OT1/cmr/bx/sc' undefined", levelInfo, "./main.tex", 5)
	expect(t, entries, "There were undefined references", levelWarning, "./main.tex", 0)
}

func TestParseLogPathWithSpaces(t *testing.T) {
	// A project directory containing a space is read whole.
	entries := parseTeXLog("(/Users/me/My Thesis/main.tex\n! Undefined control sequence.\nl.9 \\x\n\n)\n", []string{"/Users/me/My Thesis/"})
	expect(t, entries, "Undefined control sequence", levelError, "/Users/me/My Thesis/main.tex", 9)
}

func TestParseTectonicConsole(t *testing.T) {
	entries := parseTectonicConsole(readFixture(t, "tectonic-errors.console"))
	expect(t, entries, `LaTeX Error: \begin{itemize}`, levelError, "chapters/one", 5)
	expect(t, entries, "Undefined control sequence", levelError, "main.tex", 8)
	expect(t, entries, "Overfull", levelWarning, "main.tex", 7)
	if _, ok := find(entries, "errors were issued"); ok {
		t.Fatal("kept Tectonic's summary warning")
	}

	entries = parseTectonicConsole("note: Running TeX ...\nerror: something bad happened inside XeTeX; its output follows:\nwarning: accessing absolute path `/x`; build may not be reproducible\n")
	if len(entries) != 1 || entries[0].Level != levelError || entries[0].File != "" {
		t.Fatalf("entries %+v", entries)
	}
}

func TestParseBibtexLog(t *testing.T) {
	blg := "This is BibTeX, Version 0.99d\nI couldn't open database file references.bib\n---line 20 of file main.aux\nWarning--I didn't find a database entry for \"knuth1984\"\n(There were 2 error messages)\n"
	entries := parseBibtexLog(blg)
	if len(entries) != 2 || entries[0].Level != levelError || entries[1].Level != levelWarning {
		t.Fatalf("entries %+v", entries)
	}
}

// collect merges the log and the console without double-counting and maps files to project paths.
func TestCollectMapsAndMergesTectonicOutput(t *testing.T) {
	proj := t.TempDir()
	os.MkdirAll(filepath.Join(proj, "chapters"), 0o755)
	os.WriteFile(filepath.Join(proj, "main.tex"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(proj, "chapters", "one.tex"), []byte("x"), 0o644)
	outDir := filepath.Join(proj, ".begbeg", "build")
	os.MkdirAll(outDir, 0o755)
	start := time.Now()
	out := outputsFor(outDir, ".~begbeg-main")
	os.WriteFile(out.log, []byte(readFixture(t, "tectonic-errors.log")), 0o644)
	os.WriteFile(out.pdf, []byte("%PDF-1.5"), 0o644)

	p, failed := prepare(Job{ProjectDir: proj, MainFile: "main.tex", OutDir: outDir})
	if failed != nil {
		t.Fatal(failed.Entries)
	}
	console := readFixture(t, "tectonic-errors.console")
	res := collect(p, out, start, console, parseTectonicConsole(console), nil)
	if !res.OK || res.PDFPath != out.pdf || res.SynctexPath != "" {
		t.Fatalf("result %+v", res)
	}
	expect(t, res.Entries, `LaTeX Error: \begin{itemize}`, levelError, "chapters/one.tex", 5)
	expect(t, res.Entries, "Undefined control sequence", levelError, "main.tex", 8)
	if c := countEntries(res.Entries); c.Errors != 2 || c.Warnings != 5 {
		t.Fatalf("counts %+v: %+v", c, res.Entries)
	}
}

func TestCollectWithoutPDFReportsAnError(t *testing.T) {
	proj := t.TempDir()
	os.WriteFile(filepath.Join(proj, "main.tex"), []byte("x"), 0o644)
	outDir := filepath.Join(proj, ".begbeg", "build")
	os.MkdirAll(outDir, 0o755)
	p, _ := prepare(Job{ProjectDir: proj, MainFile: "main.tex", OutDir: outDir})
	res := collect(p, outputsFor(outDir, "main"), time.Now(), "note: Running TeX ...\nfatal: out of memory\n", nil, nil)
	if res.OK || len(res.Entries) != 1 || !strings.Contains(res.Entries[0].Message, "fatal: out of memory") {
		t.Fatalf("result %+v", res)
	}
}

func TestParseLogDoubledPeriodAndNamelessFile(t *testing.T) {
	entries := parseTeXLog(readFixture(t, "missing-files.log"), nil)
	e, ok := find(entries, "File `missing.sty' not found")
	if !ok || e.Message != "LaTeX Error: File `missing.sty' not found." {
		t.Fatalf("missing.sty entry: %+v", entries)
	}
	if _, ok := find(entries, "File `.' not found"); ok {
		t.Fatalf("entry for an empty file name kept: %+v", entries)
	}
	if _, ok := find(entries, "Emergency stop"); !ok {
		t.Fatalf("lost the following error: %+v", entries)
	}
}

func TestCleanMessage(t *testing.T) {
	for in, want := range map[string]string{
		"not found..": "not found.",
		"not found.":  "not found.",
		"wait...":     "wait...",
		"no period":   "no period",
	} {
		if got := cleanMessage(in); got != want {
			t.Errorf("cleanMessage(%q) = %q, want %q", in, got, want)
		}
	}
}
