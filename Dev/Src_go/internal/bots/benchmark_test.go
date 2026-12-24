package bots_test

import (
	"math"
	"reflect"
	"testing"

	"firefight/internal/bots"
	"firefight/internal/protocol"
	"firefight/internal/sim"
)

func ptrBool(v bool) *bool        { return &v }
func ptrInt(v int) *int           { return &v }
func ptrStr(v string) *string     { return &v }
func ptrFloat(v float64) *float64 { return &v }

func benchmarkView(turn, cols, rows int, units []protocol.UnitView, enemies []protocol.EnemyView, objectives []protocol.ObjectiveView, intel []protocol.IntelView, cells map[string]string) *protocol.State {
	lines := make([]string, rows)
	for r := 0; r < rows; r++ {
		row := make([]byte, cols)
		for c := range row {
			code := cells[protocol.Pos{c, r}.Key()]
			if code == "" {
				code = "O"
			}
			row[c] = code[0]
		}
		lines[r] = string(row)
	}
	return &protocol.State{
		Version: protocol.ProtocolVersion, Turn: turn, Phase: protocol.PhasePlanning, Side: protocol.SideBlue,
		Units: units, VisibleEnemies: enemies, Objectives: objectives, Intel: intel,
		Terrain: protocol.TerrainView{
			Grid: [2]int{cols, rows}, Rows: lines, RoadRows: make([]string, rows), ChangedRows: map[string]string{},
		},
		UavStock: map[string]int{}, Air: &protocol.AirView{Fighters: []protocol.FighterView{}, UsedThisTurn: ptrBool(true)},
		EnemyAir: &protocol.EnemyAirView{}, FFWarnings: []protocol.FFWarning{}, Rejections: []protocol.Rejection{},
	}
}

func benchUnit(id, kind string, pos protocol.Pos, form *string, ammo map[string]int) protocol.UnitView {
	return protocol.UnitView{
		ID: id, Kind: kind, Pos: pos, Posture: protocol.PostureCombat,
		Cohesion: protocol.CohesionFormed, InNet: ptrBool(true), Form: form, Ammo: ammo,
	}
}

func ordersFor(out *protocol.Orders, unitID string) []protocol.Order {
	var res []protocol.Order
	for _, o := range out.Orders {
		if o.Unit == unitID {
			res = append(res, o)
		}
	}
	return res
}

func TestBenchmarkInterfaceAndDeterminism(t *testing.T) {
	if _, err := bots.NewBenchmark(protocol.SideBlue, "hard"); err == nil {
		t.Fatal("未知档位应报错")
	}
	m1 := bots.NewMediumBot(protocol.SideBlue)
	m2, _ := bots.NewBenchmark(protocol.SideBlue, "medium")
	if m1.Name() != "benchmark-medium-blue" || m2.Name() != m1.Name() {
		t.Fatalf("中等档名称不一致：%s / %s", m1.Name(), m2.Name())
	}
	view := benchmarkView(2, 30, 30,
		[]protocol.UnitView{benchUnit("b-a", "cn_rifle_squad", protocol.Pos{15, 3}, ptrStr("squad"), map[string]int{"small_arms": 12})},
		nil, []protocol.ObjectiveView{{ID: "O1", Pos: protocol.Pos{15, 15}, Kind: "core"}}, nil, nil)

	a := bots.NewStrongBot(protocol.SideBlue)
	b := bots.NewStrongBot(protocol.SideBlue)
	oa, err1 := a.Plan(view)
	ob, err2 := b.Plan(view)
	if err1 != nil || err2 != nil || !reflect.DeepEqual(oa, ob) {
		t.Fatalf("同输入强档命令不确定：%v / %v\n%v\n%v", err1, err2, oa, ob)
	}
	if a.TurnsPlanned() != 1 {
		t.Fatalf("TurnsPlanned=%d", a.TurnsPlanned())
	}
}

