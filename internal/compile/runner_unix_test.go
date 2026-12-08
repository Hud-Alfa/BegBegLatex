//go:build !windows

package compile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/engine"
	"github.com/begbeglatex/begbeglatex/internal/project"
)

type fakeEngine struct {
	engine.Manager
	path string
	err  error
}

func (f fakeEngine) EnsureTectonic(context.Context, engine.Progress) (string, error) {
	return f.path, f.err
}

// fakeTectonic stands in for the binary: it records its arguments, working directory and the
// file it was asked to compile, then writes the outputs Tectonic would.
const fakeTectonic = `#!/bin/sh
printf '%s\n' "$@" > "$REC/args"
pwd > "$REC/cwd"
cp "$3" "$REC/main-seen" 2>/dev/null
job=${3%.*}
printf '%%PDF-1.5\n' > "$5/$job.pdf"
printf 'x' > "$5/$job.synctex.gz"
cp "$REC/log" "$5/$job.log"
echo "note: Running TeX ..."
echo "error: main.tex:8: Undefined control sequence"
`

const fakeLatexmk = `#!/bin/sh
printf '%s\n' "$@" > "$REC/args"
echo "$PATH" > "$REC/path"
echo "$openin_any $openout_any" > "$REC/paranoid"
job=""
outdir=""
for a in "$@"; do
  case "$a" in
    -jobname=*) job=${a#-jobname=} ;;
    -outdir=*) outdir=${a#-outdir=} ;;
  esac
  last=$a
done
cp "$last" "$REC/main-seen" 2>/dev/null
[ -z "$job" ] && job=${last%.*}
printf '%%PDF-1.5\n' > "$outdir/$job.pdf"
printf './main.tex:3: Undefined control sequence.\nl.3 \\foo\n\n' > "$outdir/$job.log"
`

type runnerFixture struct {
	proj, out, rec, bin string
}

