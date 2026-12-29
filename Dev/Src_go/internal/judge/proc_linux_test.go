//go:build linux

package judge

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"firefight/internal/sim"
)

func TestLinuxTimeoutKillsWholeProcessGroup(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	script := filepath.Join(dir, "slow-bot.sh")
	body := fmt.Sprintf("#!/bin/sh\nsleep 30 &\necho $! > %q\nsleep 30\n", pidFile)
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	policy := DefaultPolicy()
	policy.TurnTimeout = 300 * time.Millisecond
	policy.Rerun = false

	rep, _, err := Run(Config{
		Scenario: testScenario(),
		Blue: func() (sim.Commander, error) {
			return StartProcess(ProcessOptions{Name: "slow-linux", Command: script, Policy: policy})
		},
		Red:      helperFactory(t, "echo", "echo-red", policy),
		MaxTurns: 2,
		Policy:   policy,
	})
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if rep.Blue.Timeouts != 1 || rep.Blue.Forfeited {
		t.Fatalf("应仅首回合超时、后续空命令且不判负：%+v", rep.Blue)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("子进程 PID 文件未生成：%v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 1 {
		t.Fatalf("非法子进程 PID：%q", raw)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		out, _ := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).CombinedOutput()
		st := strings.TrimSpace(string(out))
		if st == "" || strings.HasPrefix(st, "Z") {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("超时后子进程仍在运行（pid=%d）", pid)
}