func TestStrongCoreSpreadPostureAndThreat(t *testing.T) {
	core := []protocol.ObjectiveView{{ID: "O1", Pos: protocol.Pos{15, 15}, Kind: "core"}}
	view := benchmarkView(2, 30, 30, []protocol.UnitView{
		benchUnit("b-a", "cn_rifle_squad", protocol.Pos{15, 3}, ptrStr("squad"), map[string]int{"small_arms": 12}),
		benchUnit("b-b", "cn_rifle_squad", protocol.Pos{14, 3}, ptrStr("squad"), map[string]int{"small_arms": 12}),
	}, nil, core, nil, nil)
	out, err := bots.NewStrongBot(protocol.SideBlue).Plan(view)
	if err != nil {
		t.Fatal(err)
	}
	ends := map[string]protocol.Pos{}
	for _, id := range []string{"b-a", "b-b"} {
		os := ordersFor(out, id)
		var moves, postures []protocol.Order
		for _, o := range os {
			if o.Type == protocol.OrderMove {
				moves = append(moves, o)
			}
			if o.Type == protocol.OrderPosture {
				postures = append(postures, o)
			}
		}
		if len(moves) != 1 || len(moves[0].Path) <= 1 {
			t.Fatalf("%s 移动命令异常：%+v", id, moves)
		}
		end := moves[0].Path[len(moves[0].Path)-1]
		if !moves[0].Path[0].Equal(view.Units[0].Pos) && id == "b-a" || protocol.Distance(end, core[0].Pos) > 1 {
			t.Fatalf("%s 路径起点/落点异常：%v", id, moves[0].Path)
		}
		ends[id] = end
		if len(postures) != 1 || postures[0].Value != protocol.PostureMarch {
			t.Fatalf("%s 应切 march：%+v", id, postures)
		}
	}
	if ends["b-a"].Equal(ends["b-b"]) {
		t.Fatalf("两个单位落点未分散：%v", ends)
	}

	marchU := benchUnit("b-a", "cn_rifle_squad", protocol.Pos{15, 3}, ptrStr("squad"), map[string]int{"small_arms": 12})
	marchU.Posture = protocol.PostureMarch
	nearView := benchmarkView(2, 30, 30, []protocol.UnitView{marchU}, []protocol.EnemyView{{
		ID: "r-near", Class: protocol.EnemyClassInf, Pos: protocol.Pos{15, 13}, Confidence: protocol.ConfidenceIdentified,
	}}, core, nil, nil)
	nearOut, _ := bots.NewStrongBot(protocol.SideBlue).Plan(nearView)
	foundCombat := false
	for _, o := range ordersFor(nearOut, "b-a") {
		if o.Type == protocol.OrderPosture && o.Value == protocol.PostureCombat {
			foundCombat = true
		}
	}
	if !foundCombat {
		t.Fatal("18 格内有敌情未切回 combat")
	}
}

