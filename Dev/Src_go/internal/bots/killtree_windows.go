//go:build windows

package bots

import (
	"os/exec"
	"strconv"
	"syscall"
	"unsafe"
)

// Windows Job Object：把 bot 进程及其派生的子进程绑进一个作业，
// 设置 JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE——终止/关闭作业时整棵进程树退出。
// 单靠 Process.Kill 只结束主进程；taskkill /T 在主进程已退出时找不到树（错误 128），
// 都会留下孤儿子进程。Job Object 由内核保证子进程随作业一起清理。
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

// assignJob 创建 kill-on-close 作业并把 bot 进程（按 pid）绑进去，返回作业句柄。
// 失败返回 0（降级到 taskkill / Kill）。
func assignJob(pid int) uintptr {
	h, _, _ := procCreateJobObject.Call(0, 0)
	if h == 0 {
		return 0
	}
	// JOBOBJECT_EXTENDED_LIMIT_INFORMATION（class 9）x64 固定 144 字节，
	// 内嵌 BasicLimitInformation 的 LimitFlags 在偏移 16。用定长缓冲按偏移写入，
	// 避免 Go 结构体对齐与 Windows 布局不一致导致 ERROR_BAD_LENGTH。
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

// attachJob 把 bot 进程绑进 kill-on-close 作业，返回句柄（失败 0）。
func attachJob(pid int) uintptr { return assignJob(pid) }

// killTree 终止 bot 的整个进程树。优先用 Job Object 终止（内核保证连子进程一起清理），
// 再兜底 taskkill /T 与 Process.Kill。
func (b *ProcessBot) killTree() {
	if b.jobHandle != 0 {
		procTerminateJobObject.Call(b.jobHandle, 1)
		syscall.CloseHandle(syscall.Handle(b.jobHandle))
		b.jobHandle = 0
	}
	if b.cmd == nil || b.cmd.Process == nil {
		return
	}
	pid := strconv.Itoa(b.cmd.Process.Pid)
	_ = exec.Command("taskkill", "/T", "/F", "/PID", pid).Run()
	_ = b.cmd.Process.Kill()
}