package compile

import (
	"context"
	"errors"
	"os/exec"
	"sync"
	"time"
)

// maxConsole caps the captured stdout/stderr of an engine; only the tail is kept.
const maxConsole = 1 << 20

// invocation is one engine process.
type invocation struct {
	bin  string
	args []string
	dir  string
	env  []string
}

// execute runs inv and returns its combined output. A non-zero exit is not an error here:
// TeX engines exit non-zero on document errors, which the logs describe. On cancellation
// the whole process tree is killed, so latexmk's pdflatex children do not linger.
func execute(ctx context.Context, inv invocation) (string, error) {
	cmd := exec.Command(inv.bin, inv.args...)
	cmd.Dir = inv.dir
	cmd.Env = inv.env
	out := &tailBuffer{max: maxConsole}
	cmd.Stdout, cmd.Stderr = out, out
	setProcessGroup(cmd)
	// A grandchild that survives the kill would otherwise keep the pipe and Wait open.
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var exitErr *exec.ExitError
		if err != nil && !errors.As(err, &exitErr) {
			return out.String(), err
		}
		return out.String(), nil
	case <-ctx.Done():
		killTree(cmd)
		<-done
		return out.String(), ctx.Err()
	}
}

type tailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if over := len(b.buf) - b.max; over > 0 {
		b.buf = append(b.buf[:0], b.buf[over:]...)
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}
