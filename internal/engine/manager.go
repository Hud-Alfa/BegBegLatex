package engine

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/events"
	"github.com/begbeglatex/begbeglatex/internal/fsutil"
)

// Engine event states, sent as events.Event{Type: events.TypeEngine}.
const (
	StateDownloading = "downloading"
	StateInstalling  = "installing"
	StateReady       = "ready"
	StateError       = "error"
)

// markerName records which archive the installed binary came from, so a pin change
// triggers a reinstall.
const markerName = "tectonic.json"

type marker struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

// stallTimeout aborts a download that receives nothing for this long.
const stallTimeout = 60 * time.Second

type manager struct {
	dir      string
	bus      *events.Bus
	platform string
	assets   map[string]asset
	client   *http.Client

	lookPath func(string) (string, error)
	glob     func(string) ([]string, error)

	mu       sync.Mutex
	inflight *download
}

type download struct {
	done      chan struct{}
	listeners []Progress
	path      string
	err       error
}

// NewManager returns a Manager that installs Tectonic into <appDataDir>/engine and reports
// download progress on bus.
func NewManager(appDataDir string, bus *events.Bus) Manager {
	return &manager{
		dir:      filepath.Join(appDataDir, "engine"),
		bus:      bus,
		platform: runtime.GOOS + "/" + runtime.GOARCH,
		assets:   tectonicAssets,
		client: &http.Client{Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout:   30 * time.Second,
			ResponseHeaderTimeout: 60 * time.Second,
		}},
		lookPath: exec.LookPath,
		glob:     filepath.Glob,
	}
}

func binaryName() string {
	if runtime.GOOS == "windows" {
		return "tectonic.exe"
	}
	return "tectonic"
}

func (m *manager) binPath() string { return filepath.Join(m.dir, binaryName()) }

// installed reports the managed binary if it exists and came from the pinned archive.
func (m *manager) installed() (string, bool) {
	a, ok := m.assets[m.platform]
	if !ok {
		return "", false
	}
	var mk marker
	if found, err := fsutil.ReadJSON(filepath.Join(m.dir, markerName), &mk); !found || err != nil {
		return "", false
	}
	if mk.Version != TectonicVersion || mk.SHA256 != a.SHA256 {
		return "", false
	}
	p := m.binPath()
	if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
		return "", false
	}
	return p, true
}

func (m *manager) Info(ctx context.Context) Info {
	var info Info
	if p, ok := m.installed(); ok {
		info.Tectonic = TectonicInfo{Installed: true, Version: TectonicVersion, Path: p}
	}
	if p, ok := m.LatexmkPath(); ok {
		info.Latexmk = LatexmkInfo{Found: true, Path: p}
	}
	return info
}

