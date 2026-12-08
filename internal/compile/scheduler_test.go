package compile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/events"
	"github.com/begbeglatex/begbeglatex/internal/prefs"
	"github.com/begbeglatex/begbeglatex/internal/project"
)

// fakeStore serves one project directory; the scheduler only needs Dir, Settings and
// SetCompiling.
type fakeStore struct {
	project.Store
	dir      string
	settings project.Settings

	mu        sync.Mutex
	compiling []bool
}

func (f *fakeStore) SetCompiling(_ string, running bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.compiling = append(f.compiling, running)
}

func (f *fakeStore) Dir(id string) (string, error) {
	if id != "p" {
		return "", project.ErrNotFound
	}
	return f.dir, nil
}

func (f *fakeStore) Settings(string) (project.Settings, error) { return f.settings, nil }

type runRecord struct {
	phase   Phase
	content string // main.tex as the run saw it
}

// fakeRunner records runs and lets a test hold them open. It writes a PDF holding the
// content it compiled unless fail is set.
type fakeRunner struct {
	mu      sync.Mutex
	active  int
	peak    int
	runs    []runRecord
	hold    chan struct{} // when set, each run waits for a receive... or for cancellation
	started chan Phase
	fail    bool
	panics  bool
	delay   time.Duration
}

func (r *fakeRunner) Run(ctx context.Context, job Job) (Result, error) {
	content, _ := os.ReadFile(filepath.Join(job.ProjectDir, job.MainFile))
	r.mu.Lock()
	r.active++
	r.peak = max(r.peak, r.active)
	hold, fail, delay, panics := r.hold, r.fail, r.delay, r.panics
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.active--
		r.runs = append(r.runs, runRecord{phase: job.Phase, content: string(content)})
		r.mu.Unlock()
	}()
	if r.started != nil {
		r.started <- job.Phase
	}
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}
	if panics {
		panic("log parser bug")
	}
	if fail {
		return Result{Log: "! Undefined control sequence.", Entries: []LogEntry{{Level: levelError, File: "main.tex", Line: 3, Message: "Undefined control sequence."}}}, nil
	}
	os.MkdirAll(job.OutDir, 0o755)
	pdf := filepath.Join(job.OutDir, "main.pdf")
	os.WriteFile(pdf, append([]byte("%PDF-1.5\n"), content...), 0o644)
	return Result{OK: true, PDFPath: pdf, Entries: []LogEntry{{Level: levelWarning, Message: "w"}}}, nil
}

func (r *fakeRunner) snapshot() ([]runRecord, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]runRecord(nil), r.runs...), r.peak
}

type harness struct {
	s      *scheduler
	r      *fakeRunner
	store  *fakeStore
	dir    string
	bus    *events.Bus
	events <-chan events.Event
	mu     sync.Mutex
	prefs  prefs.Prefs
}

func newHarness(t *testing.T, delayMs, idleMs int) *harness {
	t.Helper()
	h := &harness{r: &fakeRunner{}, dir: t.TempDir(), bus: &events.Bus{}}
	h.prefs = prefs.Default()
	h.prefs.CompileDelayMs, h.prefs.FullPassIdleMs = delayMs, idleMs
	h.write("v0")
	store := &fakeStore{dir: h.dir, settings: project.DefaultSettings()}
	h.store = store
	h.events = h.bus.Subscribe()
	h.s = newScheduler(store, func() prefs.Prefs {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.prefs
	}, h.bus, func(project.Settings) (Runner, error) { return h.r, nil })
	t.Cleanup(h.s.Close)
	return h
}

func (h *harness) write(content string) {
	os.WriteFile(filepath.Join(h.dir, "main.tex"), []byte(content), 0o644)
}

