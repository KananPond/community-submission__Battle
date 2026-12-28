package rating_test

import (
	"testing"

	"firefight/internal/protocol"
	"firefight/internal/rating"
	"firefight/internal/replay"
	"firefight/internal/sim"
)

type idleCommander struct{ name string }

func (c idleCommander) Name() string { return c.name }
func (c idleCommander) Close() error { return nil }
func (c idleCommander) Plan(*protocol.State) (*protocol.Orders, error) {
	return &protocol.Orders{Orders: []protocol.Order{}}, nil
}

func TestLoadMatchRecordsVerifiesReplayBeforeRating(t *testing.T) {
	sc, err := sim.CreateScenario(sim.ScenarioConfig{MapID: "c01-burghaun", Seed: 11})
	if err != nil {
		t.Fatal(err)
	}
	f, _, err := replay.RunAndRecord(sc, sim.MatchInput{
		MaxTurns: 2, Blue: idleCommander{name: "A"}, Red: idleCommander{name: "B"},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/replay.json"
	if err := replay.SaveFile(path, f); err != nil {
		t.Fatal(err)
	}
	if _, err := rating.LoadMatchRecords([]string{path}); err != nil {
		t.Fatalf("合法回放应可计分：%v", err)
	}
	// 帧哈希外篡改终局（Outcome 本身不在帧哈希里）也必须被 Verify 拦下
	f.Outcome.Winner = "blue"
	f.Outcome.Verdict = "tampered"
	if err := replay.SaveFile(path, f); err != nil {
		t.Fatal(err)
	}
	if _, err := rating.LoadMatchRecords([]string{path}); err == nil {
		t.Fatal("篡改终局的回放不应进入天梯")
	}
}