func (m *manager) EnsureTectonic(ctx context.Context, progress Progress) (string, error) {
	if p, ok := m.installed(); ok {
		return p, nil
	}
	m.mu.Lock()
	d := m.inflight
	if d == nil {
		d = &download{done: make(chan struct{})}
		m.inflight = d
		// The download outlives the caller's context: other callers may be waiting on it,
		// and a finished install is useful to the next compile anyway.
		go m.runDownload(d)
	}
	if progress != nil {
		d.listeners = append(d.listeners, progress)
	}
	m.mu.Unlock()

	select {
	case <-d.done:
		return d.path, d.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (m *manager) runDownload(d *download) {
	p, err := m.install(d)
	if err != nil {
		m.publish(StateError, nil, err.Error())
	} else {
		one := 1.0
		m.publish(StateReady, &one, "Tectonic "+TectonicVersion+" installed")
	}
	m.mu.Lock()
	m.inflight = nil
	d.path, d.err = p, err
	m.mu.Unlock()
	close(d.done)
}

func (m *manager) publish(state string, progress *float64, msg string) {
	if m.bus == nil {
		return
	}
	m.bus.Publish(events.Event{Type: events.TypeEngine, State: state, Progress: progress, Message: msg})
}

func (m *manager) report(d *download, received, total int64) {
	m.mu.Lock()
	ls := append([]Progress(nil), d.listeners...)
	m.mu.Unlock()
	for _, l := range ls {
		l(received, total)
	}
}

func (m *manager) install(d *download) (string, error) {
	a, ok := m.assets[m.platform]
	if !ok {
		return "", fmt.Errorf("no Tectonic build for %s", m.platform)
	}
	// Private: whoever can replace the binary runs code as the user on the next compile.
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(m.dir, 0o700); err != nil {
		return "", err
	}
	archive, err := m.fetch(d, a)
	if err != nil {
		return "", err
	}
	defer os.Remove(archive)

	m.publish(StateInstalling, nil, "Installing Tectonic "+TectonicVersion)
	tmpBin := tempName(m.dir)
	defer os.Remove(tmpBin)
	if err := extractBinary(archive, a.Zip, binaryName(), tmpBin); err != nil {
		return "", err
	}
	if err := os.Chmod(tmpBin, 0o755); err != nil {
		return "", err
	}
	// Remove the marker first so a crash between the two renames leaves "not installed"
	// rather than a marker vouching for the wrong binary.
	os.Remove(filepath.Join(m.dir, markerName))
	if err := os.Rename(tmpBin, m.binPath()); err != nil {
		return "", err
	}
	if err := fsutil.WriteJSON(filepath.Join(m.dir, markerName), marker{Version: TectonicVersion, SHA256: a.SHA256}); err != nil {
		return "", err
	}
	return m.binPath(), nil
}

func tempName(dir string) string {
	var b [6]byte
	rand.Read(b[:])
	return filepath.Join(dir, fsutil.TempPrefix+hex.EncodeToString(b[:]))
}

// fetch downloads the archive into the engine dir and verifies size and SHA-256.
func (m *manager) fetch(d *download, a asset) (_ string, err error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
	if err != nil {
		return "", err
	}
	m.publish(StateDownloading, new(float64), "Downloading Tectonic "+TectonicVersion)
	resp, err := m.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download tectonic: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download tectonic: HTTP %s", resp.Status)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != a.Size {
		return "", fmt.Errorf("download tectonic: size %d, expected %d", resp.ContentLength, a.Size)
	}

	path := tempName(m.dir)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(path)
		}
	}()

	stall := time.AfterFunc(stallTimeout, cancel)
	defer stall.Stop()
	h := sha256.New()
	var received int64
	lastPct := -1
	buf := make([]byte, 64<<10)
	// One byte past the expected size is enough to detect an oversized body.
	body := io.LimitReader(resp.Body, a.Size+1)
	for {
		n, rerr := body.Read(buf)
		if n > 0 {
			stall.Reset(stallTimeout)
			if _, err := f.Write(buf[:n]); err != nil {
				return "", err
			}
			h.Write(buf[:n])
			received += int64(n)
			m.report(d, received, a.Size)
			if pct := int(received * 100 / a.Size); pct != lastPct {
				lastPct = pct
				p := float64(received) / float64(a.Size)
				m.publish(StateDownloading, &p, "")
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			if ctx.Err() != nil {
				return "", errors.New("download tectonic: stalled")
			}
			return "", fmt.Errorf("download tectonic: %w", rerr)
		}
	}
	if received != a.Size {
		return "", fmt.Errorf("download tectonic: got %d bytes, expected %d", received, a.Size)
	}
	if sum := hex.EncodeToString(h.Sum(nil)); sum != a.SHA256 {
		return "", fmt.Errorf("download tectonic: SHA-256 mismatch (got %s)", sum)
	}
	return path, nil
}

// latexmkDirs are checked after PATH, newest TeX Live first. A macOS app started from the
// Finder gets a minimal PATH that leaves out all of them.
var latexmkDirs = []string{
	"/Library/TeX/texbin",
	"/usr/local/texlive/*/bin/*",
	"/opt/homebrew/bin",
	"/usr/local/bin",
}

func (m *manager) LatexmkPath() (string, bool) {
	name := "latexmk"
	if runtime.GOOS == "windows" {
		name = "latexmk.exe"
	}
	if p, err := m.lookPath(name); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			return abs, true
		}
	}
	if runtime.GOOS == "windows" {
		return "", false
	}
	for _, pattern := range latexmkDirs {
		dirs, err := m.glob(pattern)
		if err != nil {
			continue
		}
		sort.Sort(sort.Reverse(sort.StringSlice(dirs)))
		for _, d := range dirs {
			p := filepath.Join(d, name)
			if isExecutable(p) {
				return p, true
			}
		}
	}
	return "", false
}

func isExecutable(p string) bool {
	fi, err := os.Stat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	return runtime.GOOS == "windows" || fi.Mode().Perm()&0o111 != 0
}
