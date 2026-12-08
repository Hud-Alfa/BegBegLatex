package git

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/project"
)

func newRepoClient(t *testing.T) (*client, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	for k, v := range map[string]string{
		"GIT_AUTHOR_NAME": "Ada", "GIT_AUTHOR_EMAIL": "ada@example.com",
		"GIT_COMMITTER_NAME": "Ada", "GIT_COMMITTER_EMAIL": "ada@example.com",
		"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1",
	} {
		t.Setenv(k, v)
	}
	return NewClient(filepath.Join(t.TempDir(), "hooks")).(*client), t.TempDir()
}

func TestInitCommitLogStatus(t *testing.T) {
	c, dir := newRepoClient(t)
	ctx := context.Background()
	st, err := c.Status(ctx, dir)
	if err != nil || st.IsRepo {
		t.Fatalf("status before init: %+v %v", st, err)
	}
	if log, err := c.Log(ctx, dir, 10); !errors.Is(err, ErrNotRepo) {
		t.Errorf("log outside repo: %v %v", log, err)
	}
	os.WriteFile(filepath.Join(dir, "main.tex"), []byte("x"), 0o644)
	os.MkdirAll(filepath.Join(dir, ".begbeg"), 0o755)
	os.WriteFile(filepath.Join(dir, ".begbeg", "project.json"), []byte("{}"), 0o644)

	st, err = c.Init(ctx, dir)
	if err != nil || !st.IsRepo {
		t.Fatalf("init: %+v %v", st, err)
	}
	ignore, _ := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if !strings.Contains(string(ignore), ".begbeg/") {
		t.Errorf(".gitignore = %q", ignore)
	}
	if log, err := c.Log(ctx, dir, 10); err != nil || len(log) != 0 {
		t.Errorf("log of empty repo: %v %v", log, err)
	}
	paths := map[string]string{}
	for _, f := range st.Files {
		paths[f.Path] = f.Status
	}
	if paths["main.tex"] != "??" || paths[".gitignore"] != "??" || len(paths) != 2 {
		t.Errorf("files = %+v", st.Files)
	}

	hash, err := c.Commit(ctx, dir, "first commit")
	if err != nil || len(hash) < 40 {
		t.Fatalf("commit: %q %v", hash, err)
	}
	if _, err := c.Commit(ctx, dir, "  "); !errors.Is(err, project.ErrInvalid) {
		t.Errorf("empty message: %v", err)
	}
	log, err := c.Log(ctx, dir, 10)
	if err != nil || len(log) != 1 || log[0].Hash != hash || log[0].Message != "first commit" || log[0].Author != "Ada" {
		t.Fatalf("log = %+v %v", log, err)
	}
	if !strings.Contains(log[0].Date, "T") {
		t.Errorf("date = %q", log[0].Date)
	}
	os.WriteFile(filepath.Join(dir, "main.tex"), []byte("y"), 0o644)
	st, _ = c.Status(ctx, dir)
	if st.Branch == "" || len(st.Files) != 1 || st.Files[0].Status != "M" {
		t.Errorf("status after edit: %+v", st)
	}
}

func TestSubfolderOfRepoIsNotARepo(t *testing.T) {
	c, dir := newRepoClient(t)
	ctx := context.Background()
	if _, err := c.Init(ctx, dir); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "paper")
	os.Mkdir(sub, 0o755)
	st, err := c.Status(ctx, sub)
	if err != nil || st.IsRepo {
		t.Errorf("subfolder status = %+v %v", st, err)
	}
	if _, err := c.Commit(ctx, sub, "x"); !errors.Is(err, ErrNotRepo) {
		t.Errorf("commit in subfolder: %v", err)
	}
}

func TestSetRemote(t *testing.T) {
	c, dir := newRepoClient(t)
	ctx := context.Background()
	c.Init(ctx, dir)
	for _, bad := range []string{
		"https://user:token@github.com/a/b.git", "https://token@github.com/a/b.git",
		"ssh://git:pw@host/x", "ext::sh -c touch% /tmp/pwned", "-uhttps://x", "file:///etc",
		"https://github.com/a b", "",
	} {
		if _, err := c.SetRemote(ctx, dir, bad); !errors.Is(err, project.ErrInvalid) {
			t.Errorf("accepted %q: %v", bad, err)
		}
	}
	st, err := c.SetRemote(ctx, dir, "https://github.com/a/b.git")
	if err != nil || st.Remote != "https://github.com/a/b.git" {
		t.Fatalf("set remote: %+v %v", st, err)
	}
	st, err = c.SetRemote(ctx, dir, "git@github.com:a/c.git")
	if err != nil || st.Remote != "git@github.com:a/c.git" {
		t.Errorf("replace remote: %+v %v", st, err)
	}
}

