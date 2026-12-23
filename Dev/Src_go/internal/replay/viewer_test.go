package replay_test

import (
	"os"
	"strings"
	"testing"

	"firefight/internal/replay"
	"firefight/internal/sim"
)

func TestRenderSingleFileHTMLSafeAndSelfContained(t *testing.T) {
	sc, err := sim.CreateScenario(sim.ScenarioConfig{MapID: "c01-burghaun", Seed: 5})
	if err != nil {
		t.Fatal(err)
	}
	f, _, err := replay.RunAndRecord(sc, replayInput(sc, 2))
	if err != nil {
		t.Fatal(err)
	}
	// 注入闭合 script 字符串验证 JSON 转义安全性
	f.Turns[0].Units[0].ID = "</script><script>alert(1)</script>"
	html, err := replay.RenderHTML(f)
	if err != nil {
		t.Fatal(err)
	}
	s := string(html)
	if strings.Contains(s, "__REPLAY_JSON__") {
		t.Fatal("模板占位符未替换")
	}
	if strings.Count(s, "</script>") != 2 {
		t.Fatalf("script 闭合标签数量异常，可能存在注入：%d", strings.Count(s, "</script>"))
	}
	if strings.Contains(s, "<script src=") || strings.Contains(s, "<link rel=") {
		t.Fatal("单文件 viewer 不应依赖外部脚本或样式")
	}
	if !strings.Contains(s, `type="application/json"`) || !strings.Contains(s, "data-persp=\"blue\"") {
		t.Fatal("缺少内嵌数据或视角切换控件")
	}
	path := t.TempDir() + "/viewer.html"
	if err := replay.SaveHTML(path, f); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Size() < 10000 {
		t.Fatalf("SaveHTML 文件异常：%v", err)
	}
}
