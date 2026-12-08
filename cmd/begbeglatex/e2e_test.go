//go:build e2e

package main

// End-to-end tests over HTTP: a real server (wire + server.New), real Tectonic and the warm
// package cache volume of scripts/go-docker.sh. They download Tectonic once into the cache
// volume and need network access for packages missing from the cache:
//
//	bash scripts/go-docker.sh go test -tags e2e -run E2E -v -timeout 30m ./cmd/begbeglatex/
//
// BEGBEG_E2E_COLD=1 gives each TestE2EDurations subtest an empty package cache.

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/compile"
	"github.com/begbeglatex/begbeglatex/internal/events"
	"github.com/begbeglatex/begbeglatex/internal/project"
	"github.com/begbeglatex/begbeglatex/internal/server"
	"github.com/begbeglatex/begbeglatex/web"
)

const e2eToken = "e2e-token-0123456789abcdef0123456789abcdef"

type e2e struct {
	t     *testing.T
	base  string
	app   *components
	token string // from the launch nonce handshake, as the UI gets it

	mu     sync.Mutex
	events []events.Event
	notify chan struct{}
}

// engineCache keeps the downloaded Tectonic in the package cache volume between runs.
func engineCache() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".cache", "tectonic", "begbeg-e2e-engine")
}

func copyDir(t *testing.T, src, dst string) {
	t.Helper()
	entries, err := os.ReadDir(src)
	if err != nil {
		return
	}
	os.MkdirAll(dst, 0o755)
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, e.Name()), b, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func startE2E(t *testing.T, compileDelayMs, fullPassIdleMs int) *e2e {
	t.Helper()
	appData := t.TempDir()
	copyDir(t, engineCache(), filepath.Join(appData, "engine"))

	bus := &events.Bus{}
	prefsHolder, err := server.LoadPrefs(filepath.Join(appData, "prefs.json"))
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	app, err := wire(t.TempDir(), appData, bus, prefsHolder.Get, logger)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	srv := server.New(server.Deps{
		Version: "e2e", Token: e2eToken, Port: port,
		Projects: app.Projects, Scheduler: app.Scheduler, Engine: app.Engine,
		History: app.History, Comments: app.Comments, Git: app.Git,
		Prefs: prefsHolder, Bus: bus, UI: web.Dist, Log: logger,
	})
	httpSrv := &http.Server{Handler: srv.Handler()}
	httpSrv.RegisterOnShutdown(srv.CloseStreams)
	go httpSrv.Serve(ln)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		httpSrv.Shutdown(ctx)
		app.Close()
	})

	e := &e2e{t: t, base: fmt.Sprintf("http://127.0.0.1:%d", port), app: app, notify: make(chan struct{}, 1)}
	e.startSession(srv)
	e.listen()
	e.doJSON("PUT", "/api/prefs", map[string]any{"compileDelayMs": compileDelayMs, "fullPassIdleMs": fullPassIdleMs}, nil)

	start := time.Now()
	if _, err := app.Engine.EnsureTectonic(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(engineCache()); err != nil {
		copyDir(t, filepath.Join(appData, "engine"), engineCache())
		t.Logf("tectonic installed in %d ms", time.Since(start).Milliseconds())
	}
	return e
}

func (e *e2e) request(method, path string, body io.Reader) *http.Request {
	r, err := http.NewRequest(method, e.base+path, body)
	if err != nil {
		e.t.Fatal(err)
	}
	if e.token != "" {
		r.Header.Set(server.TokenHeader, e.token)
	}
	return r
}

func (e *e2e) do(method, path string, body []byte) (int, []byte, http.Header) {
	e.t.Helper()
	resp, err := http.DefaultClient.Do(e.request(method, path, bytes.NewReader(body)))
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b, resp.Header
}

func (e *e2e) doJSON(method, path string, in, out any) {
	e.t.Helper()
	var body []byte
	if in != nil {
		body, _ = json.Marshal(in)
	}
	code, b, _ := e.do(method, path, body)
	if code >= 300 {
		e.t.Fatalf("%s %s: %d %s", method, path, code, b)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			e.t.Fatalf("%s %s: %v in %s", method, path, err, b)
		}
	}
}

