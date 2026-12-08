//go:build e2e

package compile

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/engine"
	"github.com/begbeglatex/begbeglatex/internal/events"
	"github.com/begbeglatex/begbeglatex/internal/prefs"
	"github.com/begbeglatex/begbeglatex/internal/project"
)

// TestE2ETectonic downloads the pinned Tectonic, compiles the article template through the
// real scheduler and checks PDF, SyncTeX and the fast/full passes. It needs network access:
//
//	bash scripts/go-docker.sh go test -tags e2e -run E2E -v -timeout 20m ./internal/compile/
//
// BEGBEG_E2E_COLD=1 points Tectonic at an empty package cache to measure a first-ever compile.
func TestE2ETectonic(t *testing.T) {
	if os.Getenv("BEGBEG_E2E_COLD") == "1" {
		t.Setenv("XDG_CACHE_HOME", t.TempDir())
	}
	proj := t.TempDir()
	copyTemplate(t, proj)
	addFigure(t, proj)

	bus := &events.Bus{}
	sub := bus.Subscribe()
	eng := engine.NewManager(t.TempDir(), bus)
	p := prefs.Default()
	p.CompileDelayMs, p.FullPassIdleMs = 100, 60_000
	store := &fakeStore{dir: proj, settings: project.DefaultSettings()}
	s := NewScheduler(store, eng, func() prefs.Prefs { return p }, bus)
	defer s.Close()

	wait := func(label string) events.Event {
		t.Helper()
		timeout := time.After(15 * time.Minute)
		for {
			select {
			case e := <-sub:
				if e.Type == events.TypeCompile && (e.State == events.StateDone || e.State == events.StateError) {
					res, _ := s.LastResult("p")
					if e.State == events.StateError || e.Counts.Errors > 0 {
						t.Fatalf("%s: %s %s\n%+v\n%s", label, e.State, e.Message, res.Entries, tail(res.Log))
					}
					t.Logf("%s: %s pass, %d ms, %d warnings", label, e.Phase, e.DurationMs, e.Counts.Warnings)
					return e
				}
			case <-timeout:
				t.Fatalf("%s: no result", label)
			}
		}
	}

	start := time.Now()
	if _, err := eng.EnsureTectonic(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	t.Logf("tectonic %s installed in %d ms", engine.TectonicVersion, time.Since(start).Milliseconds())

	s.CompileNow("p", true)
	cold := wait("first full pass")
	pdf, build, ok := s.LastPDF("p")
	if !ok {
		t.Fatal("no PDF")
	}
	if b, _ := os.ReadFile(pdf); !bytes.HasPrefix(b, []byte("%PDF")) {
		t.Fatalf("%s is not a PDF", pdf)
	}
	if _, err := os.Stat(servedSynctex(filepath.Dir(pdf), build)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(proj, ".~begbeg-main.tex")); err == nil {
		t.Fatal("wrapper left in the project")
	}

	// An edit: fast pass (--reruns 0) that still resolves references through the kept .aux.
	main := filepath.Join(proj, "main.tex")
	src, _ := os.ReadFile(main)
	src = bytes.Replace(src, []byte("See Section"), []byte("Edited. See Section"), 1)
	src = bytes.Replace(src, []byte(`\begin{document}`), []byte(`\begin{document}\typeout{BEGBEG-JOB:\jobname}`), 1)
	os.WriteFile(main, src, 0o644)
	s.Notify("p")
	fast := wait("fast pass after an edit")
	if fast.Phase != string(PhaseFast) {
		t.Fatalf("phase %s", fast.Phase)
	}
	res, _ := s.LastResult("p")
	// The fast pass runs the wrapper main; the document still sees its own job name.
	if !strings.Contains(res.Log, "BEGBEG-JOB:main") {
		t.Fatalf("\\jobname differs in the fast pass:\n%s", tail(res.Log))
	}
	for _, e := range res.Entries {
		if strings.Contains(e.Message, "undefined") {
			t.Fatalf("fast pass lost references: %+v", e)
		}
	}

	s.CompileNow("p", true)
	warm := wait("warm full pass")

	line := lineOf(t, main, `\section{Method}`)
	box, err := s.Forward("p", "main.tex", line, 0)
	if err != nil || box.Page != 1 {
		t.Fatalf("forward: %+v %v", box, err)
	}
	pos, err := s.Inverse("p", box.Page, box.X+1, box.Y+box.H/2)
	if err != nil || pos.File != "main.tex" || pos.Line != line {
		t.Fatalf("inverse of line %d: %+v %v", line, pos, err)
	}
	t.Logf("durations: first full %d ms, fast %d ms, warm full %d ms", cold.DurationMs, fast.DurationMs, warm.DurationMs)
}

// TestE2ELatexmk compiles with a TeX Live latexmk, if one is installed, under kpathsea's
// paranoid mode: bibliographies through bibtex and biber, with the main file at the root and
// in a subfolder, plus a draft pass that goes through -usepretex.
func TestE2ELatexmk(t *testing.T) {
	bin, err := exec.LookPath("latexmk")
	if err != nil {
		t.Skip("latexmk not installed")
	}
	const bib = `@book{knuth, author={Donald Knuth}, title={The TeXbook}, year={1984}, publisher={Addison-Wesley}}
`
	const bibtexDoc = `\documentclass{article}
\begin{document}
See \cite{knuth} and Section~\ref{sec:a}.
\section{A}\label{sec:a}
\bibliographystyle{plain}
\bibliography{refs}
\end{document}
`
	const biberDoc = `\documentclass{article}
\usepackage[backend=biber]{biblatex}
\addbibresource{refs.bib}
\begin{document}
See \cite{knuth}.
\printbibliography
\end{document}
`
	cases := []struct {
		name, main, doc, bibcmd string
		draft                   bool
	}{
		{"bibtex", "main.tex", bibtexDoc, "auto", false},
		{"bibtex in a subfolder", "paper/main.tex", bibtexDoc, "bibtex", false},
		{"draft", "main.tex", bibtexDoc, "auto", true},
		{"biber", "main.tex", biberDoc, "biber", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.bibcmd == "biber" {
				if _, err := exec.LookPath("biber"); err != nil {
					t.Skip("biber not installed")
				}
			}
			proj := t.TempDir()
			main := filepath.Join(proj, filepath.FromSlash(c.main))
			os.MkdirAll(filepath.Dir(main), 0o755)
			os.WriteFile(main, []byte(c.doc), 0o644)
			os.WriteFile(filepath.Join(filepath.Dir(main), "refs.bib"), []byte(bib), 0o644)
			s := project.DefaultSettings()
			s.MainFile, s.Engine, s.Bibcmd, s.Draft = c.main, project.EngineLatexmk, c.bibcmd, c.draft
			job := Job{ProjectDir: proj, MainFile: c.main, Settings: s, Phase: PhaseFull, OutDir: buildDir(proj)}
			res, err := latexmkRunner{path: bin}.Run(t.Context(), job)
			if err != nil || !res.OK || countEntries(res.Entries).Errors > 0 {
				t.Fatalf("%v %+v\n%s", err, res.Entries, tail(res.Log))
			}
			for _, e := range res.Entries {
				if strings.Contains(e.Message, "undefined") || strings.Contains(e.Message, "Citation") {
					t.Fatalf("unresolved: %+v\n%s", e, tail(res.Log))
				}
			}
			if res.SynctexPath == "" {
				t.Error("no SyncTeX")
			}
			if bbl, _ := os.ReadFile(filepath.Join(job.OutDir, "main.bbl")); !strings.Contains(string(bbl), "TeXbook") {
				t.Errorf("bibliography not built: %q", bbl)
			}
			if c.draft && !strings.Contains(res.Log, "draft") {
				t.Errorf("draft option not seen in the log")
			}
		})
	}

	// A file name that would run a command if latexmk handed it to the shell unchecked.
	proj := t.TempDir()
	evil := "a`touch " + filepath.ToSlash(filepath.Join(proj, "pwned")) + "`.tex"
	os.MkdirAll(filepath.Dir(filepath.Join(proj, evil)), 0o755)
	os.WriteFile(filepath.Join(proj, evil), []byte(bibtexDoc), 0o644)
	s := project.DefaultSettings()
	s.Engine = project.EngineLatexmk
	res, err := latexmkRunner{path: bin}.Run(t.Context(), Job{ProjectDir: proj, MainFile: evil, Settings: s, Phase: PhaseFull, OutDir: buildDir(proj)})
	if err != nil || res.OK {
		t.Fatalf("unsafe name compiled: %+v %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(proj, "pwned")); err == nil {
		t.Fatal("command in the file name ran")
	}
}

func copyTemplate(t *testing.T, dst string) {
	t.Helper()
	var src string
	for _, c := range []string{"../project/templates/article"} {
		if _, err := os.Stat(filepath.Join(c, "main.tex")); err == nil {
			src = c
			break
		}
	}
	if src == "" {
		t.Skip("article template not found")
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dst, e.Name()), b, 0o644)
	}
}

