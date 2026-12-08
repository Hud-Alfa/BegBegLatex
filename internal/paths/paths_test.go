package paths

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestClean(t *testing.T) {
	ok := []struct{ in, want, goos string }{
		{"main.tex", "main.tex", "windows"},
		{"a/b/c.tex", "a/b/c.tex", "windows"},
		{`a\b\c.tex`, "a/b/c.tex", "windows"},
		{"./a//b/./c", "a/b/c", "darwin"},
		{"sub/.begbeg/x", "sub/.begbeg/x", "darwin"},
		{"ab:c.tex", "ab:c.tex", "darwin"},
		{"trailing.", "trailing.", "darwin"},
		{"console.tex", "console.tex", "windows"},
		{"notes~draft.tex", "notes~draft.tex", "windows"},
		{"BEGBEG~1/x.tex", "BEGBEG~1/x.tex", "darwin"},
	}
	for _, c := range ok {
		got, err := clean(c.in, false, c.goos)
		if err != nil || got != c.want {
			t.Errorf("clean(%q, %s) = %q, %v; want %q", c.in, c.goos, got, err, c.want)
		}
	}
	bad := []struct{ in, goos string }{
		{"", "darwin"},
		{".", "darwin"},
		{"/etc/passwd", "darwin"},
		{`\server\share`, "windows"},
		{`\Windows`, "windows"},
		{"C:/x", "windows"},
		{`c:x`, "darwin"},
		{"../x", "darwin"},
		{`a\..\..\x`, "darwin"},
		{"a/../b", "darwin"},
		{".begbeg/project.json", "darwin"},
		{".BegBeg/project.json", "windows"},
		{`.begbeg\build`, "darwin"},
		{"./.begbeg", "darwin"},
		{".git/config", "darwin"},
		{"sub/.GIT/hooks/pre-commit", "windows"},
		{"GIT~1/config", "windows"},
		{"BEGBEG~1/project.json", "windows"},
		{"sub/PAPER~12.TEX", "windows"},
		{"a\x00b", "darwin"},
		{".. /x", "windows"},
		{"x/..../y", "windows"},
		{"a.tex:stream", "windows"},
		{"nul", "windows"},
		{"sub/COM1.txt", "windows"},
		{string(make([]byte, MaxLen+1)), "darwin"},
	}
	for _, c := range bad {
		if got, err := clean(c.in, false, c.goos); !errors.Is(err, ErrUnsafe) {
			t.Errorf("clean(%q, %s) = %q, %v; want ErrUnsafe", c.in, c.goos, got, err)
		}
	}
	if got, err := clean("./", true, "darwin"); err != nil || got != "" {
		t.Errorf("allowEmpty: got %q, %v", got, err)
	}
}

func TestResolve(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.tex"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	abs, rel, err := Resolve(root, `sub\new\file.tex`)
	if err != nil || rel != "sub/new/file.tex" || abs != filepath.Join(root, "sub", "new", "file.tex") {
		t.Fatalf("got %q %q %v", abs, rel, err)
	}
	if _, _, err := Resolve(root, "main.tex/x"); err != nil && errors.Is(err, ErrUnsafe) {
		t.Fatalf("path through a file should not be reported as unsafe: %v", err)
	}
	if _, _, err := Resolve(root, ""); !errors.Is(err, ErrUnsafe) {
		t.Fatalf("empty path: %v", err)
	}
	if abs, rel, err := ResolveDir(root, ""); err != nil || rel != "" || abs != root {
		t.Fatalf("ResolveDir root: %q %q %v", abs, rel, err)
	}
}

func TestResolveSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".begbeg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "out")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(filepath.Join(root, ".begbeg"), filepath.Join(root, "meta")); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"out", "out/secret.txt", "out/missing/deep.tex", "meta/project.json"} {
		if _, _, err := Resolve(root, rel); !errors.Is(err, ErrUnsafe) {
			t.Errorf("Resolve(%q) = %v; want ErrUnsafe", rel, err)
		}
	}
}

func TestMetaDirReplacesLinks(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, ".begbeg")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	d, err := MetaDir(root, "build")
	if err != nil || d != filepath.Join(root, ".begbeg", "build") {
		t.Fatalf("MetaDir = %q, %v", d, err)
	}
	if fi, err := os.Lstat(filepath.Join(root, ".begbeg")); err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf(".begbeg is not a plain folder: %v %v", fi, err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("wrote through the link: %v", entries)
	}
	if _, _, err := Resolve(root, "x/.git/config"); !errors.Is(err, ErrUnsafe) {
		t.Fatalf(".git reachable: %v", err)
	}
}

func TestIsHidden(t *testing.T) {
	for _, n := range []string{".begbeg", ".BEGBEG", ".git", ".DS_Store", "Thumbs.db", ".~begbeg-abc"} {
		if !IsHidden(n) {
			t.Errorf("%q should be hidden", n)
		}
	}
	for _, n := range []string{"main.tex", ".latexmkrc", "begbeg"} {
		if IsHidden(n) {
			t.Errorf("%q should not be hidden", n)
		}
	}
}

func TestDirs(t *testing.T) {
	t.Setenv("BEGBEG_APPDATA", "")
	t.Setenv("BEGBEG_PROJECTS", "")
	d, err := AppDataDir()
	if err != nil || filepath.Base(d) != "BegBegLatex" {
		t.Fatalf("AppDataDir = %q, %v", d, err)
	}
	d, err = DocumentsProjectsDir()
	if err != nil || filepath.Base(filepath.Dir(d)) != "Documents" {
		t.Fatalf("DocumentsProjectsDir = %q, %v", d, err)
	}
	t.Setenv("BEGBEG_APPDATA", "X")
	if d, _ := AppDataDir(); d != "X" {
		t.Fatalf("override ignored: %q", d)
	}
}