func TestStrongHideStandoffUavIntelAndSupply(t *testing.T) {
	core := []protocol.ObjectiveView{{ID: "O1", Pos: protocol.Pos{15, 15}, Kind: "core"}}
	hideOut, _ := bots.NewStrongBot(protocol.SideBlue).Plan(benchmarkView(2, 24, 24,
		[]protocol.UnitView{benchUnit("b-s", "cn_rifle_squad", protocol.Pos{15, 15}, ptrStr("squad"), map[string]int{"small_arms": 12})},
		nil, core, nil, map[string]string{"15,15": "U"}))
	so := ordersFor(hideOut, "b-s")
	if len(so) != 1 || so[0].Type != protocol.OrderConceal {
		t.Fatalf("建筑群无敌情应隐蔽：%+v", so)
	}

	owOut, _ := bots.NewStrongBot(protocol.SideBlue).Plan(benchmarkView(2, 30, 30,
		[]protocol.UnitView{benchUnit("b-s", "cn_rifle_squad", protocol.Pos{15, 15}, ptrStr("squad"), map[string]int{"small_arms": 12})},
		[]protocol.EnemyView{{ID: "r-ow", Class: protocol.EnemyClassInf, Pos: protocol.Pos{24, 15}, Confidence: protocol.ConfidenceIdentified}}, core, nil, nil))
	var sector []float64
	for _, o := range ordersFor(owOut, "b-s") {
		if o.Type == protocol.OrderOverwatch {
			sector = o.Sector
		}
	}
	if len(sector) != 2 {
		t.Fatalf("开阔地应待机射击：%+v", ordersFor(owOut, "b-s"))
	}
	dir := sim.Bearing(protocol.Pos{15, 15}, protocol.Pos{24, 15})
	opposite := math.Mod(dir+180, 360)
	if !sim.InSector([2]float64{sector[0], sector[1]}, dir) || sim.InSector([2]float64{sector[0], sector[1]}, opposite) {
		t.Fatal("待机射界方向不正确")
	}

	// 连部 6 格 standoff 且不直射
	hq := benchUnit("b-hq", "cn_company_hq", protocol.Pos{15, 3}, nil, map[string]int{"he": 4})
	hqOut, _ := bots.NewStrongBot(protocol.SideBlue).Plan(benchmarkView(2, 30, 30, []protocol.UnitView{hq},
		[]protocol.EnemyView{{ID: "r-hq", Class: protocol.EnemyClassInf, Pos: protocol.Pos{15, 8}, Confidence: protocol.ConfidenceIdentified}}, core, nil, nil))
	var hqEnd protocol.Pos
	for _, o := range ordersFor(hqOut, "b-hq") {
		if o.Type == protocol.OrderFire {
			t.Fatal("连部不应直射")
		}
		if o.Type == protocol.OrderMove && len(o.Path) > 0 {
			hqEnd = o.Path[len(o.Path)-1]
		}
	}
	if protocol.Distance(hqEnd, core[0].Pos) < 6 {
		t.Fatalf("连部 standoff 不足：end=%v", hqEnd)
	}

	// 无人机前出
	uav := benchUnit("b-uav", "cn_ch4", protocol.Pos{10, 5}, nil, nil)
	endurance, op := 4, "b-op"
	uav.EnduranceLeft, uav.Operator = &endurance, &op
	uavOut, _ := bots.NewStrongBot(protocol.SideBlue).Plan(benchmarkView(2, 30, 30, []protocol.UnitView{uav}, nil,
		[]protocol.ObjectiveView{{ID: "O1", Pos: protocol.Pos{10, 20}, Kind: "core"}, {ID: "O2", Pos: protocol.Pos{10, 25}, Kind: "edge"}}, nil, nil))
	uo := ordersFor(uavOut, "b-uav")
	if len(uo) != 1 || uo[0].Type != protocol.OrderMove || len(uo[0].Path) < 2 || len(uo[0].Path) > 11 {
		t.Fatalf("无人机前出命令异常：%+v", uo)
	}

	// 情报过滤 + 补给紧迫度排序
	arty := benchUnit("b-arty", "cn_plz52", protocol.Pos{2, 2}, nil, map[string]int{"he": 24, "smoke": 6})
	expiresOld, expiresNew, expiresNew2 := 9, 12, 12
	intel := []protocol.IntelView{
		{ID: "i-old", Level: "L1", ApproxPos: protocol.Pos{10, 10}, ExpiresTurn: &expiresOld, TargetID: "r1"},
		{ID: "i-stale", Level: "L2", ApproxPos: protocol.Pos{11, 11}, ExpiresTurn: &expiresNew, TargetID: "r1"},
		{ID: "i-ff", Level: "L2", ApproxPos: protocol.Pos{8, 10}, ExpiresTurn: &expiresNew2, TargetID: "r2"},
		{ID: "i-a-ok", Level: "L2", ApproxPos: protocol.Pos{10, 10}, ExpiresTurn: &expiresNew, TargetID: "r1"},
	}
	friend := benchUnit("b-friend", "cn_rifle_squad", protocol.Pos{8, 10}, ptrStr("squad"), nil)
	enemies := []protocol.EnemyView{
		{ID: "r1", Class: "inf", Pos: protocol.Pos{10, 10}, Confidence: protocol.ConfidenceIdentified},
		{ID: "r2", Class: "inf", Pos: protocol.Pos{8, 10}, Confidence: protocol.ConfidenceIdentified},
	}
	fOut, _ := bots.NewStrongBot(protocol.SideBlue).Plan(benchmarkView(10, 40, 40, []protocol.UnitView{arty, friend}, enemies, nil, intel, nil))
	foundOK := false
	for _, o := range ordersFor(fOut, "b-arty") {
		if o.Type == protocol.OrderIndirectFire && o.Indication != nil && o.Indication.IntelID == "i-a-ok" {
			foundOK = true
		}
	}
	if !foundOK {
		t.Fatalf("未选择过滤后的最佳情报：%+v", ordersFor(fOut, "b-arty"))
	}

	truck := benchUnit("b-truck", "cn_supply_truck", protocol.Pos{5, 5}, nil, nil)
	truck.Supply = map[string]int{"small_arms": 60}
	truck.SupplyMaxTargets = ptrInt(3)
	u1 := benchUnit("b-u1", "cn_rifle_squad", protocol.Pos{5, 6}, ptrStr("squad"), map[string]int{"small_arms": 2, "he": 10})
	u2 := benchUnit("b-u2", "cn_rifle_squad", protocol.Pos{6, 5}, ptrStr("squad"), map[string]int{"small_arms": 1, "atgm": 4})
	u3 := benchUnit("b-u3", "cn_rifle_squad", protocol.Pos{4, 5}, ptrStr("squad"), map[string]int{"small_arms": 0, "he": 0})
	sOut, _ := bots.NewStrongBot(protocol.SideBlue).Plan(benchmarkView(2, 20, 20, []protocol.UnitView{truck, u1, u2, u3}, nil, nil, nil, nil))
	wantTargets := []string{"b-u3", "b-u2", "b-u1"}
	foundOrder := false
	for _, o := range ordersFor(sOut, "b-truck") {
		if o.Type == protocol.OrderSupply && reflect.DeepEqual(o.Targets, wantTargets) {
			foundOrder = true
		}
	}
	if !foundOrder {
		t.Fatalf("补给排序错误：%+v", ordersFor(sOut, "b-truck"))
	}
}

