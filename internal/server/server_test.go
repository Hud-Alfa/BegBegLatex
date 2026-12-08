package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/compile"
	"github.com/begbeglatex/begbeglatex/internal/engine"
	"github.com/begbeglatex/begbeglatex/internal/events"
	"github.com/begbeglatex/begbeglatex/internal/git"
	"github.com/begbeglatex/begbeglatex/internal/project"
)

const (
	testToken = "test-token-0123456789abcdef"
	testHost  = "127.0.0.1:8090"
)

// Fakes embed the interface so unexercised methods panic instead of silently passing.

type fakeStore struct {
	project.Store
	mu      sync.Mutex
	dir     string
	files   map[string][]byte
	watches int
}

func (f *fakeStore) Get(id string) (project.Project, error) {
	if id != "p1" {
		return project.Project{}, fmt.Errorf("project %q: %w", id, project.ErrNotFound)
	}
	return project.Project{ID: "p1", Name: "Paper", MainFile: "main.tex"}, nil
}

func (f *fakeStore) Dir(id string) (string, error) {
	if _, err := f.Get(id); err != nil {
		return "", err
	}
	return f.dir, nil
}

func (f *fakeStore) ReadFile(id, rel string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.files[rel]
	if !ok {
		return nil, fmt.Errorf("%s: %w", rel, project.ErrNotFound)
	}
	return b, nil
}

func (f *fakeStore) WriteFile(id, rel string, data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[rel] = data
	return nil
}

func (f *fakeStore) Upload(id, dir, name string, r io.Reader) (string, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	return name, f.WriteFile(id, name, b)
}

func (f *fakeStore) Watch(id string) error {
	if _, err := f.Get(id); err != nil {
		return err
	}
	f.mu.Lock()
	f.watches++
	f.mu.Unlock()
	return nil
}

func (f *fakeStore) Unwatch(string) {
	f.mu.Lock()
	f.watches--
	f.mu.Unlock()
}

type fakeScheduler struct {
	compile.Scheduler
	mu       sync.Mutex
	notified int
	full     []bool
	pdf      string
	status   compile.Status
}

func (f *fakeScheduler) Status(string) compile.Status { return f.status }

func (f *fakeScheduler) Notify(string) {
	f.mu.Lock()
	f.notified++
	f.mu.Unlock()
}

func (f *fakeScheduler) CompileNow(_ string, full bool) {
	f.mu.Lock()
	f.full = append(f.full, full)
	f.mu.Unlock()
}

func (f *fakeScheduler) LastPDF(string) (string, string, bool) { return f.pdf, "b7", f.pdf != "" }

// BuildPDF keeps b6 and b7, like the real scheduler keeps the current and the previous build.
func (f *fakeScheduler) BuildPDF(_, build string) (string, bool) {
	return f.pdf, f.pdf != "" && (build == "b6" || build == "b7")
}

func (f *fakeScheduler) LastResult(string) (compile.Result, bool) {
	return compile.Result{Log: "raw log", Entries: []compile.LogEntry{{Level: "error", File: "main.tex", Line: 3, Message: "Undefined control sequence"}}}, true
}

func (f *fakeScheduler) Forward(_, file string, line, col int) (compile.SyncBox, error) {
	return compile.SyncBox{Page: 1, X: 72, Y: 100, W: 300, H: 12}, nil
}

type fakeEngine struct{ engine.Manager }

func (fakeEngine) Info(context.Context) engine.Info {
	return engine.Info{Tectonic: engine.TectonicInfo{Installed: true, Version: "0.17.0"}}
}

type fakeGit struct{ git.Client }

func (fakeGit) Available() bool { return true }

func (fakeGit) Status(context.Context, string) (git.Status, error) {
	return git.Status{IsRepo: true, Branch: "main", Remote: "https://example.com/r.git", Files: []git.FileStatus{
		{Path: "main.tex", Index: " ", Worktree: "M"},
		{Path: "new.tex", Index: "?", Worktree: "?", Status: "??"},
	}}, nil
}

func (fakeGit) Log(_ context.Context, _ string, limit int) ([]git.Commit, error) {
	return []git.Commit{{Hash: "abc123", Subject: "first", Author: "Ada", Date: "2026-12-08T10:00:00Z"}}, nil
}

