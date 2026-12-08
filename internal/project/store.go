package project

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/events"
	"github.com/begbeglatex/begbeglatex/internal/fsutil"
	"github.com/begbeglatex/begbeglatex/internal/paths"
)

const (
	metaFile     = "project.json"
	registryFile = "projects.json"
	trashDir     = "trash"
	maxNameLen   = 120
	// touchEvery limits how often a file save rewrites project.json just to bump updatedAt.
	touchEvery = time.Minute
)

var idRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// meta is .begbeg/project.json.
type meta struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	Settings
}

type regEntry struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

type store struct {
	projectsDir string
	appDataDir  string
	bus         *events.Bus
	onChange    func(string)

	mu        sync.Mutex // guards roots, lastTouch, the registry file and every project.json update
	roots     map[string]string
	lastTouch map[string]time.Time

	selfMu     sync.Mutex
	selfWrites map[string]time.Time // projectID + "\x00" + rel

	watchMu      sync.Mutex
	watchers     map[string]*watcher
	compiling    map[string]time.Time // zero while a compile runs, else when the last one ended
	pollInterval time.Duration
	selfWindow   time.Duration
}

// NewStore keeps projects under projectsDir and the registry of external folders plus the trash
// under appDataDir. onChange runs after every write through the Store and for external changes
// the watcher detects; bus receives "fs" events for the latter. Both may be nil.
func NewStore(projectsDir, appDataDir string, bus *events.Bus, onChange func(projectID string)) (Store, error) {
	if !filepath.IsAbs(projectsDir) || !filepath.IsAbs(appDataDir) {
		return nil, fmt.Errorf("%w: storage directories must be absolute", ErrInvalid)
	}
	for _, d := range []string{projectsDir, appDataDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	if onChange == nil {
		onChange = func(string) {}
	}
	return &store{
		projectsDir:  filepath.Clean(projectsDir),
		appDataDir:   filepath.Clean(appDataDir),
		bus:          bus,
		onChange:     onChange,
		roots:        map[string]string{},
		lastTouch:    map[string]time.Time{},
		selfWrites:   map[string]time.Time{},
		watchers:     map[string]*watcher{},
		compiling:    map[string]time.Time{},
		pollInterval: 500 * time.Millisecond,
		selfWindow:   time.Second,
	}, nil
}

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand does not fail on supported platforms
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func validateName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > maxNameLen || strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return "", fmt.Errorf("%w: project name must be 1-%d printable characters", ErrInvalid, maxNameLen)
	}
	return name, nil
}

func metaPath(root string) string { return filepath.Join(root, paths.Reserved, metaFile) }

// sanitizeSettings replaces stored values that fail validation with defaults, so a hand-edited
// project.json cannot break the project.
func sanitizeSettings(s Settings) Settings {
	d := DefaultSettings()
	if _, err := cleanMainFile(s.MainFile); err == nil {
		d.MainFile = s.MainFile
	}
	if validEngine(s.Engine) {
		d.Engine = s.Engine
	}
	if validCompiler(s.Compiler) {
		d.Compiler = s.Compiler
	}
	if validBibcmd(s.Bibcmd) {
		d.Bibcmd = s.Bibcmd
	}
	d.StopOnFirstError, d.ShellEscape, d.Draft, d.FocusMode = s.StopOnFirstError, s.ShellEscape, s.Draft, s.FocusMode
	return d
}

func cleanMainFile(p string) (string, error) {
	c, err := paths.Clean(p, false)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(filepath.Ext(c), ".tex") {
		return "", fmt.Errorf("%w: main file must be a .tex file", ErrInvalid)
	}
	// Engines get the name on their command line, where a leading dash is an option.
	if strings.HasPrefix(path.Base(c), "-") {
		return "", fmt.Errorf("%w: main file name must not start with '-'", ErrInvalid)
	}
	return c, nil
}

func validEngine(e Engine) bool {
	return e == EngineAuto || e == EngineTectonic || e == EngineLatexmk
}

func validCompiler(c string) bool {
	return c == "pdflatex" || c == "xelatex" || c == "lualatex"
}

func validBibcmd(b string) bool {
	return b == "auto" || b == "bibtex" || b == "biber" || b == "none"
}