// settle waits until the scheduler has had nothing running or queued for quiet. A pending
// full pass counts as queued unless the test set an idle time it never means to reach.
func (h *harness) settle(t *testing.T, quiet time.Duration) {
	t.Helper()
	h.mu.Lock()
	idleCounts := h.prefs.FullPassIdleMs < 10_000
	h.mu.Unlock()
	deadline := time.Now().Add(10 * time.Second)
	calmSince := time.Now()
	for time.Now().Before(deadline) {
		h.s.mu.Lock()
		st := h.s.projects["p"]
		busy := st != nil && (st.running || st.dirty || st.timer != nil && (idleCounts || !st.pendingSince.IsZero()))
		h.s.mu.Unlock()
		if busy {
			calmSince = time.Now()
		} else if time.Since(calmSince) >= quiet {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("scheduler did not settle")
}

func (h *harness) nextEvent(t *testing.T, state State) events.Event {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case e := <-h.events:
			if e.Type == events.TypeCompile && e.State == string(state) {
				return e
			}
		case <-timeout:
			t.Fatalf("no %s event", state)
		}
	}
}

func TestNoLostEditAndSingleFlight(t *testing.T) {
	h := newHarness(t, 5, 60_000)
	h.r.delay = 15 * time.Millisecond
	for i := 1; i <= 60; i++ {
		h.write(fmt.Sprintf("v%d", i))
		h.s.Notify("p")
		time.Sleep(time.Duration(i%7) * time.Millisecond)
	}
	h.settle(t, 50*time.Millisecond)
	runs, peak := h.r.snapshot()
	if peak != 1 {
		t.Fatalf("%d compiles ran at once", peak)
	}
	if len(runs) == 0 || runs[len(runs)-1].content != "v60" {
		t.Fatalf("last compile saw %+v, want v60", runs[len(runs)-1:])
	}
	if len(runs) >= 60 {
		t.Fatalf("%d runs for 60 edits: no debouncing or coalescing", len(runs))
	}
	for _, r := range runs {
		if r.phase != PhaseFast {
			t.Fatalf("full pass while edits kept coming: %+v", runs)
		}
	}
	if st := h.s.Status("p"); st.State != StateDone || st.Counts.Warnings != 1 || st.BuildID == "" {
		t.Fatalf("status %+v", st)
	}
}

func TestEditsDuringCompileCoalesceIntoOneRerun(t *testing.T) {
	h := newHarness(t, 5, 60_000)
	h.r.hold = make(chan struct{})
	h.r.started = make(chan Phase, 10)
	h.s.CompileNow("p", false)
	<-h.r.started
	for i := 1; i <= 10; i++ {
		h.write(fmt.Sprintf("v%d", i))
		h.s.Notify("p")
	}
	h.s.CompileNow("p", false)
	h.r.hold <- struct{}{}
	<-h.r.started // the coalesced rerun starts immediately, without the debounce
	h.r.hold <- struct{}{}
	h.settle(t, 30*time.Millisecond)
	runs, peak := h.r.snapshot()
	if len(runs) != 2 || peak != 1 {
		t.Fatalf("runs %+v, peak %d; want exactly one rerun", runs, peak)
	}
	if runs[1].content != "v10" {
		t.Fatalf("rerun saw %q, want v10", runs[1].content)
	}
}

func TestFullPassAfterIdle(t *testing.T) {
	h := newHarness(t, 5, 80)
	h.s.Notify("p")
	h.nextEvent(t, StateDone)
	h.settle(t, 150*time.Millisecond)
	runs, _ := h.r.snapshot()
	if len(runs) != 2 || runs[0].phase != PhaseFast || runs[1].phase != PhaseFull {
		t.Fatalf("runs %+v, want fast then full", runs)
	}

	// No edits since the full pass: nothing more to do.
	time.Sleep(150 * time.Millisecond)
	if runs, _ := h.r.snapshot(); len(runs) != 2 {
		t.Fatalf("extra runs: %+v", runs)
	}
}

