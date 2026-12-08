package compile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/engine"
	"github.com/begbeglatex/begbeglatex/internal/events"
	"github.com/begbeglatex/begbeglatex/internal/fsutil"
	"github.com/begbeglatex/begbeglatex/internal/paths"
	"github.com/begbeglatex/begbeglatex/internal/prefs"
	"github.com/begbeglatex/begbeglatex/internal/project"
)

// A good build is served from copies named after its build ID in the build dir:
// .served-<buildId>.pdf and .served-<buildId>.synctex.gz. Every build gets new files, because
// Windows cannot replace a file the server is still sending. The current and the previous
// build are kept, and currentName holds the current build's ID for the next session. The
// prefix keeps the copies apart from engine outputs: a main named chapter-1.tex writes
// chapter-1.pdf to the same folder.
const (
	currentName  = "current"
	servedPrefix = ".served-"
)

var (
	buildIDRE = regexp.MustCompile(`^[0-9a-z]+-[0-9]+$`)
	servedRE  = regexp.MustCompile(`^\.served-([0-9a-z]+-[0-9]+)\.(pdf|synctex\.gz)$`)
)

// legacyServed are the served copies older versions kept; they are removed with the first
// new build.
var legacyServed = []string{"last.pdf", "last.synctex.gz"}

func servedPDF(outDir, buildID string) string {
	return filepath.Join(outDir, servedPrefix+buildID+".pdf")
}

func servedSynctex(outDir, buildID string) string {
	return filepath.Join(outDir, servedPrefix+buildID+".synctex.gz")
}

// maxWaitFactor bounds the debounce: someone typing without pause still gets a fast pass
// every maxWaitFactor*compileDelayMs instead of never.
const maxWaitFactor = 3

type scheduler struct {
	store     project.Store
	prefs     func() prefs.Prefs
	bus       *events.Bus
	runnerFor func(project.Settings) (Runner, error)

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	epoch  string

	mu       sync.Mutex
	projects map[string]*projState
	closed   bool
	seq      uint64
}

type projState struct {
	timer        *time.Timer
	timerGen     uint64
	pendingSince time.Time // start of the current debounce window; zero when none

	running  bool
	swept    bool // stale wrappers removed before the first compile of this session
	cancel   context.CancelFunc
	stopped  bool
	dirty    bool // a change or request arrived during the running compile
	wantFull bool // a full pass was asked for explicitly
	needFull bool // edits since the last full pass
	lastEdit time.Time
	focus    string

	status      Status
	beforeQueue Status // restored when a queued compile is dropped
	result      Result
	hasResult   bool
	pdf         string
	pdfBuild    string

	sync      *synctexData
	syncBuild string
}

// NewScheduler returns the continuous compile scheduler. prefs is read on every decision,
// so changed preferences apply to the next compile.
func NewScheduler(store project.Store, eng engine.Manager, prefs func() prefs.Prefs, bus *events.Bus) Scheduler {
	return newScheduler(store, prefs, bus, defaultRunner(eng))
}

func newScheduler(store project.Store, p func() prefs.Prefs, bus *events.Bus, runnerFor func(project.Settings) (Runner, error)) *scheduler {
	ctx, cancel := context.WithCancel(context.Background())
	if bus == nil {
		bus = &events.Bus{}
	}
	return &scheduler{
		store:     store,
		prefs:     p,
		bus:       bus,
		runnerFor: runnerFor,
		ctx:       ctx,
		cancel:    cancel,
		// Build IDs cache-bust the PDF URL, so they must not repeat across restarts.
		epoch:    strconv.FormatInt(time.Now().UnixMilli(), 36),
		projects: map[string]*projState{},
	}
}

func (s *scheduler) state(id string) *projState {
	st := s.projects[id]
	if st == nil {
		st = &projState{status: Status{State: StateIdle}}
		s.projects[id] = st
	}
	return st
}

func ms(n int) time.Duration { return time.Duration(n) * time.Millisecond }

