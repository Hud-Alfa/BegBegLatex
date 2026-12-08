package engine

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/events"
)

const fakeBinary = "#!/bin/sh\necho fake tectonic\n"

type tarEntry struct {
	name string
	body string
	typ  byte
}

func makeTarGz(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		h := &tar.Header{Name: e.name, Mode: 0o755, Size: int64(len(e.body)), Typeflag: typ}
		if typ == tar.TypeSymlink {
			h.Size, h.Linkname = 0, "/etc/passwd"
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			tw.Write([]byte(e.body))
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func makeZip(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	zw.Close()
	return buf.Bytes()
}

type fixture struct {
	m        *manager
	bus      *events.Bus
	requests atomic.Int32
	srv      *httptest.Server
}

// newFixture serves archive from a test server and pins the manager to it. gate, when not
// nil, holds every response until it is closed.
func newFixture(t *testing.T, archive []byte, isZip bool, gate chan struct{}) *fixture {
	t.Helper()
	f := &fixture{bus: &events.Bus{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		if gate != nil {
			<-gate
		}
		w.Write(archive)
	}))
	t.Cleanup(f.srv.Close)
	sum := sha256.Sum256(archive)
	f.m = NewManager(t.TempDir(), f.bus).(*manager)
	f.m.platform = "test/x"
	f.m.assets = map[string]asset{"test/x": {
		URL: f.srv.URL + "/tectonic.archive", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(archive)), Zip: isZip,
	}}
	return f
}

func TestEnsureTectonicInstallsVerifiedBinary(t *testing.T) {
	archive := makeTarGz(t, tarEntry{name: "README", body: "x"}, tarEntry{name: binaryName(), body: fakeBinary})
	f := newFixture(t, archive, false, nil)
	sub := f.bus.Subscribe()

	var lastReceived, lastTotal int64
	p, err := f.m.EnsureTectonic(context.Background(), func(r, total int64) { lastReceived, lastTotal = r, total })
	if err != nil {
		t.Fatal(err)
	}
	if p != filepath.Join(f.m.dir, binaryName()) {
		t.Fatalf("path %q", p)
	}
	got, err := os.ReadFile(p)
	if err != nil || string(got) != fakeBinary {
		t.Fatalf("binary content %q, %v", got, err)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o755 {
			t.Fatalf("mode %v", fi.Mode())
		}
		if fi, _ := os.Stat(f.m.dir); fi.Mode().Perm() != 0o700 {
			t.Fatalf("engine dir mode %v", fi.Mode())
		}
	}
	if lastReceived != int64(len(archive)) || lastTotal != int64(len(archive)) {
		t.Fatalf("progress %d/%d", lastReceived, lastTotal)
	}
	entries, _ := os.ReadDir(f.m.dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".~begbeg-") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}

	var states []string
	var sawProgress bool
	for len(sub) > 0 {
		e := <-sub
		if e.Type != events.TypeEngine {
			t.Fatalf("event type %q", e.Type)
		}
		states = append(states, e.State)
		if e.Progress != nil && *e.Progress > 0 && *e.Progress <= 1 {
			sawProgress = true
		}
	}
	if !sawProgress || states[0] != StateDownloading || states[len(states)-1] != StateReady {
		t.Fatalf("engine events %v", states)
	}

	// Installed: no second download, and Info reports it.
	if _, err := f.m.EnsureTectonic(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if n := f.requests.Load(); n != 1 {
		t.Fatalf("%d requests, want 1", n)
	}
	if info := f.m.Info(context.Background()); !info.Tectonic.Installed || info.Tectonic.Version != TectonicVersion {
		t.Fatalf("info %+v", info)
	}
}

func TestConcurrentEnsureSharesOneDownload(t *testing.T) {
	gate := make(chan struct{})
	f := newFixture(t, makeTarGz(t, tarEntry{name: binaryName(), body: fakeBinary}), false, gate)

	// A caller that gives up must not abort the download for the others.
	ctx, cancel := context.WithCancel(context.Background())
	quit := make(chan error, 1)
	go func() {
		_, err := f.m.EnsureTectonic(ctx, nil)
		quit <- err
	}()

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.m.EnsureTectonic(context.Background(), nil)
			errs <- err
		}()
	}
	waitFor(t, func() bool { return f.requests.Load() == 1 })
	cancel()
	if err := <-quit; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled caller got %v", err)
	}
	close(gate)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := f.requests.Load(); n != 1 {
		t.Fatalf("%d downloads, want 1", n)
	}
}