type env struct {
	srv   *Server
	store *fakeStore
	sched *fakeScheduler
	bus   *events.Bus
	quit  chan struct{}
}

func newEnv(t *testing.T, ui fstest.MapFS) *env {
	t.Helper()
	dir := t.TempDir()
	p, _ := LoadPrefs(filepath.Join(dir, "prefs.json"))
	e := &env{
		store: &fakeStore{dir: dir, files: map[string][]byte{"main.tex": []byte(`\documentclass{article}`)}},
		sched: &fakeScheduler{},
		bus:   &events.Bus{},
		quit:  make(chan struct{}),
	}
	if ui == nil {
		ui = fstest.MapFS{"index.html": {Data: []byte("<!doctype html><title>app</title>")}}
	}
	e.srv = New(Deps{
		Version: "test", Token: testToken, Port: 8090,
		Projects: e.store, Scheduler: e.sched, Engine: fakeEngine{}, Git: fakeGit{},
		Prefs: p, Bus: e.bus, UI: ui, TempDir: dir,
		OnQuit: func() { close(e.quit) },
	})
	return e
}

func (e *env) do(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(w, r)
	return w
}

func apiReq(method, target string, body io.Reader) *http.Request {
	r := httptest.NewRequest(method, target, body)
	r.Host = testHost
	r.Header.Set(TokenHeader, testToken)
	return r
}

func errCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct{ Code, Message string }
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Code == "" || body.Message == "" {
		t.Fatalf("error body = %q, want {code,message}", w.Body.String())
	}
	return body.Code
}

func TestAuth(t *testing.T) {
	e := newEnv(t, nil)

	r := apiReq("GET", "/api/projects/p1/tree", nil)
	r.Header.Del(TokenHeader)
	if w := e.do(r); w.Code != http.StatusUnauthorized || errCode(t, w) != "unauthorized" {
		t.Fatalf("no token: status %d", w.Code)
	}

	r = apiReq("GET", "/api/info", nil)
	r.Header.Set(TokenHeader, testToken+"x")
	if w := e.do(r); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: status %d", w.Code)
	}

	if w := e.do(apiReq("GET", "/api/info", nil)); w.Code != http.StatusOK {
		t.Fatalf("header token: status %d %s", w.Code, w.Body)
	}
}

// sessionReq is POST /api/session as the UI sends it: no token header.
func sessionReq(nonce string) *http.Request {
	r := apiReq("POST", "/api/session", strings.NewReader(`{"nonce":"`+nonce+`"}`))
	r.Header.Del(TokenHeader)
	return r
}

func (e *env) fakeClock() *time.Time {
	now := time.Unix(1_800_000_000, 0)
	e.srv.now = func() time.Time { return now }
	return &now
}

func TestSessionNonceIsSingleUse(t *testing.T) {
	e := newEnv(t, nil)
	n, err := e.srv.NewLaunchNonce()
	if err != nil || len(n) != 32 {
		t.Fatalf("nonce %q, %v", n, err)
	}
	w := e.do(sessionReq(n))
	var body struct{ Token string }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Token != testToken {
		t.Fatalf("session: %d %s", w.Code, w.Body)
	}
	if w := e.do(sessionReq(n)); w.Code != http.StatusUnauthorized || errCode(t, w) != "unauthorized" {
		t.Fatalf("reused nonce: %d", w.Code)
	}
	for _, bad := range []string{"", "0123456789abcdef0123456789abcdef"} {
		if w := e.do(sessionReq(bad)); w.Code != http.StatusUnauthorized {
			t.Errorf("nonce %q: %d", bad, w.Code)
		}
	}
}

func TestSessionNonceExpires(t *testing.T) {
	e := newEnv(t, nil)
	now := e.fakeClock()
	fresh, _ := e.srv.NewLaunchNonce()
	stale, _ := e.srv.NewLaunchNonce()
	*now = now.Add(nonceTTL - time.Second)
	if w := e.do(sessionReq(fresh)); w.Code != http.StatusOK {
		t.Fatalf("nonce within TTL: %d", w.Code)
	}
	*now = now.Add(2 * time.Second)
	if w := e.do(sessionReq(stale)); w.Code != http.StatusUnauthorized {
		t.Fatalf("expired nonce: %d", w.Code)
	}
}