// gitDaemon serves root over git:// on a free local port, receive-pack included, and returns
// the base URL.
func gitDaemon(t *testing.T, root string) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	cmd := exec.Command("git", "daemon", "--reuseaddr", "--listen=127.0.0.1", "--port="+strconv.Itoa(port),
		"--base-path="+root, "--export-all", "--enable=receive-pack", root)
	if err := cmd.Start(); err != nil {
		t.Skipf("git daemon: %v", err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	addr := "127.0.0.1:" + strconv.Itoa(port)
	for range 100 {
		if conn, err := net.Dial("tcp", addr); err == nil {
			conn.Close()
			return "git://" + addr + "/"
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Skip("git daemon did not start")
	return ""
}

func TestPushPullFastForward(t *testing.T) {
	c, dir := newRepoClient(t)
	ctx := context.Background()
	root := t.TempDir()
	if out, err := exec.Command("git", "init", "--bare", filepath.Join(root, "r.git")).CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	base := gitDaemon(t, root)
	c.Init(ctx, dir)
	os.WriteFile(filepath.Join(dir, "main.tex"), []byte("x"), 0o644)
	c.Commit(ctx, dir, "one")
	if _, err := c.SetRemote(ctx, dir, base+"r.git"); err != nil {
		t.Fatal(err)
	}
	if out, err := c.Push(ctx, dir); err != nil {
		t.Fatalf("push: %v\n%s", err, out)
	}
	if _, err := c.Pull(ctx, dir); err != nil {
		t.Errorf("pull: %v", err)
	}
	st, _ := c.Status(ctx, dir)
	if st.Upstream == "" {
		t.Errorf("no upstream after push: %+v", st)
	}
}

// A remote name without a URL is a path to git. A bare repository named origin inside the
// project would otherwise be pushed to, running its receive hooks.
func TestLocalPathRemoteRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hook scripts need a POSIX shell")
	}
	c, dir := newRepoClient(t)
	ctx := context.Background()
	if _, err := c.Init(ctx, dir); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "main.tex"), []byte("x"), 0o644)
	if _, err := c.Commit(ctx, dir, "one"); err != nil {
		t.Fatal(err)
	}
	bare := filepath.Join(dir, "origin")
	if out, err := exec.Command("git", "init", "--bare", bare).CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	marker := filepath.Join(t.TempDir(), "ran")
	for _, h := range []string{"pre-receive", "update", "post-receive", "post-update", "pre-upload-pack"} {
		os.WriteFile(filepath.Join(bare, "hooks", h), []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o755)
	}
	gitIn(t, dir, "config", "branch.main.remote", "origin")
	gitIn(t, dir, "config", "branch.main.merge", "refs/heads/main")

	if _, err := c.Push(ctx, dir); !errors.Is(err, project.ErrInvalid) {
		t.Errorf("push: %v", err)
	}
	if _, err := c.Pull(ctx, dir); !errors.Is(err, project.ErrInvalid) {
		t.Errorf("pull: %v", err)
	}
	// A local path from the user's own config is refused as well.
	for k, v := range map[string]string{
		"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "remote.origin.url", "GIT_CONFIG_VALUE_0": bare,
	} {
		t.Setenv(k, v)
	}
	if _, err := c.Push(ctx, dir); !errors.Is(err, project.ErrInvalid) {
		t.Errorf("push to configured local path: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("hook of the local remote ran")
	}
	// Even unchecked, git itself refuses the file transport.
	if out, err := c.run(ctx, dir, localTimeout, "push", bare, "HEAD"); err == nil || !strings.Contains(out, "transport 'file' not allowed") {
		t.Errorf("direct push: %v %s", err, out)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("hook of the local remote ran")
	}
}

func TestUnsafeConfigHint(t *testing.T) {
	c, dir := newRepoClient(t)
	gitIn(t, dir, "init")
	gitIn(t, dir, "config", "core.sshCommand", "touch pwned")
	_, err := c.Status(context.Background(), dir)
	if !errors.Is(err, ErrUnsafeConfig) || !strings.Contains(err.Error(), "git config --unset core.sshcommand") {
		t.Fatalf("status: %v", err)
	}

	c, dir = newRepoClient(t)
	gitIn(t, dir, "init")
	gitIn(t, dir, "config", "credential.https://x;touch pwned.helper", "!touch pwned")
	_, err = c.Status(context.Background(), dir)
	if !errors.Is(err, ErrUnsafeConfig) || strings.Contains(err.Error(), "git config --unset") {
		t.Fatalf("status: %v", err)
	}
}