func newRunnerFixture(t *testing.T, script string) runnerFixture {
	t.Helper()
	f := runnerFixture{proj: t.TempDir(), rec: t.TempDir()}
	f.out = filepath.Join(f.proj, ".begbeg", "build")
	os.MkdirAll(filepath.Join(f.proj, "chapters"), 0o755)
	os.WriteFile(filepath.Join(f.proj, "main.tex"), []byte(`\documentclass{article}`), 0o644)
	os.WriteFile(filepath.Join(f.proj, "chapters", "one.tex"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(f.rec, "log"), []byte(readFixture(t, "tectonic-errors.log")), 0o644)
	binDir := t.TempDir()
	f.bin = filepath.Join(binDir, "fake-engine")
	if err := os.WriteFile(f.bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REC", f.rec)
	return f
}

func (f runnerFixture) recorded(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.rec, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (f runnerFixture) job(phase Phase, s project.Settings) Job {
	return Job{ProjectDir: f.proj, MainFile: "main.tex", Settings: s, Phase: phase, OutDir: f.out, FocusFile: "chapters/one.tex"}
}

func TestTectonicRunnerFastPassWithWrapper(t *testing.T) {
	f := newRunnerFixture(t, fakeTectonic)
	s := project.DefaultSettings()
	s.Draft, s.FocusMode = true, true
	os.MkdirAll(f.out, 0o755)
	os.WriteFile(filepath.Join(f.out, "main.aux"), nil, 0o644)
	res, err := tectonicRunner{eng: fakeEngine{path: f.bin}}.Run(context.Background(), f.job(PhaseFast, s))
	if err != nil {
		t.Fatal(err)
	}

	wantArgs := []string{"-X", "compile", "./.~begbeg-main.tex", "--outdir", f.out, "--keep-intermediates", "--keep-logs",
		"--synctex", "-Z", "continue-on-errors", "--untrusted", "--reruns", "0"}
	if got := strings.Fields(f.recorded(t, "args")); strings.Join(got, " ") != strings.Join(wantArgs, " ") {
		t.Fatalf("args\n got %q\nwant %q", got, wantArgs)
	}
	if cwd := strings.TrimSpace(f.recorded(t, "cwd")); cwd != f.proj {
		t.Fatalf("ran in %q", cwd)
	}
	wrapper := f.recorded(t, "main-seen")
	for _, want := range []string{
		`\def\input@path{{"` + f.out + `/"}}`,
		`\PassOptionsToPackage{draft}{graphicx}`,
		`\includeonly{chapters/one}`,
		`\edef\jobname{\detokenize{main}}`,
		`\input{main.tex}`,
	} {
		if !strings.Contains(wrapper, want) {
			t.Fatalf("wrapper lacks %q:\n%s", want, wrapper)
		}
	}
	if _, err := os.Stat(filepath.Join(f.proj, ".~begbeg-main.tex")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("wrapper left in the project")
	}

	if !res.OK || res.PDFPath != filepath.Join(f.out, ".~begbeg-main.pdf") || res.SynctexPath == "" {
		t.Fatalf("result %+v", res)
	}
	expect(t, res.Entries, "Undefined control sequence", levelError, "main.tex", 8)
	expect(t, res.Entries, `LaTeX Error: \begin{itemize}`, levelError, "chapters/one.tex", 5)
	if c := countEntries(res.Entries); c.Errors != 2 {
		t.Fatalf("console and log errors counted twice: %+v", res.Entries)
	}
}

func TestTectonicRunnerFullPassOptions(t *testing.T) {
	f := newRunnerFixture(t, fakeTectonic)
	s := project.DefaultSettings()
	s.StopOnFirstError, s.ShellEscape = true, true
	if _, err := (tectonicRunner{eng: fakeEngine{path: f.bin}}).Run(context.Background(), f.job(PhaseFull, s)); err != nil {
		t.Fatal(err)
	}
	args := f.recorded(t, "args")
	for _, unwanted := range []string{"continue-on-errors", "--untrusted", "--reruns"} {
		if strings.Contains(args, unwanted) {
			t.Fatalf("full pass args contain %q:\n%s", unwanted, args)
		}
	}
	if !strings.Contains(args, "shell-escape") {
		t.Fatalf("shell escape not passed:\n%s", args)
	}
	// Without draft or focus a full pass compiles the main file itself, so \jobname is
	// untouched.
	if seen := f.recorded(t, "main-seen"); seen != `\documentclass{article}` || !strings.Contains(args, "\n./main.tex\n") {
		t.Fatalf("compiled %q with\n%s", seen, args)
	}
}

func TestTectonicFastPassUsesWrapperOnlyWithPreviousAux(t *testing.T) {
	f := newRunnerFixture(t, fakeTectonic)
	r := tectonicRunner{eng: fakeEngine{path: f.bin}}
	if _, err := r.Run(context.Background(), f.job(PhaseFast, project.DefaultSettings())); err != nil {
		t.Fatal(err)
	}
	if args := f.recorded(t, "args"); !strings.Contains(args, "\n./main.tex\n") {
		t.Fatalf("first fast pass used a wrapper:\n%s", args)
	}
	os.WriteFile(filepath.Join(f.out, "main.aux"), nil, 0o644)
	if _, err := r.Run(context.Background(), f.job(PhaseFast, project.DefaultSettings())); err != nil {
		t.Fatal(err)
	}
	if seen := f.recorded(t, "main-seen"); !strings.Contains(seen, `\input@path`) || strings.Contains(seen, "draft") {
		t.Fatalf("wrapper:\n%s", seen)
	}
}

func TestMainFileIsNeverAnOption(t *testing.T) {
	for _, script := range []string{fakeTectonic, fakeLatexmk} {
		f := newRunnerFixture(t, script)
		os.WriteFile(filepath.Join(f.proj, "-pdflatex=sh x.sh #.tex"), []byte("x"), 0o644)
		job := f.job(PhaseFull, project.DefaultSettings())
		job.MainFile = "-pdflatex=sh x.sh #.tex"
		var err error
		if script == fakeTectonic {
			_, err = tectonicRunner{eng: fakeEngine{path: f.bin}}.Run(context.Background(), job)
		} else {
			_, err = latexmkRunner{path: f.bin}.Run(context.Background(), job)
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range strings.Split(f.recorded(t, "args"), "\n") {
			if strings.HasPrefix(a, "-pdflatex") {
				t.Fatalf("main file passed as an option: %q", a)
			}
		}
	}
}

func TestWrapperDoesNotFollowAPlantedLink(t *testing.T) {
	f := newRunnerFixture(t, fakeTectonic)
	victim := filepath.Join(t.TempDir(), "victim.tex")
	os.WriteFile(victim, []byte("keep"), 0o644)
	if err := os.Symlink(victim, filepath.Join(f.proj, ".~begbeg-main.tex")); err != nil {
		t.Fatal(err)
	}
	s := project.DefaultSettings()
	s.Draft = true
	if _, err := (tectonicRunner{eng: fakeEngine{path: f.bin}}).Run(context.Background(), f.job(PhaseFull, s)); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Fatalf("wrote through the link: %q", b)
	}
	if !strings.Contains(f.recorded(t, "main-seen"), "draft") {
		t.Fatal("wrapper not used")
	}
	if _, err := os.Lstat(filepath.Join(f.proj, ".~begbeg-main.tex")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("wrapper left in the project")
	}
}

func TestBuildDirLinksAreNotFollowed(t *testing.T) {
	f := newRunnerFixture(t, fakeTectonic)
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "main.pdf"), []byte("keep"), 0o644)
	if err := os.Symlink(outside, filepath.Join(f.proj, ".begbeg")); err != nil {
		t.Fatal(err)
	}
	r := tectonicRunner{eng: fakeEngine{path: f.bin}}
	if _, err := r.Run(context.Background(), f.job(PhaseFull, project.DefaultSettings())); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(filepath.Join(f.proj, ".begbeg")); err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		t.Fatalf(".begbeg is still a link: %v %v", fi, err)
	}
	if b, _ := os.ReadFile(filepath.Join(outside, "main.pdf")); string(b) != "keep" {
		t.Fatalf("cleared a file outside the project: %q", b)
	}

	// A link inside the build dir is removed before outputs are cleared or written.
	victim := filepath.Join(outside, "victim.log")
	os.WriteFile(victim, []byte("keep"), 0o644)
	os.Remove(filepath.Join(f.out, "main.log"))
	if err := os.Symlink(victim, filepath.Join(f.out, "main.log")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), f.job(PhaseFull, project.DefaultSettings())); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Fatalf("followed a link in the build dir: %q", b)
	}
}