// startSession trades a launch nonce for the session token over HTTP, as the UI does, and
// checks that the nonce works once and that cookies play no part.
func (e *e2e) startSession(srv *server.Server) {
	e.t.Helper()
	nonce, err := srv.NewLaunchNonce()
	if err != nil {
		e.t.Fatal(err)
	}
	if code, _, _ := e.do("GET", "/api/info", nil); code != http.StatusUnauthorized {
		e.t.Fatalf("API without token: %d", code)
	}
	code, b, h := e.do("POST", "/api/session", []byte(`{"nonce":"`+nonce+`"}`))
	var body struct{ Token string }
	if code != http.StatusOK || json.Unmarshal(b, &body) != nil || body.Token != e2eToken || h.Get("Set-Cookie") != "" {
		e.t.Fatalf("session: %d %s", code, b)
	}
	if code, _, _ := e.do("POST", "/api/session", []byte(`{"nonce":"`+nonce+`"}`)); code != http.StatusUnauthorized {
		e.t.Fatalf("reused nonce: %d", code)
	}
	e.token = body.Token
}

// listen records every SSE event of the server.
func (e *e2e) listen() {
	ctx, cancel := context.WithCancel(context.Background())
	e.t.Cleanup(cancel)
	resp, err := http.DefaultClient.Do(e.request("GET", "/api/events", nil).WithContext(ctx))
	if err != nil {
		e.t.Fatal(err)
	}
	ready := make(chan struct{})
	go func() {
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		named := false
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				named = true
			case line == "":
				named = false
			case strings.HasPrefix(line, "data: ") && named:
				close(ready) // hello
			case strings.HasPrefix(line, "data: "):
				var ev events.Event
				if json.Unmarshal([]byte(line[6:]), &ev) == nil {
					e.mu.Lock()
					e.events = append(e.events, ev)
					e.mu.Unlock()
					select {
					case e.notify <- struct{}{}:
					default:
					}
				}
			}
		}
	}()
	<-ready
}

func (e *e2e) compileEvents(id string) []events.Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []events.Event
	for _, ev := range e.events {
		if ev.Type == events.TypeCompile && ev.ProjectID == id {
			out = append(out, ev)
		}
	}
	return out
}

func terminal(ev events.Event) bool {
	return ev.State == events.StateDone || ev.State == events.StateError
}

// idle waits until the project's last compile event is terminal, of the wanted phase if
// given, and nothing new arrived for quiet. It returns that event and the event count.
func (e *e2e) idle(id string, phase compile.Phase, quiet, limit time.Duration) (events.Event, int) {
	e.t.Helper()
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		evs := e.compileEvents(id)
		if n := len(evs); n > 0 && terminal(evs[n-1]) && (phase == "" || evs[n-1].Phase == string(phase)) {
			time.Sleep(quiet)
			if len(e.compileEvents(id)) == n {
				return evs[n-1], n
			}
			continue
		}
		select {
		case <-e.notify:
		case <-time.After(200 * time.Millisecond):
		}
	}
	e.t.Fatalf("project %s did not become idle: %+v", id, e.compileEvents(id))
	return events.Event{}, 0
}

// checkNoOverlap asserts that compile runs of a project never overlap: every running event
// is followed by a terminal one before the next running event.
func checkNoOverlap(t *testing.T, evs []events.Event) (runs int) {
	t.Helper()
	open := false
	for _, ev := range evs {
		switch {
		case ev.State == events.StateRunning:
			if open {
				t.Fatalf("compile started while another was running: %+v", evs)
			}
			open = true
			runs++
		case terminal(ev):
			if !open {
				t.Fatalf("compile finished without starting: %+v", evs)
			}
			open = false
		}
	}
	return runs
}

func (e *e2e) create(template string) project.Project {
	e.t.Helper()
	var p project.Project
	e.doJSON("POST", "/api/projects", map[string]string{"name": "e2e " + template, "template": template}, &p)
	return p
}

