package project

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/events"
	"github.com/begbeglatex/begbeglatex/internal/paths"
)

type changes struct {
	mu  sync.Mutex
	ids []string
}

func (c *changes) add(id string) { c.mu.Lock(); c.ids = append(c.ids, id); c.mu.Unlock() }
func (c *changes) count() int    { c.mu.Lock(); defer c.mu.Unlock(); return len(c.ids) }

func newTestStore(t *testing.T) (*store, *changes, *events.Bus) {
	t.Helper()
	base := t.TempDir()
	bus := &events.Bus{}
	ch := &changes{}
	s, err := NewStore(filepath.Join(base, "projects"), filepath.Join(base, "appdata"), bus, ch.add)
	if err != nil {
		t.Fatal(err)
	}
	st := s.(*store)
	st.pollInterval = 20 * time.Millisecond
	st.selfWindow = 300 * time.Millisecond
	return st, ch, bus
}

func mustCreate(t *testing.T, s *store, tmpl string) Project {
	t.Helper()
	p, err := s.Create("Paper", tmpl)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCreateFromEveryTemplate(t *testing.T) {
	s, _, _ := newTestStore(t)
	for _, tmpl := range Templates {
		p, err := s.Create(tmpl, tmpl)
		if err != nil {
			t.Fatalf("%s: %v", tmpl, err)
		}
		if p.MainFile != "main.tex" {
			t.Errorf("%s: main file %q", tmpl, p.MainFile)
		}
		data, err := s.ReadFile(p.ID, "main.tex")
		if err != nil || !bytes.Contains(data, []byte(`\documentclass`)) {
			t.Errorf("%s: main.tex not copied: %v", tmpl, err)
		}
	}
	if _, err := s.Create("x", "nope"); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown template: %v", err)
	}
	if _, err := s.Create("  ", "blank"); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty name: %v", err)
	}
	list, err := s.List()
	if err != nil || len(list) != len(Templates) {
		t.Fatalf("list = %d, %v", len(list), err)
	}
}

