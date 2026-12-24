package sim_test

import (
	"errors"
	"math"
	"testing"

	"firefight/internal/orbat"
	"firefight/internal/protocol"
	"firefight/internal/sim"
)

func flatOrbatMap(cols, rows int) *sim.Map {
	terrain := make([][]string, rows)
	for r := range terrain {
		terrain[r] = make([]string, cols)
		for c := range terrain[r] {
			terrain[r][c] = "O"
		}
	}
	return &sim.Map{
		ID: "test-orbat-flat", Name: "ORBAT Flat",
		Grid: protocol.GridSize{Cols: cols, Rows: rows}, HexM: 100, Terrain: terrain,
	}
}

func sampleOrbatDoc() map[string]any {
	return map[string]any{
		"version": float64(1), "side": "blue", "country": "CN",
		"companies": []any{map[string]any{
			"id": "c1", "hq": "c1hq",
			"units": []any{"a", "b", "ifv", "supply", "recon"},
			"platoons": []any{
				map[string]any{"id": "p1", "units": []any{"a", "b"}},
				map[string]any{"id": "p2", "units": []any{"ifv"}},
			},
		}},
		"units": []any{
			map[string]any{"id": "hq", "kind": "cn_battalion_hq"},
			map[string]any{"id": "c1hq", "kind": "cn_company_hq"},
			map[string]any{"id": "a", "kind": "cn_rifle_squad"},
			map[string]any{"id": "b", "kind": "cn_rifle_squad"},
			map[string]any{"id": "ifv", "kind": "cn_vt4"},
			map[string]any{"id": "supply", "kind": "cn_supply_truck"},
			map[string]any{"id": "recon", "kind": "cn_recon_squad"},
		},
	}
}

func TestBuiltinRosterOrbatAndScenario(t *testing.T) {
	want := map[string][2]int{
		"CN": {22, 40_590_000}, "US": {23, 104_390_000}, "RU": {22, 47_660_000},
	}
	m := flatOrbatMap(30, 30)
	for country, w := range want {
		doc, err := sim.RosterOrbat(country)
		if err != nil {
			t.Fatal(err)
		}
		res := orbat.Validate(doc)
		if !res.OK {
			t.Fatalf("%s 内置 ORBAT 非法：%+v", country, res.Errors)
		}
		if res.Summary.UnitCount != w[0] || res.Summary.CostUSD != float64(w[1]) {
			t.Fatalf("%s 摘要=%+v，期望 %v", country, *res.Summary, w)
		}
		sc, err := sim.CreateScenario(sim.ScenarioConfig{
			Map: m, MapID: m.ID, BlueCountry: country, RedCountry: country, Seed: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(sc.Blue) != w[0] || len(sc.Red) != w[0] {
			t.Fatalf("%s 场景单位数 蓝%d 红%d", country, len(sc.Blue), len(sc.Red))
		}
		for _, u := range sc.Blue {
			if u.Pos[1] >= 6 || u.K != 1 {
				t.Fatalf("蓝方摆位或 K 异常：%s pos=%v K=%v", u.ID, u.Pos, u.K)
			}
		}
		for _, u := range sc.Red {
			if u.Pos[1] < m.Grid.Rows-6 {
				t.Fatalf("红方未落在北进场区：%s pos=%v", u.ID, u.Pos)
			}
		}
	}
}

func TestCustomOrbatEntryAndUavStockMixed(t *testing.T) {
	blueDoc := sampleOrbatDoc()
	blueDoc["uav_stock"] = map[string]any{"us_rq20": float64(1)} // 库存来源国 US 也计入 F
	redDoc, _ := sim.RosterOrbat("RU")
	m := flatOrbatMap(40, 40)
	sc, err := sim.CreateScenario(sim.ScenarioConfig{
		Map: m, MapID: m.ID, BlueCountry: "CN", RedCountry: "RU", Seed: 7,
		BlueOrbat: blueDoc, RedOrbat: redDoc,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sc.Blue) != 7 || sc.Engine.UavStock["blue"]["us_rq20"] != 1 {
		t.Fatalf("自定义编成或无人机库存未入场：blue=%d stock=%v", len(sc.Blue), sc.Engine.UavStock["blue"])
	}
	if sc.OrbatSummary["blue"].Mixed.F != 2 || sc.Engine.Mixed["blue"].F != 2 {
		t.Fatalf("uav_stock 来源国未计入 F：%v / %v", sc.OrbatSummary["blue"].Mixed, sc.Engine.Mixed["blue"])
	}
	wantK := sc.OrbatSummary["blue"].Mixed.K
	for _, u := range sc.Blue {
		if math.Abs(u.K-wantK) > 1e-12 {
			t.Fatalf("单位 %s K=%v，期望 %v", u.ID, u.K, wantK)
		}
	}
	// 规范化后的 ORBAT 可用于无外部文件重放
	cfgJSON := sim.ScenarioConfigJSON(sc.Config)
	if cfgJSON["blue_orbat"] == nil {
		t.Fatal("规范化 BlueOrbat 未写入配置")
	}

	bad := sampleOrbatDoc()
	delete(bad, "units")
	_, err = sim.CreateScenario(sim.ScenarioConfig{Map: m, MapID: m.ID, BlueOrbat: bad})
	var ce *orbat.CompileError
	if err == nil || !errors.As(err, &ce) {
		t.Fatalf("非法 BlueOrbat 应在装配前拒绝并带 CompileError，实际 %v", err)
	}
}

func TestMixedKBelowThresholdAddsC2Delay(t *testing.T) {
	m := flatOrbatMap(20, 20)
	sc, err := sim.CreateScenario(sim.ScenarioConfig{Map: m, MapID: m.ID, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	e := sc.Engine
	e.Turn = 5
	u := e.Units[0]
	order := protocol.Order{Unit: u.ID, Type: protocol.OrderMove}
	u.K = 1
	dNormal := sim.OrderDelay(e, u, order)
	u.K = 0.79
	dLowK := sim.OrderDelay(e, u, order)
	if dLowK != dNormal+1 {
		t.Fatalf("K<%.2f 应令 C2 延迟 +1：normal=%d low=%d", sim.C2.LowKAt, dNormal, dLowK)
	}
}