func readMeta(root string) (meta, bool, error) {
	var m meta
	// A .begbeg or project.json that is a link was not written by the app; it is ignored and
	// replaced on the next write.
	if fi, err := os.Lstat(filepath.Join(root, paths.Reserved)); err == nil && !fi.IsDir() {
		return meta{}, false, nil
	}
	if fi, err := os.Lstat(metaPath(root)); err == nil && !fi.Mode().IsRegular() {
		return meta{}, false, nil
	}
	found, err := fsutil.ReadJSON(metaPath(root), &m)
	if err != nil {
		var syn *json.SyntaxError
		var typ *json.UnmarshalTypeError
		if errors.As(err, &syn) || errors.As(err, &typ) {
			// A corrupt project.json is replaced by defaults rather than hiding the project.
			return meta{Name: filepath.Base(root), Settings: DefaultSettings()}, true, nil
		}
		return meta{}, false, err
	}
	if !found {
		return meta{}, false, nil
	}
	if strings.TrimSpace(m.Name) == "" {
		m.Name = filepath.Base(root)
	}
	m.Settings = sanitizeSettings(m.Settings)
	return m, true, nil
}

func writeMeta(root string, m meta) error {
	if _, err := paths.MetaDir(root); err != nil {
		return err
	}
	return fsutil.WriteJSON(metaPath(root), m)
}

func summary(id, root string, m meta) Project {
	return Project{ID: id, Name: m.Name, Path: root, UpdatedAt: m.UpdatedAt, MainFile: m.MainFile}
}

func (s *store) registryPath() string { return filepath.Join(s.appDataDir, registryFile) }

func (s *store) readRegistry() ([]regEntry, error) {
	var list []regEntry
	if _, err := fsutil.ReadJSON(s.registryPath(), &list); err != nil {
		return nil, err
	}
	out := list[:0]
	for _, e := range list {
		if idRE.MatchString(e.ID) && filepath.IsAbs(e.Path) {
			out = append(out, e)
		}
	}
	return out, nil
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// rootLocked maps a project id to its folder. Caller holds s.mu.
func (s *store) rootLocked(id string) (string, error) {
	if !idRE.MatchString(id) {
		return "", fmt.Errorf("%w: invalid project id", ErrInvalid)
	}
	if r, ok := s.roots[id]; ok && isDir(r) {
		return r, nil
	}
	internal := filepath.Join(s.projectsDir, id)
	if _, err := os.Stat(metaPath(internal)); err == nil {
		s.roots[id] = internal
		return internal, nil
	}
	reg, err := s.readRegistry()
	if err != nil {
		return "", err
	}
	for _, e := range reg {
		if e.ID == id && isDir(e.Path) {
			s.roots[id] = e.Path
			return e.Path, nil
		}
	}
	return "", fmt.Errorf("%w: project %s", ErrNotFound, id)
}

func (s *store) Dir(id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rootLocked(id)
}

// loadLocked returns the project's metadata, creating it when the folder has none yet
// (a registered folder whose .begbeg was deleted). Caller holds s.mu.
func (s *store) loadLocked(id string) (string, meta, error) {
	root, err := s.rootLocked(id)
	if err != nil {
		return "", meta{}, err
	}
	m, found, err := readMeta(root)
	if err != nil {
		return "", meta{}, err
	}
	if !found || m.ID != id {
		if !found {
			m = newMeta(root, filepath.Base(root))
		}
		m.ID = id
		if err := writeMeta(root, m); err != nil {
			return "", meta{}, err
		}
	}
	return root, m, nil
}

func newMeta(root, name string) meta {
	now := time.Now().UTC()
	st := DefaultSettings()
	st.MainFile = detectMainFile(root)
	return meta{Name: name, CreatedAt: now, UpdatedAt: now, Settings: st}
}

func (s *store) List() ([]Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.projectsDir)
	if err != nil {
		return nil, err
	}
	out := []Project{}
	for _, e := range entries {
		if !e.IsDir() || !idRE.MatchString(e.Name()) {
			continue
		}
		root := filepath.Join(s.projectsDir, e.Name())
		m, found, err := readMeta(root)
		if err != nil || !found {
			continue
		}
		s.roots[e.Name()] = root
		out = append(out, summary(e.Name(), root, m))
	}
	reg, err := s.readRegistry()
	if err != nil {
		return nil, err
	}
	for _, e := range reg {
		if !isDir(e.Path) {
			continue // e.g. an unplugged drive; keep the entry for when it comes back
		}
		s.roots[e.ID] = e.Path
		_, m, err := s.loadLocked(e.ID)
		if err != nil {
			continue
		}
		out = append(out, summary(e.ID, e.Path, m))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}

func (s *store) Get(id string) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	root, m, err := s.loadLocked(id)
	if err != nil {
		return Project{}, err
	}
	return summary(id, root, m), nil
}

// update applies fn to the project's metadata and stores it with a fresh updatedAt.
func (s *store) update(id string, fn func(*meta) error) (string, meta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	root, m, err := s.loadLocked(id)
	if err != nil {
		return "", meta{}, err
	}
	if err := fn(&m); err != nil {
		return "", meta{}, err
	}
	m.UpdatedAt = time.Now().UTC()
	if err := writeMeta(root, m); err != nil {
		return "", meta{}, err
	}
	s.lastTouch[id] = time.Now()
	return root, m, nil
}

