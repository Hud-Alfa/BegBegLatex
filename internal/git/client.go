package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/project"
)

const (
	localTimeout  = 30 * time.Second
	remoteTimeout = 2 * time.Minute
	maxMessageLen = 10_000
	maxURLLen     = 2048
	maxLogLimit   = 1000
)

// ErrNotRepo is wrapped (with project.ErrInvalid) when the project folder is not the root of a
// git repository.
var ErrNotRepo = errors.New("not a git repository")

// ErrUnavailable is returned when no git binary is installed.
var ErrUnavailable = errors.New("git is not installed")

type client struct {
	bin string
}

// NewClient looks git up in PATH once. The project store is not needed today: every method
// takes the project root, which the server resolves.
func NewClient(_ project.Store) Client {
	bin, _ := exec.LookPath("git")
	return &client{bin: bin}
}

func (c *client) Available() bool { return c.bin != "" }

// Error carries git's own message, with credentials in URLs redacted.
type Error struct {
	Args   []string
	Output string
	Err    error
}

func (e *Error) Error() string {
	msg := strings.TrimSpace(e.Output)
	if msg == "" {
		msg = e.Err.Error()
	}
	return "git " + e.Args[0] + ": " + msg
}

func (e *Error) Unwrap() error { return e.Err }

var credRE = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)[^/@\s]+@`)

// Redact hides the user-info part of URLs in s.
func Redact(s string) string { return credRE.ReplaceAllString(s, "${1}***@") }

func (c *client) run(ctx context.Context, dir string, timeout time.Duration, args ...string) (string, error) {
	if c.bin == "" {
		return "", ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// fsmonitor and protocol settings come from the repo's own config otherwise; both can run
	// arbitrary programs in a folder the user merely opened.
	full := append([]string{"-c", "core.fsmonitor=false", "-c", "core.quotepath=off", "-c", "protocol.ext.allow=never"}, args...)
	cmd := exec.CommandContext(ctx, c.bin, full...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GCM_INTERACTIVE=never",
		"GIT_ASKPASS=",
		"SSH_ASKPASS=",
		"LC_ALL=C",
		"GIT_ALLOW_PROTOCOL=https:http:ssh:git:file",
		// Stops discovery at the project folder, so a repository in a parent folder (a home
		// directory under version control, say) is never picked up.
		"GIT_CEILING_DIRECTORIES="+filepath.Dir(dir),
	)
	if os.Getenv("GIT_SSH_COMMAND") == "" {
		cmd.Env = append(cmd.Env, "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	text := Redact(out.String())
	if ctx.Err() == context.DeadlineExceeded {
		return text, &Error{Args: args, Output: "timed out", Err: ctx.Err()}
	}
	if err != nil {
		return text, &Error{Args: args, Output: text, Err: err}
	}
	return text, nil
}

func samePath(a, b string) bool {
	if ra, err := filepath.EvalSymlinks(a); err == nil {
		a = ra
	}
	if rb, err := filepath.EvalSymlinks(b); err == nil {
		b = rb
	}
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "linux" {
		return a == b
	}
	return strings.EqualFold(a, b)
}

// isRepo reports whether dir itself is the top level of a work tree.
func (c *client) isRepo(ctx context.Context, dir string) (bool, error) {
	if c.bin == "" {
		return false, ErrUnavailable
	}
	out, err := c.run(ctx, dir, localTimeout, "rev-parse", "--show-toplevel")
	if err != nil {
		return false, nil
	}
	return samePath(strings.TrimSpace(out), dir), nil
}

func (c *client) requireRepo(ctx context.Context, dir string) error {
	ok, err := c.isRepo(ctx, dir)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: %w", project.ErrInvalid, ErrNotRepo)
	}
	return nil
}

func (c *client) Status(ctx context.Context, dir string) (Status, error) {
	ok, err := c.isRepo(ctx, dir)
	if err != nil || !ok {
		return Status{}, err
	}
	out, err := c.run(ctx, dir, localTimeout, "status", "--porcelain=v1", "--branch", "-z", "--untracked-files=all")
	if err != nil {
		return Status{}, err
	}
	st := parseStatus(out)
	if remote, err := c.run(ctx, dir, localTimeout, "remote", "get-url", "origin"); err == nil {
		st.Remote = strings.TrimSpace(remote)
	}
	return st, nil
}

var aheadRE = regexp.MustCompile(`ahead (\d+)`)
var behindRE = regexp.MustCompile(`behind (\d+)`)

func parseStatus(out string) Status {
	st := Status{IsRepo: true, Files: []FileStatus{}}
	recs := strings.Split(out, "\x00")
	for i := 0; i < len(recs); i++ {
		r := recs[i]
		if strings.HasPrefix(r, "## ") {
			head := strings.TrimPrefix(r, "## ")
			if b, ok := strings.CutPrefix(head, "No commits yet on "); ok {
				st.Branch = b
				continue
			}
			if b, ok := strings.CutPrefix(head, "Initial commit on "); ok {
				st.Branch = b
				continue
			}
			branch, track, _ := strings.Cut(head, " [")
			branch, st.Upstream, _ = strings.Cut(branch, "...")
			st.Branch = branch
			if m := aheadRE.FindStringSubmatch(track); m != nil {
				st.Ahead, _ = strconv.Atoi(m[1])
			}
			if m := behindRE.FindStringSubmatch(track); m != nil {
				st.Behind, _ = strconv.Atoi(m[1])
			}
			continue
		}
		if len(r) < 4 {
			continue
		}
		f := FileStatus{Index: r[0:1], Worktree: r[1:2], Path: r[3:], Status: strings.TrimSpace(r[:2])}
		if r[0] == 'R' || r[0] == 'C' {
			// With -z the original path of a rename is the next record.
			if i+1 < len(recs) {
				i++
				f.From = recs[i]
			}
		}
		st.Files = append(st.Files, f)
	}
	return st
}

func (c *client) Init(ctx context.Context, dir string) (Status, error) {
	ok, err := c.isRepo(ctx, dir)
	if err != nil {
		return Status{}, err
	}
	if !ok {
		if _, err := c.run(ctx, dir, localTimeout, "init", "--initial-branch=main"); err != nil {
			// git before 2.28 has no --initial-branch.
			if _, err := c.run(ctx, dir, localTimeout, "init"); err != nil {
				return Status{}, err
			}
		}
	}
	if err := ensureIgnore(dir); err != nil {
		return Status{}, err
	}
	return c.Status(ctx, dir)
}

var ignoreLines = []string{".begbeg/", ".~begbeg-*"}

// ensureIgnore adds the app's metadata folder to .gitignore, keeping what is already there.
func ensureIgnore(dir string) error {
	p := filepath.Join(dir, ".gitignore")
	data, err := os.ReadFile(p)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	have := map[string]bool{}
	for _, l := range strings.Split(string(data), "\n") {
		have[strings.TrimSpace(l)] = true
	}
	var add []string
	for _, l := range ignoreLines {
		if !have[l] {
			add = append(add, l)
		}
	}
	if len(add) == 0 {
		return nil
	}
	if len(data) > 0 && !bytes.HasSuffix(data, []byte("\n")) {
		data = append(data, '\n')
	}
	data = append(data, strings.Join(add, "\n")+"\n"...)
	return os.WriteFile(p, data, 0o644)
}

func (c *client) Commit(ctx context.Context, dir, message string) (string, error) {
	message = strings.TrimSpace(message)
	if message == "" || len(message) > maxMessageLen || strings.ContainsRune(message, 0) {
		return "", fmt.Errorf("%w: commit message must be 1-%d characters", project.ErrInvalid, maxMessageLen)
	}
	if err := c.requireRepo(ctx, dir); err != nil {
		return "", err
	}
	if _, err := c.run(ctx, dir, localTimeout, "add", "-A"); err != nil {
		return "", err
	}
	if _, err := c.run(ctx, dir, localTimeout, "commit", "-m", message); err != nil {
		return "", err
	}
	out, err := c.run(ctx, dir, localTimeout, "rev-parse", "HEAD")
	return strings.TrimSpace(out), err
}

func (c *client) Log(ctx context.Context, dir string, limit int) ([]Commit, error) {
	if limit <= 0 || limit > maxLogLimit {
		limit = maxLogLimit
	}
	if err := c.requireRepo(ctx, dir); err != nil {
		return nil, err
	}
	if _, err := c.run(ctx, dir, localTimeout, "rev-parse", "--verify", "-q", "HEAD"); err != nil {
		return []Commit{}, nil // no commits yet
	}
	out, err := c.run(ctx, dir, localTimeout, "log", "-n", strconv.Itoa(limit), "--format=%H%x1f%an%x1f%ae%x1f%aI%x1f%s%x1e")
	if err != nil {
		return nil, err
	}
	list := []Commit{}
	for _, rec := range strings.Split(out, "\x1e") {
		f := strings.Split(strings.TrimLeft(rec, "\n"), "\x1f")
		if len(f) != 5 {
			continue
		}
		list = append(list, Commit{Hash: f[0], Author: f[1], Email: f[2], Date: f[3], Subject: f[4], Message: f[4]})
	}
	return list, nil
}

var scpLikeRE = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:[^\s]+$`)

