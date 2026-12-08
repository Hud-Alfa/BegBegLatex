package project

import (
	"io/fs"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/events"
	"github.com/begbeglatex/begbeglatex/internal/fsutil"
)

type fileState struct {
	mtime int64
	size  int64
	dir   bool
}

type watcher struct {
	refs int
	stop chan struct{}
}

// CompileQuiet is how long after a compile the watcher holds back onChange. Engine outputs
// seen in that window are dropped; any other change fires one onChange once it is over.
const CompileQuiet = time.Second

func (s *store) SetCompiling(id string, running bool) {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	if running {
		s.compiling[id] = time.Time{}
	} else {
		s.compiling[id] = time.Now()
	}
}

// compileQuiet reports whether a compile of id is running or ended within CompileQuiet.
func (s *store) compileQuiet(id string) bool {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	ended, ok := s.compiling[id]
	return ok && (ended.IsZero() || time.Since(ended) < CompileQuiet)
}

func (s *store) Watch(id string) error {
	root, err := s.Dir(id)
	if err != nil {
		return err
	}
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	if w, ok := s.watchers[id]; ok {
		w.refs++
		return nil
	}
	w := &watcher{refs: 1, stop: make(chan struct{})}
	s.watchers[id] = w
	initial := scan(root)
	go s.poll(id, root, w.stop, initial)
	return nil
}

func (s *store) Unwatch(id string) {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	w, ok := s.watchers[id]
	if !ok {
		return
	}
	if w.refs--; w.refs <= 0 {
		close(w.stop)
		delete(s.watchers, id)
	}
}

// stopWatcher ends polling regardless of subscribers. It does not wait for the poll goroutine,
// which may be inside onChange calling back into the store.
func (s *store) stopWatcher(id string) {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	if w, ok := s.watchers[id]; ok {
		close(w.stop)
		delete(s.watchers, id)
	}
}

func scan(root string) map[string]fileState {
	m := map[string]fileState{}
	walkProject(root, func(rel string, info fs.FileInfo) {
		st := fileState{dir: info.IsDir()}
		if !st.dir {
			st.mtime, st.size = info.ModTime().UnixNano(), info.Size()
		}
		m[rel] = st
	})
	return m
}

func (s *store) poll(id, root string, stop <-chan struct{}, prev map[string]fileState) {
	t := time.NewTicker(s.pollInterval)
	defer t.Stop()
	// deferred is set when a real edit arrived while a compile was running or had just ended;
	// it turns into one onChange once the quiet window is over.
	deferred := false
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		cur := scan(root)
		var changed []string
		for p, st := range cur {
			if old, ok := prev[p]; !ok || old != st {
				changed = append(changed, p)
			}
		}
		for p := range prev {
			if _, ok := cur[p]; !ok {
				changed = append(changed, p)
			}
		}
		prev = cur
		external := changed[:0]
		var job string
		if len(changed) > 0 {
			if st, err := s.Settings(id); err == nil {
				job = strings.TrimSuffix(st.MainFile, path.Ext(st.MainFile))
			}
		}
		for _, p := range changed {
			if !s.isSelf(id, p) && !isBuildOutput(p, job) {
				external = append(external, p)
			}
		}
		quiet := s.compileQuiet(id)
		fire := false
		if !quiet && deferred {
			fire, deferred = true, false
		}
		if len(external) > 0 {
			select {
			case <-stop:
				return // removed while scanning
			default:
			}
			sort.Strings(external)
			if s.bus != nil {
				s.bus.Publish(events.Event{Type: events.TypeFS, ProjectID: id, Paths: external})
			}
			if !quiet {
				fire = true
			} else if slices.ContainsFunc(external, func(p string) bool { return !isEngineOutput(p, job) }) {
				deferred = true
			}
		}
		if fire {
			s.onChange(id)
		}
	}
}

// buildExts are outputs a LaTeX run may leave next to the main file. The build normally goes
// to .begbeg/build, but packages that write their own files, or a latexmk run outside the
// app, put them in the project; reacting to them would recompile forever.
var buildExts = []string{
	".aux", ".log", ".pdf", ".synctex", ".synctex.gz", ".fls", ".fdb_latexmk", ".out", ".toc",
	".lof", ".lot", ".blg", ".bcf", ".run.xml", ".xdv", ".nav", ".snm", ".vrb", ".idx", ".ilg", ".ind",
}

// isBuildOutput reports whether rel is a compiler output of job (the main file without its
// extension, project-relative). Wrapper mains and their outputs carry fsutil.TempPrefix and
// are already left out of scans.
func isBuildOutput(rel, job string) bool {
	if job == "" || !strings.HasPrefix(rel, job+".") {
		return false
	}
	ext := rel[len(job):]
	for _, e := range buildExts {
		if strings.EqualFold(ext, e) {
			return true
		}
	}
	return false
}

// engineExts are files packages write as <jobname>.<ext> while a compile runs (minted,
// pythontex, tikz externalize, \write18 helpers).
var engineExts = []string{
	".pyg", ".pygtex", ".pygstyle", ".pytxcode", ".md5", ".dpth", ".dep", ".w18", ".cpt",
	".mps", ".auxlock", ".listing", ".figlist", ".makefile",
}

// externalizeRE matches tikz externalize's <jobname>-figure<N> files, which land under
// whatever prefix folder the document configures.
var externalizeRE = regexp.MustCompile(`^-figure[0-9]+\.(md5|dpth|dep|log|pdf)$`)

// isEngineOutput reports whether a change seen during a compile is the engine's own write.
// Only names the engine derives from the job name (job is the main file without its
// extension) count; anything else, such as a hand-edited data.table, may be the user's and
// is left for the onChange after the compile.
func isEngineOutput(rel, job string) bool {
	var jobs []string
	if job != "" {
		base := strings.ToLower(path.Base(job))
		// Tectonic compiles a generated wrapper whose job name carries the temp prefix.
		jobs = []string{base, strings.ToLower(fsutil.TempPrefix) + base}
	}
	segs := strings.Split(strings.ToLower(rel), "/")
	for _, seg := range segs[:len(segs)-1] {
		if seg == "_minted" || seg == "svg-inkscape" {
			return true
		}
		for _, j := range jobs {
			if seg == "_minted-"+j || seg == "pythontex-files-"+j {
				return true
			}
		}
	}
	name := segs[len(segs)-1]
	for _, j := range jobs {
		rest, ok := strings.CutPrefix(name, j)
		if !ok {
			continue
		}
		if ext, ok := strings.CutPrefix(rest, "."); ok {
			// pgfplots writes <jobname>.<id>.gnuplot and .table, with id "pgf-plot" by default.
			if strings.HasSuffix(ext, ".gnuplot") || strings.HasSuffix(ext, ".table") {
				return true
			}
			for _, e := range slices.Concat(buildExts, engineExts) {
				// A PDF named after the job is a build output only beside the main file, which
				// isBuildOutput already handles.
				if e != ".pdf" && "."+ext == e {
					return true
				}
			}
		}
		if strings.HasPrefix(rest, "-gnuplottex-fig") || externalizeRE.MatchString(rest) {
			return true
		}
	}
	return false
}
