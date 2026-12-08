package comments

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/begbeglatex/begbeglatex/internal/project"
)

func TestSaveAndList(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(nil)
	if list, err := s.List(dir); err != nil || len(list) != 0 || list == nil {
		t.Fatalf("empty list = %#v %v", list, err)
	}
	in := []Comment{
		{ID: "c1", Type: "comment", File: `chapters\a.tex`, From: 3, To: 9, Quote: "hello", Text: "Fix", Author: "Ada"},
		{ID: "c2", Type: "change", Kind: "delete", File: "main.tex", From: 1, To: 1, Text: "gone",
			Replies: []Reply{{ID: "r1", Text: "ok"}}},
	}
	saved, err := s.Save(dir, in)
	if err != nil {
		t.Fatal(err)
	}
	if saved[0].File != "chapters/a.tex" || saved[0].Replies == nil {
		t.Errorf("not normalized: %+v", saved[0])
	}
	list, err := s.List(dir)
	if err != nil || len(list) != 2 || list[1].Replies[0].ID != "r1" {
		t.Errorf("list = %+v %v", list, err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".begbeg", "comments.json")); err != nil {
		t.Error(err)
	}
}

func TestSaveRejectsInvalid(t *testing.T) {
	s := NewStore(nil)
	ok := Comment{ID: "a", Type: "comment", File: "main.tex"}
	cases := map[string]Comment{
		"no id":       {Type: "comment", File: "main.tex"},
		"bad type":    {ID: "a", Type: "note", File: "main.tex"},
		"change kind": {ID: "a", Type: "change", File: "main.tex"},
		"escape":      {ID: "a", Type: "comment", File: "../x.tex"},
		"metadata":    {ID: "a", Type: "comment", File: ".begbeg/x"},
		"range":       {ID: "a", Type: "comment", File: "main.tex", From: 5, To: 2},
		"long text":   {ID: "a", Type: "comment", File: "main.tex", Text: strings.Repeat("x", maxTextLen+1)},
		"reply id":    {ID: "a", Type: "comment", File: "main.tex", Replies: []Reply{{Text: "x"}}},
	}
	for name, c := range cases {
		if _, err := s.Save(t.TempDir(), []Comment{c}); !errors.Is(err, project.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := s.Save(t.TempDir(), []Comment{ok, ok}); !errors.Is(err, project.ErrInvalid) {
		t.Errorf("duplicate id: %v", err)
	}
	many := make([]Comment, MaxComments+1)
	if _, err := s.Save(t.TempDir(), many); !errors.Is(err, project.ErrInvalid) {
		t.Errorf("too many: %v", err)
	}
}

func TestCorruptFileReadsAsEmpty(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, ".begbeg"), 0o755)
	os.WriteFile(filepath.Join(dir, ".begbeg", "comments.json"), []byte("{oops"), 0o644)
	if list, err := NewStore(nil).List(dir); err != nil || len(list) != 0 {
		t.Errorf("list = %v %v", list, err)
	}
}

func TestCommentsSymlinkNotFollowed(t *testing.T) {
	s := NewStore(nil)
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.json")
	os.WriteFile(outside, []byte(`[{"id":"x","type":"comment","file":"a.tex"}]`), 0o644)
	os.MkdirAll(filepath.Join(dir, ".begbeg"), 0o755)
	link := filepath.Join(dir, ".begbeg", "comments.json")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if list, err := s.List(dir); err != nil || len(list) != 0 {
		t.Fatalf("list through link = %+v %v", list, err)
	}
	if _, err := s.Save(dir, []Comment{{ID: "c1", Type: "comment", File: "a.tex"}}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(outside); !strings.Contains(string(b), `"x"`) || strings.Contains(string(b), "c1") {
		t.Errorf("link target was modified: %s", b)
	}
	if list, err := s.List(dir); err != nil || len(list) != 1 {
		t.Errorf("list after save = %+v %v", list, err)
	}

	// A planted .begbeg link is replaced by a folder, not written through.
	dir2, away := t.TempDir(), t.TempDir()
	os.Symlink(away, filepath.Join(dir2, ".begbeg"))
	if _, err := s.Save(dir2, []Comment{{ID: "c1", Type: "comment", File: "a.tex"}}); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(away); len(entries) != 0 {
		t.Errorf("outside folder was written to: %v", entries)
	}
}