func TestEnsureTectonicFromZip(t *testing.T) {
	f := newFixture(t, makeZip(t, map[string]string{binaryName(): fakeBinary, "doc/x.txt": "y"}), true, nil)
	p, err := f.m.EnsureTectonic(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); string(got) != fakeBinary {
		t.Fatalf("content %q", got)
	}
}

func TestEnsureTectonicRejectsBadArchives(t *testing.T) {
	good := makeTarGz(t, tarEntry{name: binaryName(), body: fakeBinary})
	cases := []struct {
		name    string
		archive []byte
		isZip   bool
		tamper  func(a *asset)
		want    string
	}{
		{name: "hash mismatch", archive: good, tamper: func(a *asset) { a.SHA256 = strings.Repeat("0", 64) }, want: "SHA-256"},
		{name: "size mismatch", archive: good, tamper: func(a *asset) { a.Size++ }, want: "size"},
		{name: "path escape", archive: makeTarGz(t, tarEntry{name: "../evil", body: "x"}, tarEntry{name: binaryName(), body: fakeBinary}), want: "unsafe"},
		{name: "absolute path", archive: makeTarGz(t, tarEntry{name: "/etc/evil", body: "x"}), want: "unsafe"},
		{name: "binary is a symlink", archive: makeTarGz(t, tarEntry{name: binaryName(), typ: tar.TypeSymlink}), want: "regular file"},
		{name: "no binary", archive: makeTarGz(t, tarEntry{name: "README", body: "x"}), want: "does not contain"},
		{name: "zip escape", archive: makeZip(t, map[string]string{`..\evil`: "x", binaryName(): fakeBinary}), isZip: true, want: "unsafe"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, tc.archive, tc.isZip, nil)
			if tc.tamper != nil {
				a := f.m.assets["test/x"]
				tc.tamper(&a)
				f.m.assets["test/x"] = a
			}
			_, err := f.m.EnsureTectonic(context.Background(), nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err %v, want %q", err, tc.want)
			}
			if _, ok := f.m.installed(); ok {
				t.Fatal("reported installed after failure")
			}
			entries, _ := os.ReadDir(f.m.dir)
			if len(entries) != 0 {
				t.Fatalf("engine dir not clean: %v", entries)
			}
		})
	}
}

func TestEnsureTectonicHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	m := NewManager(t.TempDir(), nil).(*manager)
	m.platform = "test/x"
	m.assets = map[string]asset{"test/x": {URL: srv.URL, SHA256: "00", Size: 1}}
	if _, err := m.EnsureTectonic(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("err %v", err)
	}
}

func TestUnsupportedPlatform(t *testing.T) {
	m := NewManager(t.TempDir(), nil).(*manager)
	m.platform = "plan9/386"
	if _, err := m.EnsureTectonic(context.Background(), nil); err == nil {
		t.Fatal("expected an error")
	}
}

func TestPinnedAssetsCoverReleasePlatforms(t *testing.T) {
	for _, p := range []string{"darwin/arm64", "darwin/amd64", "windows/amd64", "linux/amd64"} {
		a, ok := tectonicAssets[p]
		if !ok || len(a.SHA256) != 64 || a.Size <= 0 || !strings.HasPrefix(a.URL, "https://github.com/tectonic-typesetting/tectonic/releases/download/") {
			t.Fatalf("%s: bad pin %+v", p, a)
		}
		if a.Zip != strings.HasSuffix(a.URL, ".zip") {
			t.Fatalf("%s: archive type does not match URL", p)
		}
	}
}

func TestLatexmkPathSearchesTeXDirs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("macOS/Linux directory search")
	}
	root := t.TempDir()
	older := filepath.Join(root, "texlive", "2023", "bin", "universal-darwin")
	newer := filepath.Join(root, "texlive", "2025", "bin", "universal-darwin")
	for _, d := range []string{older, newer} {
		os.MkdirAll(d, 0o755)
		os.WriteFile(filepath.Join(d, "latexmk"), []byte("#!/bin/sh\n"), 0o755)
	}
	m := NewManager(t.TempDir(), nil).(*manager)
	m.lookPath = func(string) (string, error) { return "", errors.New("not in PATH") }
	m.glob = func(pattern string) ([]string, error) {
		if pattern == "/usr/local/texlive/*/bin/*" {
			return filepath.Glob(filepath.Join(root, "texlive", "*", "bin", "*"))
		}
		return nil, nil
	}
	p, ok := m.LatexmkPath()
	if !ok || p != filepath.Join(newer, "latexmk") {
		t.Fatalf("got %q %v, want the newest TeX Live", p, ok)
	}

	m.glob = func(string) ([]string, error) { return nil, nil }
	if _, ok := m.LatexmkPath(); ok {
		t.Fatal("found latexmk where there is none")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
