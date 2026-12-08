package prefs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadMissingGivesDefaults(t *testing.T) {
	p, err := Load(filepath.Join(t.TempDir(), FileName))
	if err != nil || p != Default() {
		t.Fatalf("got %+v, %v", p, err)
	}
	if !p.AutoCompile || p.CompileDelayMs != 800 || p.FullPassIdleMs != 3000 || p.CompileTimeoutSec != 0 {
		t.Fatalf("unexpected defaults %+v", p)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	path := Path(t.TempDir())
	want := Default()
	want.Keymap = "vim"
	want.CompileDelayMs = 300
	want.PDFDarkMode = true
	want.Theme = "system"
	want.AuthorName = "Ada Lovelace"
	want.AuthorEmail = "ada@example.com"
	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil || got != want {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestLoadPartialKeepsDefaults(t *testing.T) {
	path := Path(t.TempDir())
	if err := os.WriteFile(path, []byte(`{"fontSize":18}`), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := Load(path)
	if err != nil || p.FontSize != 18 || p.CompileDelayMs != 800 || !p.Wrap {
		t.Fatalf("got %+v, %v", p, err)
	}
}

func TestLoadCorruptOrInvalid(t *testing.T) {
	for _, body := range []string{`{not json`, `{"fontSize":"big"}`, `{"compileDelayMs":-5}`} {
		path := Path(t.TempDir())
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		p, err := Load(path)
		if !errors.Is(err, ErrInvalid) || p != Default() {
			t.Errorf("%s: got %+v, %v", body, p, err)
		}
	}
}

func TestSaveRejectsInvalid(t *testing.T) {
	p := Default()
	p.Keymap = "nano"
	if err := Save(Path(t.TempDir()), p); !errors.Is(err, ErrInvalid) {
		t.Fatalf("got %v", err)
	}
	for _, name := range []string{strings.Repeat("a", 201), "Ada\nEvil"} {
		p := Default()
		p.AuthorName = name
		if err := Save(Path(t.TempDir()), p); !errors.Is(err, ErrInvalid) {
			t.Errorf("authorName %q: %v", name, err)
		}
	}
}

func TestAuthorEmailValidation(t *testing.T) {
	for email, ok := range map[string]bool{
		"":                              true,
		"  ":                            true,
		" ada@example.com ":             true,
		"no-at-sign":                    false,
		"a@b\nc":                        false,
		"a@" + strings.Repeat("x", 200): false,
	} {
		p := Default()
		p.AuthorEmail = email
		if err := p.Validate(); (err == nil) != ok {
			t.Errorf("authorEmail %q: err = %v, want ok = %v", email, err, ok)
		}
	}
}
