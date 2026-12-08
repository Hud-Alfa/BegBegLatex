package project

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/events"
	"github.com/begbeglatex/begbeglatex/internal/fsutil"
	"github.com/begbeglatex/begbeglatex/internal/paths"
)

func TestMainFileMustNotLookLikeAnOption(t *testing.T) {
	s, _, _ := newTestStore(t)
	p := mustCreate(t, s, "blank")
	for _, main := range []string{"-x.tex", "sub/-pdflatex=sh x.sh #.tex"} {
		if _, err := s.PutSettings(p.ID, Settings{MainFile: main}); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted main %q: %v", main, err)
		}
	}
	ext := t.TempDir()
	os.WriteFile(filepath.Join(ext, "-a.tex"), []byte(`\documentclass{article}`), 0o644)
	if got := detectMainFile(ext); got != "main.tex" {
		t.Errorf("detected %q", got)
	}
}

func TestOpenFolderResetsEngineSettings(t *testing.T) {
	s, _, _ := newTestStore(t)
	ext := t.TempDir()
	os.WriteFile(filepath.Join(ext, "paper.tex"), []byte(`\documentclass{article}`), 0o644)
	foreign := meta{Name: "Theirs", Settings: Settings{MainFile: "paper.tex", Engine: EngineLatexmk,
		Compiler: "lualatex", Bibcmd: "biber", ShellEscape: true, Draft: true}}
	if err := fsutil.WriteJSON(metaPath(ext), foreign); err != nil {
		t.Fatal(err)
	}
	p, err := s.OpenFolder(ext)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := s.Settings(p.ID)
	d := DefaultSettings()
	if st.Engine != d.Engine || st.Compiler != d.Compiler || st.Bibcmd != d.Bibcmd || st.ShellEscape {
		t.Fatalf("inherited engine settings: %+v", st)
	}
	if st.MainFile != "paper.tex" || !st.Draft || p.Name != "Theirs" {
		t.Fatalf("lost harmless settings: %+v %+v", st, p)
	}
}

func TestOpenFolderReplacesLinkedMetadata(t *testing.T) {
	s, _, _ := newTestStore(t)
	ext := t.TempDir()
	outside := t.TempDir()
	os.WriteFile(filepath.Join(ext, "main.tex"), []byte(`\documentclass{article}`), 0o644)
	if err := fsutil.WriteJSON(filepath.Join(outside, metaFile), meta{Name: "Elsewhere"}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(outside, metaFile))
	if err := os.Symlink(outside, filepath.Join(ext, paths.Reserved)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	p, err := s.OpenFolder(ext)
	if err != nil {
		t.Fatal(err)
	}
	if p.Name == "Elsewhere" {
		t.Error("read metadata through a link")
	}
	if fi, err := os.Lstat(filepath.Join(ext, paths.Reserved)); err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf(".begbeg is still a link: %v %v", fi, err)
	}
	if after, _ := os.ReadFile(filepath.Join(outside, metaFile)); !bytes.Equal(before, after) {
		t.Fatal("wrote through the link")
	}
}

func zipOf(t *testing.T, names ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, n := range names {
		w, err := zw.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte("x"))
	}
	zw.Close()
	return buf.Bytes()
}

func TestImportSkipsFileAndFolderClashes(t *testing.T) {
	s, _, _ := newTestStore(t)
	data := zipOf(t, "main.tex", "a", "a/b.tex", "c.tex", "c.tex/", "d/e.tex")
	p, err := s.Import("Clash", bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(p.Skipped)
	if !slices.Equal(p.Skipped, []string{"a/b.tex", "c.tex/"}) {
		t.Fatalf("skipped %v", p.Skipped)
	}
	if b, _ := os.ReadFile(filepath.Join(p.Path, "d", "e.tex")); string(b) != "x" {
		t.Fatal("later entries not extracted")
	}
}

func TestImportCapsEntryCount(t *testing.T) {
	s, _, _ := newTestStore(t)
	names := make([]string, MaxImportEntries+1)
	for i := range names {
		names[i] = fmt.Sprintf("f%d/", i)
	}
	data := zipOf(t, names...)
	if _, err := s.Import("Many", bytes.NewReader(data), int64(len(data))); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err %v", err)
	}
	if entries, _ := os.ReadDir(s.projectsDir); len(entries) != 0 {
		t.Fatalf("left %d folders behind", len(entries))
	}
}

