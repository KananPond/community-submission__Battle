package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"firefight/internal/judge"
	"firefight/internal/rating"
	"firefight/internal/replay"
)

func TestCmdJudgeWritesReportAndReplay(t *testing.T) {
	dir := t.TempDir()
	reportPath := filepath.Join(dir, "report.json")
	recordPath := filepath.Join(dir, "replay.json")
	resultPath := filepath.Join(dir, "result.json")
	cmdJudge([]string{
		"--turns", "1", "--seed", "7",
		"--blue-name", "test-blue", "--red-name", "test-red",
		"--report", reportPath, "--record", recordPath, "--result-json", resultPath,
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
	recs, err := rating.LoadMatchRecords([]string{resultPath})
	if err != nil || len(recs) != 1 {
		t.Fatalf("result-json 应能被 arena rate 读取：%v", err)
	}
	if recs[0].Winner != rep.Final.Winner || recs[0].Verdict != rep.Final.Verdict || recs[0].Blue != "test-blue" {
		t.Fatalf("result-json 与最终裁定不一致：%+v vs %+v", recs[0], rep.Final)
	}
}

func TestCmdJudgeVoidDoesNotWriteResultJSON(t *testing.T) {
	if os.Getenv("ARENA_VOID_HELPER") == "1" {
		cmdJudge([]string{
			"--bot-blue", filepath.Join(os.TempDir(), "missing-arena-bot"),
			"--bot-red", filepath.Join(os.TempDir(), "missing-arena-bot"),
			"--blue-name", "void-blue", "--red-name", "ok-red",
			"--turns", "1", "--no-rerun",
			"--report", os.Getenv("ARENA_VOID_REPORT"), "--result-json", os.Getenv("ARENA_VOID_RESULT"),
		})
		return
	}
	dir := t.TempDir()
	reportPath := filepath.Join(dir, "judge.json")
	resultPath := filepath.Join(dir, "result.json")
	cmd := exec.Command(os.Args[0], "-test.run=^TestCmdJudgeVoidDoesNotWriteResultJSON$")
	cmd.Env = append(os.Environ(), "ARENA_VOID_HELPER=1", "ARENA_VOID_REPORT="+reportPath, "ARENA_VOID_RESULT="+resultPath)
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 4 {
		t.Fatalf("void 结果应退出码 4：err=%v out=%s", err, out)
	}
	if _, err := os.Stat(reportPath); err != nil {
		t.Fatalf("void 时也应保留裁判报告：%v", err)
	}
	if _, err := os.Stat(resultPath); !os.IsNotExist(err) {
		t.Fatalf("void 不应产出计分结果 JSON：%v", err)
	}
}