func TestBenchmarkStrongBeatsMediumBothSides(t *testing.T) {
	m := benchmarkSymMap(40)
	cases := []struct {
		blueLevel, redLevel, wantWinner string
	}{
		{"strong", "medium", protocol.SideBlue},
		{"medium", "strong", protocol.SideRed},
	}
	for _, tc := range cases {
		sc, err := sim.CreateScenario(sim.ScenarioConfig{Map: m, MapID: m.ID, BlueCountry: "CN", RedCountry: "CN", Seed: 20261204})
		if err != nil {
			t.Fatal(err)
		}
		blue, _ := bots.NewBenchmark(protocol.SideBlue, tc.blueLevel)
		red, _ := bots.NewBenchmark(protocol.SideRed, tc.redLevel)
		res, err := sim.RunMatch(sim.MatchInput{Engine: sc.Engine, Blue: blue, Red: red, MaxTurns: 40})
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range res.Log {
			if line.StructureErrors != 0 {
				t.Fatalf("%s vs %s 出现整帧结构错误 %d：%+v", tc.blueLevel, tc.redLevel, line.StructureErrors, line)
			}
		}
		if res.Winner != tc.wantWinner || !res.Finished || res.Turns >= 40 {
			t.Fatalf("%s(蓝) vs %s(红) winner=%s finished=%v turns=%d totals=%+v，期望强档提前获胜",
				tc.blueLevel, tc.redLevel, res.Winner, res.Finished, res.Turns, res.Totals)
		}
	}
}