func TestRenameDuplicateRemove(t *testing.T) {
	s, _, _ := newTestStore(t)
	p := mustCreate(t, s, "article")
	if r, err := s.Rename(p.ID, "Thesis"); err != nil || r.Name != "Thesis" {
		t.Fatalf("rename: %+v %v", r, err)
	}
	d, err := s.Duplicate(p.ID)
	if err != nil || d.ID == p.ID || d.Name != "Thesis (copy)" {
		t.Fatalf("duplicate: %+v %v", d, err)
	}
	if _, err := s.ReadFile(d.ID, "references.bib"); err != nil {
		t.Errorf("duplicate lacks files: %v", err)
	}
	if err := s.Remove(p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(p.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("removed project still found: %v", err)
	}
	trash, _ := os.ReadDir(filepath.Join(s.appDataDir, trashDir))
	if len(trash) != 1 || !strings.HasPrefix(trash[0].Name(), p.ID+"-") {
		t.Errorf("trash = %v", trash)
	}
}

func TestOpenFolderAndRemoveOnlyUnregisters(t *testing.T) {
	s, _, _ := newTestStore(t)
	ext := t.TempDir()
	os.WriteFile(filepath.Join(ext, "intro.tex"), []byte("\\section{A}"), 0o644)
	os.WriteFile(filepath.Join(ext, "paper.tex"), []byte("% x\n\\documentclass{article}"), 0o644)
	p, err := s.OpenFolder(ext)
	if err != nil {
		t.Fatal(err)
	}
	if p.MainFile != "paper.tex" {
		t.Errorf("main file = %q", p.MainFile)
	}
	again, err := s.OpenFolder(ext)
	if err != nil || again.ID != p.ID {
		t.Errorf("reopen gave %+v %v", again, err)
	}
	if err := s.Remove(p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(ext, "paper.tex")); err != nil {
		t.Errorf("external folder touched: %v", err)
	}
	if _, err := s.Get(p.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("still registered: %v", err)
	}
	if _, err := s.OpenFolder("relative/dir"); !errors.Is(err, ErrInvalid) {
		t.Errorf("relative path: %v", err)
	}
}

func TestSettings(t *testing.T) {
	s, ch, _ := newTestStore(t)
	p := mustCreate(t, s, "blank")
	st, err := s.Settings(p.ID)
	if err != nil || st != DefaultSettings() {
		t.Fatalf("defaults: %+v %v", st, err)
	}
	st.MainFile, st.Engine, st.Draft = `chapters\a.tex`, EngineLatexmk, true
	got, err := s.PutSettings(p.ID, st)
	if err != nil || got.MainFile != "chapters/a.tex" || got.Engine != EngineLatexmk || !got.Draft {
		t.Fatalf("put: %+v %v", got, err)
	}
	if ch.count() != 1 {
		t.Errorf("onChange calls = %d", ch.count())
	}
	for _, bad := range []Settings{
		{MainFile: "../x.tex"}, {MainFile: "a.pdf"}, {MainFile: "a.tex", Engine: "xx"}, {MainFile: "a.tex", Compiler: "tex"},
	} {
		if _, err := s.PutSettings(p.ID, bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestCorruptProjectJSONFallsBackToDefaults(t *testing.T) {
	s, _, _ := newTestStore(t)
	p := mustCreate(t, s, "blank")
	os.WriteFile(filepath.Join(p.Path, paths.Reserved, metaFile), []byte("{not json"), 0o644)
	list, err := s.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %v %v", list, err)
	}
	if st, err := s.Settings(p.ID); err != nil || st.MainFile != "main.tex" {
		t.Errorf("settings = %+v %v", st, err)
	}
}

func TestFileOperations(t *testing.T) {
	s, ch, _ := newTestStore(t)
	p := mustCreate(t, s, "blank")
	if err := s.WriteFile(p.ID, "chapters/one.tex", []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := s.Mkdir(p.ID, "figures"); err != nil {
		t.Fatal(err)
	}
	if err := s.Mkdir(p.ID, "figures"); !errors.Is(err, ErrExists) {
		t.Errorf("mkdir twice: %v", err)
	}
	rel, err := s.Upload(p.ID, "figures", `C:\Users\me\plot.png`, strings.NewReader("png"))
	if err != nil || rel != "figures/plot.png" {
		t.Fatalf("upload: %q %v", rel, err)
	}
	if err := s.Move(p.ID, "chapters/one.tex", "chapters/1.tex"); err != nil {
		t.Fatal(err)
	}
	if err := s.Move(p.ID, "chapters", "chapters/sub"); !errors.Is(err, ErrInvalid) {
		t.Errorf("move into itself: %v", err)
	}
	if err := s.Move(p.ID, "main.tex", "chapters/1.tex"); !errors.Is(err, ErrExists) {
		t.Errorf("move onto existing: %v", err)
	}
	if err := s.Delete(p.ID, "figures"); err != nil {
		t.Fatal(err)
	}
	tree, err := s.Tree(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range tree {
		got = append(got, e.Type+":"+e.Path)
	}
	want := []string{"dir:chapters", "file:chapters/1.tex", "file:main.tex"}
	if !slices.Equal(got, want) {
		t.Errorf("tree = %v, want %v", got, want)
	}
	if ch.count() != 5 {
		t.Errorf("onChange calls = %d, want 5", ch.count())
	}
	if _, err := s.ReadFile(p.ID, "chapters"); !errors.Is(err, ErrInvalid) {
		t.Errorf("read folder: %v", err)
	}
}

func TestPathEscapesRejected(t *testing.T) {
	s, _, _ := newTestStore(t)
	p := mustCreate(t, s, "blank")
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o644)
	linked := runtime.GOOS != "windows" && os.Symlink(outside, filepath.Join(p.Path, "link")) == nil

	bad := []string{"../x.tex", "/etc/passwd", `..\x`, ".begbeg/project.json", ".BEGBEG/x", ""}
	if linked {
		bad = append(bad, "link/secret.txt")
	}
	for _, rel := range bad {
		if _, err := s.ReadFile(p.ID, rel); !errors.Is(err, paths.ErrUnsafe) {
			t.Errorf("read %q: %v", rel, err)
		}
		if err := s.WriteFile(p.ID, rel, []byte("x")); !errors.Is(err, paths.ErrUnsafe) {
			t.Errorf("write %q: %v", rel, err)
		}
		if err := s.Delete(p.ID, rel); !errors.Is(err, paths.ErrUnsafe) {
			t.Errorf("delete %q: %v", rel, err)
		}
	}
	if err := s.Move(p.ID, "main.tex", "../main.tex"); !errors.Is(err, paths.ErrUnsafe) {
		t.Errorf("move out: %v", err)
	}
	if _, err := s.Upload(p.ID, "../", "x.tex", strings.NewReader("x")); !errors.Is(err, paths.ErrUnsafe) {
		t.Errorf("upload out: %v", err)
	}
	if linked {
		tree, _ := s.Tree(p.ID)
		for _, e := range tree {
			if strings.HasPrefix(e.Path, "link") {
				t.Errorf("tree lists escaping link %q", e.Path)
			}
		}
	}
	if _, err := s.Get("../../etc"); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad id: %v", err)
	}
}

func makeZip(t *testing.T, entries map[string]string, extra func(*zip.Writer)) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	if extra != nil {
		extra(zw)
	}
	zw.Close()
	return buf.Bytes()
}

func TestImportZipSlipAndSkips(t *testing.T) {
	s, _, _ := newTestStore(t)
	data := makeZip(t, map[string]string{
		"paper/main.tex":        "\\documentclass{article}",
		"paper/sec/a.tex":       "a",
		"paper/../../evil.tex":  "evil",
		"paper/.git/config":     "x",
		"paper/.begbeg/x.json":  "x",
		"__MACOSX/paper/._main": "x",
	}, func(zw *zip.Writer) {
		h := &zip.FileHeader{Name: "paper/link"}
		h.SetMode(os.ModeSymlink | 0o777)
		w, _ := zw.CreateHeader(h)
		w.Write([]byte("/etc/passwd"))
	})
	p, err := s.Import("Imported", bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if p.MainFile != "main.tex" {
		t.Errorf("main = %q", p.MainFile)
	}
	slices.Sort(p.Skipped)
	want := []string{"paper/.begbeg/x.json", "paper/.git/config", "paper/../../evil.tex", "paper/link"}
	slices.Sort(want)
	if !slices.Equal(p.Skipped, want) {
		t.Errorf("skipped = %v, want %v", p.Skipped, want)
	}
	if _, err := os.Stat(filepath.Join(s.projectsDir, "evil.tex")); err == nil {
		t.Error("zip-slip wrote outside the project")
	}
	tree, _ := s.Tree(p.ID)
	if len(tree) != 3 { // main.tex, sec, sec/a.tex
		t.Errorf("tree = %+v", tree)
	}
	if _, err := s.Import("x", bytes.NewReader([]byte("nope")), 4); !errors.Is(err, ErrInvalid) {
		t.Errorf("not a zip: %v", err)
	}
}

func TestExportExcludesMetadata(t *testing.T) {
	s, _, _ := newTestStore(t)
	p := mustCreate(t, s, "article")
	os.MkdirAll(filepath.Join(p.Path, ".git"), 0o755)
	os.WriteFile(filepath.Join(p.Path, ".git", "HEAD"), []byte("ref"), 0o644)
	var buf bytes.Buffer
	if err := s.Export(p.ID, &buf); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	slices.Sort(names)
	if want := []string{"main.tex", "references.bib"}; !slices.Equal(names, want) {
		t.Errorf("export = %v, want %v", names, want)
	}
}

func waitFor(t *testing.T, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func TestWatcherReportsExternalChangesOnly(t *testing.T) {
	s, ch, bus := newTestStore(t)
	p := mustCreate(t, s, "blank")
	sub := bus.Subscribe()
	defer bus.Unsubscribe(sub)
	if err := s.Watch(p.ID); err != nil {
		t.Fatal(err)
	}
	defer s.Unwatch(p.ID)

	// The store's own write: one onChange from WriteFile, none from the watcher.
	if err := s.WriteFile(p.ID, "main.tex", []byte("changed by the app, longer")); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(p.Path, paths.Reserved, "build.log"), []byte("x"), 0o644)
	// Compiler leftovers: the wrapper main and outputs named after the main file.
	for _, name := range []string{".~begbeg-main.tex", "main.aux", "main.synctex.gz", "main.pdf"} {
		os.WriteFile(filepath.Join(p.Path, name), []byte("x"), 0o644)
	}
	time.Sleep(150 * time.Millisecond)
	select {
	case e := <-sub:
		t.Fatalf("own write reported: %+v", e)
	default:
	}
	if ch.count() != 1 {
		t.Fatalf("onChange calls = %d, want 1", ch.count())
	}

	os.WriteFile(filepath.Join(p.Path, "ext.tex"), []byte("from another editor"), 0o644)
	select {
	case e := <-sub:
		if e.Type != events.TypeFS || e.ProjectID != p.ID || !slices.Equal(e.Paths, []string{"ext.tex"}) {
			t.Errorf("event = %+v", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("external change not reported")
	}
	if !waitFor(t, func() bool { return ch.count() == 2 }) {
		t.Errorf("onChange calls = %d, want 2", ch.count())
	}
}

func TestUnwatchStopsPolling(t *testing.T) {
	s, ch, _ := newTestStore(t)
	p := mustCreate(t, s, "blank")
	s.Watch(p.ID)
	s.Watch(p.ID)
	s.Unwatch(p.ID)
	s.watchMu.Lock()
	n := len(s.watchers)
	s.watchMu.Unlock()
	if n != 1 {
		t.Fatalf("watchers after one of two unwatch = %d", n)
	}
	s.Unwatch(p.ID)
	time.Sleep(50 * time.Millisecond)
	os.WriteFile(filepath.Join(p.Path, "late.tex"), []byte("x"), 0o644)
	time.Sleep(100 * time.Millisecond)
	if ch.count() != 0 {
		t.Errorf("onChange after unwatch: %d", ch.count())
	}
}