func (s *scheduler) Notify(id string) {
	p := s.prefs()
	if !p.AutoCompile {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	st := s.state(id)
	now := time.Now()
	st.lastEdit = now
	st.needFull = true
	if st.running {
		st.dirty = true
		return
	}
	delay := ms(p.CompileDelayMs)
	if st.pendingSince.IsZero() {
		st.pendingSince = now
	} else if left := st.pendingSince.Add(maxWaitFactor * delay).Sub(now); left < delay {
		delay = max(left, 0)
	}
	s.arm(id, st, delay)
	s.setQueued(id, st)
}

func (s *scheduler) setQueued(id string, st *projState) {
	if st.status.State == StateQueued {
		return
	}
	st.beforeQueue = st.status
	st.status.State = StateQueued
	s.publish(id, st, "")
}

// unqueue drops a queued compile. The status goes back to the last finished build, or to an
// error when there is none, and the event says the same, so a client that reloads the status
// sees what the events showed. Caller holds s.mu.
func (s *scheduler) unqueue(id string, st *projState, msg string) {
	if st.status.State != StateQueued {
		return
	}
	st.status = st.beforeQueue
	if st.status.State != StateDone && st.status.State != StateError {
		st.status.State = StateError
	}
	s.publish(id, st, msg)
}

// arm (re)starts the project's single timer. The generation check makes a timer that fired
// just before being replaced a no-op.
func (s *scheduler) arm(id string, st *projState, d time.Duration) {
	s.disarm(st)
	gen := st.timerGen
	st.timer = time.AfterFunc(d, func() { s.onTimer(id, gen) })
}

func (s *scheduler) disarm(st *projState) {
	st.timerGen++
	if st.timer != nil {
		st.timer.Stop()
		st.timer = nil
	}
}

func (s *scheduler) onTimer(id string, gen uint64) {
	p := s.prefs()
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.projects[id]
	if s.closed || st == nil || st.timerGen != gen {
		return
	}
	st.timer = nil
	st.pendingSince = time.Time{}
	if st.running {
		st.dirty = true
		return
	}
	if !st.needFull && !st.wantFull && st.status.State != StateQueued {
		return
	}
	if !p.AutoCompile && !st.wantFull {
		st.needFull = false
		s.unqueue(id, st, "Auto compile is off.")
		return
	}
	s.start(id, st, st.wantFull || time.Since(st.lastEdit) >= ms(p.FullPassIdleMs), p)
}

func (s *scheduler) CompileNow(id string, full bool) {
	p := s.prefs()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	st := s.state(id)
	s.disarm(st)
	st.pendingSince = time.Time{}
	if full {
		st.wantFull = true
	}
	if st.running {
		st.dirty = true
		return
	}
	s.start(id, st, st.wantFull, p)
}

// start launches a compile. Caller holds s.mu and has checked that none is running.
func (s *scheduler) start(id string, st *projState, full bool, p prefs.Prefs) {
	phase := PhaseFast
	if full {
		phase = PhaseFull
		st.wantFull = false
		st.needFull = false
	}
	s.seq++
	buildID := s.epoch + "-" + strconv.FormatUint(s.seq, 10)
	var (
		ctx    context.Context
		cancel context.CancelFunc
	)
	timeout := time.Duration(p.CompileTimeoutSec) * time.Second
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(s.ctx, timeout)
	} else {
		ctx, cancel = context.WithCancel(s.ctx)
	}
	st.running, st.cancel, st.stopped, st.dirty = true, cancel, false, false
	st.status = Status{State: StateRunning, Phase: phase, BuildID: buildID, Counts: st.status.Counts}
	s.publish(id, st, "")
	sweep := !st.swept
	st.swept = true
	s.wg.Add(1)
	go s.run(ctx, id, buildID, phase, st.focus, timeout, sweep)
}