func TestFullPassWaitsForTypingToStop(t *testing.T) {
	h := newHarness(t, 5, 100)
	end := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(end) {
		h.s.Notify("p")
		time.Sleep(20 * time.Millisecond)
	}
	h.settle(t, 200*time.Millisecond)
	runs, _ := h.r.snapshot()
	for i, r := range runs[:len(runs)-1] {
		if r.phase == PhaseFull {
			t.Fatalf("full pass %d while typing: %+v", i, runs)
		}
	}
	if runs[len(runs)-1].phase != PhaseFull {
		t.Fatalf("no full pass after typing stopped: %+v", runs)
	}
}

func TestCompileNowFull(t *testing.T) {
	h := newHarness(t, 1000, 60_000)
	h.s.CompileNow("p", true)
	e := h.nextEvent(t, StateRunning)
	if e.Phase != string(PhaseFull) {
		t.Fatalf("phase %q", e.Phase)
	}
	done := h.nextEvent(t, StateDone)
	if done.BuildID != e.BuildID || done.Counts == nil || done.Counts.Warnings != 1 || done.ProjectID != "p" {
		t.Fatalf("done event %+v", done)
	}
}

func TestEventsAndDebounce(t *testing.T) {
	h := newHarness(t, 30, 60_000)
	h.s.Notify("p")
	h.s.Notify("p")
	h.nextEvent(t, StateQueued)
	if st := h.s.Status("p"); st.State != StateQueued {
		t.Fatalf("status %+v", st)
	}
	run := h.nextEvent(t, StateRunning)
	done := h.nextEvent(t, StateDone)
	if run.BuildID == "" || done.BuildID != run.BuildID {
		t.Fatalf("build ids %q %q", run.BuildID, done.BuildID)
	}
	if runs, _ := h.r.snapshot(); len(runs) != 1 {
		t.Fatalf("two notifies inside the debounce gave %d runs", len(runs))
	}
}

func TestErrorKeepsLastGoodPDF(t *testing.T) {
	h := newHarness(t, 5, 60_000)
	h.write("good")
	h.s.CompileNow("p", false)
	h.nextEvent(t, StateDone)
	pdf, build, ok := h.s.LastPDF("p")
	if !ok || filepath.Base(pdf) != servedPrefix+build+".pdf" {
		t.Fatalf("LastPDF %q %v", pdf, ok)
	}

	h.r.mu.Lock()
	h.r.fail = true
	h.r.mu.Unlock()
	h.write("broken")
	h.s.CompileNow("p", false)
	e := h.nextEvent(t, StateError)
	if e.Counts.Errors != 1 || e.LastGoodBuildID != build || e.BuildID == build {
		t.Fatalf("error event %+v", e)
	}
	if got, ok := h.s.BuildPDF("p", build); !ok || got != pdf {
		t.Fatalf("BuildPDF of the good build: %q %v", got, ok)
	}
	for _, bad := range []string{e.BuildID, "../x", ""} {
		if got, ok := h.s.BuildPDF("p", bad); ok {
			t.Errorf("BuildPDF(%q) = %q", bad, got)
		}
	}
	pdf2, build2, ok := h.s.LastPDF("p")
	got, _ := os.ReadFile(pdf2)
	if !ok || pdf2 != pdf || build2 != build || !strings.Contains(string(got), "good") {
		t.Fatalf("last PDF changed after a failed compile: %q %q %q", pdf2, build2, got)
	}
	res, ok := h.s.LastResult("p")
	if !ok || res.OK || len(res.Entries) != 1 || res.Entries[0].Line != 3 {
		t.Fatalf("LastResult %+v", res)
	}
	if st := h.s.Status("p"); st.State != StateError || st.Counts.Errors != 1 || st.LastGoodBuildID != build {
		t.Fatalf("status %+v", st)
	}
}

func TestStopCancelsTheRun(t *testing.T) {
	h := newHarness(t, 5, 50)
	h.r.hold = make(chan struct{}) // never released: only cancellation ends the run
	h.r.started = make(chan Phase, 10)
	h.s.Notify("p")
	<-h.r.started
	h.s.Notify("p") // would rerun, but Stop drops it
	h.s.Stop("p")
	e := h.nextEvent(t, StateError)
	if !strings.Contains(e.Message, "stopped") {
		t.Fatalf("event %+v", e)
	}
	h.settle(t, 150*time.Millisecond)
	if runs, _ := h.r.snapshot(); len(runs) != 1 {
		t.Fatalf("compiled again after Stop: %+v", runs)
	}

	// Stopping does not switch auto-compile off: the next edit compiles.
	h.r.mu.Lock()
	h.r.hold = nil
	h.r.mu.Unlock()
	h.s.Notify("p")
	h.nextEvent(t, StateDone)
}