func TestSessionRateLimited(t *testing.T) {
	e := newEnv(t, nil)
	now := e.fakeClock()
	// Malformed nonces are refused without counting against the limit.
	for range 3 * sessionPerMin {
		if w := e.do(sessionReq("guess")); w.Code != http.StatusUnauthorized {
			t.Fatalf("malformed nonce: %d", w.Code)
		}
	}
	for i := range sessionPerMin {
		if w := e.do(sessionReq("0123456789abcdef0123456789abcdef")); w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	// A valid nonce does not get through the limit either.
	n, _ := e.srv.NewLaunchNonce()
	w := e.do(sessionReq(n))
	if w.Code != http.StatusTooManyRequests || errCode(t, w) != "rate_limited" || w.Header().Get("Retry-After") == "" {
		t.Fatalf("over the limit: %d %q", w.Code, w.Header())
	}
	// The refused attempt never read the nonce, so it still works once the bucket refills.
	*now = now.Add(time.Minute / sessionPerMin)
	if w := e.do(sessionReq(n)); w.Code != http.StatusOK {
		t.Fatalf("after refill: %d", w.Code)
	}
}

// Redeeming real launch links must not use up the attempts a later failed guess is charged.
func TestSessionSuccessNotCharged(t *testing.T) {
	e := newEnv(t, nil)
	e.fakeClock()
	for i := range 2 * sessionPerMin {
		n, _ := e.srv.NewLaunchNonce()
		if w := e.do(sessionReq(n)); w.Code != http.StatusOK {
			t.Fatalf("redeem %d: %d", i, w.Code)
		}
	}
	for i := range sessionPerMin {
		if w := e.do(sessionReq("0123456789abcdef0123456789abcdef")); w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	if w := e.do(sessionReq("0123456789abcdef0123456789abcdef")); w.Code != http.StatusTooManyRequests {
		t.Fatalf("over the limit: %d", w.Code)
	}
}

func TestHeaderOnlyAuth(t *testing.T) {
	e := newEnv(t, nil)
	for _, name := range []string{"t", "begbeg_t_8090"} {
		r := apiReq("GET", "/api/info", nil)
		r.Header.Del(TokenHeader)
		r.AddCookie(&http.Cookie{Name: name, Value: testToken})
		if w := e.do(r); w.Code != http.StatusUnauthorized {
			t.Errorf("cookie %s: status %d", name, w.Code)
		}
	}
	// The old token URL is just the UI now: no cookie, no redirect.
	r := httptest.NewRequest("GET", "/?t="+testToken, nil)
	r.Host = testHost
	if w := e.do(r); w.Code != http.StatusOK || len(w.Result().Cookies()) != 0 {
		t.Fatalf("token URL: %d cookies %v", w.Code, w.Result().Cookies())
	}
}

func TestLaunchNonceRequiresToken(t *testing.T) {
	e := newEnv(t, nil)
	r := apiReq("POST", "/api/launch-nonce", nil)
	r.Header.Del(TokenHeader)
	if w := e.do(r); w.Code != http.StatusUnauthorized {
		t.Fatalf("without token: %d", w.Code)
	}
	w := e.do(apiReq("POST", "/api/launch-nonce", nil))
	var body struct{ Nonce string }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Nonce == "" {
		t.Fatalf("launch-nonce: %d %s", w.Code, w.Body)
	}
	if w := e.do(sessionReq(body.Nonce)); w.Code != http.StatusOK {
		t.Fatalf("minted nonce refused: %d", w.Code)
	}
}

func TestLaunchURLCarriesOnlyNonce(t *testing.T) {
	if got := LaunchURL(5000, "abc"); got != "http://127.0.0.1:5000/#n=abc" {
		t.Fatalf("LaunchURL = %q", got)
	}
}

func TestHostCheck(t *testing.T) {
	e := newEnv(t, nil)
	for _, host := range []string{"evil.example:8090", "127.0.0.1:9999", "localhost"} {
		r := apiReq("GET", "/api/info", nil)
		r.Host = host
		if w := e.do(r); w.Code != http.StatusForbidden {
			t.Errorf("Host %q: status %d", host, w.Code)
		}
		ui := httptest.NewRequest("GET", "/", nil)
		ui.Host = host
		if w := e.do(ui); w.Code != http.StatusForbidden {
			t.Errorf("UI Host %q: status %d", host, w.Code)
		}
	}
	r := apiReq("GET", "/api/info", nil)
	r.Host = "localhost:8090"
	if w := e.do(r); w.Code != http.StatusOK {
		t.Errorf("localhost: status %d", w.Code)
	}
}

func TestOriginCheck(t *testing.T) {
	e := newEnv(t, nil)
	cases := []struct {
		name, origin, site string
		want               int
	}{
		{"foreign origin", "http://evil.example", "", http.StatusForbidden},
		{"other local port", "http://127.0.0.1:3000", "", http.StatusForbidden},
		{"cross-site fetch", "", "cross-site", http.StatusForbidden},
		{"same-site fetch", "", "same-site", http.StatusForbidden},
		{"same origin", "http://127.0.0.1:8090", "same-origin", http.StatusAccepted},
		{"no origin", "", "", http.StatusAccepted},
	}
	for _, c := range cases {
		r := apiReq("POST", "/api/projects/p1/compile", strings.NewReader(`{"full":true}`))
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		if c.site != "" {
			r.Header.Set("Sec-Fetch-Site", c.site)
		}
		if w := e.do(r); w.Code != c.want {
			t.Errorf("%s: status %d, want %d", c.name, w.Code, c.want)
		}
	}
	if len(e.sched.full) != 2 || !e.sched.full[0] {
		t.Errorf("CompileNow calls = %v", e.sched.full)
	}
}

func TestTraversalRejected(t *testing.T) {
	e := newEnv(t, nil)
	for _, p := range []string{"../etc/passwd", "a/../../x", "/etc/passwd", ".begbeg/project.json", `..\x`, ""} {
		w := e.do(apiReq("GET", "/api/projects/p1/file?path="+urlEscape(p), nil))
		if w.Code != http.StatusBadRequest {
			t.Errorf("read %q: status %d", p, w.Code)
		}
		w = e.do(apiReq("PUT", "/api/projects/p1/file?path="+urlEscape(p), strings.NewReader("x")))
		if w.Code != http.StatusBadRequest {
			t.Errorf("write %q: status %d", p, w.Code)
		}
	}
	w := e.do(apiReq("POST", "/api/projects/p1/upload?dir=..", strings.NewReader("")))
	if w.Code != http.StatusBadRequest {
		t.Errorf("upload dir: status %d", w.Code)
	}
	w = e.do(apiReq("GET", "/api/projects/p1/synctex/forward?file=../a.tex&line=1", nil))
	if w.Code != http.StatusBadRequest {
		t.Errorf("synctex file: status %d", w.Code)
	}
	if e.sched.notified != 0 {
		t.Errorf("scheduler notified %d times", e.sched.notified)
	}
}

func urlEscape(s string) string {
	return strings.NewReplacer("%", "%25", "\\", "%5C", "&", "%26", "#", "%23", " ", "%20").Replace(s)
}

func TestFileRoundTrip(t *testing.T) {
	e := newEnv(t, nil)
	w := e.do(apiReq("PUT", "/api/projects/p1/file?path=sec/intro.tex", strings.NewReader("hello")))
	if w.Code != http.StatusNoContent || e.sched.notified != 1 {
		t.Fatalf("put: status %d notified %d", w.Code, e.sched.notified)
	}
	w = e.do(apiReq("GET", "/api/projects/p1/file?path=sec/intro.tex", nil))
	if w.Code != http.StatusOK || w.Body.String() != "hello" || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("get: %d %q %q", w.Code, w.Body, w.Header().Get("Content-Type"))
	}
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("API headers = %v", w.Header())
	}
	if w := e.do(apiReq("GET", "/api/projects/nope/file?path=a.tex", nil)); w.Code != http.StatusNotFound || errCode(t, w) != "not_found" {
		t.Errorf("unknown project: status %d", w.Code)
	}
}