func TestWatcherQuietDuringCompile(t *testing.T) {
	s, ch, bus := newTestStore(t)
	p := mustCreate(t, s, "blank")
	sub := bus.Subscribe()
	defer bus.Unsubscribe(sub)
	s.Watch(p.ID)
	defer s.Unwatch(p.ID)

	s.SetCompiling(p.ID, true)
	os.MkdirAll(filepath.Join(p.Path, "_minted-main"), 0o755)
	os.WriteFile(filepath.Join(p.Path, "_minted-main", "x.pygtex"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(p.Path, "main-figure0.md5"), []byte("x"), 0o644)
	select {
	case e := <-sub:
		if e.Type != events.TypeFS {
			t.Fatalf("event %+v", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("change during the compile not published")
	}
	// A real edit while the compile runs must not be lost: it waits for the quiet window.
	os.WriteFile(filepath.Join(p.Path, "chapter.tex"), []byte("edited"), 0o644)
	time.Sleep(3 * s.pollInterval)
	if ch.count() != 0 {
		t.Fatalf("recompile triggered during the compile")
	}
	s.SetCompiling(p.ID, false)
	time.Sleep(CompileQuiet / 2)
	if ch.count() != 0 {
		t.Fatalf("recompile triggered inside the quiet window")
	}
	if !waitFor(t, func() bool { return ch.count() == 1 }) {
		t.Fatalf("onChange calls = %d after the quiet period, want 1", ch.count())
	}
	time.Sleep(3 * s.pollInterval)
	if ch.count() != 1 {
		t.Fatalf("onChange calls = %d, want exactly 1", ch.count())
	}

	// Engine outputs alone during a compile trigger nothing.
	s.SetCompiling(p.ID, true)
	os.WriteFile(filepath.Join(p.Path, "_minted-main", "x.pygtex"), []byte("rewritten"), 0o644)
	time.Sleep(3 * s.pollInterval)
	s.SetCompiling(p.ID, false)
	time.Sleep(CompileQuiet + 3*s.pollInterval)
	if ch.count() != 1 {
		t.Fatalf("engine output triggered a recompile: %d", ch.count())
	}

	os.WriteFile(filepath.Join(p.Path, "later.tex"), []byte("x"), 0o644)
	if !waitFor(t, func() bool { return ch.count() == 2 }) {
		t.Fatalf("onChange calls = %d after the quiet period", ch.count())
	}
}

// A file the user edits during a compile is matched by name, not extension: data.table is
// theirs and recompiles once afterwards, while main.out is the engine's and recompiles nothing.
func TestWatcherEditDuringCompileByName(t *testing.T) {
	s, ch, _ := newTestStore(t)
	p := mustCreate(t, s, "blank")
	s.Watch(p.ID)
	defer s.Unwatch(p.ID)

	s.SetCompiling(p.ID, true)
	os.WriteFile(filepath.Join(p.Path, "data.table"), []byte("1 2"), 0o644)
	time.Sleep(3 * s.pollInterval)
	s.SetCompiling(p.ID, false)
	if !waitFor(t, func() bool { return ch.count() == 1 }) {
		t.Fatalf("onChange calls = %d after editing data.table, want 1", ch.count())
	}

	s.SetCompiling(p.ID, true)
	os.WriteFile(filepath.Join(p.Path, "main.out"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(p.Path, "main.pgf-plot.table"), []byte("x"), 0o644)
	time.Sleep(3 * s.pollInterval)
	s.SetCompiling(p.ID, false)
	time.Sleep(CompileQuiet + 3*s.pollInterval)
	if ch.count() != 1 {
		t.Fatalf("engine output triggered a recompile: %d", ch.count())
	}
}

func TestIsEngineOutput(t *testing.T) {
	for rel, want := range map[string]bool{
		"main.out": true, "main.pgf-plot.gnuplot": true, "figs/main-figure3.md5": true,
		"main-gnuplottex-fig1.gnuplot": true, "_minted-main/x.pygtex": true, "_minted/x.pyg": true,
		"pythontex-files-main/a.out": true, ".~begbeg-main.pytxcode": true,
		"data.table": false, "plot.gnuplot": false, "fig.mps": false, "code.listing": false,
		"notes.out": false, "deps.dep": false, "main.pdf": false, "_minted-other/x.pyg": false,
	} {
		if got := isEngineOutput(rel, "main"); got != want {
			t.Errorf("isEngineOutput(%q) = %v, want %v", rel, got, want)
		}
	}
}

// slowReader returns its data only after delay, like an upload over a slow link.
type slowReader struct {
	delay time.Duration
	done  bool
}

func (r *slowReader) Read(b []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	time.Sleep(r.delay)
	r.done = true
	return copy(b, "slow"), nil
}

func TestSlowWriteIsNotReportedAsExternal(t *testing.T) {
	s, ch, _ := newTestStore(t)
	p := mustCreate(t, s, "blank")
	s.Watch(p.ID)
	defer s.Unwatch(p.ID)
	if _, err := s.Upload(p.ID, "", "slow.tex", &slowReader{delay: 2 * s.selfWindow}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if ch.count() != 1 {
		t.Fatalf("onChange calls = %d, want 1 (the upload itself)", ch.count())
	}
}
