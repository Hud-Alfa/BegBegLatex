package project

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/begbeglatex/begbeglatex/internal/paths"
)

// MaxImportTotal caps the uncompressed size of an imported archive.
const MaxImportTotal = 2 << 30

// MaxImportEntries caps the number of entries in an imported archive.
const MaxImportEntries = 50_000

func (s *store) Import(name string, r io.ReaderAt, size int64) (Project, error) {
	if strings.TrimSpace(name) == "" {
		name = "Imported project"
	}
	clean, err := validateName(name)
	if err != nil {
		return Project{}, err
	}
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return Project{}, fmt.Errorf("%w: not a zip archive: %v", ErrInvalid, err)
	}
	if len(zr.File) > MaxImportEntries {
		return Project{}, fmt.Errorf("%w: archive has more than %d entries", ErrInvalid, MaxImportEntries)
	}
	id := newID()
	root := filepath.Join(s.projectsDir, id)
	if err := os.Mkdir(root, 0o755); err != nil {
		return Project{}, err
	}
	skipped, err := extract(zr, root)
	if err != nil {
		os.RemoveAll(root)
		return Project{}, err
	}
	p, err := s.initProject(id, root, clean)
	if err != nil {
		os.RemoveAll(root)
		return Project{}, err
	}
	p.Skipped = skipped
	return p, nil
}

// commonTop returns the single folder every entry lives in ("repo-main/" in a GitHub
// download), or "" when there is none.
func commonTop(files []*zip.File) string {
	top := ""
	for _, f := range files {
		name := strings.ReplaceAll(f.Name, `\`, "/")
		if strings.HasPrefix(name, "__MACOSX/") {
			continue
		}
		first, _, found := strings.Cut(name, "/")
		if !found {
			return "" // a file at the root
		}
		if top == "" {
			top = first
		} else if top != first {
			return ""
		}
	}
	if top == "" {
		return ""
	}
	return top + "/"
}

// extract writes the archive into the empty folder root. Unsafe names, links, .git and
// .begbeg content, oversized files, duplicates and entries whose path runs through a file
// are skipped and reported; entries past the total size cap are skipped too.
func extract(zr *zip.Reader, root string) ([]string, error) {
	strip := commonTop(zr.File)
	var skipped []string
	var total int64
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, `\`, "/")
		if strings.HasPrefix(name, "__MACOSX/") || name == strip {
			continue
		}
		name = strings.TrimPrefix(name, strip)
		target, _, err := paths.Resolve(root, name)
		if err != nil {
			skipped = append(skipped, f.Name)
			continue
		}
		mode := f.Mode()
		switch {
		case mode.IsDir():
			if err := mkdirEntry(root, target); err == errSkip {
				skipped = append(skipped, f.Name)
			} else if err != nil {
				return nil, err
			}
			continue
		case !mode.IsRegular():
			skipped = append(skipped, f.Name)
			continue
		case f.UncompressedSize64 > MaxFileSize || total+int64(f.UncompressedSize64) > MaxImportTotal:
			skipped = append(skipped, f.Name)
			continue
		}
		n, err := extractFile(f, root, target)
		if err == errSkip {
			skipped = append(skipped, f.Name)
			continue
		}
		if err != nil {
			return nil, err
		}
		total += n
	}
	return skipped, nil
}

var errSkip = errors.New("skip entry")

// mkdirEntry creates dir below root, or reports errSkip when an earlier entry put a file
// where one of its folders goes ("a" as a file, then "a/b.tex").
func mkdirEntry(root, dir string) error {
	err := os.MkdirAll(dir, 0o755)
	if err == nil {
		return nil
	}
	for p := dir; p != root && len(p) > len(root); p = filepath.Dir(p) {
		if fi, lerr := os.Lstat(p); lerr == nil && !fi.IsDir() {
			return errSkip
		}
	}
	return err
}

func extractFile(f *zip.File, root, target string) (int64, error) {
	if err := mkdirEntry(root, filepath.Dir(target)); err != nil {
		return 0, err
	}
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if os.IsExist(err) {
			return 0, errSkip // duplicate or case-colliding entry
		}
		return 0, err
	}
	in, err := f.Open()
	if err != nil {
		out.Close()
		os.Remove(target)
		return 0, errSkip
	}
	defer in.Close()
	// The declared size can lie; never write more than it promised.
	n, err := io.Copy(out, io.LimitReader(in, int64(f.UncompressedSize64)+1))
	cerr := out.Close()
	if err != nil || n > int64(f.UncompressedSize64) {
		os.Remove(target)
		return 0, errSkip
	}
	if cerr != nil {
		return 0, cerr
	}
	if !f.Modified.IsZero() {
		os.Chtimes(target, f.Modified, f.Modified)
	}
	return n, nil
}

func (s *store) Export(id string, w io.Writer) error {
	root, err := s.Dir(id)
	if err != nil {
		return err
	}
	type item struct {
		rel  string
		info fs.FileInfo
	}
	var items []item
	if err := walkProject(root, func(rel string, info fs.FileInfo) {
		items = append(items, item{rel, info})
	}); err != nil {
		return err
	}
	zw := zip.NewWriter(w)
	for _, it := range items {
		hdr := &zip.FileHeader{Name: it.rel, Modified: it.info.ModTime(), Method: zip.Deflate}
		if it.info.IsDir() {
			hdr.Name += "/"
			hdr.Method = zip.Store
			hdr.SetMode(fs.ModeDir | 0o755)
			if _, err := zw.CreateHeader(hdr); err != nil {
				return err
			}
			continue
		}
		hdr.SetMode(0o644)
		fw, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		abs, _, err := paths.Resolve(root, it.rel)
		if err != nil {
			continue
		}
		f, err := os.Open(abs)
		if err != nil {
			continue // removed while exporting
		}
		_, err = io.Copy(fw, f)
		f.Close()
		if err != nil {
			return err
		}
	}
	return zw.Close()
}