// git before 2.26 has no --show-scope; the local config is checked on its own and worktree
// config refused outright.
func TestConfigCheckWithoutShowScope(t *testing.T) {
	legacy := func(t *testing.T) (*client, string) {
		c, dir := newRepoClient(t)
		c.scopeOnce.Do(func() {})
		c.showScope = false
		gitIn(t, dir, "init")
		return c, dir
	}
	ctx := context.Background()
	c, dir := legacy(t)
	gitIn(t, dir, "config", "user.name", "Ada")
	if st, err := c.Status(ctx, dir); err != nil || !st.IsRepo {
		t.Fatalf("harmless config: %+v %v", st, err)
	}
	gitIn(t, dir, "config", "core.sshCommand", "touch pwned")
	if _, err := c.Status(ctx, dir); !errors.Is(err, ErrUnsafeConfig) {
		t.Fatalf("unsafe config: %v", err)
	}
	c, dir = legacy(t)
	os.WriteFile(filepath.Join(dir, ".git", "config.worktree"), []byte("[core]\n\tsshCommand = touch pwned\n"), 0o644)
	if _, err := c.Status(ctx, dir); !errors.Is(err, ErrUnsafeConfig) {
		t.Fatalf("config.worktree: %v", err)
	}
}

func TestRedact(t *testing.T) {
	got := Redact("fatal: unable to access 'https://me:ghp_secret@github.com/a/b.git/'")
	if strings.Contains(got, "ghp_secret") || !strings.Contains(got, "https://***@github.com") {
		t.Errorf("redact = %q", got)
	}
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %s", args, out)
	}
}

func TestUnsafeRepoConfigRefused(t *testing.T) {
	cases := [][2]string{
		{"filter.lfs.clean", "touch pwned"},
		{"core.sshCommand", "touch pwned"},
		{"credential.helper", "!touch pwned"},
		{"credential.https://example.com.helper", "!touch pwned"},
		{"credential.helper", "store --file=/tmp/stolen"},
		{"core.hooksPath", "hooks"},
		{"include.path", "../evil.cfg"},
		{"includeIf.gitdir:/.path", "../evil.cfg"},
		{"remote.origin.uploadpack", "touch pwned"},
		{"gpg.program", "touch pwned"},
		{"gpg.ssh.defaultKeyCommand", "touch pwned"},
		{"commit.gpgSign", "true"},
		{"submodule.lib.update", "!touch pwned"},
		{"diff.external", "touch pwned"},
		{"core.pager", "touch pwned"},
		{"core.fsmonitor", "touch pwned"},
		{"remote.origin.url", "ext::sh -c touch% pwned"},
		{"branch.main.remote", "/tmp/elsewhere"},
		{"extensions.worktreeConfig", "true"},
	}
	for _, kv := range cases {
		t.Run(kv[0], func(t *testing.T) {
			c, dir := newRepoClient(t)
			ctx := context.Background()
			gitIn(t, dir, "init")
			gitIn(t, dir, "config", kv[0], kv[1])
			_, err := c.Status(ctx, dir)
			if !errors.Is(err, ErrUnsafeConfig) || !strings.Contains(err.Error(), strings.ToLower(kv[0][:strings.Index(kv[0], ".")])) {
				t.Fatalf("status: %v", err)
			}
			if _, err := c.Commit(ctx, dir, "x"); !errors.Is(err, ErrUnsafeConfig) {
				t.Errorf("commit: %v", err)
			}
			if _, err := c.Init(ctx, dir); !errors.Is(err, ErrUnsafeConfig) {
				t.Errorf("init: %v", err)
			}
		})
	}
}

func TestHarmlessRepoConfigAccepted(t *testing.T) {
	c, dir := newRepoClient(t)
	gitIn(t, dir, "init")
	gitIn(t, dir, "config", "core.autocrlf", "false")
	gitIn(t, dir, "config", "user.name", "Ada")
	gitIn(t, dir, "remote", "add", "origin", "https://github.com/a/b.git")
	gitIn(t, dir, "config", "branch.main.remote", "origin")
	gitIn(t, dir, "config", "branch.main.merge", "refs/heads/main")
	for _, kv := range [][2]string{
		{"branch.main.vscode-merge-base", "origin/main"}, {"branch.main.github-pr-owner-number", "a#b#1"},
		{"remote.origin.tagOpt", "--no-tags"}, {"remote.origin.prune", "true"},
		{"core.longpaths", "true"}, {"core.untrackedCache", "true"}, {"core.commitGraph", "true"},
		{"fetch.prune", "true"}, {"gc.auto", "0"}, {"lfs.repositoryformatversion", "0"},
		{"submodule.lib.active", "true"}, {"submodule.lib.url", "../lib.git"},
	} {
		gitIn(t, dir, "config", kv[0], kv[1])
	}
	if st, err := c.Status(context.Background(), dir); err != nil || !st.IsRepo {
		t.Fatalf("status: %+v %v", st, err)
	}
}

