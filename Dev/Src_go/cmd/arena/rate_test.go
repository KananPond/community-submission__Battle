package main

import (
	"os"
	"path/filepath"
	"testing"

	"firefight/internal/rating"
)

func TestRunRateOptionsAndOutputs(t *testing.T) {
	dir := t.TempDir()
	resDir := filepath.Join(dir, "results")
	if err := os.MkdirAll(resDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 4 名参赛者、同图两局换边，共 6 组小系列 / 12 局
	pairs := [][2]string{{"A", "B"}, {"A", "C"}, {"A", "D"}, {"B", "C"}, {"B", "D"}, {"C", "D"}}
	idx := 0
	for _, p := range pairs {
		for legNo := 0; legNo < 2; legNo++ {
			blue, red := p[0], p[1]
			if legNo == 1 {
				blue, red = red, blue
			}
			winner := "blue"
			if (idx+legNo)%3 == 0 {
				winner = "red"
			} else if idx == 4 {
				winner = "draw"
			}
			rec := rating.MatchRecord{
				Version: 1, MapID: "map-x", Seed: uint32(idx + 1), Blue: blue, Red: red, Winner: winner,
				Remaining: rating.FloatPair{Blue: 20 + float64(idx), Red: 15}, Totals: rating.FloatPair{Blue: 40, Red: 30},
				Turns: 20,
			}
			if err := rating.SaveMatchRecord(filepath.Join(resDir, string(rune('a'+idx))+".json"), rec); err != nil {
				t.Fatal(err)
			}
			idx++
		}
	}

	seriesDir := filepath.Join(dir, "series-out")
	ev, err := runRate(rateOptions{Inputs: []string{resDir}, OutDir: seriesDir})
	if err != nil {
		t.Fatal(err)
	}
	if len(ev.Report.Players) != 4 || ev.Report.Items != 6 || ev.Report.Legs != 12 {
		t.Fatalf("默认 series/batch 汇总数量错误：items=%d legs=%d players=%d", ev.Report.Items, ev.Report.Legs, len(ev.Report.Players))
	}
	for _, name := range []string{"ratings.json", "ladder.json", "ladder.svg", "index.html"} {
		if st, err := os.Stat(filepath.Join(seriesDir, name)); err != nil || st.Size() == 0 {
			t.Fatalf("缺输出文件 %s：%v", name, err)
		}
	}

	// match + sequential + 关闭分档
	evM, err := runRate(rateOptions{Inputs: []string{resDir}, OutDir: filepath.Join(dir, "match-out"), Unit: "match", Period: "sequential", TiersMode: "off"})
	if err != nil {
		t.Fatal(err)
	}
	if evM.Report.Items != 12 || evM.Report.TiersEnabled {
		t.Fatalf("match 模式参数未生效：%+v", evM.Report)
	}
	for _, r := range evM.Report.Players {
		if r.Tier != "" {
			t.Fatal("tiers=off 仍有分档")
		}
	}

	// 续算：用上一轮 ratings.json 作为 state
	stateFile := filepath.Join(seriesDir, "ratings.json")
	ev2, err := runRate(rateOptions{Inputs: []string{resDir}, OutDir: filepath.Join(dir, "period2"), StatePath: stateFile})
	if err != nil {
		t.Fatal(err)
	}
	foundP := false
	for _, r := range ev2.Report.Players {
		if r.Player == "A" {
			foundP = true
			if r.Games <= 3 || r.RatingBefore == 0 {
				t.Fatalf("state 续算统计未累加：%+v", r)
			}
		}
	}
	if !foundP {
		t.Fatal("续算结果缺 A")
	}

	// 错误路径：缺输入、非法 tier-cuts、非法 tau、单局不完整 strict
	if _, err := runRate(rateOptions{Inputs: nil}); err == nil {
		t.Fatal("空输入未报错")
	}
	if _, err := runRate(rateOptions{Inputs: []string{resDir}, TierCuts: "0.3,0.1,0.6"}); err == nil {
		t.Fatal("逆序 tier-cuts 未报错")
	}
	if _, err := runRate(rateOptions{Inputs: []string{resDir}, Tau: -0.5}); err == nil {
		t.Fatal("负 tau 未报错")
	}
	onePath := filepath.Join(dir, "one.json")
	_ = rating.SaveMatchRecord(onePath, rating.MatchRecord{Version: 1, MapID: "m", Blue: "X", Red: "Y", Winner: "blue", Remaining: rating.FloatPair{Blue: 1}})
	if _, err := runRate(rateOptions{Inputs: []string{onePath}, StrictComplete: true}); err == nil {
		t.Fatal("strict-complete 未拒绝 1 局小系列")
	}
}

func TestParticipantLabelPriority(t *testing.T) {
	if got := participantLabel("custom", "/x/bot-a.exe", "strong", "CN"); got != "custom" {
		t.Fatalf("显式标签优先级错误：%s", got)
	}
	if got := participantLabel("", "/x/bot-a.exe", "strong", "CN"); got != "bot-a" {
		t.Fatalf("子进程文件名标签错误：%s", got)
	}
	if got := participantLabel("", "", "strong", "cn"); got != "strong-CN" {
		t.Fatalf("内置 bot 标签错误：%s", got)
	}
}
