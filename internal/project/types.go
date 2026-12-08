// Package project manages project folders, their files and per-project settings.
package project

import (
	"errors"
	"io"
	"time"
)

// Errors returned by Store implementations (wrapped). Path rejections wrap paths.ErrUnsafe.
var (
	ErrNotFound = errors.New("not found")
	ErrExists   = errors.New("already exists")
	ErrInvalid  = errors.New("invalid input")
)

// Project is one entry of GET /api/projects.
type Project struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Path      string    `json:"path"`
	UpdatedAt time.Time `json:"updatedAt"`
	MainFile  string    `json:"mainFile"`
	// Skipped lists archive entries Import left out (unsafe names, links, .git, too large).
	Skipped []string `json:"skipped,omitempty"`
}

// Templates are the ids accepted by Store.Create.
var Templates = []string{"blank", "article", "report", "beamer", "letter", "cv", "thesis", "book", "poster"}

// Engine selects the compiler toolchain. EngineAuto currently means tectonic.
type Engine string

const (
	EngineAuto     Engine = "auto"
	EngineTectonic Engine = "tectonic"
	EngineLatexmk  Engine = "latexmk"
)

// Settings mirrors GET/PUT /api/projects/{id}/settings, stored in .begbeg/project.json.
type Settings struct {
	MainFile string `json:"mainFile"`
	Engine   Engine `json:"engine"`
	// Compiler is pdflatex, xelatex or lualatex; used by latexmk only.
	Compiler         string `json:"compiler"`
	StopOnFirstError bool   `json:"stopOnFirstError"`
	ShellEscape      bool   `json:"shellEscape"`
	Draft            bool   `json:"draft"`
	FocusMode        bool   `json:"focusMode"`
	// FocusFile is the project-relative file focus mode compiles; "" until the UI sets it.
	FocusFile string `json:"focusFile"`
	// Bibcmd is auto, bibtex, biber or none; used by latexmk only.
	Bibcmd string `json:"bibcmd"`
}

// DefaultSettings are the settings of a new or freshly opened project.
func DefaultSettings() Settings {
	return Settings{MainFile: "main.tex", Engine: EngineAuto, Compiler: "pdflatex", Bibcmd: "auto"}
}

// TreeEntry is one item of GET /api/projects/{id}/tree.
type TreeEntry struct {
	Path string `json:"path"` // project-relative, forward slashes
	Type string `json:"type"` // "file" or "dir"
	Size int64  `json:"size"`
	// Mtime is Unix milliseconds.
	Mtime int64 `json:"mtime"`
}

// Store is the project and file layer used by the HTTP server and the compile scheduler.
// Every rel/dir/from/to argument is a client path and is validated with paths.Resolve.
type Store interface {
	List() ([]Project, error)
	Get(id string) (Project, error)
	// Dir returns the absolute project root.
	Dir(id string) (string, error)
	Create(name, template string) (Project, error)
	Rename(id, name string) (Project, error)
	Duplicate(id string) (Project, error)
	// Remove moves a project under projectsDir to the app's trash folder; an external folder is
	// only unregistered.
	Remove(id string) error
	// OpenFolder registers an existing folder as a project without moving it.
	OpenFolder(path string) (Project, error)
	// Import creates a project from a zip archive (zip-slip safe).
	Import(name string, r io.ReaderAt, size int64) (Project, error)
	// Export writes the project as a zip, without .begbeg.
	Export(id string, w io.Writer) error

	Settings(id string) (Settings, error)
	PutSettings(id string, s Settings) (Settings, error)

	Tree(id string) ([]TreeEntry, error)
	ReadFile(id, rel string) ([]byte, error)
	WriteFile(id, rel string, data []byte) error
	Mkdir(id, rel string) error
	Move(id, from, to string) error
	Delete(id, rel string) error
	// Upload stores one uploaded file named name under dir ("" = root) and returns its path.
	Upload(id, dir, name string, r io.Reader) (string, error)

	// Watch starts polling the project for external changes while at least one subscriber
	// holds it; every Watch needs a matching Unwatch.
	Watch(id string) error
	Unwatch(id string)
	// SetCompiling tells the watcher a compile is running. Changes it sees then, and for
	// CompileQuiet after, are still published as fs events. Engine outputs among them are
	// dropped, as reacting to them would recompile in a loop; any other change calls onChange
	// once, when the quiet window ends.
	SetCompiling(id string, running bool)
}
