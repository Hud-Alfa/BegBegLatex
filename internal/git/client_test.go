package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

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
	return NewClient(nil).(*client), t.TempDir()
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

func TestPushPullFastForward(t *testing.T) {
	c, dir := newRepoClient(t)
	ctx := context.Background()
	bare := t.TempDir()
	if out, err := exec.Command("git", "init", "--bare", bare).CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	c.Init(ctx, dir)
	os.WriteFile(filepath.Join(dir, "main.tex"), []byte("x"), 0o644)
	c.Commit(ctx, dir, "one")
	// A local path is not an allowed remote URL, so add it with git directly.
	if out, err := exec.Command("git", "-C", dir, "remote", "add", "origin", bare).CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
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

func TestRedact(t *testing.T) {
	got := Redact("fatal: unable to access 'https://me:ghp_secret@github.com/a/b.git/'")
	if strings.Contains(got, "ghp_secret") || !strings.Contains(got, "https://***@github.com") {
		t.Errorf("redact = %q", got)
	}
}
