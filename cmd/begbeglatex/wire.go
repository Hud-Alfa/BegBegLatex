package main

import (
	"log/slog"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/begbeglatex/begbeglatex/internal/comments"
	"github.com/begbeglatex/begbeglatex/internal/compile"
	"github.com/begbeglatex/begbeglatex/internal/engine"
	"github.com/begbeglatex/begbeglatex/internal/events"
	"github.com/begbeglatex/begbeglatex/internal/git"
	"github.com/begbeglatex/begbeglatex/internal/history"
	"github.com/begbeglatex/begbeglatex/internal/prefs"
	"github.com/begbeglatex/begbeglatex/internal/project"
)

func wire(projectsDir, appData string, bus *events.Bus, prefsFn func() prefs.Prefs, log *slog.Logger) (*components, error) {
	eng := engine.NewManager(appData, bus)
	// The store reports external edits through onChange, but the scheduler needs the store
	// first; the late-bound pointer breaks the cycle.
	var sched atomic.Pointer[compile.Scheduler]
	store, err := project.NewStore(projectsDir, appData, bus, func(id string) {
		if s := sched.Load(); s != nil {
			(*s).Notify(id)
		}
	})
	if err != nil {
		return nil, err
	}
	sc := compile.NewScheduler(store, eng, prefsFn, bus)
	sched.Store(&sc)

	if list, err := store.List(); err == nil {
		for _, p := range list {
			if st, err := store.Settings(p.ID); err == nil && st.FocusFile != "" {
				sc.SetFocusFile(p.ID, st.FocusFile)
			}
		}
	}

	hist := history.NewStore(store)
	c := &components{
		Projects:  store,
		Scheduler: sc,
		Engine:    eng,
		History:   hist,
		Comments:  comments.NewStore(store),
		Git: git.NewClient(filepath.Join(appData, "git-hooks"), git.WithIdentity(func() (string, string) {
			p := prefsFn()
			return p.AuthorName, p.AuthorEmail
		})),
	}
	c.stopAuto = autoSnapshots(bus, store, hist, log)
	return c, nil
}

// autoSnapshots takes a history snapshot after every successful full compile. It runs off
// the event bus so the scheduler stays unaware of history; a dropped event only skips one
// snapshot, and Auto itself rate-limits.
func autoSnapshots(bus *events.Bus, store project.Store, hist history.Store, log *slog.Logger) (stop func()) {
	ch := bus.Subscribe()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for e := range ch {
			if e.Type != events.TypeCompile || e.State != events.StateDone || e.Phase != string(compile.PhaseFull) {
				continue
			}
			dir, err := store.Dir(e.ProjectID)
			if err != nil {
				continue
			}
			if _, _, err := hist.Auto(dir); err != nil {
				log.Warn("auto snapshot failed", "project", e.ProjectID, "err", err)
			}
		}
	}()
	return func() {
		bus.Unsubscribe(ch)
		wg.Wait()
	}
}