// compileFull runs a full pass after anything already queued and returns its result.
func (e *e2e) compileFull(id string) events.Event {
	e.t.Helper()
	before := len(e.compileEvents(id))
	e.doJSON("POST", "/api/projects/"+id+"/compile", map[string]bool{"full": true}, nil)
	deadline := time.Now().Add(15 * time.Minute)
	for time.Now().Before(deadline) {
		evs := e.compileEvents(id)
		for _, ev := range evs[min(before, len(evs)):] {
			if terminal(ev) && ev.Phase == string(compile.PhaseFull) {
				return ev
			}
		}
		select {
		case <-e.notify:
		case <-time.After(200 * time.Millisecond):
		}
	}
	e.t.Fatalf("no full compile result for %s", id)
	return events.Event{}
}

type logBody struct {
	Raw     string             `json:"raw"`
	Entries []compile.LogEntry `json:"entries"`
}

func (e *e2e) errors(id string) []compile.LogEntry {
	var l logBody
	e.doJSON("GET", "/api/projects/"+id+"/log", nil, &l)
	var errs []compile.LogEntry
	for _, en := range l.Entries {
		if en.Level == "error" {
			errs = append(errs, en)
		}
	}
	return errs
}

func (e *e2e) pdf(id string) ([]byte, string) {
	e.t.Helper()
	code, b, h := e.do("GET", "/api/projects/"+id+"/pdf", nil)
	if code != http.StatusOK || !bytes.HasPrefix(b, []byte("%PDF")) {
		e.t.Fatalf("pdf: %d, %d bytes", code, len(b))
	}
	return b, h.Get("X-BegBeg-Build")
}

func (e *e2e) put(id, rel, content string) {
	e.t.Helper()
	if code, b, _ := e.do("PUT", "/api/projects/"+id+"/file?path="+url.QueryEscape(rel), []byte(content)); code != http.StatusNoContent {
		e.t.Fatalf("put %s: %d %s", rel, code, b)
	}
}

func (e *e2e) read(id, rel string) string {
	e.t.Helper()
	code, b, _ := e.do("GET", "/api/projects/"+id+"/file?path="+url.QueryEscape(rel), nil)
	if code != http.StatusOK {
		e.t.Fatalf("read %s: %d", rel, code)
	}
	return string(b)
}

var streamRE = regexp.MustCompile(`(?s)stream\r?\n(.*?)endstream`)

// pdfContains looks for s in the PDF bytes and in every Flate stream: xdvipdfmx compresses
// object streams, where the document info dictionary may end up.
func pdfContains(pdf []byte, s string) bool {
	if bytes.Contains(pdf, []byte(s)) {
		return true
	}
	for _, m := range streamRE.FindAllSubmatch(pdf, -1) {
		r, err := zlib.NewReader(bytes.NewReader(m[1]))
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(r)
		if bytes.Contains(b, []byte(s)) {
			return true
		}
	}
	return false
}

func TestE2ETemplates(t *testing.T) {
	e := startE2E(t, 300, 60_000)
	for _, tpl := range project.Templates {
		t.Run(tpl, func(t *testing.T) {
			p := e.create(tpl)
			ev := e.compileFull(p.ID)
			errs := e.errors(p.ID)
			if ev.State != events.StateDone || len(errs) > 0 {
				var l logBody
				e.doJSON("GET", "/api/projects/"+p.ID+"/log", nil, &l)
				t.Fatalf("%s: %s, errors %+v\n%s", tpl, ev.State, errs, tailStr(l.Raw))
			}
			e.pdf(p.ID)
			t.Logf("%s: full pass %d ms, %d warnings", tpl, ev.DurationMs, ev.Counts.Warnings)
		})
	}
}

func tailStr(s string) string {
	if len(s) > 3000 {
		return s[len(s)-3000:]
	}
	return s
}

func TestE2ENoFeedbackLoop(t *testing.T) {
	e := startE2E(t, 300, 60_000)
	p := e.create("article")
	e.doJSON("POST", "/api/projects/"+p.ID+"/watch", nil, nil)
	e.compileFull(p.ID)
	_, n := e.idle(p.ID, compile.PhaseFull, time.Second, time.Minute)

	// The compile wrote the wrapper main next to main.tex and its outputs to .begbeg; neither
	// may look like an edit to the watcher.
	time.Sleep(10 * time.Second)
	if evs := e.compileEvents(p.ID); len(evs) != n {
		t.Fatalf("compile events after an idle compile: %+v", evs[n:])
	}
	var tree []project.TreeEntry
	e.doJSON("GET", "/api/projects/"+p.ID+"/tree", nil, &tree)
	for _, en := range tree {
		if strings.HasPrefix(en.Path, ".~begbeg-") || strings.HasPrefix(en.Path, ".begbeg") {
			t.Errorf("tree shows %s", en.Path)
		}
	}
}

