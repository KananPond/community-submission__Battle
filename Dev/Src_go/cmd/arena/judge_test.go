package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"firefight/internal/judge"
	"firefight/internal/replay"
)

func TestCmdJudgeWritesReportAndReplay(t *testing.T) {
	dir := t.TempDir()
	reportPath := filepath.Join(dir, "report.json")
	recordPath := filepath.Join(dir, "replay.json")
	cmdJudge([]string{
		"--turns", "1", "--seed", "7",
		"--blue-name", "test-blue", "--red-name", "test-red",
		"--report", reportPath, "--record", recordPath,
	})

	raw, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("读取裁判报告失败：%v", err)
	}
	var rep judge.Report
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatalf("解析裁判报告失败：%v", err)
	}
	if rep.Version != judge.ReportVersion || rep.MaxTurns != 1 {
		t.Fatalf("报告头部异常：version=%d max_turns=%d", rep.Version, rep.MaxTurns)
	}
	if rep.Blue.Name != "test-blue" || rep.Red.Name != "test-red" {
		t.Fatalf("参赛身份未写入报告：蓝=%q 红=%q", rep.Blue.Name, rep.Red.Name)
	}
	if rep.ReplayVerify == nil || !rep.ReplayVerify.OK {
		t.Fatalf("第一跑回放复核未通过：%+v", rep.ReplayVerify)
	}
	if rep.Rerun == nil || !rep.Rerun.Checked || !rep.Rerun.Identical {
		t.Fatalf("确定性复核结果异常：%+v", rep.Rerun)
	}
	if rep.Final.Source != "engine" || rep.Final.Verdict == "" {
		t.Fatalf("最终裁定异常：%+v", rep.Final)
	}

	f, err := replay.LoadFile(recordPath)
	if err != nil {
		t.Fatalf("读取首跑回放失败：%v", err)
	}
	if vr := replay.Verify(f); !vr.OK {
		t.Fatalf("首跑回放复核失败：%+v", vr)
	}
	if len(f.Turns) != 1 {
		t.Fatalf("回放回合数=%d，应为 1", len(f.Turns))
	}
}
