package history

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/begbeglatex/begbeglatex/internal/fsutil"
	"github.com/begbeglatex/begbeglatex/internal/paths"
	"github.com/begbeglatex/begbeglatex/internal/project"
)

const (
	// MaxFileSize leaves bigger text files (data dumps, generated tables) out of snapshots.
	MaxFileSize = 5 << 20
	// AutoInterval is the minimum gap between two automatic snapshots.
	AutoInterval = 10 * time.Minute
	// MaxAuto is how many automatic snapshots are kept; labelled ones are never pruned.
	MaxAuto     = 200
	maxLabelLen = 200
	metaFile    = "meta.json"
	filesDir    = "files"
)

var textExts = map[string]bool{
	".tex": true, ".bib": true, ".sty": true, ".cls": true, ".bst": true, ".bbx": true, ".cbx": true,
	".lbx": true, ".dtx": true, ".ins": true, ".ltx": true, ".def": true, ".cfg": true, ".clo": true,
	".fd": true, ".tikz": true, ".pgf": true, ".txt": true, ".md": true, ".csv": true, ".tsv": true,
	".dat": true, ".json": true, ".yaml": true, ".yml": true, ".xml": true, ".lua": true, ".gp": true,
}

var idRE = regexp.MustCompile(`^[0-9]{8}T[0-9]{9}Z-[0-9a-f]{6}$`)

// ErrNotFound is wrapped when a snapshot id does not exist; it is project.ErrNotFound so the
// server maps it like the other stores.
var ErrNotFound = project.ErrNotFound

type store struct {
	projects project.Store
	mu       sync.Mutex
	now      func() time.Time
}

// NewStore keeps snapshots inside each project's .begbeg/history. The project store is held for
// symmetry with the other per-project stores; every method takes the project root.
func NewStore(projects project.Store) Store {
	return &store{projects: projects, now: time.Now}
}

// IsText reports whether a project file is included in snapshots.
func IsText(name string) bool {
	base := strings.ToLower(filepath.Base(name))
	return textExts[filepath.Ext(base)] || base == "latexmkrc" || base == ".latexmkrc"
}

// writeDir creates .begbeg/history as plain folders; a planted link is replaced, never followed.
func writeDir(projectDir string) (string, error) {
	return paths.MetaDir(projectDir, "history")
}

// readDir returns the history folder only when it and .begbeg are real folders, so reads
// never go through a link and never create anything.
func readDir(projectDir string) (string, bool) {
	dir := filepath.Join(projectDir, paths.Reserved)
	for _, p := range []string{dir, filepath.Join(dir, "history")} {
		if fi, err := os.Lstat(p); err != nil || !fi.IsDir() {
			return "", false
		}
	}
	return filepath.Join(dir, "history"), true
}

func (s *store) List(projectDir string) ([]Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.list(projectDir)
}

