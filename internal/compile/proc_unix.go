//go:build !windows

package compile

import (
	"os/exec"
	"syscall"
)

// setProcessGroup puts the engine in its own process group so killTree reaches the TeX,
// BibTeX and dvipdfmx processes it starts.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	cmd.Process.Kill()
}