func (s *scheduler) run(ctx context.Context, id, buildID string, phase Phase, focus string, timeout time.Duration, sweep bool) {
	defer s.wg.Done()
	begin := time.Now()
	s.store.SetCompiling(id, true)
	res, outDir, err := s.build(ctx, id, buildID, phase, focus, sweep)
	s.store.SetCompiling(id, false)
	dur := time.Since(begin).Milliseconds()
	// After a failure the last good build may be one a previous session left.
	var diskGood string
	if outDir != "" {
		diskGood, _ = readCurrent(outDir)
	}

	p := s.prefs()
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.projects[id]
	st.cancel()
	st.running, st.cancel = false, nil

	msg := ""
	if err != nil {
		switch {
		case st.stopped:
			msg = "Compile stopped."
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			msg = fmt.Sprintf("Compile timed out after %s.", timeout)
		case s.closed:
			msg = "Compile cancelled: the app is shutting down."
		default:
			msg = err.Error()
		}
		res.Entries = append(res.Entries, LogEntry{Level: levelError, Message: msg})
		if res.Log == "" {
			res.Log = msg
		}
	}
	res.DurationMs = dur
	st.result, st.hasResult = res, true

	state := StateDone
	if err != nil || !res.OK {
		state = StateError
	}
	st.status = Status{State: state, Phase: phase, BuildID: buildID, DurationMs: dur, Counts: countEntries(res.Entries)}
	if state == StateDone {
		st.pdf, st.pdfBuild = servedPDF(outDir, buildID), buildID
	} else if st.pdf == "" && diskGood != "" {
		st.pdf, st.pdfBuild = servedPDF(outDir, diskGood), diskGood
	}
	s.publish(id, st, msg)

	if s.closed {
		return
	}
	// Stop clears dirty and needFull, so after a stop only a newer request starts a run.
	switch {
	case st.dirty:
		// Changes arrived mid-compile: one more run, at once, with the latest files.
		s.start(id, st, st.wantFull || time.Since(st.lastEdit) >= ms(p.FullPassIdleMs), p)
	case st.needFull && p.AutoCompile:
		s.arm(id, st, max(st.lastEdit.Add(ms(p.FullPassIdleMs)).Sub(time.Now()), 0))
	}
}

// build compiles and promotes a good result. A panic in a runner or the log parser fails
// this compile only; the scheduler and the server keep running.
func (s *scheduler) build(ctx context.Context, id, buildID string, phase Phase, focus string, sweep bool) (res Result, outDir string, err error) {
	defer func() {
		if r := recover(); r != nil {
			res, err = Result{}, fmt.Errorf("internal error during compile: %v", r)
		}
	}()
	res, outDir, err = s.compile(ctx, id, phase, focus, sweep)
	if err == nil && res.OK {
		err = promote(res, outDir, buildID)
	}
	return res, outDir, err
}

func (s *scheduler) compile(ctx context.Context, id string, phase Phase, focus string, sweep bool) (Result, string, error) {
	dir, err := s.store.Dir(id)
	if err != nil {
		return Result{}, "", err
	}
	outDir := buildDir(dir)
	settings, err := s.store.Settings(id)
	if err != nil {
		return Result{}, outDir, err
	}
	if sweep {
		removeStaleWrappers(dir, settings.MainFile)
	}
	runner, err := s.runnerFor(settings)
	if err != nil {
		return Result{}, outDir, err
	}
	job := Job{ProjectDir: dir, MainFile: settings.MainFile, Settings: settings, Phase: phase, OutDir: outDir, FocusFile: focus}
	res, err := runner.Run(ctx, job)
	return res, outDir, err
}

func buildDir(projectDir string) string { return filepath.Join(projectDir, paths.Reserved, "build") }

// promote copies the PDF and SyncTeX of a successful run to the served copies of buildID, so
// a later failed run cannot take the PDF away, then drops served builds older than the
// previous one.
func promote(res Result, outDir, buildID string) error {
	prev, _ := readCurrent(outDir)
	if err := copyFileAtomic(res.PDFPath, servedPDF(outDir, buildID)); err != nil {
		return fmt.Errorf("keep PDF: %w", err)
	}
	if res.SynctexPath != "" {
		if err := copyFileAtomic(res.SynctexPath, servedSynctex(outDir, buildID)); err != nil {
			return fmt.Errorf("keep SyncTeX: %w", err)
		}
	}
	if err := fsutil.WriteFileAtomic(filepath.Join(outDir, currentName), []byte(buildID), 0o644); err != nil {
		return fmt.Errorf("keep PDF: %w", err)
	}
	pruneServed(outDir, buildID, prev)
	return nil
}

