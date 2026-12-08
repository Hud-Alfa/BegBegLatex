package engine

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

// maxBinarySize bounds the extracted binary so a hostile archive cannot fill the disk.
const maxBinarySize = 256 << 20

var errNoBinary = errors.New("archive does not contain the tectonic binary")

// checkEntryName rejects names that would leave the extraction root if they were written out.
// Only one entry is ever written, to a fixed path, but an archive carrying such names is not
// the one we pinned and is refused as a whole.
func checkEntryName(name string) error {
	n := strings.ReplaceAll(name, `\`, "/")
	if n == "" || strings.HasPrefix(n, "/") || strings.ContainsRune(n, 0) ||
		(len(n) >= 2 && n[1] == ':') {
		return fmt.Errorf("unsafe archive entry %q", name)
	}
	for _, seg := range strings.Split(n, "/") {
		if seg == ".." {
			return fmt.Errorf("unsafe archive entry %q", name)
		}
	}
	return nil
}

// extractBinary copies the entry named binName (at the archive root) from the archive at src
// into dst. Every other entry is skipped.
func extractBinary(src string, isZip bool, binName, dst string) error {
	if isZip {
		return extractZip(src, binName, dst)
	}
	return extractTarGz(src, binName, dst)
}

func extractTarGz(src, binName, dst string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("read archive: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	found := false
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if errors.Is(err, tar.ErrInsecurePath) {
			return fmt.Errorf("unsafe archive entry %q", h.Name)
		}
		if err != nil {
			return fmt.Errorf("read archive: %w", err)
		}
		if err := checkEntryName(h.Name); err != nil {
			return err
		}
		if path.Clean(h.Name) != binName || found {
			continue
		}
		if h.Typeflag != tar.TypeReg {
			return fmt.Errorf("archive entry %q is not a regular file", h.Name)
		}
		if err := copyLimited(dst, tr, h.Size); err != nil {
			return err
		}
		found = true
	}
	if !found {
		return errNoBinary
	}
	return nil
}

func extractZip(src, binName, dst string) error {
	zr, err := zip.OpenReader(src)
	if errors.Is(err, zip.ErrInsecurePath) {
		return errors.New("unsafe archive entry")
	}
	if err != nil {
		return fmt.Errorf("read archive: %w", err)
	}
	defer zr.Close()
	var bin *zip.File
	for _, zf := range zr.File {
		if err := checkEntryName(zf.Name); err != nil {
			return err
		}
		if path.Clean(zf.Name) == binName && bin == nil {
			bin = zf
		}
	}
	if bin == nil {
		return errNoBinary
	}
	if !bin.Mode().IsRegular() {
		return fmt.Errorf("archive entry %q is not a regular file", bin.Name)
	}
	rc, err := bin.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	return copyLimited(dst, rc, int64(bin.UncompressedSize64))
}

func copyLimited(dst string, r io.Reader, size int64) error {
	if size < 0 || size > maxBinarySize {
		return fmt.Errorf("binary size %d is out of range", size)
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(r, maxBinarySize+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n != size {
		return fmt.Errorf("binary is %d bytes, archive header says %d", n, size)
	}
	return nil
}