func TestStopDuringRunThenCompileNowStillRuns(t *testing.T) {
	h := newHarness(t, 5, 60_000)
	h.r.hold = make(chan struct{})
	h.r.started = make(chan Phase, 10)
	h.s.CompileNow("p", false)
	<-h.r.started
	h.s.Stop("p")
	h.s.CompileNow("p", true) // may arrive before the stopped run has returned
	select {
	case p := <-h.r.started:
		if p != PhaseFull {
			t.Fatalf("phase %q", p)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("request after Stop was lost")
	}
	close(h.r.hold)
}

func TestTimeout(t *testing.T) {
	h := newHarness(t, 5, 60_000)
	h.prefs.CompileTimeoutSec = 1
	h.r.hold = make(chan struct{})
	h.s.CompileNow("p", false)
	e := h.nextEvent(t, StateError)
	if !strings.Contains(e.Message, "timed out") {
		t.Fatalf("event %+v", e)
	}
}

func TestAutoCompileOff(t *testing.T) {
	h := newHarness(t, 5, 10)
	h.prefs.AutoCompile = false
	h.s.Notify("p")
	time.Sleep(60 * time.Millisecond)
	if runs, _ := h.r.snapshot(); len(runs) != 0 {
		t.Fatalf("compiled with auto-compile off: %+v", runs)
	}
	h.s.CompileNow("p", false) // manual compile still works
	h.nextEvent(t, StateDone)
}

func TestRunnerErrorIsReported(t *testing.T) {
	h := newHarness(t, 5, 60_000)
	h.s.runnerFor = func(project.Settings) (Runner, error) { return nil, errors.New("latexmk was not found") }
	h.s.CompileNow("p", false)
	e := h.nextEvent(t, StateError)
	if !strings.Contains(e.Message, "latexmk was not found") {
		t.Fatalf("event %+v", e)
	}
	if res, ok := h.s.LastResult("p"); !ok || res.Entries[0].Level != levelError {
		t.Fatalf("result %+v", res)
	}
}

func TestCloseCancelsRunningCompiles(t *testing.T) {
	h := newHarness(t, 5, 60_000)
	h.r.hold = make(chan struct{})
	h.r.started = make(chan Phase, 1)
	h.s.CompileNow("p", false)
	<-h.r.started
	done := make(chan struct{})
	go func() { h.s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return")
	}
	h.s.Notify("p") // no-op after Close
}

func TestLastPDFFromPreviousSession(t *testing.T) {
	h := newHarness(t, 5, 60_000)
	if _, _, ok := h.s.LastPDF("p"); ok {
		t.Fatal("PDF reported before any build")
	}
	out := filepath.Join(h.dir, ".begbeg", "build")
	os.MkdirAll(out, 0o755)
	os.WriteFile(filepath.Join(out, currentName), []byte("abc-7\n"), 0o644)
	if _, _, ok := h.s.LastPDF("p"); ok {
		t.Fatal("PDF reported although the current build's file is missing")
	}
	p := servedPDF(out, "abc-7")
	os.WriteFile(p, []byte("%PDF"), 0o644)
	os.WriteFile(filepath.Join(out, currentName), []byte("../../x"), 0o644)
	if got, _, ok := h.s.LastPDF("p"); ok {
		t.Fatalf("followed a bad build ID to %q", got)
	}
	os.WriteFile(filepath.Join(out, currentName), []byte("abc-7\n"), 0o644)
	if got, build, ok := h.s.LastPDF("p"); !ok || got != p || build != "abc-7" {
		t.Fatalf("LastPDF %q %q %v", got, build, ok)
	}
	if st := h.s.Status("p"); st.State != StateIdle || st.LastGoodBuildID != "abc-7" {
		t.Fatalf("status %+v", st)
	}
	// A failed first compile of the session reports the previous session's build as good.
	h.r.mu.Lock()
	h.r.fail = true
	h.r.mu.Unlock()
	h.s.CompileNow("p", false)
	if e := h.nextEvent(t, StateError); e.LastGoodBuildID != "abc-7" {
		t.Fatalf("error event %+v", e)
	}
}

// Served copies of versions before the .served- prefix are taken over, not lost.
func TestUnprefixedServedBuildMigrates(t *testing.T) {
	h := newHarness(t, 5, 60_000)
	out := filepath.Join(h.dir, ".begbeg", "build")
	os.MkdirAll(out, 0o755)
	os.WriteFile(filepath.Join(out, currentName), []byte("abc-7"), 0o644)
	os.WriteFile(filepath.Join(out, "abc-7.pdf"), []byte("%PDF old"), 0o644)
	os.WriteFile(filepath.Join(out, "abc-7.synctex.gz"), []byte("x"), 0o644)
	got, build, ok := h.s.LastPDF("p")
	if !ok || build != "abc-7" || got != servedPDF(out, "abc-7") {
		t.Fatalf("LastPDF %q %q %v", got, build, ok)
	}
	if _, err := os.Stat(servedSynctex(out, "abc-7")); err != nil {
		t.Fatal(err)
	}
}

func TestServedBuildsKeepTheLastTwo(t *testing.T) {
	h := newHarness(t, 5, 60_000)
	out := filepath.Join(h.dir, ".begbeg", "build")
	os.MkdirAll(out, 0o755)
	os.WriteFile(filepath.Join(out, "last.pdf"), []byte("%PDF"), 0o644)
	// The output of a main named chapter-1.tex looks like a build ID; pruning must skip it.
	os.WriteFile(filepath.Join(out, "chapter-1.pdf"), []byte("%PDF"), 0o644)
	var builds []string
	for i := range 3 {
		h.write(fmt.Sprint("v", i))
		h.s.CompileNow("p", false)
		builds = append(builds, h.nextEvent(t, StateDone).BuildID)
	}
	pdf, build, _ := h.s.LastPDF("p")
	if build != builds[2] || pdf != servedPDF(out, builds[2]) {
		t.Fatalf("LastPDF %q %q, builds %v", pdf, build, builds)
	}
	if got, _ := os.ReadFile(pdf); !strings.Contains(string(got), "v2") {
		t.Fatalf("served %q", got)
	}
	for _, name := range []string{servedPrefix + builds[0] + ".pdf", "last.pdf"} {
		if _, err := os.Stat(filepath.Join(out, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s not pruned", name)
		}
	}
	if _, err := os.Stat(filepath.Join(out, "chapter-1.pdf")); err != nil {
		t.Errorf("engine output pruned: %v", err)
	}
	if _, err := os.Stat(servedPDF(out, builds[1])); err != nil {
		t.Errorf("previous build pruned: %v", err)
	}
	if cur, ok := readCurrent(out); !ok || cur != builds[2] {
		t.Errorf("current %q %v", cur, ok)
	}
}

func TestStatusBeforeFirstBuild(t *testing.T) {
	h := newHarness(t, 5, 60_000)
	b, _ := json.Marshal(h.s.Status("p"))
	if string(b) != `{"state":"idle","counts":{"errors":0,"warnings":0,"infos":0}}` {
		t.Fatalf("status %s", b)
	}
}

func TestStopWhileQueuedAgreesWithStatus(t *testing.T) {
	h := newHarness(t, 60_000, 60_000)
	h.s.Notify("p")
	h.nextEvent(t, StateQueued)
	h.s.Stop("p")
	e := h.nextEvent(t, StateError)
	if st := h.s.Status("p"); st.State != StateError || !strings.Contains(e.Message, "stopped") {
		t.Fatalf("no build yet: status %+v event %+v", st, e)
	}

	h.s.CompileNow("p", false)
	done := h.nextEvent(t, StateDone)
	h.s.Notify("p")
	h.nextEvent(t, StateQueued)
	h.s.Stop("p")
	e = h.nextEvent(t, StateDone)
	if st := h.s.Status("p"); st.State != StateDone || st.BuildID != done.BuildID || e.BuildID != done.BuildID || e.Message == "" {
		t.Fatalf("after a build: status %+v event %+v", st, e)
	}
}

func TestTimerHonoursAutoCompileOff(t *testing.T) {
	h := newHarness(t, 50, 60_000)
	h.s.Notify("p")
	h.nextEvent(t, StateQueued)
	h.mu.Lock()
	h.prefs.AutoCompile = false
	h.mu.Unlock()
	e := h.nextEvent(t, StateError)
	if !strings.Contains(e.Message, "Auto compile is off") {
		t.Fatalf("event %+v", e)
	}
	if runs, _ := h.r.snapshot(); len(runs) != 0 {
		t.Fatalf("compiled with auto-compile off: %+v", runs)
	}
}

func TestPanicBecomesCompileError(t *testing.T) {
	h := newHarness(t, 5, 60_000)
	h.r.panics = true
	h.s.CompileNow("p", false)
	if e := h.nextEvent(t, StateError); !strings.Contains(e.Message, "log parser bug") {
		t.Fatalf("event %+v", e)
	}
	h.r.mu.Lock()
	h.r.panics = false
	h.r.mu.Unlock()
	h.s.CompileNow("p", false)
	h.nextEvent(t, StateDone)
}

func TestCompileTellsStoreAndSweepsWrappers(t *testing.T) {
	h := newHarness(t, 5, 60_000)
	stale := filepath.Join(h.dir, ".~begbeg-old.tex")
	os.WriteFile(stale, []byte("x"), 0o644)
	h.s.CompileNow("p", false)
	h.nextEvent(t, StateDone)
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stale wrapper left")
	}
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	if fmt.Sprint(h.store.compiling) != "[true false]" {
		t.Fatalf("SetCompiling calls %v", h.store.compiling)
	}
}

func TestForwardAndInverseThroughScheduler(t *testing.T) {
	h := newHarness(t, 5, 60_000)
	if _, err := h.s.Forward("p", "main.tex", 22, 0); !errors.Is(err, ErrNoSyncTeX) {
		t.Fatalf("err %v before any build", err)
	}
	out := filepath.Join(h.dir, ".begbeg", "build")
	os.MkdirAll(out, 0o755)
	os.WriteFile(servedPDF(out, "abc-1"), []byte("%PDF"), 0o644)
	os.WriteFile(filepath.Join(out, currentName), []byte("abc-1"), 0o644)
	rewriteSynctex(t, "article.synctex.gz", "/w/sp/my art", h.dir, servedSynctex(out, "abc-1"))

	box, err := h.s.Forward("p", "main.tex", 25, 0)
	if err != nil || box.Page != 1 || box.W <= 0 {
		t.Fatalf("forward %+v %v", box, err)
	}
	pos, err := h.s.Inverse("p", box.Page, box.X+2, box.Y+box.H/2)
	if err != nil || pos.File != "main.tex" || pos.Line != 25 {
		t.Fatalf("inverse %+v %v", pos, err)
	}
	if _, err := h.s.Forward("p", "other.tex", 1, 0); !errors.Is(err, ErrNoMatch) {
		t.Fatalf("unknown file: %v", err)
	}
	if _, err := h.s.Forward("p", "../etc/passwd", 1, 0); err == nil {
		t.Fatal("accepted an unsafe path")
	}
}

func TestShellSafePercent(t *testing.T) {
	if got, want := shellSafe("C:/Users/%USERNAME%/paper"), runtime.GOOS != "windows"; got != want {
		t.Fatalf("shellSafe with %%VAR%% = %v, want %v", got, want)
	}
}
