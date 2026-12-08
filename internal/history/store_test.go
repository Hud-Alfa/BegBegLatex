package history

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/project"
)

func setup(t *testing.T) (*store, string) {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "main.tex", "v1")
	write(t, dir, "refs.bib", "@book{a}")
	write(t, dir, "fig.png", "\x89PNG")
	write(t, dir, ".git/config", "x")
	write(t, dir, ".begbeg/project.json", "{}")
	return NewStore(nil).(*store), dir
}

func write(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, dir, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCreateListFiles(t *testing.T) {
	s, dir := setup(t)
	snap, err := s.Create(dir, "  first draft ")
	if err != nil || snap.Label != "first draft" || snap.Auto {
		t.Fatalf("create: %+v %v", snap, err)
	}
	files, err := s.Files(dir, snap.ID)
	if err != nil {
		t.Fatal(err)
	}
	keys := slices.Sorted(maps.Keys(files))
	if !slices.Equal(keys, []string{"main.tex", "refs.bib"}) {
		t.Errorf("files = %v", keys)
	}
	list, err := s.List(dir)
	if err != nil || len(list) != 1 || list[0] != snap {
		t.Errorf("list = %+v %v", list, err)
	}
	if _, err := s.Files(dir, "../../etc"); !errors.Is(err, project.ErrNotFound) {
		t.Errorf("bad id: %v", err)
	}
	if _, err := s.Create(dir, "bad\nlabel"); !errors.Is(err, project.ErrInvalid) {
		t.Errorf("bad label: %v", err)
	}
}

func TestRestoreTakesSafetySnapshot(t *testing.T) {
	s, dir := setup(t)
	snap, _ := s.Create(dir, "v1")
	write(t, dir, "main.tex", "v2")
	write(t, dir, "new.tex", "added later")

	res, err := s.Restore(dir, snap.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Restored, []string{"main.tex"}) {
		t.Errorf("restored = %v", res.Restored)
	}
	if got := read(t, dir, "main.tex"); got != "v1" {
		t.Errorf("main.tex = %q", got)
	}
	if got := read(t, dir, "new.tex"); got != "added later" {
		t.Errorf("restore removed a newer file: %q", got)
	}
	backup, err := s.Files(dir, res.BackupID)
	if err != nil || backup["main.tex"] != "v2" {
		t.Errorf("backup = %v %v", backup, err)
	}
}

func TestRestoreIgnoresTamperedPaths(t *testing.T) {
	s, dir := setup(t)
	snap, _ := s.Create(dir, "x")
	write(t, dir, ".begbeg/history/"+snap.ID+"/files/.begbeg/project.json", "pwned")
	if _, err := s.Restore(dir, snap.ID); err != nil {
		t.Fatal(err)
	}
	if got := read(t, dir, ".begbeg/project.json"); got != "{}" {
		t.Errorf("restore wrote into .begbeg: %q", got)
	}
}

func TestAutoThrottlesSkipsUnchangedAndPrunes(t *testing.T) {
	s, dir := setup(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }

	if _, ok, err := s.Auto(dir); !ok || err != nil {
		t.Fatalf("first auto: %v %v", ok, err)
	}
	write(t, dir, "main.tex", "changed")
	now = now.Add(5 * time.Minute)
	if _, ok, _ := s.Auto(dir); ok {
		t.Error("auto snapshot within 10 minutes")
	}
	now = now.Add(6 * time.Minute)
	if _, ok, _ := s.Auto(dir); !ok {
		t.Error("auto snapshot after 11 minutes")
	}
	now = now.Add(time.Hour)
	if _, ok, _ := s.Auto(dir); ok {
		t.Error("auto snapshot without changes")
	}

	labelled, _ := s.Create(dir, "keep me")
	for i := range MaxAuto + 3 {
		now = now.Add(AutoInterval)
		write(t, dir, "main.tex", time.Duration(i).String())
		if _, ok, err := s.Auto(dir); !ok || err != nil {
			t.Fatalf("auto %d: %v %v", i, ok, err)
		}
	}
	list, _ := s.List(dir)
	auto := 0
	kept := false
	for _, snap := range list {
		if snap.Auto {
			auto++
		}
		kept = kept || snap.ID == labelled.ID
	}
	if auto != MaxAuto || !kept {
		t.Errorf("auto = %d, labelled kept = %v", auto, kept)
	}
}

func TestSkipsLargeAndBinaryText(t *testing.T) {
	s, dir := setup(t)
	write(t, dir, "big.dat", string(make([]byte, MaxFileSize+1)))
	write(t, dir, "latin1.txt", "caf\xe9")
	snap, _ := s.Create(dir, "")
	files, _ := s.Files(dir, snap.ID)
	if _, ok := files["big.dat"]; ok {
		t.Error("file over the cap was stored")
	}
	if _, ok := files["latin1.txt"]; ok {
		t.Error("non-UTF-8 file was stored")
	}
}

func TestHistorySymlinkNotFollowed(t *testing.T) {
	s, dir := setup(t)
	outside := t.TempDir()
	write(t, outside, "marker.txt", "keep")
	if err := os.Symlink(outside, filepath.Join(dir, ".begbeg", "history")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if list, err := s.List(dir); err != nil || len(list) != 0 {
		t.Fatalf("list through link = %+v %v", list, err)
	}
	snap, err := s.Create(dir, "x")
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(outside)
	if len(entries) != 1 || entries[0].Name() != "marker.txt" {
		t.Errorf("outside folder was written to: %v", entries)
	}
	if fi, err := os.Lstat(filepath.Join(dir, ".begbeg", "history")); err != nil || !fi.IsDir() {
		t.Errorf("history link was not replaced by a folder: %v", err)
	}
	if _, err := s.Files(dir, snap.ID); err != nil {
		t.Errorf("snapshot unreadable after replace: %v", err)
	}

	// A snapshot folder that is itself a link is not a snapshot.
	if err := os.Rename(filepath.Join(dir, ".begbeg", "history", snap.ID), filepath.Join(outside, snap.ID)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, snap.ID), filepath.Join(dir, ".begbeg", "history", snap.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Files(dir, snap.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("linked snapshot read: %v", err)
	}
}