// list returns snapshots newest first.
func (s *store) list(projectDir string) ([]Snapshot, error) {
	hist, ok := readDir(projectDir)
	if !ok {
		return []Snapshot{}, nil
	}
	entries, err := os.ReadDir(hist)
	if errors.Is(err, fs.ErrNotExist) {
		return []Snapshot{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Snapshot{}
	for _, e := range entries {
		if !e.IsDir() || !idRE.MatchString(e.Name()) {
			continue
		}
		var snap Snapshot
		meta := filepath.Join(hist, e.Name(), metaFile)
		if _, ok := fsutil.RegularFile(meta); !ok {
			continue
		}
		found, err := fsutil.ReadJSON(meta, &snap)
		if err != nil || !found || snap.ID != e.Name() {
			continue // half-written or hand-edited snapshot
		}
		out = append(out, snap)
	}
	// Ids start with the UTC time, so they sort chronologically.
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

func (s *store) Create(projectDir, label string) (Snapshot, error) {
	label = strings.TrimSpace(label)
	if len([]rune(label)) > maxLabelLen || strings.ContainsFunc(label, func(r rune) bool { return r < 0x20 }) {
		return Snapshot{}, fmt.Errorf("%w: label must be at most %d printable characters", project.ErrInvalid, maxLabelLen)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	files, err := collect(projectDir)
	if err != nil {
		return Snapshot{}, err
	}
	return s.write(projectDir, label, false, files)
}

func (s *store) Auto(projectDir string) (Snapshot, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.list(projectDir)
	if err != nil {
		return Snapshot{}, false, err
	}
	now := s.now()
	for _, snap := range list {
		if !snap.Auto {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, snap.CreatedAt); err == nil && now.Sub(t) < AutoInterval {
			return Snapshot{}, false, nil
		}
		break
	}
	files, err := collect(projectDir)
	if err != nil {
		return Snapshot{}, false, err
	}
	if len(list) > 0 {
		last, err := readFiles(projectDir, list[0].ID)
		if err == nil && maps.Equal(last, files) {
			return Snapshot{}, false, nil
		}
	}
	snap, err := s.write(projectDir, "", true, files)
	if err != nil {
		return Snapshot{}, false, err
	}
	s.prune(projectDir, append([]Snapshot{snap}, list...))
	return snap, true, nil
}

// prune removes the oldest automatic snapshots beyond MaxAuto. list is newest first.
func (s *store) prune(projectDir string, list []Snapshot) {
	n := 0
	for _, snap := range list {
		if !snap.Auto {
			continue
		}
		if n++; n > MaxAuto {
			if hist, ok := readDir(projectDir); ok {
				os.RemoveAll(filepath.Join(hist, snap.ID))
			}
		}
	}
}

func (s *store) newID() string {
	var b [3]byte
	rand.Read(b[:])
	t := s.now().UTC()
	return t.Format("20060102T150405") + fmt.Sprintf("%03d", t.Nanosecond()/1e6) + "Z-" + hex.EncodeToString(b[:])
}

// write stores files as a new snapshot. The metadata goes last, so a crash leaves a folder
// that list ignores.
func (s *store) write(projectDir, label string, auto bool, files map[string]string) (Snapshot, error) {
	snap := Snapshot{ID: s.newID(), Label: label, CreatedAt: s.now().UTC().Format(time.RFC3339Nano), Auto: auto}
	hist, err := writeDir(projectDir)
	if err != nil {
		return Snapshot{}, err
	}
	dir := filepath.Join(hist, snap.ID)
	for rel, content := range files {
		if err := fsutil.WriteFileAtomic(filepath.Join(dir, filesDir, filepath.FromSlash(rel)), []byte(content), 0o644); err != nil {
			os.RemoveAll(dir)
			return Snapshot{}, err
		}
	}
	if err := fsutil.WriteJSON(filepath.Join(dir, metaFile), snap); err != nil {
		os.RemoveAll(dir)
		return Snapshot{}, err
	}
	return snap, nil
}

// collect reads the project's text files, skipping hidden folders, links, files over
// MaxFileSize and content that is not UTF-8.
func collect(projectDir string) (map[string]string, error) {
	files := map[string]string{}
	err := filepath.WalkDir(projectDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == projectDir {
				return err
			}
			return nil
		}
		if p == projectDir {
			return nil
		}
		if paths.IsHidden(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !IsText(d.Name()) {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > MaxFileSize {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil || !utf8.Valid(data) {
			return nil
		}
		rel, err := filepath.Rel(projectDir, p)
		if err != nil {
			return nil
		}
		files[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	return files, err
}

func (s *store) Files(projectDir, id string) (map[string]string, error) {
	if !idRE.MatchString(id) {
		return nil, fmt.Errorf("%w: snapshot %q", ErrNotFound, id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return readFiles(projectDir, id)
}

func readFiles(projectDir, id string) (map[string]string, error) {
	hist, ok := readDir(projectDir)
	if !ok {
		return nil, fmt.Errorf("%w: snapshot %q", ErrNotFound, id)
	}
	dir := filepath.Join(hist, id)
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("%w: snapshot %q", ErrNotFound, id)
	}
	if _, ok := fsutil.RegularFile(filepath.Join(dir, metaFile)); !ok {
		return nil, fmt.Errorf("%w: snapshot %q", ErrNotFound, id)
	}
	root := filepath.Join(dir, filesDir)
	files := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root && errors.Is(err, fs.ErrNotExist) {
				return filepath.SkipDir // snapshot of a project without text files
			}
			return err
		}
		if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), fsutil.TempPrefix) {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	return files, err
}

func (s *store) Restore(projectDir, id string) (RestoreResult, error) {
	if !idRE.MatchString(id) {
		return RestoreResult{}, fmt.Errorf("%w: snapshot %q", ErrNotFound, id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	files, err := readFiles(projectDir, id)
	if err != nil {
		return RestoreResult{}, err
	}
	current, err := collect(projectDir)
	if err != nil {
		return RestoreResult{}, err
	}
	backup, err := s.write(projectDir, "Before restore", false, current)
	if err != nil {
		return RestoreResult{}, err
	}
	res := RestoreResult{Restored: []string{}, BackupID: backup.ID}
	rels := make([]string, 0, len(files))
	for rel := range files {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	for _, rel := range rels {
		if current[rel] == files[rel] {
			if _, ok := current[rel]; ok {
				continue
			}
		}
		// Snapshot folders can be edited by hand, so their paths get the same checks as client paths.
		abs, clean, err := paths.Resolve(projectDir, rel)
		if err != nil {
			continue
		}
		if err := fsutil.WriteFileAtomic(abs, []byte(files[rel]), 0o644); err != nil {
			return res, err
		}
		res.Restored = append(res.Restored, clean)
	}
	return res, nil
}
