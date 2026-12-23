package rating_test

import (
	"math"
	"testing"

	"firefight/internal/rating"
)

func closeEnough(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

// TestOfficialGlickmanExampleVector 对拍 Glickman《Example of the Glicko-2 system》完整 4 人向量。
func TestOfficialGlickmanExampleVector(t *testing.T) {
	players := map[string]rating.Player{
		"A": {ID: "A", Rating: 1500, RD: 200, Volatility: 0.06},
		"B": {ID: "B", Rating: 1400, RD: 30, Volatility: 0.06},
		"C": {ID: "C", Rating: 1550, RD: 100, Volatility: 0.06},
		"D": {ID: "D", Rating: 1700, RD: 300, Volatility: 0.06},
	}
	games := []rating.Game{
		{PlayerA: "A", PlayerB: "B", ScoreA: 1},
		{PlayerA: "A", PlayerB: "C", ScoreA: 0},
		{PlayerA: "A", PlayerB: "D", ScoreA: 0},
	}
	want := map[string][3]float64{
		"A": {1464.050670539, 151.516524124, 0.05999598429},
		"B": {1398.143558, 31.67021528, 0.05999912373},
		"C": {1570.394740, 97.70916852, 0.05999941947},
		"D": {1784.421790, 251.56556453, 0.05999901176},
	}
	got, err := rating.UpdatePeriod(players, games, rating.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	for id, w := range want {
		g := got[id]
		if !closeEnough(g.Rating, w[0], 1e-5) || !closeEnough(g.RD, w[1], 1e-5) || !closeEnough(g.Volatility, w[2], 1e-8) {
			t.Errorf("%s = (%.9f, %.8f, %.11f)，期望 (%.9f, %.8f, %.11f)", id, g.Rating, g.RD, g.Volatility, w[0], w[1], w[2])
		}
	}
	// 不修改输入 map
	if players["A"].Rating != 1500 {
		t.Fatal("UpdatePeriod 修改了调用方输入 map")
	}

	// 批次内乱序输入必须逐位一致（同分、同对手多重比赛）
	shuffled := []rating.Game{games[2], games[0], games[1]}
	got2, err := rating.UpdatePeriod(players, shuffled, rating.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	for id := range got {
		if got[id].Rating != got2[id].Rating || got[id].RD != got2[id].RD || got[id].Volatility != got2[id].Volatility {
			t.Fatalf("乱序批次导致结果不同：%s %+v vs %+v", id, got[id], got2[id])
		}
	}
}

func TestDrawIdleDecayMaxRDCapAndValidation(t *testing.T) {
	cfg := rating.DefaultConfig()
	// 同分同 RD 平局：rating 保持 1500，RD 略降，σ 基本不变
	out, err := rating.UpdatePeriod(map[string]rating.Player{}, []rating.Game{{PlayerA: "X", PlayerB: "Y", ScoreA: 0.5}}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !closeEnough(out["X"].Rating, 1500, 1e-9) || !closeEnough(out["Y"].Rating, 1500, 1e-9) || out["X"].RD >= 350 {
		t.Fatalf("同分平局结果异常：%+v", out["X"])
	}
	if out["X"].Draws != 1 || out["X"].Games != 1 || out["X"].Legs != 1 {
		t.Fatalf("统计字段未更新：%+v", out["X"])
	}

	// 无比赛玩家只在 batch 模式 RD 增长并受 MaxRD 封顶
	players := map[string]rating.Player{
		"A": {ID: "A", Rating: 1500, RD: 348, Volatility: 0.06},
		"B": {ID: "B", Rating: 1500, RD: 350, Volatility: 0.06},
		"I": {ID: "I", Rating: 1600, RD: 349.9, Volatility: 0.06},
	}
	batch, err := rating.UpdatePeriod(players, []rating.Game{{PlayerA: "A", PlayerB: "B", ScoreA: 1, Legs: 2}}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if batch["I"].Rating != 1600 || batch["I"].RD > cfg.MaxRD+1e-12 || batch["I"].RD < 349.9 {
		t.Fatalf("批次 idle RD 增长/封顶异常：%+v", batch["I"])
	}
	seq, err := rating.UpdateSequential(players, []rating.Game{{PlayerA: "A", PlayerB: "B", ScoreA: 1, Legs: 2}}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if seq["I"].RD != players["I"].RD {
		t.Fatalf("sequential 不应改未参战玩家 RD：%+v", seq["I"])
	}
	if seq["A"].Legs != 2 || seq["A"].Wins != 1 {
		t.Fatalf("sequential Legs/Win 统计不对：%+v", seq["A"])
	}

	// 参数与对局校验
	if _, err := rating.UpdatePeriod(nil, []rating.Game{{PlayerA: "A", PlayerB: "A", ScoreA: 1}}, cfg); err == nil {
		t.Fatal("自我对局未被拒绝")
	}
	if _, err := rating.UpdatePeriod(nil, []rating.Game{{PlayerA: "A", PlayerB: "B", ScoreA: 1.2}}, cfg); err == nil {
		t.Fatal("超界 ScoreA 未被拒绝")
	}
	badCfg := cfg
	badCfg.Tau = -1
	if _, err := rating.UpdatePeriod(nil, nil, badCfg); err == nil {
		t.Fatal("负 Tau 未被拒绝")
	}
}
