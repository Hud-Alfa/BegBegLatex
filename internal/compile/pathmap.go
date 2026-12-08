package compile

import (
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/begbeglatex/begbeglatex/internal/fsutil"
	"github.com/begbeglatex/begbeglatex/internal/paths"
)

// pathMapper turns file names from logs and SyncTeX into project-relative paths. Engines
// print names relative to the directory they ran in (the main file's directory) or absolute.
type pathMapper struct {
	baseDir string
	roots   []string // the project dir, and its symlink-resolved form if different
	exists  map[string]bool
}

func newPathMapper(projectDir, baseDir string) *pathMapper {
	pm := &pathMapper{baseDir: baseDir, roots: []string{filepath.Clean(projectDir)}, exists: map[string]bool{}}
	if real, err := filepath.EvalSymlinks(projectDir); err == nil && real != pm.roots[0] {
		pm.roots = append(pm.roots, real)
	}
	return pm
}

// rel returns the project-relative path (forward slashes) of name, or false when name lies
// outside the project, in .begbeg, or is the generated wrapper.
func (pm *pathMapper) rel(name string) (string, bool) {
	name = strings.Trim(name, `"`)
	if name == "" {
		return "", false
	}
	p := filepath.FromSlash(name)
	if !filepath.IsAbs(p) {
		p = filepath.Join(pm.baseDir, p)
	}
	p = filepath.Clean(p)
	for _, root := range pm.roots {
		r, ok := within(root, p)
		if !ok {
			continue
		}
		r = filepath.ToSlash(r)
		first, _, _ := strings.Cut(r, "/")
		if strings.EqualFold(first, paths.Reserved) || strings.HasPrefix(path.Base(r), fsutil.TempPrefix) {
			return "", false
		}
		return r, true
	}
	return "", false
}

// logFile maps a file name printed in a log. TeX often drops the .tex extension ("(chapters/one"),
// so it is added back when that file exists. Names outside the project are kept as printed.
func (pm *pathMapper) logFile(name string) string {
	if name == "" {
		return ""
	}
	r, ok := pm.rel(name)
	if !ok {
		if strings.Contains(name, fsutil.TempPrefix) {
			return ""
		}
		return strings.Trim(name, `"`)
	}
	if path.Ext(r) == "" && !pm.fileExists(r) && pm.fileExists(r+".tex") {
		return r + ".tex"
	}
	if !pm.fileExists(r) {
		// A package or class file that TeX found elsewhere, printed with a relative name.
		return path.Base(r)
	}
	return r
}

func within(root, p string) (string, bool) {
	r, err := filepath.Rel(root, p)
	if err == nil && r != "." && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) && !filepath.IsAbs(r) {
		return r, true
	}
	// Case-insensitive file systems (macOS, Windows) may report another spelling of the root.
	if runtime.GOOS != "linux" && len(p) > len(root)+1 && strings.EqualFold(p[:len(root)], root) && p[len(root)] == filepath.Separator {
		return p[len(root)+1:], true
	}
	return "", false
}

func (pm *pathMapper) fileExists(rel string) bool {
	if v, ok := pm.exists[rel]; ok {
		return v
	}
	fi, err := os.Stat(filepath.Join(pm.roots[0], filepath.FromSlash(rel)))
	v := err == nil && fi.Mode().IsRegular()
	pm.exists[rel] = v
	return v
}

func (pm *pathMapper) mapEntries(entries []LogEntry) []LogEntry {
	for i := range entries {
		entries[i].File = pm.logFile(entries[i].File)
	}
	return entries
}

// sameFile compares project-relative paths the way the file system does.
func sameFile(a, b string) bool {
	if runtime.GOOS == "linux" {
		return a == b
	}
	return strings.EqualFold(a, b)
}