// readCurrent returns the build ID currentName points at, if its PDF is still there.
func readCurrent(outDir string) (string, bool) {
	fi, ok := fsutil.RegularFile(filepath.Join(outDir, currentName))
	if !ok || fi.Size() > 64 {
		return "", false
	}
	b, err := os.ReadFile(filepath.Join(outDir, currentName))
	if err != nil {
		return "", false
	}
	id := strings.TrimSpace(string(b))
	if !buildIDRE.MatchString(id) {
		return "", false
	}
	if _, ok := fsutil.RegularFile(servedPDF(outDir, id)); !ok && !migrateServed(outDir, id) {
		return "", false
	}
	return id, true
}

// migrateServed renames the unprefixed copies an older version served for id.
func migrateServed(outDir, id string) bool {
	old := filepath.Join(outDir, id+".pdf")
	if _, ok := fsutil.RegularFile(old); !ok {
		return false
	}
	if err := os.Rename(old, servedPDF(outDir, id)); err != nil {
		return false
	}
	if _, ok := fsutil.RegularFile(filepath.Join(outDir, id+".synctex.gz")); ok {
		os.Rename(filepath.Join(outDir, id+".synctex.gz"), servedSynctex(outDir, id))
	}
	return true
}

// pruneServed removes served copies of every build but keep. A file still being sent may
// refuse removal on Windows; the next build retries.
func pruneServed(outDir string, keep ...string) {
	entries, err := os.ReadDir(outDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if slices.Contains(legacyServed, name) {
			os.Remove(filepath.Join(outDir, name))
			continue
		}
		if m := servedRE.FindStringSubmatch(name); m != nil && !slices.Contains(keep, m[1]) {
			os.Remove(filepath.Join(outDir, name))
		}
	}
}

func copyFileAtomic(src, dst string) (err error) {
	if filepath.Clean(src) == filepath.Clean(dst) {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), fsutil.TempPrefix+"*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	if _, err = io.Copy(tmp, in); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dst)
}

func (s *scheduler) Stop(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.projects[id]
	if st == nil {
		return
	}
	s.disarm(st)
	st.pendingSince = time.Time{}
	st.dirty, st.wantFull, st.needFull = false, false, false
	if st.running {
		st.stopped = true
		st.cancel()
		return
	}
	s.unqueue(id, st, "Compile stopped.")
}

func (s *scheduler) Status(id string) Status {
	_, good, _ := s.LastPDF(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Status{State: StateIdle}
	if ps := s.projects[id]; ps != nil {
		st = ps.status
	}
	st.LastGoodBuildID = good
	return st
}

// LastPDF returns <build dir>/.served-<buildId>.pdf of the last good build. The file is never
// rewritten in place; it is deleted once two newer builds succeeded.
func (s *scheduler) LastPDF(id string) (string, string, bool) {
	s.mu.Lock()
	if st := s.projects[id]; st != nil && st.pdf != "" {
		defer s.mu.Unlock()
		return st.pdf, st.pdfBuild, true
	}
	s.mu.Unlock()
	// Nothing compiled in this session: serve the PDF a previous session left behind.
	dir, err := s.store.Dir(id)
	if err != nil {
		return "", "", false
	}
	outDir := buildDir(dir)
	if build, ok := readCurrent(outDir); ok {
		return servedPDF(outDir, build), build, true
	}
	return "", "", false
}

// BuildPDF returns the PDF of buildID while it is still kept: the current and the previous
// good build.
func (s *scheduler) BuildPDF(id, buildID string) (string, bool) {
	if !buildIDRE.MatchString(buildID) {
		return "", false
	}
	dir, err := s.store.Dir(id)
	if err != nil {
		return "", false
	}
	p := servedPDF(buildDir(dir), buildID)
	if _, ok := fsutil.RegularFile(p); !ok {
		return "", false
	}
	return p, true
}

// servedBuild returns the build dir and ID of the last good build, this session or before.
func (s *scheduler) servedBuild(id string) (string, string, bool) {
	p, build, ok := s.LastPDF(id)
	if !ok {
		return "", "", false
	}
	return filepath.Dir(p), build, true
}

func (s *scheduler) LastResult(id string) (Result, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st := s.projects[id]; st != nil && st.hasResult {
		return st.result, true
	}
	return Result{}, false
}

func (s *scheduler) SetFocusFile(id, rel string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.state(id).focus = rel
	}
}