// touched bumps updatedAt after a file change, at most once per touchEvery.
func (s *store) touched(id string) {
	s.mu.Lock()
	last := s.lastTouch[id]
	s.mu.Unlock()
	if time.Since(last) < touchEvery {
		return
	}
	s.update(id, func(*meta) error { return nil })
}

func (s *store) Create(name, template string) (Project, error) {
	clean, err := validateName(name)
	if err != nil {
		return Project{}, err
	}
	if !slices.Contains(Templates, template) {
		return Project{}, fmt.Errorf("%w: unknown template %q", ErrInvalid, template)
	}
	id := newID()
	root := filepath.Join(s.projectsDir, id)
	if err := os.Mkdir(root, 0o755); err != nil {
		return Project{}, err
	}
	if err := copyTemplate(template, root); err != nil {
		os.RemoveAll(root)
		return Project{}, err
	}
	return s.initProject(id, root, clean)
}

func (s *store) initProject(id, root, name string) (Project, error) {
	m := newMeta(root, name)
	m.ID = id
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := writeMeta(root, m); err != nil {
		return Project{}, err
	}
	s.roots[id] = root
	return summary(id, root, m), nil
}

func (s *store) Rename(id, name string) (Project, error) {
	clean, err := validateName(name)
	if err != nil {
		return Project{}, err
	}
	root, m, err := s.update(id, func(m *meta) error {
		m.Name = clean
		return nil
	})
	if err != nil {
		return Project{}, err
	}
	return summary(id, root, m), nil
}

func (s *store) Duplicate(id string) (Project, error) {
	s.mu.Lock()
	src, m, err := s.loadLocked(id)
	s.mu.Unlock()
	if err != nil {
		return Project{}, err
	}
	newID := newID()
	root := filepath.Join(s.projectsDir, newID)
	if err := copyDir(src, root, func(rel string) bool { return strings.EqualFold(rel, paths.Reserved) }); err != nil {
		os.RemoveAll(root)
		return Project{}, err
	}
	name := m.Name + " (copy)"
	if r := []rune(name); len(r) > maxNameLen {
		name = string(r[:maxNameLen])
	}
	now := time.Now().UTC()
	cp := meta{ID: newID, Name: name, CreatedAt: now, UpdatedAt: now, Settings: m.Settings}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := writeMeta(root, cp); err != nil {
		os.RemoveAll(root)
		return Project{}, err
	}
	s.roots[newID] = root
	return summary(newID, root, cp), nil
}

func (s *store) Remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	root, err := s.rootLocked(id)
	if err != nil {
		return err
	}
	s.stopWatcher(id)
	if filepath.Dir(root) == s.projectsDir {
		dst := filepath.Join(s.appDataDir, trashDir, id+"-"+time.Now().UTC().Format("20060102T150405Z"))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.Rename(root, dst); err != nil {
			// Documents and app data can live on different volumes.
			if err := copyDir(root, dst, nil); err != nil {
				os.RemoveAll(dst)
				return err
			}
			if err := os.RemoveAll(root); err != nil {
				return err
			}
		}
	} else {
		reg, err := s.readRegistry()
		if err != nil {
			return err
		}
		reg = slices.DeleteFunc(reg, func(e regEntry) bool { return e.ID == id })
		if err := fsutil.WriteJSON(s.registryPath(), reg); err != nil {
			return err
		}
	}
	delete(s.roots, id)
	delete(s.lastTouch, id)
	return nil
}

func sameFile(a, b string) bool {
	if runtime.GOOS == "linux" {
		return a == b
	}
	return strings.EqualFold(a, b)
}

