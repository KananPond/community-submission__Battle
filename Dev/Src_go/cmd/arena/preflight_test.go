package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func buildProbeBot(t *testing.T, source string) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	if err := os.WriteFile(src, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "probe-bot")
	cmd := exec.Command("go", "build", "-o", exe, src)
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("编译探测 bot 失败：%v\n%s", err, out)
	}
	return exe
}

const goodProbeBot = `package main
import ("bufio"; "fmt"; "os")
func main() { r := bufio.NewScanner(os.Stdin); for r.Scan() { fmt.Println("{\"version\":2,\"orders\":[]}") } }
`

const crashingProbeBot = `package main
import ("fmt"; "os")
func main() { fmt.Println("not-json"); os.Exit(7) }
`

func TestRunPreflightAdmitsGoodBotAndWritesHashes(t *testing.T) {
	exe := buildProbeBot(t, goodProbeBot)
	outPath := filepath.Join(t.TempDir(), "admission.json")
	code, err := runPreflight([]string{
		"--bot", exe, "--map-pool", "d01", "--probe-turns", "1", "--turn-timeout", "3s", "--out", outPath,
	}, ioDiscard{})
	if err != nil || code != preflightExitOK {
		t.Fatalf("好 bot 应准入：code=%d err=%v", code, err)
	}
	b, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	var rep preflightReport
	if err := json.Unmarshal(b, &rep); err != nil {
		t.Fatal(err)
	}
	if !rep.OK || rep.Verdict != "ADMIT" || len(rep.Checks) != 2 || len(rep.BotSHA256) != 64 {
		t.Fatalf("准入报告字段异常：%+v", rep)
	}
}

func TestRunPreflightRejectsCrashingBot(t *testing.T) {
	exe := buildProbeBot(t, crashingProbeBot)
	outPath := filepath.Join(t.TempDir(), "reject.json")
	code, err := runPreflight([]string{
		"--bot", exe, "--map-pool", "d01-demerthin", "--probe-turns", "2", "--turn-timeout", "2s", "--out", outPath,
	}, ioDiscard{})
	if err != nil || code != preflightExitReject {
		t.Fatalf("崩溃 bot 应判 REJECT：code=%d err=%v", code, err)
	}
	b, _ := os.ReadFile(outPath)
	var rep preflightReport
	if err := json.Unmarshal(b, &rep); err != nil {
		t.Fatal(err)
	}
	if rep.OK || len(rep.Failures) == 0 {
		t.Fatalf("拒绝原因应写入报告：%+v", rep)
	}
}

func TestRunPreflightRejectsMissingBotWithReport(t *testing.T) {
	outPath := filepath.Join(t.TempDir(), "missing.json")
	code, err := runPreflight([]string{
		"--bot", filepath.Join(t.TempDir(), "missing-bot"), "--out", outPath,
	}, ioDiscard{})
	if err != nil || code != preflightExitReject {
		t.Fatalf("缺失 bot 应给出 REJECT 报告：code=%d err=%v", code, err)
	}
}

func TestDeploymentForMapRespectsScopeAndFallsBack(t *testing.T) {
	raw := []byte(`{"version":1,"maps":{"m1":{"blue":{"u1":[5,6]},"red":{"u1":[7,8]}}}}`)
	dep, err := deploymentForMap(raw, "m1", "blue")
	if err != nil || dep["u1"][0] != 5 {
		t.Fatalf("蓝方部署解析错误：%+v %v", dep, err)
	}
	dep, err = deploymentForMap(raw, "m2", "blue")
	if err != nil || len(dep) != 0 {
		t.Fatalf("其他地图应回退默认摆位：%+v %v", dep, err)
	}
	single := []byte(`{"version":1,"side":"blue","deployments":{"u1":[5,6]}}`)
	dep, err = deploymentForMap(single, "m1", "red")
	if err != nil || len(dep) != 0 {
		t.Fatalf("blue 单方部署不应套到 red 坐标：%+v %v", dep, err)
	}
}

type ioDiscard struct{}

func (ioDiscard) Write(p []byte) (int, error) { return len(p), nil }