func TestE2ERapidEdits(t *testing.T) {
	e := startE2E(t, 300, 1500)
	p := e.create("article")
	e.compileFull(p.ID)
	_, start := e.idle(p.ID, compile.PhaseFull, time.Second, time.Minute)

	orig := e.read(p.ID, "main.tex")
	var last string
	for i := range 20 {
		last = fmt.Sprintf("BEGBEGMARKER%02dX%d", i, time.Now().UnixNano())
		// The marker goes into the document info, where it survives as plain bytes;
		// page text is encoded as glyph IDs and cannot be searched for.
		src := strings.Replace(orig, `\begin{document}`, `\special{pdf:docinfo<</Subject(`+last+`)>>}`+"\n"+`\begin{document}`, 1)
		e.put(p.ID, "main.tex", src)
		time.Sleep(50 * time.Millisecond)
	}
	final, _ := e.idle(p.ID, compile.PhaseFull, 3*time.Second, 5*time.Minute)
	if final.State != events.StateDone {
		t.Fatalf("last compile: %+v", final)
	}
	evs := e.compileEvents(p.ID)[start:]
	runs := checkNoOverlap(t, evs)
	pdf, build := e.pdf(p.ID)
	if build != final.BuildID {
		t.Fatalf("served build %s, last compile %s", build, final.BuildID)
	}
	if !pdfContains(pdf, last) {
		t.Fatalf("PDF of build %s lacks the last marker %s", build, last)
	}
	t.Logf("20 edits in %d ms intervals -> %d compiles, none overlapping; last full pass %d ms", 50, runs, final.DurationMs)
}

