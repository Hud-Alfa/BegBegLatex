// Package compile runs LaTeX builds and schedules continuous recompilation.
package compile

import (
	"context"

	"github.com/begbeglatex/begbeglatex/internal/events"
	"github.com/begbeglatex/begbeglatex/internal/project"
)

// Phase is the kind of pass: fast while edits keep coming, full once the user is idle.
type Phase string

const (
	PhaseFast Phase = "fast"
	PhaseFull Phase = "full"
)

// Job describes one compile.
type Job struct {
	ProjectDir string
	// MainFile is the project's main file, project-relative. Runners generate the wrapper
	// main for draft and focus mode themselves.
	MainFile string
	Settings project.Settings
	Phase    Phase
	// OutDir is absolute, normally <ProjectDir>/.begbeg/build.
	OutDir string
	// FocusFile is the project-relative file open in the editor; focus mode compiles only it
	// (\includeonly). Empty when unknown.
	FocusFile string
}

// LogEntry is one parsed log message. Level is "error", "warning" or "info".
type LogEntry struct {
	Level   string `json:"level"`
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"` // 0 when unknown
	Message string `json:"message"`
}

// Result is the outcome of a finished compile.
type Result struct {
	// OK is true when a PDF was produced. LaTeX errors with a PDF still count as OK.
	OK          bool
	PDFPath     string
	SynctexPath string
	Log         string
	Entries     []LogEntry
	DurationMs  int64
}

// Runner runs one engine. A LaTeX failure is reported in Result with a nil error; the
// error is for failures to run at all (engine missing, cancelled, timeout).
type Runner interface {
	Run(ctx context.Context, job Job) (Result, error)
}

// State of a project's compile, as shown by Status. Values match the SSE compile states,
// plus StateIdle before the first compile.
type State string

const (
	StateIdle    State = "idle"
	StateQueued  State = events.StateQueued
	StateRunning State = events.StateRunning
	StateDone    State = events.StateDone
	StateError   State = events.StateError
)

// Status is a snapshot of a project's compile state.
type Status struct {
	State      State         `json:"state"`
	Phase      Phase         `json:"phase,omitempty"`
	BuildID    string        `json:"buildId,omitempty"`
	DurationMs int64         `json:"durationMs,omitempty"`
	Counts     events.Counts `json:"counts"`
	// LastGoodBuildID is the build /pdf serves, which BuildID is not after a failed compile.
	LastGoodBuildID string `json:"lastGoodBuildId,omitempty"`
}

// SyncBox is a forward SyncTeX hit in PDF points.
type SyncBox struct {
	Page int     `json:"page"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	W    float64 `json:"w"`
	H    float64 `json:"h"`
}

// SyncPos is an inverse SyncTeX hit.
type SyncPos struct {
	File string `json:"file"`
	Line int    `json:"line"`
}

// Scheduler owns continuous compilation: debounce, one compile per project, coalescing
// of changes that arrive mid-compile, and fast/full phases. It publishes compile events.
type Scheduler interface {
	// Notify records a change; a compile follows after the debounce.
	Notify(projectID string)
	// CompileNow starts a compile without debounce; full selects a full pass.
	CompileNow(projectID string, full bool)
	// Stop cancels the running compile of the project, if any.
	Stop(projectID string)
	Status(projectID string) Status
	// LastPDF returns the last good PDF and its build ID.
	LastPDF(projectID string) (path, buildID string, ok bool)
	// BuildPDF returns the PDF of one build while it is kept (the current and the previous
	// good build).
	BuildPDF(projectID, buildID string) (path string, ok bool)
	// LastResult returns the most recent compile result, good or not, for GET .../log.
	LastResult(projectID string) (Result, bool)
	Forward(projectID, file string, line, col int) (SyncBox, error)
	Inverse(projectID string, page int, x, y float64) (SyncPos, error)
	// SetFocusFile records the file open in the editor, used by focus mode.
	SetFocusFile(projectID, rel string)
	// Close stops all compiles and timers.
	Close()
}