// addFigure checks that \graphicspath and images still resolve against the project, not the
// build dir, when the wrapper main is used.
func addFigure(t *testing.T, proj string) {
	t.Helper()
	os.MkdirAll(filepath.Join(proj, "figures"), 0o755)
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for i := range 8 {
		img.Set(i, i, color.Black)
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)
	os.WriteFile(filepath.Join(proj, "figures", "dot.png"), buf.Bytes(), 0o644)
	main := filepath.Join(proj, "main.tex")
	src, _ := os.ReadFile(main)
	src = bytes.Replace(src, []byte(`\begin{document}`), []byte("\\graphicspath{{figures/}}\n\\begin{document}"), 1)
	src = bytes.Replace(src, []byte(`\end{document}`), []byte("\\includegraphics[width=1cm]{dot}\n\\end{document}"), 1)
	os.WriteFile(main, src, 0o644)
}

func lineOf(t *testing.T, path, text string) int {
	t.Helper()
	b, _ := os.ReadFile(path)
	for i, l := range strings.Split(string(b), "\n") {
		if strings.Contains(l, text) {
			return i + 1
		}
	}
	t.Fatalf("%q not in %s", text, path)
	return 0
}

func tail(s string) string {
	if len(s) > 3000 {
		return s[len(s)-3000:]
	}
	return s
}
