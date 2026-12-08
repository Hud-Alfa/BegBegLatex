// Package git drives the system git binary for a project folder.
package git

import "context"

// FileStatus is one line of `git status --porcelain`.
type FileStatus struct {
	Path     string `json:"path"`
	Index    string `json:"index"`
	Worktree string `json:"worktree"`
	// Status is the two-letter porcelain code without padding ("M", "??", "MM").
	Status string `json:"status"`
	From   string `json:"from,omitempty"` // original path of a rename or copy
}

// Status is GET .../git/status. Only IsRepo is set when the folder is not a repository.
type Status struct {
	IsRepo   bool         `json:"isRepo"`
	Branch   string       `json:"branch,omitempty"`
	Upstream string       `json:"upstream,omitempty"`
	Ahead    int          `json:"ahead"`
	Behind   int          `json:"behind"`
	Files    []FileStatus `json:"files,omitempty"`
	Remote   string       `json:"remote,omitempty"` // credentials redacted
}

// Commit is one entry of GET .../git/log.
type Commit struct {
	Hash    string `json:"hash"`
	Author  string `json:"author"`
	Email   string `json:"email"`
	Date    string `json:"date"`
	Subject string `json:"subject"`
	Message string `json:"message"` // same as Subject; the UI reads either

}

// Client runs git with GIT_TERMINAL_PROMPT=0 and argument arrays only.
type Client interface {
	// Available reports whether a git binary was found.
	Available() bool
	Status(ctx context.Context, dir string) (Status, error)
	Init(ctx context.Context, dir string) (Status, error)
	Commit(ctx context.Context, dir, message string) (hash string, err error)
	Log(ctx context.Context, dir string, limit int) ([]Commit, error)
	SetRemote(ctx context.Context, dir, url string) (Status, error)
	Push(ctx context.Context, dir string) (output string, err error)
	// Pull is fast-forward only.
	Pull(ctx context.Context, dir string) (output string, err error)
}
