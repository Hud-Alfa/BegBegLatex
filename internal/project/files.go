package project

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/fsutil"
	"github.com/begbeglatex/begbeglatex/internal/paths"
)

// MaxFileSize caps a single file read, written, uploaded or imported through the store.
const MaxFileSize = 200 << 20

// resolve maps a client path of project id to an absolute path.
func (s *store) resolve(id, rel string, allowRoot bool) (root, abs, clean string, err error) {
	root, err = s.Dir(id)
	if err != nil {
		return "", "", "", err
	}
	if allowRoot {
		abs, clean, err = paths.ResolveDir(root, rel)
	} else {
		abs, clean, err = paths.Resolve(root, rel)
	}
	return root, abs, clean, err
}

// markSelf records that the store is about to change rel (a file or a whole subtree), so the
// watcher does not report the store's own writes as external changes. Writers call it before
// and after the write: a slow write would otherwise outlast the window.
func (s *store) markSelf(id, rel string) {
	s.selfMu.Lock()
	defer s.selfMu.Unlock()
	now := time.Now()
	for k, t := range s.selfWrites {
		if now.Sub(t) > s.selfWindow {
			delete(s.selfWrites, k)
		}
	}
	s.selfWrites[id+"\x00"+rel] = now
}

// isSelf reports whether rel lies in something the store changed within the last selfWindow.
func (s *store) isSelf(id, rel string) bool {
	s.selfMu.Lock()
	defer s.selfMu.Unlock()
	now := time.Now()
	for k, t := range s.selfWrites {
		pid, p, _ := strings.Cut(k, "\x00")
		if pid == id && now.Sub(t) <= s.selfWindow && (rel == p || strings.HasPrefix(rel, p+"/")) {
			return true
		}
	}
	return false
}

func (s *store) changed(id string) {
	s.touched(id)
	s.onChange(id)
}

func (s *store) Tree(id string) ([]TreeEntry, error) {
	root, err := s.Dir(id)
	if err != nil {
		return nil, err
	}
	out := []TreeEntry{}
	err = walkProject(root, func(rel string, info fs.FileInfo) {
		e := TreeEntry{Path: rel, Type: "file", Size: info.Size(), Mtime: info.ModTime().UnixMilli()}
		if info.IsDir() {
			e.Type, e.Size = "dir", 0
		}
		out = append(out, e)
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// walkProject visits every visible file and folder below root with its slash-separated path.
// Hidden names (.begbeg, .git, temp files) are skipped with their subtrees. A symlink is
// reported with its target's info only when it stays inside the project, and linked folders
// are not descended into.
func walkProject(root string, fn func(rel string, info fs.FileInfo)) error {
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root {
				return err
			}
			return nil // vanished or unreadable entries are left out
		}
		if p == root {
			return nil
		}
		if paths.IsHidden(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if d.Type()&fs.ModeSymlink != 0 {
			abs, _, err := paths.Resolve(root, rel)
			if err != nil {
				return nil
			}
			if info, err := os.Stat(abs); err == nil && (info.Mode().IsRegular() || info.IsDir()) {
				fn(rel, info)
			}
			return nil
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		fn(rel, info)
		return nil
	})
}

func (s *store) ReadFile(id, rel string) ([]byte, error) {
	_, abs, _, err := s.resolve(id, rel, false)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a file", ErrInvalid, rel)
	}
	if st.Size() > MaxFileSize {
		return nil, fmt.Errorf("%w: %s is larger than %d MB", ErrInvalid, rel, MaxFileSize>>20)
	}
	return os.ReadFile(abs)
}

func (s *store) WriteFile(id, rel string, data []byte) error {
	if len(data) > MaxFileSize {
		return fmt.Errorf("%w: file is larger than %d MB", ErrInvalid, MaxFileSize>>20)
	}
	_, abs, clean, err := s.resolve(id, rel, false)
	if err != nil {
		return err
	}
	perm := fs.FileMode(0o644)
	if st, err := os.Stat(abs); err == nil {
		if st.IsDir() {
			return fmt.Errorf("%w: %s is a folder", ErrExists, clean)
		}
		perm = st.Mode().Perm()
	}
	s.markSelf(id, clean)
	if err := fsutil.WriteFileAtomic(abs, data, perm); err != nil {
		return err
	}
	s.markSelf(id, clean)
	s.changed(id)
	return nil
}

func (s *store) Mkdir(id, rel string) error {
	_, abs, clean, err := s.resolve(id, rel, false)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(abs); err == nil {
		return fmt.Errorf("%w: %s", ErrExists, clean)
	}
	s.markSelf(id, clean)
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return err
	}
	s.markSelf(id, clean)
	s.changed(id)
	return nil
}

func (s *store) Move(id, from, to string) error {
	_, src, cleanFrom, err := s.resolve(id, from, false)
	if err != nil {
		return err
	}
	_, dst, cleanTo, err := s.resolve(id, to, false)
	if err != nil {
		return err
	}
	if strings.HasPrefix(cleanTo, cleanFrom+"/") {
		return fmt.Errorf("%w: cannot move a folder into itself", ErrInvalid)
	}
	srcInfo, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrNotFound, cleanFrom)
	}
	if dstInfo, err := os.Lstat(dst); err == nil {
		// On case-insensitive filesystems "a.tex" -> "A.tex" finds the source itself.
		if !os.SameFile(srcInfo, dstInfo) {
			return fmt.Errorf("%w: %s", ErrExists, cleanTo)
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	s.markSelf(id, cleanFrom)
	s.markSelf(id, cleanTo)
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	s.markSelf(id, cleanFrom)
	s.markSelf(id, cleanTo)
	s.changed(id)
	return nil
}

func (s *store) Delete(id, rel string) error {
	_, abs, clean, err := s.resolve(id, rel, false)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(abs); err != nil {
		return fmt.Errorf("%w: %s", ErrNotFound, clean)
	}
	s.markSelf(id, clean)
	if err := os.RemoveAll(abs); err != nil {
		return err
	}
	s.markSelf(id, clean)
	s.changed(id)
	return nil
}

// uploadName keeps only the last segment of a browser-supplied file name; some browsers send
// the client-side path.
func uploadName(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	return name
}

func (s *store) Upload(id, dir, name string, r io.Reader) (string, error) {
	cleanDir, err := paths.Clean(dir, true)
	if err != nil {
		return "", err
	}
	base := uploadName(name)
	if base == "" {
		return "", fmt.Errorf("%w: missing file name", ErrInvalid)
	}
	rel := base
	if cleanDir != "" {
		rel = cleanDir + "/" + base
	}
	_, abs, clean, err := s.resolve(id, rel, false)
	if err != nil {
		return "", err
	}
	if st, err := os.Stat(abs); err == nil && st.IsDir() {
		return "", fmt.Errorf("%w: %s is a folder", ErrExists, clean)
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return "", err
	}
	s.markSelf(id, clean)
	if err := writeStream(abs, r, MaxFileSize); err != nil {
		return "", err
	}
	s.markSelf(id, clean)
	s.changed(id)
	return clean, nil
}

var errTooLarge = errors.New("file too large")

// writeStream copies at most limit bytes from r into path through a temp file and a rename.
func writeStream(path string, r io.Reader, limit int64) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), fsutil.TempPrefix+"*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(tmp)
		}
	}()
	n, err := io.Copy(f, io.LimitReader(r, limit+1))
	if err != nil {
		return err
	}
	if n > limit {
		return fmt.Errorf("%w: %w (over %d MB)", ErrInvalid, errTooLarge, limit>>20)
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Chmod(tmp, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