func TestSizeLimits(t *testing.T) {
	e := newEnv(t, nil)
	big := `{"theme":"` + strings.Repeat("a", maxJSON) + `"}`
	if w := e.do(apiReq("PUT", "/api/prefs", strings.NewReader(big))); w.Code != http.StatusRequestEntityTooLarge || errCode(t, w) != "too_large" {
		t.Errorf("prefs: status %d", w.Code)
	}
	body := io.LimitReader(zeroReader{}, maxFilePut+1)
	if w := e.do(apiReq("PUT", "/api/projects/p1/file?path=big.bin", body)); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("file: status %d", w.Code)
	}
	if _, ok := e.store.files["big.bin"]; ok {
		t.Error("oversized file was stored")
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestUpload(t *testing.T) {
	e := newEnv(t, nil)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "fig.png")
	fw.Write([]byte("png"))
	mw.Close()
	r := apiReq("POST", "/api/projects/p1/upload", &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	w := e.do(r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "fig.png") || e.sched.notified != 1 {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
}

func TestSSEDeliversEvents(t *testing.T) {
	e := newEnv(t, nil)
	var counts []int
	var mu sync.Mutex
	e.srv.d.OnClients = func(n int) { mu.Lock(); counts = append(counts, n); mu.Unlock() }
	ts := httptest.NewServer(e.srv.Handler())
	defer ts.Close()

	req, _ := http.NewRequest("GET", ts.URL+"/api/events", nil)
	req.Host = testHost
	req.Header.Set(TokenHeader, testToken)
	ctx, cancel := context.WithCancel(context.Background())
	resp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	waitFor(t, func() bool { return e.srv.Clients() == 1 })

	e.bus.Publish(events.Event{Type: events.TypeCompile, ProjectID: "p1", State: events.StateDone, BuildID: "b1", DurationMs: 42, Counts: &events.Counts{Errors: 1}})
	sc := bufio.NewScanner(resp.Body)
	var got events.Event
	for sc.Scan() {
		if data, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
			if err := json.Unmarshal([]byte(data), &got); err != nil {
				t.Fatal(err)
			}
			if got.Type == "hello" {
				continue
			}
			break
		}
	}
	if got.Type != "compile" || got.BuildID != "b1" || got.DurationMs != 42 || got.Counts == nil || got.Counts.Errors != 1 {
		t.Fatalf("event = %+v", got)
	}

	cancel()
	resp.Body.Close()
	waitFor(t, func() bool { return e.srv.Clients() == 0 })
	mu.Lock()
	defer mu.Unlock()
	if len(counts) != 2 || counts[0] != 1 || counts[1] != 0 {
		t.Errorf("client counts = %v", counts)
	}
}

func TestSSEEndsOnCloseStreams(t *testing.T) {
	e := newEnv(t, nil)
	ts := httptest.NewServer(e.srv.Handler())
	defer ts.Close()
	req, _ := http.NewRequest("GET", ts.URL+"/api/events", nil)
	req.Host = testHost
	req.Header.Set(TokenHeader, testToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	waitFor(t, func() bool { return e.srv.Clients() == 1 })
	e.srv.CloseStreams()
	done := make(chan struct{})
	go func() { io.Copy(io.Discard, resp.Body); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stream still open after CloseStreams")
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

func TestStaticUI(t *testing.T) {
	e := newEnv(t, nil)
	r := httptest.NewRequest("GET", "/", nil)
	r.Host = testHost
	w := e.do(r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<title>app</title>") {
		t.Fatalf("index: %d %q", w.Code, w.Body)
	}
	if got := w.Header().Get("Content-Security-Policy"); got != uiCSP {
		t.Errorf("CSP = %q", got)
	}
	for _, h := range []string{"X-Content-Type-Options", "Referrer-Policy"} {
		if w.Header().Get(h) == "" {
			t.Errorf("missing %s", h)
		}
	}

	post := httptest.NewRequest("POST", "/", nil)
	post.Host = testHost
	if w := e.do(post); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /: status %d", w.Code)
	}

	empty := newEnv(t, fstest.MapFS{})
	r = httptest.NewRequest("GET", "/", nil)
	r.Host = testHost
	w = empty.do(r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "npm run build") {
		t.Errorf("unbuilt UI: %d %q", w.Code, w.Body)
	}
}

func TestQuit(t *testing.T) {
	e := newEnv(t, nil)
	if w := e.do(apiReq("POST", "/api/quit", nil)); w.Code != http.StatusNoContent {
		t.Fatalf("status %d", w.Code)
	}
	select {
	case <-e.quit:
	case <-time.After(5 * time.Second):
		t.Fatal("OnQuit not called")
	}
	// A second quit must not call OnQuit again (it would close a closed channel).
	e.do(apiReq("POST", "/api/quit", nil))
}

func TestWatchIsCounted(t *testing.T) {
	e := newEnv(t, nil)
	for range 2 {
		if w := e.do(apiReq("POST", "/api/projects/p1/watch", nil)); w.Code != http.StatusNoContent {
			t.Fatalf("watch: %d %s", w.Code, w.Body)
		}
	}
	for range 3 {
		e.do(apiReq("POST", "/api/projects/p1/unwatch", nil))
	}
	if e.store.watches != 0 {
		t.Errorf("watches = %d, want 0", e.store.watches)
	}
	if w := e.do(apiReq("POST", "/api/projects/nope/watch", nil)); w.Code != http.StatusNotFound {
		t.Errorf("unknown project: %d", w.Code)
	}
}

func TestShapes(t *testing.T) {
	e := newEnv(t, nil)

	var st struct {
		IsRepo bool
		Branch string
		Remote string
		Files  []struct{ Path, Status string }
	}
	decode(t, e.do(apiReq("GET", "/api/projects/p1/git/status", nil)), &st)
	if !st.IsRepo || st.Branch != "main" || len(st.Files) != 2 || st.Files[0].Status != "M" || st.Files[1].Status != "??" {
		t.Errorf("git status = %+v", st)
	}

	var log []map[string]string
	decode(t, e.do(apiReq("GET", "/api/projects/p1/git/log", nil)), &log)
	if len(log) != 1 || log[0]["message"] != "first" || log[0]["hash"] != "abc123" || log[0]["author"] != "Ada" || log[0]["date"] == "" {
		t.Errorf("git log = %v", log)
	}

	var cl struct {
		Raw     string
		Entries []compile.LogEntry
	}
	decode(t, e.do(apiReq("GET", "/api/projects/p1/log", nil)), &cl)
	if cl.Raw != "raw log" || len(cl.Entries) != 1 || cl.Entries[0].Line != 3 {
		t.Errorf("log = %+v", cl)
	}

	var box compile.SyncBox
	decode(t, e.do(apiReq("GET", "/api/projects/p1/synctex/forward?file=main.tex&line=3", nil)), &box)
	if box.Page != 1 || box.Y != 100 {
		t.Errorf("forward = %+v", box)
	}

	var prefs map[string]any
	decode(t, e.do(apiReq("GET", "/api/prefs", nil)), &prefs)
	if prefs["theme"] != "system" {
		t.Errorf("prefs = %v", prefs)
	}
	if _, ok := prefs["authorName"]; !ok {
		t.Errorf("prefs lack authorName: %v", prefs)
	}

	var info map[string]any
	decode(t, e.do(apiReq("GET", "/api/info", nil)), &info)
	if info["version"] != "test" || info["engines"] == nil || info["git"] != true {
		t.Errorf("info = %v", info)
	}
}

func decode(t *testing.T, w *httptest.ResponseRecorder, v any) {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if err := json.Unmarshal(w.Body.Bytes(), v); err != nil {
		t.Fatalf("decode %q: %v", w.Body, err)
	}
}

func TestPrefsPutMergesAndValidates(t *testing.T) {
	e := newEnv(t, nil)
	w := e.do(apiReq("PUT", "/api/prefs", strings.NewReader(`{"fontSize":18,"authorName":"Ada"}`)))
	var got map[string]any
	decode(t, w, &got)
	if got["fontSize"] != float64(18) || got["authorName"] != "Ada" || got["theme"] != "system" {
		t.Errorf("prefs = %v", got)
	}
	if w := e.do(apiReq("PUT", "/api/prefs", strings.NewReader(`{"fontSize":2}`))); w.Code != http.StatusBadRequest {
		t.Errorf("invalid prefs: status %d", w.Code)
	}
	if w := e.do(apiReq("PUT", "/api/prefs", strings.NewReader(`{`))); w.Code != http.StatusBadRequest {
		t.Errorf("bad JSON: status %d", w.Code)
	}
}

func TestPDF(t *testing.T) {
	e := newEnv(t, nil)
	if w := e.do(apiReq("GET", "/api/projects/p1/pdf", nil)); w.Code != http.StatusNotFound {
		t.Fatalf("no pdf: status %d", w.Code)
	}
	p := filepath.Join(t.TempDir(), "main.pdf")
	os.WriteFile(p, []byte("%PDF-1.7"), 0o600)
	e.sched.pdf = p
	w := e.do(apiReq("GET", "/api/projects/p1/pdf?v=b7", nil))
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/pdf" || w.Body.String() != "%PDF-1.7" {
		t.Fatalf("pdf: %d %q", w.Code, w.Header())
	}
	if csp := w.Header().Get("Content-Security-Policy"); csp != "default-src 'none'; sandbox" {
		t.Errorf("pdf CSP = %q", csp)
	}
	if b := w.Header().Get("X-BegBeg-Build"); b != "b7" {
		t.Errorf("X-BegBeg-Build = %q", b)
	}
	if w := e.do(apiReq("GET", "/api/projects/p1/pdf?v=b6", nil)); w.Code != http.StatusOK || w.Header().Get("X-BegBeg-Build") != "b6" {
		t.Errorf("previous build: %d %q", w.Code, w.Header().Get("X-BegBeg-Build"))
	}
	if w := e.do(apiReq("GET", "/api/projects/p1/pdf?v=b5", nil)); w.Code != http.StatusNotFound {
		t.Errorf("pruned build: status %d", w.Code)
	}
	if w := e.do(apiReq("GET", "/api/projects/p1/pdf", nil)); w.Code != http.StatusOK || w.Header().Get("X-BegBeg-Build") != "b7" {
		t.Errorf("latest: %d %q", w.Code, w.Header().Get("X-BegBeg-Build"))
	}
}

func TestGitRemoteRejectsOptionsAndExt(t *testing.T) {
	for _, u := range []string{"--upload-pack=touch /tmp/x", "ext::sh -c id", "", "https://a b"} {
		if checkRemoteURL(u) == nil {
			t.Errorf("%q accepted", u)
		}
	}
	if err := checkRemoteURL("git@github.com:user/repo.git"); err != nil {
		t.Errorf("ssh remote refused: %v", err)
	}
}

// openStream connects to /api/events and returns the client ID from the hello event.
func openStream(t *testing.T, ts *httptest.Server, lastID string) (string, func()) {
	t.Helper()
	req, _ := http.NewRequest("GET", ts.URL+"/api/events", nil)
	req.Host = testHost
	req.Header.Set(TokenHeader, testToken)
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	ctx, cancel := context.WithCancel(context.Background())
	resp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if id, ok := strings.CutPrefix(sc.Text(), "id: "); ok {
			return id, func() { cancel(); resp.Body.Close() }
		}
	}
	t.Fatal("no hello event")
	return "", nil
}

func (e *env) watches() int {
	e.store.mu.Lock()
	defer e.store.mu.Unlock()
	return e.store.watches
}

func TestWatchesReleasedWhenClientLeaves(t *testing.T) {
	e := newEnv(t, nil)
	e.srv.watchGrace = 50 * time.Millisecond
	ts := httptest.NewServer(e.srv.Handler())
	defer ts.Close()

	a, closeA := openStream(t, ts, "")
	b, closeB := openStream(t, ts, "")
	if a == b {
		t.Fatal("two streams share a client ID")
	}
	watchAs := func(client string) {
		r := apiReq("POST", "/api/projects/p1/watch", nil)
		if client != "" {
			r.Header.Set(ClientHeader, client)
		}
		if w := e.do(r); w.Code != http.StatusNoContent {
			t.Fatalf("watch: %d", w.Code)
		}
	}
	watchAs(a)
	watchAs(b)
	watchAs("") // a UI that does not send its client ID

	closeA()
	waitFor(t, func() bool { return e.watches() == 2 })

	// A reconnect within the grace period keeps the client's watches.
	closeB()
	b2, closeB2 := openStream(t, ts, b)
	if b2 != b {
		t.Fatalf("reconnect got a new ID %q, want %q", b2, b)
	}
	time.Sleep(150 * time.Millisecond)
	if e.watches() != 2 {
		t.Fatalf("after reconnect: watches = %d, want 2", e.watches())
	}

	// The last stream gone releases the rest, including watches without a client ID.
	closeB2()
	waitFor(t, func() bool { return e.watches() == 0 })
	// A late unwatch from the closed tab must not go negative.
	r := apiReq("POST", "/api/projects/p1/unwatch", nil)
	r.Header.Set(ClientHeader, a)
	e.do(r)
	if e.watches() != 0 {
		t.Fatalf("late unwatch: watches = %d", e.watches())
	}
}

func TestErrorMapping(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{git.ErrUnavailable, http.StatusServiceUnavailable, "git_unavailable"},
		{fmt.Errorf("%w: %w", project.ErrInvalid, git.ErrNotRepo), http.StatusConflict, "not_a_repo"},
		{fmt.Errorf("%w: filter.x.clean", git.ErrUnsafeConfig), http.StatusConflict, "unsafe_repo_config"},
		{&git.Error{Args: []string{"push"}, Output: "fatal: could not read from https://***@host/r.git", Err: errors.New("exit status 128")}, http.StatusBadGateway, "git_failed"},
		{&git.Error{Args: []string{"commit", "-m", "x"}, Output: "nothing to commit", Err: errors.New("exit status 1")}, http.StatusBadRequest, "git_failed"},
		{compile.ErrNoSyncTeX, http.StatusNotFound, "no_synctex"},
		{compile.ErrNoMatch, http.StatusNotFound, "no_synctex"},
	}
	for _, c := range cases {
		got := classify(fmt.Errorf("wrapped: %w", c.err))
		if got.status != c.status || got.code != c.code {
			t.Errorf("%v: %d %s, want %d %s", c.err, got.status, got.code, c.status, c.code)
		}
	}
	if got := classify(&git.Error{Args: []string{"push"}, Output: "remote said no"}); !strings.Contains(got.message, "remote said no") {
		t.Errorf("git output not passed on: %q", got.message)
	}
}

