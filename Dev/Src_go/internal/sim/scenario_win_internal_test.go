package sim

import "testing"

// 验证攻守剧本守方开局持有核心目标时，即便超过 V4 连控回合数也不会提前判胜。
func TestNonContestedSkipsV4AndChecksContested(t *testing.T) {
	sc, err := CreateScenario(ScenarioConfig{MapID: "c02-langenschwarz", MapDir: DefaultMapsDir(), Seed: 9})
	if err != nil {
		t.Fatal(err)
	}
	e := sc.Engine
	for _, o := range e.Objectives {
		if o.Kind == "core" {
			o.Owner = "blue"
		}
	}
	e.Stats.CoreHold["blue"] = Scoring.Victory.CoreHoldTurns + 5
	checkVictory(e)
	if e.Finished {
		t.Fatalf("非争夺剧本不应触发 V4 提前结束，实际 verdict=%s", e.Verdict)
	}

	// 争夺剧本对照：核心独占达到阈值仍触发 V4
	sc2, err := CreateScenario(ScenarioConfig{MapID: "c01-burghaun", MapDir: DefaultMapsDir(), Seed: 9})
	if err != nil {
		t.Fatal(err)
	}
	e2 := sc2.Engine
	for _, o := range e2.Objectives {
		if o.Kind == "core" {
			o.Owner = "blue"
		}
	}
	e2.Stats.CoreHold["blue"] = Scoring.Victory.CoreHoldTurns + 1
	checkVictory(e2)
	if !e2.Finished || e2.Verdict != "V4" {
		t.Fatalf("争夺剧本应保留 V4 规则，实得 finished=%v verdict=%s", e2.Finished, e2.Verdict)
	}
}