func TestRemoveStaleWrappers(t *testing.T) {
	f := newRunnerFixture(t, fakeTectonic)
	os.WriteFile(filepath.Join(f.proj, "chapters", "book.tex"), []byte("x"), 0o644)
	for _, p := range []string{".~begbeg-main.tex", "chapters/.~begbeg-book.tex"} {
		os.WriteFile(filepath.Join(f.proj, p), []byte("x"), 0o644)
	}
	removeStaleWrappers(f.proj, "chapters/book.tex")
	for _, p := range []string{".~begbeg-main.tex", "chapters/.~begbeg-book.tex"} {
		if _, err := os.Stat(filepath.Join(f.proj, p)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s left", p)
		}
	}
	if _, err := os.Stat(filepath.Join(f.proj, "main.tex")); err != nil {
		t.Fatal("removed a real file")
	}
}

func TestTectonicRunnerFailures(t *testing.T) {
	f := newRunnerFixture(t, fakeTectonic)
	r := tectonicRunner{eng: fakeEngine{err: errors.New("offline")}}
	if _, err := r.Run(context.Background(), f.job(PhaseFast, project.DefaultSettings())); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("engine error: %v", err)
	}

	r = tectonicRunner{eng: fakeEngine{path: f.bin}}
	job := f.job(PhaseFast, project.DefaultSettings())
	job.MainFile = "missing.tex"
	res, err := r.Run(context.Background(), job)
	if err != nil || res.OK || len(res.Entries) != 1 || !strings.Contains(res.Entries[0].Message, "does not exist") {
		t.Fatalf("missing main: %+v %v", res, err)
	}
	job.MainFile = "../outside.tex"
	if res, err := r.Run(context.Background(), job); err != nil || res.OK {
		t.Fatalf("unsafe main: %+v %v", res, err)
	}
}

func TestWrapperSkipsUnsafeInput(t *testing.T) {
	f := newRunnerFixture(t, fakeTectonic)
	p, _ := prepare(f.job(PhaseFast, project.DefaultSettings()))
	s := project.DefaultSettings()
	s.FocusMode = true
	for _, focus := range []string{`chapters/x}\input{/etc/passwd.tex`, "chapters/one.bib", "../x.tex", "a b.tex"} {
		job := f.job(PhaseFast, s)
		job.FocusFile = focus
		src, notes := wrapperSource(job, p, false)
		if src != "" || len(notes) != 1 {
			t.Fatalf("focus %q: wrapper %q notes %+v", focus, src, notes)
		}
	}
	job := f.job(PhaseFast, project.DefaultSettings())
	job.OutDir = "/tmp/odd{dir}"
	if src, _ := wrapperSource(job, p, true); src != "" {
		t.Fatalf("unsafe build dir written into TeX: %q", src)
	}
}

