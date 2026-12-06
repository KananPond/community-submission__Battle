//go:build !windows

package bots

// attachJob 在非 Windows 平台无操作（Job Object 是 Windows 机制）。
func attachJob(int) uintptr { return 0 }

// killTree 终止 bot 进程。非 Windows 平台 Process.Kill 已足够；
// 进程组清理由调用方按需设置 Setpgid 处理。
func (b *ProcessBot) killTree() {
	if b.cmd != nil && b.cmd.Process != nil {
		_ = b.cmd.Process.Kill()
	}
}