func benchmarkSymMap(size int) *sim.Map {
	return benchmarkMap(size, false)
}

func benchmarkMap(size int, centerUrban bool) *sim.Map {
	cx := size / 2
	if size == 40 {
		cx = 19
	}
	terrain := make([][]string, size)
	for r := range terrain {
		terrain[r] = make([]string, size)
		for c := range terrain[r] {
			terrain[r][c] = "O"
		}
	}
	if centerUrban {
		for dr := -2; dr <= 2; dr++ {
			for dc := -2; dc <= 2; dc++ {
				terrain[cx+dr][cx+dc] = "U"
			}
		}
	}
	return &sim.Map{
		ID: "sym-bench", Name: "sym-bench", Grid: protocol.GridSize{Cols: size, Rows: size}, HexM: 100, Terrain: terrain,
		Objectives: []sim.MapObjective{
			{ID: "O1", Pos: protocol.Pos{cx, cx}, Kind: "core"},
			{ID: "O2", Pos: protocol.Pos{cx, cx - 7}, Kind: "hub"},
			{ID: "O3", Pos: protocol.Pos{cx, cx + 8}, Kind: "hub"},
			{ID: "O4", Pos: protocol.Pos{cx - 11, cx - 9}, Kind: "height"},
			{ID: "O5", Pos: protocol.Pos{cx - 11, cx + 10}, Kind: "height"},
			{ID: "O6", Pos: protocol.Pos{cx + 10, cx - 9}, Kind: "edge"},
			{ID: "O7", Pos: protocol.Pos{cx + 10, cx + 10}, Kind: "edge"},
		},
	}
}

// TestBenchmarkThirtyGameSeparation 对齐 PLAN 的 3 类同国对称地形 × 5 种子 × 换边双向 30 局验收。
func TestBenchmarkThirtyGameSeparation(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过 30 局区分度")
	}
	layouts := []struct {
		name  string
		size  int
		urban bool
	}{{"40x40 开阔", 40, false}, {"61x61 开阔", 61, false}, {"61x61 中心建筑群", 61, true}}
	wins, openWins := 0, 0
	for _, layout := range layouts {
		m := benchmarkMap(layout.size, layout.urban)
		for seed := uint32(1); seed <= 5; seed++ {
			for _, pair := range [][2]string{{"strong", "medium"}, {"medium", "strong"}} {
				wantSide := protocol.SideBlue
				if pair[0] == "medium" {
					wantSide = protocol.SideRed
				}
				sc, err := sim.CreateScenario(sim.ScenarioConfig{
					Map: m, MapID: m.ID, BlueCountry: "CN", RedCountry: "CN", Seed: seed,
				})
				if err != nil {
					t.Fatal(err)
				}
				blue, _ := bots.NewBenchmark(protocol.SideBlue, pair[0])
				red, _ := bots.NewBenchmark(protocol.SideRed, pair[1])
				res, err := sim.RunMatch(sim.MatchInput{Engine: sc.Engine, Blue: blue, Red: red, MaxTurns: 60})
				if err != nil {
					t.Fatal(err)
				}
				strongWon := res.Winner == wantSide && res.Finished && res.Turns < 60
				if strongWon {
					wins++
					if !layout.urban {
						openWins++
					}
				} else {
					t.Logf("未提前胜：%s seed=%d %s vs %s -> winner=%s finished=%v turns=%d totals=%+v",
						layout.name, seed, pair[0], pair[1], res.Winner, res.Finished, res.Turns, res.Totals)
				}
			}
		}
	}
	t.Logf("强档提前胜率：%d/30（其中开阔场 %d/20）", wins, openWins)
	if openWins != 20 {
		t.Fatalf("开阔对称场强档区分度不足：%d/20", openWins)
	}
}