func TestE2EExternalWrite(t *testing.T) {
	// fullPassIdleMs 0 makes the debounced compile a full pass, so one change means one compile.
	e := startE2E(t, 300, 0)
	p := e.create("article")
	e.doJSON("POST", "/api/projects/"+p.ID+"/watch", nil, nil)
	e.compileFull(p.ID)
	_, n := e.idle(p.ID, compile.PhaseFull, time.Second, time.Minute)

	if err := os.WriteFile(filepath.Join(p.Path, "notes.tex"), []byte("% written by another editor\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.idle(p.ID, "", 10*time.Second, 2*time.Minute)
	if runs := checkNoOverlap(t, e.compileEvents(p.ID)[n:]); runs != 1 {
		t.Fatalf("external write started %d compiles, want 1", runs)
	}
}

func TestE2EErrorKeepsPDF(t *testing.T) {
	e := startE2E(t, 300, 0)
	p := e.create("article")
	if ev := e.compileFull(p.ID); ev.State != events.StateDone {
		t.Fatalf("first compile: %+v", ev)
	}
	good, goodBuild := e.pdf(p.ID)
	orig := e.read(p.ID, "main.tex")

	// A missing \input file is fatal for Tectonic: no PDF at all, unlike most LaTeX errors,
	// which still produce one.
	e.put(p.ID, "main.tex", strings.Replace(orig, `\begin{document}`, `\begin{document}`+"\n"+`\input{begbeg-no-such-file}`, 1))
	bad, _ := e.idle(p.ID, compile.PhaseFull, 2*time.Second, 2*time.Minute)
	if bad.State != events.StateError {
		t.Fatalf("broken document: %+v", bad)
	}
	if len(e.errors(p.ID)) == 0 {
		t.Fatal("no error entries in /log")
	}
	still, build := e.pdf(p.ID)
	if build != goodBuild || !bytes.Equal(still, good) {
		t.Fatalf("PDF changed after a failed compile: build %s, was %s", build, goodBuild)
	}
	if bad.LastGoodBuildID != goodBuild {
		t.Fatalf("error event lastGoodBuildId %q, want %s", bad.LastGoodBuildID, goodBuild)
	}
	code, body, _ := e.do("GET", "/api/projects/"+p.ID+"/status", nil)
	var st struct {
		BuildID         string `json:"buildId"`
		LastGoodBuildID string `json:"lastGoodBuildId"`
	}
	if code != http.StatusOK || json.Unmarshal(body, &st) != nil || st.LastGoodBuildID != goodBuild || st.BuildID != bad.BuildID {
		t.Fatalf("status after a failed compile: %d %s", code, body)
	}
	if code, _, _ := e.do("GET", "/api/projects/"+p.ID+"/pdf?v="+bad.BuildID, nil); code != http.StatusNotFound {
		t.Fatalf("PDF of the failed build: %d", code)
	}

	e.put(p.ID, "main.tex", orig)
	fixed, _ := e.idle(p.ID, compile.PhaseFull, 2*time.Second, 2*time.Minute)
	if fixed.State != events.StateDone {
		t.Fatalf("fixed document: %+v", fixed)
	}
	if _, build := e.pdf(p.ID); build != fixed.BuildID {
		t.Fatalf("served build %s, want %s", build, fixed.BuildID)
	}
}

func TestE2ESyncTeX(t *testing.T) {
	e := startE2E(t, 300, 60_000)
	p := e.create("article")
	e.compileFull(p.ID)
	src := e.read(p.ID, "main.tex")
	line := 0
	for i, l := range strings.Split(src, "\n") {
		if strings.HasPrefix(l, `\section{`) {
			line = i + 1
			break
		}
	}
	if line == 0 {
		t.Fatal(`no \section in the article template`)
	}
	var box compile.SyncBox
	e.doJSON("GET", fmt.Sprintf("/api/projects/%s/synctex/forward?file=main.tex&line=%d&col=0", p.ID, line), nil, &box)
	if box.Page < 1 || box.W <= 0 {
		t.Fatalf("forward: %+v", box)
	}
	var pos compile.SyncPos
	e.doJSON("GET", fmt.Sprintf("/api/projects/%s/synctex/inverse?page=%d&x=%g&y=%g", p.ID, box.Page, box.X+1, box.Y-1), nil, &pos)
	if pos.File != "main.tex" || pos.Line != line {
		t.Fatalf("inverse of line %d (%+v): %+v", line, box, pos)
	}
	// Lines past the end snap to the nearest record; a file outside the build has none.
	if code, _, _ := e.do("GET", fmt.Sprintf("/api/projects/%s/synctex/forward?file=nowhere.tex&line=1&col=0", p.ID), nil); code != http.StatusNotFound {
		t.Errorf("forward into a file outside the build: %d, want 404", code)
	}
	fresh := e.create("blank")
	if code, _, _ := e.do("GET", fmt.Sprintf("/api/projects/%s/synctex/inverse?page=1&x=1&y=1", fresh.ID), nil); code != http.StatusNotFound {
		t.Errorf("inverse before any compile: %d, want 404", code)
	}
}

func TestE2EDurations(t *testing.T) {
	cold := os.Getenv("BEGBEG_E2E_COLD") == "1"
	for _, tpl := range []string{"article", "thesis"} {
		t.Run(tpl, func(t *testing.T) {
			if cold {
				t.Setenv("XDG_CACHE_HOME", t.TempDir())
			}
			e := startE2E(t, 300, 60_000)
			p := e.create(tpl)
			first := e.compileFull(p.ID)
			e.idle(p.ID, compile.PhaseFull, time.Second, time.Minute)

			src := e.read(p.ID, "main.tex")
			e.put(p.ID, "main.tex", strings.Replace(src, `\end{document}`, "Edited.\n"+`\end{document}`, 1))
			fast, _ := e.idle(p.ID, compile.PhaseFast, time.Second, 5*time.Minute)
			full := e.compileFull(p.ID)
			for _, ev := range []events.Event{first, fast, full} {
				if ev.State != events.StateDone {
					t.Fatalf("%s compile: %+v", ev.Phase, ev)
				}
			}
			t.Logf("%s (cold cache=%v): first full %d ms, fast %d ms, warm full %d ms", tpl, cold, first.DurationMs, fast.DurationMs, full.DurationMs)
		})
	}
}
