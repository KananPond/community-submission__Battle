//go:build windows

package judge

import (
	"os/exec"
	"strconv"
	"syscall"
	"unsafe"
)

// Windows Job Object：把 bot 进程及其派生的子进程绑进一个作业，
// 设置 JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE——终止/关闭作业时整棵进程树退出。
var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObject          = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	procTerminateJobObject       = kernel32.NewProc("TerminateJobObject")
	procOpenProcess              = kernel32.NewProc("OpenProcess")
)

const (
	processAllAccess             = 0x001F0FFF
	jobObjectExtendedLimitInfo   = 9
	jobObjectLimitKillOnJobClose = 0x2000
)

// configureProcess 在 Windows 上无需额外进程属性（整树清理由 Job Object 保证）。
func configureProcess(*exec.Cmd) {}

// attachJob 创建 kill-on-close 作业并把 bot 进程（按 pid）绑进去，返回作业句柄。
// 失败返回 0（降级到 taskkill / Kill）。
func attachJob(pid int) uintptr {
	h, _, _ := procCreateJobObject.Call(0, 0)
	if h == 0 {
		return 0
	}
	// JOBOBJECT_EXTENDED_LIMIT_INFORMATION（class 9）x64 固定 144 字节，
	// 内嵌 BasicLimitInformation 的 LimitFlags 在偏移 16。
	var buf [144]byte
	*(*uint32)(unsafe.Pointer(&buf[16])) = jobObjectLimitKillOnJobClose
	r, _, _ := procSetInformationJobObject.Call(h, jobObjectExtendedLimitInfo, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if r == 0 {
		syscall.CloseHandle(syscall.Handle(h))
		return 0
	}
	ph, _, _ := procOpenProcess.Call(processAllAccess, 0, uintptr(pid))
	if ph == 0 {
		syscall.CloseHandle(syscall.Handle(h))
		return 0
	}
	r, _, _ = procAssignProcessToJobObject.Call(h, ph)
	syscall.CloseHandle(syscall.Handle(ph))
	if r == 0 {
		syscall.CloseHandle(syscall.Handle(h))
		return 0
	}
	return h
}

// terminateTree 终止 bot 的整个进程树。优先用 Job Object 终止（内核保证连子进程一起清理），
// 再兜底 taskkill /T 与 Process.Kill。
func terminateTree(cmd *exec.Cmd, job uintptr) {
	if job != 0 {
		procTerminateJobObject.Call(job, 1)
		syscall.CloseHandle(syscall.Handle(job))
	}
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := strconv.Itoa(cmd.Process.Pid)
	_ = exec.Command("taskkill", "/T", "/F", "/PID", pid).Run()
	_ = cmd.Process.Kill()
}
