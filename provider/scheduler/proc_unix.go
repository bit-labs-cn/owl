//go:build !windows

package scheduler

import (
	"os/exec"
	"syscall"
)

// prepareProcess 让命令在新进程组里运行，便于超时时整组结束。
func prepareProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcessTree 结束整个进程组，避免 sh -c 退出后留下后台子进程。
func killProcessTree(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && err != syscall.ESRCH {
		return err
	}
	return nil
}