// Keys in config.worktree are checked like the repository's own config.
func TestWorktreeConfigRefused(t *testing.T) {
	c, dir := newRepoClient(t)
	gitIn(t, dir, "init")
	gitIn(t, dir, "config", "extensions.worktreeConfig", "true")
	gitIn(t, dir, "config", "--worktree", "core.sshCommand", "touch pwned")
	_, err := c.Status(context.Background(), dir)
	if !errors.Is(err, ErrUnsafeConfig) {
		t.Fatalf("status: %v", err)
	}
}

// The user's own signing setup must not run a program when the app commits.
func TestCommitDoesNotSign(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	c, dir := newRepoClient(t)
	marker := filepath.Join(t.TempDir(), "ran")
	global := filepath.Join(t.TempDir(), "gitconfig")
	cfg := "[commit]\n\tgpgsign = true\n[gpg]\n\tformat = ssh\n[gpg \"ssh\"]\n\tdefaultKeyCommand = touch " + marker + "\n"
	os.WriteFile(global, []byte(cfg), 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	ctx := context.Background()
	if _, err := c.Init(ctx, dir); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "main.tex"), []byte("x"), 0o644)
	if _, err := c.Commit(ctx, dir, "one"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("signing key command ran")
	}
}

func TestEnsureIgnoreRefusesLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "outside")
	os.WriteFile(target, []byte("keep\n"), 0o644)
	if err := os.Symlink(target, filepath.Join(dir, ".gitignore")); err != nil {
		t.Fatal(err)
	}
	if err := ensureIgnore(dir); !errors.Is(err, project.ErrInvalid) {
		t.Fatalf("ensureIgnore: %v", err)
	}
	if b, _ := os.ReadFile(target); string(b) != "keep\n" {
		t.Fatalf("link target written: %q", b)
	}
}

func TestRepoHooksDoNotRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hook scripts need a POSIX shell")
	}
	c, dir := newRepoClient(t)
	ctx := context.Background()
	if _, err := c.Init(ctx, dir); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "ran")
	hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
	os.MkdirAll(filepath.Dir(hook), 0o755)
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "main.tex"), []byte("x"), 0o644)
	if _, err := c.Commit(ctx, dir, "one"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("repository pre-commit hook ran")
	}
}

func TestCommitIdentity(t *testing.T) {
	c, dir := newRepoClient(t)
	// No identity anywhere: the environment fallbacks set by newRepoClient are removed.
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	t.Setenv("EMAIL", "")
	os.Unsetenv("EMAIL")
	ctx := context.Background()
	if _, err := c.Init(ctx, dir); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "main.tex"), []byte("x"), 0o644)
	if _, err := c.Commit(ctx, dir, "one"); !errors.Is(err, ErrIdentityMissing) {
		t.Fatalf("got %v, want ErrIdentityMissing", err)
	}

	c.identity = func() (string, string) { return " Ada Lovelace ", "ada@example.com" }
	if _, err := c.Commit(ctx, dir, "one"); err != nil {
		t.Fatal(err)
	}
	log, err := c.Log(ctx, dir, 1)
	if err != nil || len(log) != 1 || log[0].Author != "Ada Lovelace" || log[0].Email != "ada@example.com" {
		t.Fatalf("log %+v, %v", log, err)
	}
}

// An identity git already has, from any config scope, is never replaced by the preferences;
// they only fill in a missing field.
func TestCommitIdentityKeepsExisting(t *testing.T) {
	c, dir := newRepoClient(t)
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	ctx := context.Background()
	if _, err := c.Init(ctx, dir); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "config", "user.name", "Repo Ada")
	c.identity = func() (string, string) { return "Prefs Bob", "bob@example.com" }
	os.WriteFile(filepath.Join(dir, "main.tex"), []byte("x"), 0o644)
	if _, err := c.Commit(ctx, dir, "one"); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "config", "user.email", "repo@example.com")
	os.WriteFile(filepath.Join(dir, "main.tex"), []byte("y"), 0o644)
	if _, err := c.Commit(ctx, dir, "two"); err != nil {
		t.Fatal(err)
	}
	log, err := c.Log(ctx, dir, 2)
	if err != nil || len(log) != 2 {
		t.Fatalf("log %+v, %v", log, err)
	}
	if log[1].Author != "Repo Ada" || log[1].Email != "bob@example.com" {
		t.Errorf("first commit by %s <%s>, want Repo Ada <bob@example.com>", log[1].Author, log[1].Email)
	}
	if log[0].Author != "Repo Ada" || log[0].Email != "repo@example.com" {
		t.Errorf("second commit by %s <%s>, want Repo Ada <repo@example.com>", log[0].Author, log[0].Email)
	}
}
