package rating_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"firefight/internal/rating"
)

func leg(mapID, blue, red, winner string, remBlue, remRed float64, seed uint32) rating.MatchRecord {
	return rating.MatchRecord{
		Version: 1, MapID: mapID, Seed: seed, Blue: blue, Red: red, Winner: winner,
		Verdict: "score", Remaining: rating.FloatPair{Blue: remBlue, Red: remRed},
		Totals: rating.FloatPair{Blue: remBlue * 2, Red: remRed * 2}, Turns: 20, Finished: false,
	}
}

func TestSeriesR15PointsRemainingAndDraw(t *testing.T) {
	// 1) 累计胜利分直接定胜负
	s1, err := rating.BuildSeries([]rating.MatchRecord{
		leg("m1", "B", "A", "draw", 12, 10, 2),
		leg("m1", "A", "B", "blue", 15, 8, 1), // A 一胜一平 = 1.5 分，B 0.5 分
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(s1) != 1 || !s1[0].Complete || s1[0].Winner != "A" || s1[0].Method != "points" || s1[0].ScoreA != 1 {
		t.Fatalf("小系列按胜利分判定异常：%+v", s1)
	}

	// 2) 一胜一负（1:1）vs 两平（1:1）同分 → 比两局总剩余战力
	tieLegs := []rating.MatchRecord{
		leg("m1", "A", "B", "blue", 30, 10, 11), // A 胜：A 得 1 分，remA+30
		leg("m1", "B", "A", "blue", 15, 10, 12), // B 胜：A 得 0 分，remA+10，合计 A=40、B=10+15=25
	}
	s2, _ := rating.BuildSeries(tieLegs)
	if s2[0].Winner != "A" || s2[0].Method != "remaining" || s2[0].PointsA != 1 || s2[0].PointsB != 1 {
		t.Fatalf("剩余战力破平异常：%+v", s2[0])
	}
	// 输入顺序反转结果一致
	s2rev, _ := rating.BuildSeries([]rating.MatchRecord{tieLegs[1], tieLegs[0]})
	if !reflect.DeepEqual(s2, s2rev) {
		t.Fatal("输入顺序反转改变了小系列结果")
	}

	// 3) 两平：胜利分 1:1，剩余战力也相等 → 系列平局
	s3, _ := rating.BuildSeries([]rating.MatchRecord{
		leg("m1", "A", "B", "draw", 12, 12, 1), leg("m1", "B", "A", "draw", 12, 12, 2),
	})
	if s3[0].Winner != "draw" || s3[0].ScoreA != 0.5 || s3[0].Method != "draw" {
		t.Fatalf("两平且剩余相同应为系列平局：%+v", s3[0])
	}

	// 自我对局身份不能进入天梯
	bad := leg("m1", "A", "A", "blue", 10, 1, 1)
	if _, err := rating.BuildSeries([]rating.MatchRecord{bad}); err == nil {
		t.Fatal("Blue==Red 未拒绝")
	}
}

func TestWinnerIsAuthoritativeNotTotalsForSeries(t *testing.T) {
	// V1 等即时胜利可能总分落后但仍判胜：Winner=blue 必须给蓝方 1 分
	rec := leg("m1", "A", "B", "blue", 12, 9, 1)
	rec.Totals = rating.FloatPair{Blue: 40, Red: 120}
	rec.Verdict = "V1"
	rec.Finished = true
	ev, err := rating.Evaluate([]rating.MatchRecord{rec}, nil, rating.DefaultLadderOptions(), rating.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	// A 获胜但双方初始 RD 大，A 评分必须高于 1500、B 低于 1500
	if ev.Report.Players[0].Player != "A" || ev.Report.Players[0].Rating <= 1500 || ev.Report.Players[1].Rating >= 1500 {
		t.Fatalf("未按 Winner 给 Glicko 分（或总分覆盖了 Winner）：%+v", ev.Report.Players)
	}
}

func TestEvaluateUnitPeriodTiersAndWarnings(t *testing.T) {
	// sequential 顺序效应：A 先赢后输 vs 先输后赢结果不同；batch 对称两局则回到 1500 附近
	w1 := leg("m", "A", "B", "blue", 10, 5, 1)
	w2 := leg("m", "B", "A", "blue", 10, 5, 2) // B 在蓝方赢 = A 输
	optsSeq := rating.DefaultLadderOptions()
	optsSeq.Unit, optsSeq.Period = "match", "sequential"
	ev12, err := rating.Evaluate([]rating.MatchRecord{w1, w2}, nil, optsSeq, rating.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	ev21, _ := rating.Evaluate([]rating.MatchRecord{w2, w1}, nil, optsSeq, rating.DefaultConfig())
	r12A, r21A := 0.0, 0.0
	for _, r := range ev12.Report.Players {
		if r.Player == "A" {
			r12A = r.Rating
		}
	}
	for _, r := range ev21.Report.Players {
		if r.Player == "A" {
			r21A = r.Rating
		}
	}
	if !(r21A > r12A+20) {
		t.Fatalf("sequential 顺序效应不明显：先输后赢 A=%.2f，先赢后输 A=%.2f", r21A, r12A)
	}

	// batch 同样对称两局结果与顺序无关
	optsBatch := optsSeq
	optsBatch.Period = "batch"
	b12, _ := rating.Evaluate([]rating.MatchRecord{w1, w2}, nil, optsBatch, rating.DefaultConfig())
	b21, _ := rating.Evaluate([]rating.MatchRecord{w2, w1}, nil, optsBatch, rating.DefaultConfig())
	if mathAbs(b12.Report.Players[0].Rating-b21.Report.Players[0].Rating) > 1e-9 {
		t.Fatalf("batch 顺序不应影响结果：%v vs %v", b12.Report.Players, b21.Report.Players)
	}

	// 10 人 10/20/30/40 分档：S1 / A2 / B3 / C4
	prior := map[string]rating.Player{}
	recs := []rating.MatchRecord{}
	for i := 0; i < 10; i++ {
		id := string(rune('A' + i))
		prior[id] = rating.Player{ID: id, Rating: float64(2000 - 20*i), RD: 20, Volatility: 0.06}
	}
	recs = append(recs, leg("m", "A", "B", "blue", 10, 5, 1)) // 让 A 更高，其余无局者保持分差排序
	opts10 := rating.DefaultLadderOptions()
	ev10, err := rating.Evaluate(recs, prior, opts10, rating.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, row := range ev10.Report.Players {
		counts[row.Tier]++
	}
	if counts["S"] != 1 || counts["A"] != 2 || counts["B"] != 3 || counts["C"] != 4 {
		t.Fatalf("10人分档数量不对：%v，rows=%+v", counts, ev10.Report.Players)
	}

	// 关闭分档
	optsOff := opts10
	optsOff.TiersEnabled = false
	evOff, _ := rating.Evaluate(recs, prior, optsOff, rating.DefaultConfig())
	for _, row := range evOff.Report.Players {
		if row.Tier != "" {
			t.Fatalf("关闭分档后 tier 非空：%+v", row)
		}
	}

	// 非完整小系列：默认警告不拒；StrictComplete 报错
	oneLeg := []rating.MatchRecord{leg("m", "A", "B", "blue", 10, 5, 1)}
	evPart, err := rating.Evaluate(oneLeg, nil, opts10, rating.DefaultConfig())
	if err != nil || len(evPart.Report.Warnings) != 1 {
		t.Fatalf("非完整系列应给警告：%v %+v", err, evPart)
	}
	strict := opts10
	strict.StrictComplete = true
	if _, err := rating.Evaluate(oneLeg, nil, strict, rating.DefaultConfig()); err == nil {
		t.Fatal("StrictComplete 未拒绝单局不完整系列")
	}
}

func mathAbs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func TestLoadMatchRecordsFormatsAndStateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	r1 := leg("m1", "A", "B", "blue", 20, 10, 1)
	r2 := leg("m1", "B", "A", "red", 5, 15, 2) // 换边：红 A 胜，A 两连胜
	mkJSON := func(v any) []byte { b, _ := json.Marshal(v); return b }

	_ = os.WriteFile(filepath.Join(dir, "01.json"), mkJSON([]rating.MatchRecord{r1}), 0o644)
	line2, _ := json.Marshal(r2)
	_ = os.WriteFile(filepath.Join(dir, "02.jsonl"), append(append([]byte(`{"matches":`), line2...), []byte(`}`)...), 0o644) // 故意非数组测试报错路径
	if _, err := rating.LoadMatchRecords([]string{filepath.Join(dir, "02.jsonl")}); err == nil {
		t.Fatal("非法 JSONL 未报错")
	}
	_ = os.WriteFile(filepath.Join(dir, "02.jsonl"), append(line2, '\n'), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "ratings.json"), []byte(`{"players":{}}`), 0o644) // 目录扫描跳过
	_ = os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"game":"firefight"}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "summary.json"), []byte(`{"status":"complete-frozen"}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "01.judge.json"), []byte(`{"version":1,"final":{"verdict":"J-FORFEIT"}}`), 0o644)

	recs, err := rating.LoadMatchRecords([]string{dir})
	if err != nil || len(recs) != 2 {
		t.Fatalf("目录混合 JSON/JSONL 读取异常：%v %+v", err, recs)
	}
	// 包装格式
	wrapPath := filepath.Join(dir, "wrap.json")
	_ = os.WriteFile(wrapPath, mkJSON(map[string]any{"results": []rating.MatchRecord{r1, r2}}), 0o644)
	wrapRecs, err := rating.LoadMatchRecords([]string{wrapPath})
	if err != nil || len(wrapRecs) != 2 {
		t.Fatalf("results 包装读取失败：%v", err)
	}

	// 两轮续算：ratings.json 保存后 LoadStateFile 恢复状态
	ev1, err := rating.Evaluate(wrapRecs, nil, rating.DefaultLadderOptions(), rating.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(dir, "state", "ratings.json")
	writeStateForTest(t, statePath, ev1.State)
	prior, cfg, err := rating.LoadStateFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if prior["A"].Games != 1 || prior["A"].Legs != 2 || cfg.DefaultRD == 0 {
		t.Fatalf("state 往返统计丢失：%+v cfg=%+v", prior["A"], cfg)
	}
	ev2, err := rating.Evaluate(wrapRecs, prior, rating.DefaultLadderOptions(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if ev2.Report.Players[0].Games != 2 {
		t.Fatalf("第二轮 Games 未累加：%+v", ev2.Report.Players[0])
	}
	if strings.TrimSpace(PlayersJSONString(ev1.State.Players)) == "" {
		t.Fatal("PlayersJSON 为空")
	}
}

func writeStateForTest(t *testing.T, path string, st rating.StateFile) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func PlayersJSONString(m map[string]rating.Player) string {
	return rating.PlayersJSON(m)
}
