package replay_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"firefight/internal/bots"
	"firefight/internal/protocol"
	"firefight/internal/replay"
	"firefight/internal/sim"
)

func TestRecordSaveLoadVerifyAndTamperDetection(t *testing.T) {
	newScenario := func() *sim.Scenario {
		sc, err := sim.CreateScenario(sim.ScenarioConfig{MapID: "c01-burghaun", BlueCountry: "CN", RedCountry: "US", Seed: 42})
		if err != nil {
			t.Fatal(err)
		}
		return sc
	}
	sc := newScenario()
	f, res, err := replay.RunAndRecord(sc, replayInput(sc, 8))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Turns) != res.Turns || f.Initial.Turn != 0 || f.Outcome.Turns != res.Turns {
		t.Fatalf("帧数或终局回合不对：turns=%d len=%d outcome=%+v", res.Turns, len(f.Turns), f.Outcome)
	}
	if f.Initial.Digest == "" || f.Turns[len(f.Turns)-1].Turn != res.Turns {
		t.Fatal("快照或帧序号未填")
	}

	dir := t.TempDir()
	p1 := filepath.Join(dir, "a.json")
	p2 := filepath.Join(dir, "b.json")
	if err := replay.SaveFile(p1, f); err != nil {
		t.Fatal(err)
	}
	// 用完全相同的配置再跑一次比较逐字节确定性
	scAgain, _ := sim.CreateScenario(sim.ScenarioConfig{MapID: "c01-burghaun", BlueCountry: "CN", RedCountry: "US", Seed: 42})
	fRepeat, _, err := replay.RunAndRecord(scAgain, replayInput(scAgain, 8))
	if err != nil {
		t.Fatal(err)
	}
	if err := replay.SaveFile(p2, fRepeat); err != nil {
		t.Fatal(err)
	}
	b1, _ := readFileBytes(t, p1)
	b2, _ := readFileBytes(t, p2)
	if string(b1) != string(b2) {
		t.Fatal("同种子同输入两次回放文件不是逐字节一致")
	}

	loaded, err := replay.LoadFile(p1)
	if err != nil {
		t.Fatal(err)
	}
	if vr := replay.Verify(loaded); !vr.OK {
		t.Fatalf("正常回放复核失败：%+v", vr)
	} else if vr.CheckedFrames != len(loaded.Turns)+1 {
		t.Fatalf("复核帧数异常：%+v", vr)
	}
	for i := 0; i <= len(loaded.Turns); i++ {
		fr, err := loaded.FrameAt(i)
		if err != nil || fr.CoreDigest() != fr.Digest {
			t.Fatalf("FrameAt(%d) 异常：%v", i, err)
		}
	}

	// 篡改快照（不改哈希）→ 完整性检查抓到
	tamperedSnap, _ := replay.Parse(b1)
	tamperedSnap.Turns[len(tamperedSnap.Turns)-1].Units[0].Pos[0]++
	if vr := replay.Verify(tamperedSnap); vr.OK {
		t.Fatal("篡改快照未被 Verify 检出")
	}

	// 篡改第 2 回合 Orders 并同步更新哈希 → 确定性重算应抓到行为分歧
	tamperedOrders, _ := replay.Parse(b1)
	tamperedOrders.Turns[1].BlueOrders = &protocol.Orders{Orders: []protocol.Order{}}
	tamperedOrders.Turns[1].Digest = tamperedOrders.Turns[1].CoreDigest()
	if vr := replay.Verify(tamperedOrders); vr.OK {
		t.Fatal("篡改命令并改哈希后仍通过确定性复核")
	}
}

// 为辅助函数集中错误处理的小包装
func replayInput(sc *sim.Scenario, turns int) sim.MatchInput {
	_ = sc
	return sim.MatchInput{
		Blue:     bots.NewStrongBot(protocol.SideBlue),
		Red:      bots.NewMediumBot(protocol.SideRed),
		MaxTurns: turns,
	}
}

func readFileBytes(t *testing.T, path string) ([]byte, error) {
	t.Helper()
	return os.ReadFile(path)
}

type viewSpy struct {
	inner  sim.Commander
	hashes []string
}

func (v *viewSpy) Name() string { return v.inner.Name() }
func (v *viewSpy) Close() error { return v.inner.Close() }
func (v *viewSpy) Plan(s *protocol.State) (*protocol.Orders, error) {
	b, _ := json.Marshal(s)
	v.hashes = append(v.hashes, string(b))
	return v.inner.Plan(s)
}

func TestRecordingDoesNotAlterBotViewsOrOutcome(t *testing.T) {
	run := func(record bool) ([]string, []string, []sim.SnapshotUnit) {
		sc, err := sim.CreateScenario(sim.ScenarioConfig{MapID: "c01-burghaun", Seed: 99})
		if err != nil {
			t.Fatal(err)
		}
		bb := &viewSpy{inner: bots.NewStrongBot(protocol.SideBlue)}
		rr := &viewSpy{inner: bots.NewSimple(protocol.SideRed)}
		in := sim.MatchInput{Engine: sc.Engine, Blue: bb, Red: rr, MaxTurns: 6}
		if record {
			_, res, err := replay.RunAndRecord(sc, in)
			if err != nil {
				t.Fatal(err)
			}
			return bb.hashes, rr.hashes, res.Snapshot
		}
		res, err := sim.RunMatch(in)
		if err != nil {
			t.Fatal(err)
		}
		return bb.hashes, rr.hashes, res.Snapshot
	}
	b1, r1, snap1 := run(false)
	b2, r2, snap2 := run(true)
	if !reflect.DeepEqual(b1, b2) || !reflect.DeepEqual(r1, r2) || !reflect.DeepEqual(snap1, snap2) {
		t.Fatal("录制过程改变了 bot 收到的 State 或终局快照")
	}
}

func TestCustomMixedOrbatReplayAndMapIndependence(t *testing.T) {
	blueOrbat := map[string]any{
		"version": float64(1),
		"companies": []any{map[string]any{
			"id": "c1", "hq": "c1hq", "units": []any{"a", "b", "ifv", "supply", "recon"},
		}},
		"units": []any{
			map[string]any{"id": "hq", "kind": "cn_battalion_hq"},
			map[string]any{"id": "c1hq", "kind": "cn_company_hq"},
			map[string]any{"id": "a", "kind": "cn_rifle_squad"},
			map[string]any{"id": "b", "kind": "us_rifle_squad"},
			map[string]any{"id": "ifv", "kind": "cn_vt4"},
			map[string]any{"id": "supply", "kind": "cn_supply_truck"},
			map[string]any{"id": "recon", "kind": "cn_recon_squad"},
		},
		"uav_stock": map[string]any{"us_rq20": float64(1)},
	}
	sc, err := sim.CreateScenario(sim.ScenarioConfig{
		MapID: "c03-grossentaft", BlueCountry: "CN", RedCountry: "RU", Seed: 11, BlueOrbat: blueOrbat,
	})
	if err != nil {
		t.Fatal(err)
	}
	f, _, err := replay.RunAndRecord(sc, sim.MatchInput{
		Blue: bots.NewMediumBot(protocol.SideBlue), Red: bots.NewStrongBot(protocol.SideRed), MaxTurns: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	buf, _ := json.Marshal(f)
	loaded, err := replay.Parse(buf)
	if err != nil {
		t.Fatal(err)
	}
	if vr := replay.Verify(loaded); !vr.OK {
		t.Fatalf("混编自定义 ORBAT 回放复核失败：%+v", vr)
	}
}
