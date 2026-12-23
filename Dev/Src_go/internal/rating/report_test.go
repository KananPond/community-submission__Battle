package rating_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"firefight/internal/rating"
)

func TestRenderSVGAndSingleFileHTMLAndSave(t *testing.T) {
	recs := []rating.MatchRecord{
		leg("m1", "A", "B", "blue", 20, 10, 1), leg("m1", "B", "A", "red", 5, 15, 2),
		leg("m1", "A", "C", "draw", 10, 10, 3), leg("m1", "C", "A", "draw", 10, 10, 4),
	}
	opts := rating.DefaultLadderOptions()
	ev, err := rating.Evaluate(recs, nil, opts, rating.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	// 注入脚本闭合测试 XML/JSON 转义
	ev.Report.Players[0].Player = `</script><script>alert("x")</script> & <tag>`
	svg := rating.RenderSVG(ev.Report)
	if strings.Contains(svg, "<script>") || !strings.Contains(svg, "&lt;") {
		t.Fatal("SVG 未正确转义玩家名称")
	}
	if !strings.Contains(svg, "Glicko-2 天梯图") || !strings.Contains(svg, "95%") {
		t.Fatal("SVG 缺少标题或图例")
	}
	htmlBytes, err := rating.RenderHTML(ev.Report)
	if err != nil {
		t.Fatal(err)
	}
	html := string(htmlBytes)
	if strings.Count(html, "</script>") != 2 {
		t.Fatalf("HTML script 闭合标签异常：%d", strings.Count(html, "</script>"))
	}
	if strings.Contains(html, "<script src=") || strings.Contains(html, "__LADDER_DATA__") {
		t.Fatal("HTML 不应依赖外部脚本且占位符应已替换")
	}

	// 正常内容 SaveEvaluation 四件套
	evClean, _ := rating.Evaluate(recs, nil, opts, rating.DefaultConfig())
	outDir := filepath.Join(t.TempDir(), "out")
	if err := rating.SaveEvaluation(outDir, evClean); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ratings.json", "ladder.json", "ladder.svg", "index.html"} {
		st, err := os.Stat(filepath.Join(outDir, name))
		if err != nil || st.Size() < 100 {
			t.Fatalf("输出文件异常 %s：%v", name, err)
		}
	}
	b, _ := os.ReadFile(filepath.Join(outDir, "ladder.json"))
	var got rating.LadderReport
	if err := json.Unmarshal(b, &got); err != nil || len(got.Players) != len(evClean.Report.Players) {
		t.Fatalf("ladder.json 无法回读：%v", err)
	}
	if ev1SVG, _ := os.ReadFile(filepath.Join(outDir, "ladder.svg")); string(ev1SVG) != rating.RenderSVG(evClean.Report) {
		t.Fatal("RenderSVG 非确定性")
	}
}
