//go:build !windows

package judge

import (
	"os/exec"
	"syscall"
)

// configureProcess 让 bot 进程自成一个进程组，超时/判负时能连同派生子进程整组清理。
func configureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// attachJob 在非 Windows 平台无操作（Job Object 是 Windows 机制）。
func attachJob(int) uintptr { return 0 }

// terminateTree 终止 bot 的整个进程组；进程已退出时仍可清掉组内残留子进程。
func terminateTree(cmd *exec.Cmd, _ uintptr) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	_ = cmd.Process.Kill()
}