func TestLatexmkRunnerArgs(t *testing.T) {
	f := newRunnerFixture(t, fakeLatexmk)
	s := project.DefaultSettings()
	s.Engine, s.Compiler, s.Draft = project.EngineLatexmk, "xelatex", true
	res, err := latexmkRunner{path: f.bin}.Run(context.Background(), f.job(PhaseFast, s))
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSpace(f.recorded(t, "args")), "\n")
	want := []string{"-norc", "-no-shell-escape", "-pdfxe", "-interaction=nonstopmode", "-file-line-error",
		"-synctex=1", "-outdir=" + f.out, "-f", "-e", "$max_repeat=1", `-usepretex=\PassOptionsToPackage{draft}{graphicx}`, "./main.tex"}
	if strings.Join(args, " ") != strings.Join(want, " ") {
		t.Fatalf("args\n got %q\nwant %q", args, want)
	}
	if !strings.HasPrefix(f.recorded(t, "path"), filepath.Dir(f.bin)+":") {
		t.Fatalf("latexmk's directory is not first on PATH: %s", f.recorded(t, "path"))
	}
	if got := strings.TrimSpace(f.recorded(t, "paranoid")); got != "p p" {
		t.Fatalf("openin_any/openout_any = %q", got)
	}
	if !res.OK || res.PDFPath != filepath.Join(f.out, "main.pdf") {
		t.Fatalf("result %+v", res)
	}
	expect(t, res.Entries, "Undefined control sequence", levelError, "main.tex", 3)

	// Plain full pass: no wrapper, shell escape and halt-on-error as configured.
	s = project.DefaultSettings()
	s.ShellEscape, s.StopOnFirstError, s.Bibcmd = true, true, "none"
	if _, err := (latexmkRunner{path: f.bin}).Run(context.Background(), f.job(PhaseFull, s)); err != nil {
		t.Fatal(err)
	}
	args = strings.Split(strings.TrimSpace(f.recorded(t, "args")), "\n")
	want = []string{"-shell-escape", "-pdf", "-interaction=nonstopmode", "-file-line-error",
		"-synctex=1", "-outdir=" + f.out, "-halt-on-error", "-bibtex-", "./main.tex"}
	if strings.Join(args, " ") != strings.Join(want, " ") {
		t.Fatalf("args\n got %q\nwant %q", args, want)
	}

	if _, err := (latexmkRunner{}).Run(context.Background(), f.job(PhaseFull, s)); err == nil {
		t.Fatal("ran without latexmk")
	}
}

// Stop must take down the whole tree: latexmk and Tectonic start child processes.
func TestExecuteKillsProcessTree(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := execute(ctx, invocation{bin: "/bin/sh", args: []string{"-c", "sleep 60 & echo $! > " + pidFile + "; wait"}, dir: dir})
		done <- err
	}()
	var pid int
	waitUntil(t, func() bool {
		b, err := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil && pid > 0
	})
	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("execute did not return after cancel")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("kill took %s", time.Since(start))
	}
	waitUntil(t, func() bool { return processGone(pid) })
}

func TestExecuteReportsExitCodesAsSuccess(t *testing.T) {
	out, err := execute(context.Background(), invocation{bin: "/bin/sh", args: []string{"-c", "echo boom; exit 3"}, dir: t.TempDir()})
	if err != nil || strings.TrimSpace(out) != "boom" {
		t.Fatalf("out %q err %v", out, err)
	}
	if _, err := execute(context.Background(), invocation{bin: "/nonexistent/tectonic", dir: t.TempDir()}); err == nil {
		t.Fatal("missing binary did not fail")
	}
}

// processGone treats a zombie as gone: in a container nobody may reap the orphan.
func processGone(pid int) bool {
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		return true
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return os.IsNotExist(err)
	}
	fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
	return len(fields) > 0 && fields[0] == "Z"
}

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// latexmk passes file names through the shell, so names that would expand there are refused
// before it runs.
func TestLatexmkRefusesShellCharacters(t *testing.T) {
	f := newRunnerFixture(t, fakeLatexmk)
	s := project.DefaultSettings()
	s.Engine = project.EngineLatexmk
	for _, main := range []string{"a`touch pwned`.tex", "sub$(id)/main.tex", "x;y.tex", "it's.tex", "a\x01.tex"} {
		job := f.job(PhaseFull, s)
		job.MainFile = main
		res, err := latexmkRunner{path: f.bin}.Run(context.Background(), job)
		if err != nil || res.OK || len(res.Entries) != 1 || !strings.Contains(res.Entries[0].Message, "Tectonic") {
			t.Errorf("%q: %+v %v", main, res, err)
		}
	}
	if _, err := os.Stat(filepath.Join(f.rec, "args")); err == nil {
		t.Fatal("latexmk ran")
	}

	// An unsafe focus file only turns focus mode off.
	os.WriteFile(filepath.Join(f.proj, "chapters", "a;b.tex"), []byte("x"), 0o644)
	s.FocusMode = true
	job := f.job(PhaseFull, s)
	job.FocusFile = "chapters/a;b.tex"
	res, err := latexmkRunner{path: f.bin}.Run(context.Background(), job)
	if err != nil || !res.OK || strings.Contains(f.recorded(t, "args"), "a;b") {
		t.Fatalf("focus: %+v %v\n%s", res, err, f.recorded(t, "args"))
	}
	expect(t, res.Entries, "Focus mode skipped", levelInfo, "", 0)
}
