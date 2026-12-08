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
	"sync"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/fsutil"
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

// ErrUnsafeConfig is wrapped when a repository's own config can make git run programs. Such
// a config usually comes with a folder the user merely opened, so git is not run there at all.
var ErrUnsafeConfig = errors.New("repository config is not allowed")

// ErrIdentityMissing is returned by Commit when git has no author identity and none is set
// in the app's preferences.
var ErrIdentityMissing = errors.New("Set your name and email in Settings to commit.")

type client struct {
	bin      string
	hooksDir string
	identity func() (name, email string)

	// scopeOnce sets showScope: `git config --show-scope` needs git 2.26.
	scopeOnce sync.Once
	showScope bool
}

// Option configures NewClient.
type Option func(*client)

// WithIdentity supplies the commit author from the app's preferences. It is called on every
// commit so changes in Settings apply without a restart.
func WithIdentity(fn func() (name, email string)) Option {
	return func(c *client) { c.identity = fn }
}

// NewClient looks git up in PATH once. hooksDir is an empty directory owned by the app; git
// runs with it as core.hooksPath so no repository hook ever executes.
func NewClient(hooksDir string, opts ...Option) Client {
	bin, _ := exec.LookPath("git")
	if hooksDir == "" {
		// An empty core.hooksPath would be relative to the work tree, i.e. the project itself.
		hooksDir = os.DevNull
	} else {
		// A missing directory disables hooks just as well, so the error is not fatal.
		_ = os.MkdirAll(hooksDir, 0o700)
	}
	c := &client{bin: bin, hooksDir: hooksDir}
	for _, o := range opts {
		o(c)
	}
	return c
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
	return c.runWith(ctx, dir, timeout, nil, args...)
}

