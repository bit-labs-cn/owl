//go:build windows

package scheduler

import (
	"os/exec"
	"strconv"
	"syscall"
)

// prepareProcess 让命令在新进程组里运行，避免继承当前控制台的 Ctrl+C 等信号。
func prepareProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
		HideWindow:    true,
	}
}

// killProcessTree 用 taskkill 结束整棵进程树；失败时至少结束直接子进程。
func killProcessTree(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	killer := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
	killer.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = killer.Run()
	return cmd.Process.Kill()
}
