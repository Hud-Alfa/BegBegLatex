package main

import (
	"github.com/begbeglatex/begbeglatex/internal/comments"
	"github.com/begbeglatex/begbeglatex/internal/compile"
	"github.com/begbeglatex/begbeglatex/internal/engine"
	"github.com/begbeglatex/begbeglatex/internal/git"
	"github.com/begbeglatex/begbeglatex/internal/history"
	"github.com/begbeglatex/begbeglatex/internal/project"
)

// components are the backend services handed to the HTTP server.
type components struct {
	Projects  project.Store
	Scheduler compile.Scheduler
	Engine    engine.Manager
	History   history.Store
	Comments  comments.Store
	Git       git.Client

	stopAuto func()
}

// Close stops compiles first, so the last compile event still reaches the snapshot loop.
func (c *components) Close() {
	c.Scheduler.Close()
	if c.stopAuto != nil {
		c.stopAuto()
	}
}