// syncFor returns the parsed SyncTeX of the last good build, the path mapper for it and the
// tag -> project file table, parsing at most once per build.
func (s *scheduler) syncFor(id string) (*synctexData, map[int]string, error) {
	dir, err := s.store.Dir(id)
	if err != nil {
		return nil, nil, err
	}
	settings, err := s.store.Settings(id)
	if err != nil {
		return nil, nil, err
	}
	outDir, build, ok := s.servedBuild(id)
	if !ok {
		return nil, nil, ErrNoSyncTeX
	}
	synPath := servedSynctex(outDir, build)
	if _, ok := fsutil.RegularFile(synPath); !ok {
		return nil, nil, ErrNoSyncTeX
	}
	key := build

	s.mu.Lock()
	st := s.state(id)
	data := st.sync
	if st.syncBuild != key {
		data = nil
	}
	s.mu.Unlock()

	if data == nil {
		if data, err = parseSynctexFile(synPath); err != nil {
			return nil, nil, fmt.Errorf("%w: %v", ErrNoSyncTeX, err)
		}
		s.mu.Lock()
		st.sync, st.syncBuild = data, key
		s.mu.Unlock()
	}

	baseDir := dir
	if abs, _, err := paths.Resolve(dir, settings.MainFile); err == nil {
		baseDir = filepath.Dir(abs)
	}
	pm := newPathMapper(dir, baseDir)
	files := make(map[int]string, len(data.inputs))
	for tag, name := range data.inputs {
		if rel, ok := pm.rel(name); ok {
			files[tag] = rel
		}
	}
	return data, files, nil
}

func (s *scheduler) Forward(id, file string, line, col int) (SyncBox, error) {
	rel, err := paths.Clean(file, false)
	if err != nil {
		return SyncBox{}, err
	}
	data, files, err := s.syncFor(id)
	if err != nil {
		return SyncBox{}, err
	}
	tags := map[int]bool{}
	for tag, f := range files {
		if sameFile(f, rel) {
			tags[tag] = true
		}
	}
	box, ok := data.forward(tags, line)
	if !ok {
		return SyncBox{}, ErrNoMatch
	}
	return box, nil
}

func (s *scheduler) Inverse(id string, page int, x, y float64) (SyncPos, error) {
	data, files, err := s.syncFor(id)
	if err != nil {
		return SyncPos{}, err
	}
	tags := make(map[int]bool, len(files))
	for tag := range files {
		tags[tag] = true
	}
	tag, line, ok := data.inverse(tags, page, x, y)
	if !ok {
		return SyncPos{}, ErrNoMatch
	}
	return SyncPos{File: files[tag], Line: line}, nil
}

func (s *scheduler) Close() {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		for _, st := range s.projects {
			s.disarm(st)
			if st.cancel != nil {
				st.cancel()
			}
		}
	}
	s.mu.Unlock()
	s.cancel()
	s.wg.Wait()
}

// publish sends the project's status as a compile event. Caller holds s.mu.
func (s *scheduler) publish(id string, ps *projState, msg string) {
	ps.status.LastGoodBuildID = ps.pdfBuild
	st := ps.status
	c := st.Counts
	s.bus.Publish(events.Event{
		Type: events.TypeCompile, ProjectID: id, State: string(st.State), Phase: string(st.Phase),
		BuildID: st.BuildID, LastGoodBuildID: st.LastGoodBuildID, DurationMs: st.DurationMs,
		Counts: &c, Message: msg,
	})
}