func TestCompileStatus(t *testing.T) {
	e := newEnv(t, nil)
	get := func() map[string]any {
		t.Helper()
		w := e.do(apiReq("GET", "/api/projects/p1/status", nil))
		var m map[string]any
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &m) != nil {
			t.Fatalf("status: %d %s", w.Code, w.Body)
		}
		for _, k := range []string{"state", "phase", "buildId", "durationMs", "counts", "lastGoodBuildId"} {
			if _, ok := m[k]; !ok {
				t.Fatalf("status lacks %q: %v", k, m)
			}
		}
		return m
	}
	if m := get(); m["state"] != "idle" {
		t.Errorf("before first build: %v", m)
	}
	e.sched.status = compile.Status{State: compile.StateError, Phase: compile.PhaseFull, BuildID: "b9", DurationMs: 310, Counts: events.Counts{Errors: 2}, LastGoodBuildID: "b8"}
	m := get()
	counts, _ := m["counts"].(map[string]any)
	if m["state"] != "error" || m["phase"] != "full" || m["buildId"] != "b9" || m["lastGoodBuildId"] != "b8" || m["durationMs"] != 310.0 || counts["errors"] != 2.0 {
		t.Errorf("after build: %v", m)
	}
	if w := e.do(apiReq("GET", "/api/projects/nope/status", nil)); w.Code != http.StatusNotFound {
		t.Errorf("unknown project: %d", w.Code)
	}
}

func TestSSEClientCap(t *testing.T) {
	e := newEnv(t, nil)
	e.srv.mu.Lock()
	e.srv.clients = maxSSEClients
	e.srv.mu.Unlock()
	w := e.do(apiReq("GET", "/api/events", nil))
	if w.Code != http.StatusServiceUnavailable || errCode(t, w) != "too_many_streams" {
		t.Fatalf("stream over the cap: %d", w.Code)
	}
	if e.srv.Clients() != maxSSEClients {
		t.Fatalf("refused stream changed the count to %d", e.srv.Clients())
	}
}
