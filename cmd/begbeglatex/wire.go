//go:build wired

package main

import (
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

func wire(projectsDir, appData string, bus *events.Bus, prefsFn func() prefs.Prefs) (*components, error) {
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
	return &components{
		Projects:  store,
		Scheduler: sc,
		Engine:    eng,
		History:   history.NewStore(store),
		Comments:  comments.NewStore(store),
		Git:       git.NewClient(store),
	}, nil
}