// ValidateRemote accepts https, http, ssh and git URLs and scp-like "user@host:path" without
// embedded passwords or tokens. Credentials belong in the OS credential helper, not in
// .git/config where any tool can read them.
func ValidateRemote(raw string) error {
	if raw == "" || len(raw) > maxURLLen || strings.HasPrefix(raw, "-") ||
		strings.ContainsFunc(raw, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return fmt.Errorf("%w: invalid remote URL", project.ErrInvalid)
	}
	if !strings.Contains(raw, "://") {
		if scpLikeRE.MatchString(raw) {
			return nil
		}
		return fmt.Errorf("%w: remote must be an https, ssh or git URL", project.ErrInvalid)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: invalid remote URL", project.ErrInvalid)
	}
	switch u.Scheme {
	case "https", "http", "git":
		if u.User != nil {
			return fmt.Errorf("%w: remote URL must not contain credentials", project.ErrInvalid)
		}
	case "ssh":
		if _, hasPass := u.User.Password(); hasPass {
			return fmt.Errorf("%w: remote URL must not contain credentials", project.ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: remote must be an https, ssh or git URL", project.ErrInvalid)
	}
	return nil
}

func (c *client) SetRemote(ctx context.Context, dir, raw string) (Status, error) {
	raw = strings.TrimSpace(raw)
	if err := ValidateRemote(raw); err != nil {
		return Status{}, err
	}
	if err := c.requireRepo(ctx, dir); err != nil {
		return Status{}, err
	}
	if _, err := c.run(ctx, dir, localTimeout, "remote", "get-url", "origin"); err == nil {
		_, err = c.run(ctx, dir, localTimeout, "remote", "set-url", "origin", raw)
		if err != nil {
			return Status{}, err
		}
	} else if _, err := c.run(ctx, dir, localTimeout, "remote", "add", "origin", raw); err != nil {
		return Status{}, err
	}
	return c.Status(ctx, dir)
}

func (c *client) Push(ctx context.Context, dir string) (string, error) {
	if err := c.requireRepo(ctx, dir); err != nil {
		return "", err
	}
	return c.run(ctx, dir, remoteTimeout, "push", "--set-upstream", "origin", "HEAD")
}

func (c *client) Pull(ctx context.Context, dir string) (string, error) {
	if err := c.requireRepo(ctx, dir); err != nil {
		return "", err
	}
	return c.run(ctx, dir, remoteTimeout, "pull", "--ff-only")
}