// runWith is run plus extra "-c" options placed before the subcommand.
func (c *client) runWith(ctx context.Context, dir string, timeout time.Duration, extra []string, args ...string) (string, error) {
	if c.bin == "" {
		return "", ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// Command-line config wins over the repository's own, which can otherwise run arbitrary
	// programs in a folder the user merely opened. The user's own system/global credential
	// helpers (osxkeychain, GCM) stay on so push works; a repo-local helper is refused upstream.
	full := append([]string{
		"-c", "core.hooksPath=" + c.hooksDir,
		"-c", "core.fsmonitor=false",
		"-c", "core.quotepath=off",
		"-c", "protocol.ext.allow=never",
		// Submodules carry their own config and hooks, and signing runs a program; none of it
		// is wanted from the app. No command the app runs produces a diff.
		"-c", "submodule.recurse=false",
		"-c", "fetch.recurseSubmodules=false",
		"-c", "push.recurseSubmodules=no",
		"-c", "status.submoduleSummary=false",
		"-c", "commit.gpgsign=false",
		"-c", "tag.gpgsign=false",
	}, append(extra, args...)...)
	cmd := exec.CommandContext(ctx, c.bin, full...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GCM_INTERACTIVE=never",
		"GIT_ASKPASS=",
		"SSH_ASKPASS=",
		"LC_ALL=C",
		// Without "file", a remote that is a local path (a bare repository inside the project,
		// whose hooks would run on push) cannot be reached even if a check upstream misses it.
		"GIT_ALLOW_PROTOCOL=https:http:ssh:git",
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

// isRepo reports whether dir itself is the top level of a work tree. A repository whose
// config is unsafe is reported as an error, which stops every operation on it.
func (c *client) isRepo(ctx context.Context, dir string) (bool, error) {
	if c.bin == "" {
		return false, ErrUnavailable
	}
	out, err := c.run(ctx, dir, localTimeout, "rev-parse", "--show-toplevel")
	if err != nil || !samePath(strings.TrimSpace(out), dir) {
		return false, nil
	}
	return true, c.checkConfig(ctx, dir)
}

// checkConfig refuses repositories whose own config (local or worktree scope) sets anything
// outside allowedKey. Many keys make git run a program or read another file, and new ones
// keep appearing, so only keys known to be harmless are let through. Reading config runs
// nothing.
func (c *client) checkConfig(ctx context.Context, dir string) error {
	entries, err := c.repoConfig(ctx, dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		key, val, _ := strings.Cut(e, "\n")
		if reason := unsafeKey(key, val); reason != "" {
			hint := "remove it to use git here"
			if hintKeyRE.MatchString(key) {
				hint = "remove it with `git config --unset " + key + "` to use git here"
			}
			return fmt.Errorf("%w: %s %s; %s", ErrUnsafeConfig, key, reason, hint)
		}
	}
	return nil
}

// hintKeyRE is what may be pasted into a suggested shell command; subsection names can hold
// anything.
var hintKeyRE = regexp.MustCompile(`^[a-z0-9.-]+$`)

// repoConfig returns the repository's own config entries as "key\nvalue".
func (c *client) repoConfig(ctx context.Context, dir string) ([]string, error) {
	c.scopeOnce.Do(func() { c.showScope = c.gitAtLeast(context.WithoutCancel(ctx), 2, 26) })
	if !c.showScope {
		// Older git cannot tell worktree config apart, so a repository that has any is refused.
		gitDir, err := c.run(ctx, dir, localTimeout, "rev-parse", "--git-dir")
		if err != nil {
			return nil, err
		}
		gitDir = strings.TrimSpace(gitDir)
		if !filepath.IsAbs(gitDir) {
			gitDir = filepath.Join(dir, gitDir)
		}
		if _, err := os.Lstat(filepath.Join(gitDir, "config.worktree")); !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: config.worktree needs git 2.26 or later; update git to use it here", ErrUnsafeConfig)
		}
		out, err := c.configList(ctx, dir, "--local")
		return splitNull(out), err
	}
	out, err := c.configList(ctx, dir, "--show-scope")
	if err != nil {
		return nil, err
	}
	// With --show-scope and --null every entry is "scope\x00key\nvalue\x00".
	var entries []string
	recs := strings.Split(out, "\x00")
	for i := 0; i+1 < len(recs); i += 2 {
		if recs[i] == "local" || recs[i] == "worktree" {
			entries = append(entries, recs[i+1])
		}
		// Other scopes are the user's own system and global config, and our -c flags.
	}
	return entries, nil
}

func (c *client) configList(ctx context.Context, dir, flag string) (string, error) {
	out, err := c.run(ctx, dir, localTimeout, "config", "--list", flag, "--no-includes", "--null")
	if err != nil {
		var ge *Error
		// Exit status 1 with no output: there is no config at all.
		if errors.As(err, &ge) && strings.TrimSpace(ge.Output) == "" {
			return "", nil
		}
		return "", err
	}
	return out, nil
}

func splitNull(out string) []string {
	var entries []string
	for _, e := range strings.Split(out, "\x00") {
		if e != "" {
			entries = append(entries, e)
		}
	}
	return entries
}

var versionRE = regexp.MustCompile(`git version (\d+)\.(\d+)`)

// gitAtLeast reports whether the installed git is major.minor or newer. An unreadable version
// counts as old, which only costs the stricter check.
func (c *client) gitAtLeast(ctx context.Context, major, minor int) bool {
	out, err := c.run(ctx, "", localTimeout, "version")
	m := versionRE.FindStringSubmatch(out)
	if err != nil || m == nil {
		return false
	}
	ma, _ := strconv.Atoi(m[1])
	mi, _ := strconv.Atoi(m[2])
	return ma > major || ma == major && mi >= minor
}

// safeKeys are repository config keys git itself writes on init and clone, or that only
// name things, and run nothing.
var safeKeys = map[string]bool{
	"core.repositoryformatversion": true, "core.filemode": true, "core.bare": true,
	"core.logallrefupdates": true, "core.ignorecase": true, "core.precomposeunicode": true,
	"core.symlinks": true, "core.autocrlf": true, "core.eol": true,
	"user.name": true, "user.email": true, "init.defaultbranch": true,
	"pull.rebase": true, "pull.ff": true, "extensions.objectformat": true,
	// Written by editors, Git for Windows and git-lfs.
	"core.longpaths": true, "core.untrackedcache": true, "core.commitgraph": true,
	"fetch.prune": true, "lfs.repositoryformatversion": true,
}

var remoteNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)

// unsafeKey returns why a repository config entry is refused, or "". Section and variable
// names arrive lower-cased from git; subsections keep their case.
func unsafeKey(key, val string) string {
	section, rest, _ := strings.Cut(key, ".")
	sub, name := "", rest
	if i := strings.LastIndex(rest, "."); i >= 0 {
		sub, name = rest[:i], rest[i+1:]
	}
	if strings.ContainsFunc(val, func(r rune) bool { return r < ' ' && r != '\t' }) {
		return "has a control character in its value"
	}
	switch {
	case safeKeys[key]:
		return ""
	case section == "remote" && sub != "" && (name == "url" || name == "pushurl"):
		if ValidateRemote(val) != nil {
			return "is not an https, ssh or git URL without credentials"
		}
		return ""
	case section == "remote" && sub != "" && (name == "fetch" || name == "tagopt" || name == "prune"):
		return ""
	case section == "branch" && sub != "" && (name == "merge" || name == "rebase" ||
		name == "vscode-merge-base" || strings.HasPrefix(name, "github-pr-")):
		return ""
	case section == "gc":
		// gc settings are thresholds and expiry times; none names a program.
		return ""
	case section == "submodule" && sub != "" && (name == "active" || name == "url"):
		// Never used: every command runs with submodule recursion off.
		return ""
	case section == "branch" && sub != "" && name == "remote":
		// The value may be a URL instead of a remote name.
		if remoteNameRE.MatchString(val) || ValidateRemote(val) == nil {
			return ""
		}
		return "is neither a remote name nor an allowed URL"
	case key == "extensions.worktreeconfig":
		return "reads per-worktree config"
	case section == "filter":
		return "runs a filter program on checkout and add"
	case key == "core.sshcommand", key == "core.gitproxy", key == "core.askpass":
		return "runs a program"
	case key == "core.hookspath":
		return "points git at repository hooks"
	case section == "include", section == "includeif":
		return "includes another config file"
	case section == "credential" && name == "helper":
		// "!cmd" runs a shell and "store --file=..." writes the user's credentials wherever the
		// repo says. The user's global helper still applies.
		return "sets a repository-local credential helper"
	case section == "remote" && sub != "" && (name == "uploadpack" || name == "receivepack"):
		return "runs a program for local remotes"
	case section == "gpg":
		return "runs a program when signing commits"
	}
	return "is not on the list of settings BegBegLatex allows in a repository"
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
	out, err := c.run(ctx, dir, localTimeout, "status", "--porcelain=v1", "--branch", "-z", "--untracked-files=all", "--ignore-submodules=all")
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
// A link is refused: the write would land wherever it points.
func ensureIgnore(dir string) error {
	p := filepath.Join(dir, ".gitignore")
	var data []byte
	if fi, err := os.Lstat(p); err == nil {
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("%w: .gitignore is not a regular file", project.ErrInvalid)
		}
		if data, err = os.ReadFile(p); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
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
	return fsutil.WriteFileAtomic(p, data, 0o644)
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
	var ident []string
	if c.identity != nil {
		name, email := c.identity()
		// The preferences only fill in what git's own config (any scope) leaves unset.
		for _, kv := range [][2]string{{"user.name", name}, {"user.email", email}} {
			val := strings.TrimSpace(kv[1])
			if val == "" {
				continue
			}
			if out, _ := c.run(ctx, dir, localTimeout, "config", "--get", kv[0]); strings.TrimSpace(out) == "" {
				ident = append(ident, "-c", kv[0]+"="+val)
			}
		}
	}
	if out, err := c.runWith(ctx, dir, localTimeout, ident, "commit", "-m", message); err != nil {
		if missingIdentity(out) {
			return "", ErrIdentityMissing
		}
		return "", err
	}
	out, err := c.run(ctx, dir, localTimeout, "rev-parse", "HEAD")
	return strings.TrimSpace(out), err
}

// missingIdentity recognises git's complaints about an unset name or email (run with LC_ALL=C).
func missingIdentity(out string) bool {
	for _, s := range []string{"identity unknown", "unable to auto-detect email address", "empty ident name"} {
		if strings.Contains(out, s) {
			return true
		}
	}
	return false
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
	if err := c.checkRemote(ctx, dir, "origin", true); err != nil {
		return "", err
	}
	return c.run(ctx, dir, remoteTimeout, "push", "--set-upstream", "origin", "HEAD")
}

func (c *client) Pull(ctx context.Context, dir string) (string, error) {
	if err := c.requireRepo(ctx, dir); err != nil {
		return "", err
	}
	// git pull uses branch.<current>.remote, or origin when it is unset.
	remote := "origin"
	if branch, err := c.run(ctx, dir, localTimeout, "symbolic-ref", "-q", "--short", "HEAD"); err == nil {
		if r, _ := c.run(ctx, dir, localTimeout, "config", "--get", "branch."+strings.TrimSpace(branch)+".remote"); strings.TrimSpace(r) != "" {
			remote = strings.TrimSpace(r)
		}
	}
	if err := c.checkRemote(ctx, dir, remote, false); err != nil {
		return "", err
	}
	return c.run(ctx, dir, remoteTimeout, "pull", "--ff-only", "--no-recurse-submodules")
}

// checkRemote refuses a remote whose URL is not one ValidateRemote allows. A remote name with
// no URL configured is taken by git as a path, so a bare repository named "origin" inside the
// project would be pushed to and its hooks run.
func (c *client) checkRemote(ctx context.Context, dir, remote string, push bool) error {
	if ValidateRemote(remote) == nil {
		return nil // branch.<name>.remote may hold a URL
	}
	if !remoteNameRE.MatchString(remote) {
		return fmt.Errorf("%w: remote %q is not an https, ssh or git URL", project.ErrInvalid, remote)
	}
	// get-url applies insteadOf (and pushInsteadOf with --push), so the URL checked is the
	// one git will use.
	args := []string{"remote", "get-url", "--all", remote}
	if push {
		args = []string{"remote", "get-url", "--push", "--all", remote}
	}
	out, err := c.run(ctx, dir, localTimeout, args...)
	if err != nil || strings.TrimSpace(out) == "" {
		return fmt.Errorf("%w: remote %q has no URL; set one in the Git panel", project.ErrInvalid, remote)
	}
	for _, u := range strings.Fields(out) {
		if err := ValidateRemote(u); err != nil {
			return fmt.Errorf("remote %q: %w", remote, err)
		}
	}
	return nil
}
