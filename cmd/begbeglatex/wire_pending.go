//go:build !wired

package main

// Stand-ins used until internal/compile and internal/engine provide their
// constructors; build with -tags wired for the real wiring in wire.go. Delete this file and
// the build tag in wire.go once those packages land.

import (
	"context"
	"errors"

	"github.com/begbeglatex/begbeglatex/internal/comments"
	"github.com/begbeglatex/begbeglatex/internal/compile"
	"github.com/begbeglatex/begbeglatex/internal/engine"
	"github.com/begbeglatex/begbeglatex/internal/events"
	"github.com/begbeglatex/begbeglatex/internal/git"
	"github.com/begbeglatex/begbeglatex/internal/history"
	"github.com/begbeglatex/begbeglatex/internal/prefs"
	"github.com/begbeglatex/begbeglatex/internal/project"
)

var errPending = errors.New("not available in this build")

func wire(projectsDir, appData string, bus *events.Bus, _ func() prefs.Prefs) (*components, error) {
	store, err := project.NewStore(projectsDir, appData, bus, func(string) {})
	if err != nil {
		return nil, err
	}
	return &components{
		Projects:  store,
		Scheduler: pendingScheduler{},
		Engine:    pendingEngine{},
		History:   history.NewStore(store),
		Comments:  comments.NewStore(store),
		Git:       git.NewClient(store),
	}, nil
}

type pendingScheduler struct{}

func (pendingScheduler) Notify(string)           {}
func (pendingScheduler) CompileNow(string, bool) {}
func (pendingScheduler) Stop(string)             {}
func (pendingScheduler) Status(string) compile.Status {
	return compile.Status{State: compile.StateIdle}
}
func (pendingScheduler) LastPDF(string) (string, string, bool)    { return "", "", false }
func (pendingScheduler) LastResult(string) (compile.Result, bool) { return compile.Result{}, false }
func (pendingScheduler) Close()                                   {}
func (pendingScheduler) Forward(string, string, int, int) (compile.SyncBox, error) {
	return compile.SyncBox{}, errPending
}
func (pendingScheduler) Inverse(string, int, float64, float64) (compile.SyncPos, error) {
	return compile.SyncPos{}, errPending
}

type pendingEngine struct{}

func (pendingEngine) Info(context.Context) engine.Info { return engine.Info{} }
func (pendingEngine) EnsureTectonic(context.Context, engine.Progress) (string, error) {
	return "", errPending
}
func (pendingEngine) LatexmkPath() (string, bool) { return "", false }
