// Package paths turns client-supplied project-relative paths into safe absolute paths and
// locates the app's storage directories.
package paths

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/begbeglatex/begbeglatex/internal/fsutil"
)

// Reserved is the per-project metadata folder. Clients can never address it.
const Reserved = ".begbeg"

// gitDir is reserved at any depth: writing .git/config or a hook would let a client run
// programs the next time git runs in the project.
const gitDir = ".git"

// isGitDir also catches "GIT~1", the 8.3 short name Windows may give ".git".
func isGitDir(seg string) bool {
	return strings.EqualFold(seg, gitDir) || strings.EqualFold(seg, "git~1")
}

var shortNameRE = regexp.MustCompile(`~[0-9]`)

// MaxLen caps the length of a client path.
const MaxLen = 1024

// ErrUnsafe is wrapped by every rejection from Clean and Resolve.
var ErrUnsafe = errors.New("unsafe path")

func reject(rel, why string) error {
	return fmt.Errorf("%w: %s: %q", ErrUnsafe, why, rel)
}

// Clean validates a client path and returns it as "a/b/c". Both / and \ separate segments on
// every OS. An empty result (the project root) is an error unless allowEmpty is set.
// It is also the zip-slip guard for archive entry names.
func Clean(rel string, allowEmpty bool) (string, error) {
	return clean(rel, allowEmpty, runtime.GOOS)
}

var windowsDevices = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true, "CONIN$": true, "CONOUT$": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

func clean(rel string, allowEmpty bool, goos string) (string, error) {
	if len(rel) > MaxLen {
		return "", reject(rel[:32]+"...", "path is too long")
	}
	if strings.ContainsRune(rel, 0) {
		return "", reject(rel, "path contains a NUL byte")
	}
	if strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, `\`) ||
		(len(rel) >= 2 && rel[1] == ':' && isLetter(rel[0])) {
		return "", reject(rel, "absolute paths are not allowed")
	}
	var segs []string
	for _, s := range strings.FieldsFunc(rel, func(r rune) bool { return r == '/' || r == '\\' }) {
		if s == "." {
			continue
		}
		if s == ".." {
			return "", reject(rel, "path leaves the project")
		}
		if goos == "windows" {
			// Windows strips trailing dots and spaces, so ".. " would act as "..";
			// ':' would address an alternate data stream.
			if strings.HasSuffix(s, ".") || strings.HasSuffix(s, " ") || strings.Contains(s, ":") {
				return "", reject(rel, "invalid file name")
			}
			base, _, _ := strings.Cut(s, ".")
			if windowsDevices[strings.ToUpper(strings.TrimRight(base, " "))] {
				return "", reject(rel, "reserved device name")
			}
			// An 8.3 short name ("BEGBEG~1") can address a reserved folder under another name.
			if shortNameRE.MatchString(s) {
				return "", reject(rel, "8.3 short names are not allowed")
			}
		}
		if isGitDir(s) {
			return "", reject(rel, "the .git folder is reserved")
		}
		segs = append(segs, s)
	}
	if len(segs) == 0 {
		if allowEmpty {
			return "", nil
		}
		return "", reject(rel, "path is empty")
	}
	// Case-insensitive because the default filesystems on macOS and Windows are.
	if strings.EqualFold(segs[0], Reserved) {
		return "", reject(rel, "the .begbeg folder is reserved")
	}
	return strings.Join(segs, "/"), nil
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// Resolve returns the absolute path of rel inside root and rel in clean form. The existing part
// of the path is resolved through symlinks, so a link pointing outside root or into .begbeg is
// rejected too. The target itself need not exist. rel must not be empty.
func Resolve(root, rel string) (abs, clean string, err error) {
	return resolve(root, rel, false)
}

// ResolveDir is Resolve that also accepts "" for the project root itself.
func ResolveDir(root, rel string) (abs, clean string, err error) {
	return resolve(root, rel, true)
}

func resolve(root, rel string, allowEmpty bool) (string, string, error) {
	norm, err := Clean(rel, allowEmpty)
	if err != nil {
		return "", "", err
	}
	abs := filepath.Join(root, filepath.FromSlash(norm))
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", err
	}
	real, err := evalExisting(abs, root)
	if err != nil {
		return "", "", err
	}
	inside, err := filepath.Rel(realRoot, real)
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) || filepath.IsAbs(inside) {
		return "", "", reject(rel, "path leaves the project")
	}
	segs := strings.Split(inside, string(filepath.Separator))
	if strings.EqualFold(segs[0], Reserved) {
		return "", "", reject(rel, "the .begbeg folder is reserved")
	}
	if slices.ContainsFunc(segs, isGitDir) {
		return "", "", reject(rel, "the .git folder is reserved")
	}
	return abs, norm, nil
}

// evalExisting resolves symlinks in the longest existing prefix of p and appends the rest.
func evalExisting(p, stopAt string) (string, error) {
	var rest []string
	for {
		real, err := filepath.EvalSymlinks(p)
		if err == nil {
			for i := len(rest) - 1; i >= 0; i-- {
				real = filepath.Join(real, rest[i])
			}
			return real, nil
		}
		if !errors.Is(err, os.ErrNotExist) && !isNotDir(err) {
			return "", err
		}
		parent := filepath.Dir(p)
		if parent == p || p == stopAt {
			return "", err
		}
		rest = append(rest, filepath.Base(p))
		p = parent
	}
}

// isNotDir covers a path running through a regular file ("a.tex/b"), which is not ENOENT on Unix.
func isNotDir(err error) bool { return errors.Is(err, syscall.ENOTDIR) }

// MetaDir returns root/.begbeg (or a folder below it), created as plain folders: a link
// planted there by whoever made the project folder is replaced, never followed.
func MetaDir(root string, sub ...string) (string, error) {
	return fsutil.RealDirs(root, append([]string{Reserved}, sub...)...)
}

// IsHidden reports whether a directory entry name is kept out of tree listings and exports.
func IsHidden(name string) bool {
	switch name {
	case ".DS_Store", "Thumbs.db":
		return true
	}
	if isGitDir(name) {
		return true
	}
	return strings.EqualFold(name, Reserved) || strings.HasPrefix(name, fsutil.TempPrefix)
}

// AppDataDir is where prefs, registered folders and the downloaded engine live:
// ~/Library/Application Support/BegBegLatex on macOS, %APPDATA%\BegBegLatex on Windows.
// BEGBEG_APPDATA overrides it (tests, portable setups).
func AppDataDir() (string, error) {
	if d := os.Getenv("BEGBEG_APPDATA"); d != "" {
		return d, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "BegBegLatex"), nil
}

// DocumentsProjectsDir is the default home of new projects: ~/Documents/BegBegLatex.
// BEGBEG_PROJECTS overrides it. A Documents folder redirected elsewhere on Windows
// (e.g. OneDrive) is not detected; that needs the shell API.
func DocumentsProjectsDir() (string, error) {
	if d := os.Getenv("BEGBEG_PROJECTS"); d != "" {
		return d, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Documents", "BegBegLatex"), nil
}
