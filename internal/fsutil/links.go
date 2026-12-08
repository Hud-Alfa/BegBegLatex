package fsutil

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// CreateExclusive creates path for writing. It fails when anything, a dangling symlink
// included, is already there, so a planted link can never redirect the write.
func CreateExclusive(path string, perm fs.FileMode) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|oNoFollow, perm)
}

// isLink covers symlinks and, on Windows, junctions and other reparse points.
func isLink(fi fs.FileInfo) bool { return fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 }

// RealDir makes sure path is a directory of its own, creating it when missing. A link found
// there is removed and replaced by an empty directory, so a folder the app did not create
// cannot send writes elsewhere. The parent is trusted.
func RealDir(path string, perm fs.FileMode) error {
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	case isLink(fi):
		if err := os.Remove(path); err != nil {
			return err
		}
	case fi.IsDir():
		return nil
	default:
		return fmt.Errorf("%s exists and is not a folder", path)
	}
	if err := os.Mkdir(path, perm); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	// Someone may have raced the Mkdir; only a real directory is accepted.
	if fi, err = os.Lstat(path); err != nil {
		return err
	}
	if !fi.IsDir() || isLink(fi) {
		return fmt.Errorf("%s is not a plain folder", path)
	}
	return nil
}

// RealDirs applies RealDir to each level of root/segs... and returns the joined path.
func RealDirs(root string, segs ...string) (string, error) {
	p := root
	for _, s := range segs {
		p = filepath.Join(p, s)
		if err := RealDir(p, 0o755); err != nil {
			return "", err
		}
	}
	return p, nil
}

// RemoveLinks deletes every symlink below dir without following any of them.
func RemoveLinks(dir string) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == dir {
				return err
			}
			return nil
		}
		if p != dir && d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		return nil
	})
}

// RegularFile reports whether path is a regular file and not a link to one.
func RegularFile(path string) (fs.FileInfo, bool) {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return nil, false
	}
	return fi, true
}
