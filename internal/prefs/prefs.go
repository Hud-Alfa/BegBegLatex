// Package prefs stores the user's editor and compile preferences in the app data dir.
package prefs

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/begbeglatex/begbeglatex/internal/fsutil"
)

// FileName is the prefs file inside the app data dir.
const FileName = "prefs.json"

// Prefs mirrors GET/PUT /api/prefs.
type Prefs struct {
	Theme       string `json:"theme"`
	FontSize    int    `json:"fontSize"`
	Keymap      string `json:"keymap"`
	Wrap        bool   `json:"wrap"`
	AutoCompile bool   `json:"autoCompile"`
	// CompileDelayMs is the debounce between the last edit and a compile.
	CompileDelayMs int `json:"compileDelayMs"`
	// FullPassIdleMs is the quiet time after which the scheduler runs a full pass.
	FullPassIdleMs int `json:"fullPassIdleMs"`
	// CompileTimeoutSec of 0 means no timeout.
	CompileTimeoutSec int  `json:"compileTimeoutSec"`
	Spellcheck        bool `json:"spellcheck"`
	PDFDarkMode       bool `json:"pdfDarkMode"`
	// AuthorName signs comments and tracked changes; empty means the UI's default.
	AuthorName string `json:"authorName"`
	// AuthorEmail is used with AuthorName as the git commit identity; optional.
	AuthorEmail string `json:"authorEmail"`
}

// Default returns the prefs used before the user changes anything.
func Default() Prefs {
	return Prefs{
		Theme:             "system",
		FontSize:          14,
		Keymap:            "default",
		Wrap:              true,
		AutoCompile:       true,
		CompileDelayMs:    800,
		FullPassIdleMs:    3000,
		CompileTimeoutSec: 0,
		Spellcheck:        true,
	}
}

// ErrInvalid is wrapped by Validate errors and by Load when the stored file is unusable.
var ErrInvalid = errors.New("invalid prefs")

// Validate checks ranges so a bad PUT or a hand-edited file cannot stall the scheduler.
func (p Prefs) Validate() error {
	switch {
	case p.Theme == "" || len(p.Theme) > 64:
		return fmt.Errorf("%w: theme", ErrInvalid)
	case p.FontSize < 8 || p.FontSize > 40:
		return fmt.Errorf("%w: fontSize must be 8-40", ErrInvalid)
	case p.Keymap != "default" && p.Keymap != "vim" && p.Keymap != "emacs":
		return fmt.Errorf("%w: keymap must be default, vim or emacs", ErrInvalid)
	case p.CompileDelayMs < 0 || p.CompileDelayMs > 60_000:
		return fmt.Errorf("%w: compileDelayMs must be 0-60000", ErrInvalid)
	case p.FullPassIdleMs < 0 || p.FullPassIdleMs > 600_000:
		return fmt.Errorf("%w: fullPassIdleMs must be 0-600000", ErrInvalid)
	case p.CompileTimeoutSec < 0 || p.CompileTimeoutSec > 86_400:
		return fmt.Errorf("%w: compileTimeoutSec must be 0-86400", ErrInvalid)
	case !printable(p.AuthorName):
		return fmt.Errorf("%w: authorName must be at most 200 printable characters", ErrInvalid)
	case !printable(p.AuthorEmail):
		return fmt.Errorf("%w: authorEmail must be at most 200 printable characters", ErrInvalid)
	case strings.TrimSpace(p.AuthorEmail) != "" && !strings.Contains(p.AuthorEmail, "@"):
		return fmt.Errorf("%w: authorEmail must contain @", ErrInvalid)
	}
	return nil
}

func printable(s string) bool {
	s = strings.TrimSpace(s)
	return len(s) <= 200 && !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// Path returns the prefs file location inside appDataDir.
func Path(appDataDir string) string { return filepath.Join(appDataDir, FileName) }

// Load reads prefs from path; fields missing from the file keep their defaults.
// A missing file yields defaults and no error. A corrupt or invalid file yields defaults
// and an error wrapping ErrInvalid, so the caller can log it and carry on. Any other
// error (e.g. permissions) is returned as is, also with defaults.
func Load(path string) (Prefs, error) {
	p := Default()
	found, err := fsutil.ReadJSON(path, &p)
	switch {
	case !found && err == nil:
		return p, nil
	case err != nil:
		var syntax *json.SyntaxError
		var typ *json.UnmarshalTypeError
		if errors.As(err, &syntax) || errors.As(err, &typ) {
			err = fmt.Errorf("%w: %s: %v", ErrInvalid, path, err)
		}
		return Default(), err
	}
	if err := p.Validate(); err != nil {
		return Default(), err
	}
	return p, nil
}

// Save validates p and writes it atomically.
func Save(path string, p Prefs) error {
	if err := p.Validate(); err != nil {
		return err
	}
	return fsutil.WriteJSON(path, p)
}