func (s *store) OpenFolder(dir string) (Project, error) {
	if !filepath.IsAbs(dir) {
		return Project{}, fmt.Errorf("%w: folder path must be absolute", ErrInvalid)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return Project{}, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	real, err = filepath.Abs(real)
	if err != nil {
		return Project{}, err
	}
	if !isDir(real) {
		return Project{}, fmt.Errorf("%w: not a folder", ErrInvalid)
	}
	home, _ := os.UserHomeDir()
	if filepath.Dir(real) == real || (home != "" && sameFile(real, filepath.Clean(home))) {
		return Project{}, fmt.Errorf("%w: choose a project folder, not the home or root folder", ErrInvalid)
	}
	if rel, err := filepath.Rel(s.projectsDir, real); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		first := strings.Split(rel, string(filepath.Separator))[0]
		if _, err := os.Stat(metaPath(filepath.Join(s.projectsDir, first))); err == nil && idRE.MatchString(first) {
			return s.Get(first)
		}
	}
	for _, d := range []string{s.projectsDir, s.appDataDir} {
		if rel, err := filepath.Rel(real, d); err == nil && !strings.HasPrefix(rel, "..") {
			return Project{}, fmt.Errorf("%w: folder contains the app's own data", ErrInvalid)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	reg, err := s.readRegistry()
	if err != nil {
		return Project{}, err
	}
	for _, e := range reg {
		if sameFile(e.Path, real) {
			s.roots[e.ID] = real
			_, m, err := s.loadLocked(e.ID)
			if err != nil {
				return Project{}, err
			}
			return summary(e.ID, real, m), nil
		}
	}
	m, found, err := readMeta(real)
	if err != nil {
		return Project{}, err
	}
	id := newID()
	if found {
		// Shell escape lets TeX run programs, and the engine settings pick which programs run;
		// none of them is inherited from a folder the app did not create.
		d := DefaultSettings()
		m.Engine, m.Compiler, m.Bibcmd, m.ShellEscape = d.Engine, d.Compiler, d.Bibcmd, d.ShellEscape
		m.UpdatedAt = time.Now().UTC()
	} else {
		m = newMeta(real, filepath.Base(real))
	}
	m.ID = id
	if err := writeMeta(real, m); err != nil {
		return Project{}, err
	}
	if err := fsutil.WriteJSON(s.registryPath(), append(reg, regEntry{ID: id, Path: real})); err != nil {
		return Project{}, err
	}
	s.roots[id] = real
	return summary(id, real, m), nil
}

func (s *store) Settings(id string) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, m, err := s.loadLocked(id)
	return m.Settings, err
}

func (s *store) PutSettings(id string, st Settings) (Settings, error) {
	main, err := cleanMainFile(st.MainFile)
	if err != nil {
		return Settings{}, fmt.Errorf("%w: mainFile: %v", ErrInvalid, err)
	}
	st.MainFile = main
	if st.FocusFile, err = paths.Clean(st.FocusFile, true); err != nil {
		return Settings{}, fmt.Errorf("%w: focusFile: %v", ErrInvalid, err)
	}
	if st.Engine == "" {
		st.Engine = EngineAuto
	}
	if st.Compiler == "" {
		st.Compiler = "pdflatex"
	}
	if st.Bibcmd == "" {
		st.Bibcmd = "auto"
	}
	switch {
	case !validEngine(st.Engine):
		return Settings{}, fmt.Errorf("%w: engine must be auto, tectonic or latexmk", ErrInvalid)
	case !validCompiler(st.Compiler):
		return Settings{}, fmt.Errorf("%w: compiler must be pdflatex, xelatex or lualatex", ErrInvalid)
	case !validBibcmd(st.Bibcmd):
		return Settings{}, fmt.Errorf("%w: bibcmd must be auto, bibtex, biber or none", ErrInvalid)
	}
	_, m, err := s.update(id, func(m *meta) error {
		m.Settings = st
		return nil
	})
	if err != nil {
		return Settings{}, err
	}
	s.onChange(id)
	return m.Settings, nil
}

var docclassRE = regexp.MustCompile(`(?m)^[^%\n]*\\documentclass`)

// detectMainFile picks the top-level .tex file that starts a document, preferring main.tex.
func detectMainFile(root string) string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return "main.tex"
	}
	var tex []string
	for _, e := range entries {
		if e.Type().IsRegular() && strings.EqualFold(filepath.Ext(e.Name()), ".tex") {
			if _, err := cleanMainFile(e.Name()); err == nil {
				tex = append(tex, e.Name())
			}
		}
	}
	sort.SliceStable(tex, func(i, j int) bool {
		return strings.EqualFold(tex[i], "main.tex") && !strings.EqualFold(tex[j], "main.tex")
	})
	for _, name := range tex {
		if startsDocument(filepath.Join(root, name)) {
			return name
		}
	}
	if len(tex) > 0 {
		return tex[0]
	}
	return "main.tex"
}

func startsDocument(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 32<<10)
	n, _ := f.Read(buf)
	return docclassRE.Match(bytes.TrimPrefix(buf[:n], []byte("\xef\xbb\xbf")))
}

// copyDir copies regular files and folders from src to dst. Symlinks are not followed or copied,
// so a link to somewhere outside the project never gets duplicated into it. skip receives
// slash-separated paths relative to src.
func copyDir(src, dst string, skip func(rel string) bool) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if rel == "." {
			return os.MkdirAll(target, 0o755)
		}
		if skip != nil && skip(filepath.ToSlash(rel)) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o755)
		case d.Type().IsRegular():
			return copyFile(p, target)
		}
		return nil
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, st.Mode().Perm()|0o600)
	if err != nil {
		return err
	}
	if _, err := out.ReadFrom(in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chtimes(dst, st.ModTime(), st.ModTime())
}
