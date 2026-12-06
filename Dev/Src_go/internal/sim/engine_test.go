package sim

import (
	"encoding/json"
	"testing"

	"firefight/internal/data"
	"firefight/internal/protocol"
)

// 测试用的地图与单位构造器。刻意不碰 catalog 与磁盘，
// 让每条测试只验证一个规则语义，失败了能立刻定位。

func flatMap(cols, rows int, objectives ...MapObjective) *Map {
	terrain := make([][]string, rows)
	for r := range terrain {
		row := make([]string, cols)
		for c := range row {
			row[c] = "O"
		}
		terrain[r] = row
	}
	return &Map{
		ID:         "test",
		Name:       "test",
		Grid:       protocol.GridSize{Cols: cols, Rows: rows},
		HexM:       100,
		Terrain:    terrain,
		Objectives: objectives,
	}
}

func intp(v int) *int { return &v }

func tankUnit(id, side string, pos protocol.Pos) *Unit {
	pen := 700
	return &Unit{
		ID: id, Side: side, Kind: "test_tank", Pos: pos,
		Class: "armor", Country: side, Sensor: protocol.SensorThermal,
		SpeedKmh: 60,
		Armor:    armorOf(600, 250, 150),
		Weapons: []Weapon{{
			ID: "w_ap", Kind: "tank_gun", Caliber: "125mm", RangeM: 2500, PenMM: &pen, Count: 1,
		}},
		Ammo: map[string]int{"ap": 12, "he": 6},
	}
}

func squadUnit(id, side string, pos protocol.Pos, strength int) *Unit {
	return &Unit{
		ID: id, Side: side, Kind: "test_squad", Pos: pos,
		Class: "infantry", Country: side, Sensor: protocol.SensorOptic,
		SpeedKmh: 5,
		Form:     protocol.FormSquad, Strength: strength,
		Weapons: []Weapon{{ID: "w_rifle", Kind: "rifle", Caliber: "5.56", RangeM: 800, Count: 4}},
		Ammo:    map[string]int{"small_arms": 12},
	}
}

func artyUnit(id, side string, pos protocol.Pos) *Unit {
	return &Unit{
		ID: id, Side: side, Kind: "test_arty", Pos: pos,
		Class: "support", Country: side, Sensor: protocol.SensorOptic,
		SpeedKmh: 40,
		Weapons:  []Weapon{{ID: "w_how", Kind: "howitzer", Caliber: "155mm", RangeM: 30000, Count: 1}},
		Ammo:     map[string]int{"he": 24},
	}
}

func hqUnit(id, side string, pos protocol.Pos) *Unit {
	return &Unit{
		ID: id, Side: side, Kind: "cn_battalion_hq", Pos: pos,
		Class: "hq", Country: side, Sensor: protocol.SensorOptic,
		SpeedKmh: 60,
		Supply:   map[string]int{"ap": 20, "he": 24},
		Ammo:     map[string]int{"small_arms": 8},
	}
}

func armorOf(front, side, rear int) *data.Armor {
	f, sd, r := [2]int{front, front}, [2]int{side, side}, [2]int{rear, rear}
	return &data.Armor{Front: &f, Side: &sd, Rear: &r}
}

func engineWith(m *Map, blue, red []*Unit, seed uint32) *Engine {
	return NewEngine(m, blue, red, seed)
}

func emptyOrders() *protocol.Orders { return &protocol.Orders{Orders: []protocol.Order{}} }

func step(e *Engine, blue, red *protocol.Orders) TurnResult {
	if blue == nil {
		blue = emptyOrders()
	}
	if red == nil {
		red = emptyOrders()
	}
	e.SubmitOrders(protocol.SideBlue, blue)
	e.SubmitOrders(protocol.SideRed, red)
	return e.ResolveTurn()
}

// ---------------------------------------------------------------------------

func TestMapTerrainAndPath(t *testing.T) {
	m := flatMap(30, 30)
	m.Terrain[5][5] = "F" // 树林（row=5, col=5）
	m.Terrain[5][6] = "W" // 水
	m.Terrain[5][7] = "U" // 建筑群

	if got := m.Code(protocol.Pos{5, 5}); got != "F" {
		t.Errorf("Code([5,5]) = %q, want F", got)
	}
	if m.Cover(protocol.Pos{5, 5}) != 3 {
		t.Errorf("树林掩体等级应为 3")
	}
	if !m.BlocksLOS(protocol.Pos{5, 5}) {
		t.Error("树林应挡视线")
	}
	if !isInf(m.MoveCost(protocol.Pos{6, 5}, MoveOpts{})) {
		t.Error("车辆不能进水")
	}
	if !isInf(m.MoveCost(protocol.Pos{7, 5}, MoveOpts{})) {
		t.Error("车辆不能进建筑群")
	}
	if isInf(m.MoveCost(protocol.Pos{7, 5}, MoveOpts{Foot: true})) {
		t.Error("步兵应能进建筑群")
	}
	// 两栖车辆能过水
	if isInf(m.MoveCost(protocol.Pos{6, 5}, MoveOpts{Amphibious: true})) {
		t.Error("两栖车辆应能过水")
	}

	from := protocol.Pos{0, 0}
	to := protocol.Pos{10, 10}
	path := FindPath(m, from, to, PathOpts{Foot: true})
	if len(path) == 0 {
		t.Fatal("应能找到路径")
	}
	if !path[0].Equal(from) || !path[len(path)-1].Equal(to) {
		t.Fatalf("路径端点不对：%v", path)
	}
	if ok, idx := protocol.IsContiguousPath(path); !ok {
		t.Fatalf("A* 返回了不连续路径，断点 %d", idx)
	}
}

func TestLOSBlockedByForest(t *testing.T) {
	m := flatMap(30, 30)
	from, to := protocol.Pos{3, 3}, protocol.Pos{9, 3}
	if !HasLOS(m, from, to) {
		t.Fatal("空地应通视")
	}
	// 在连线中间放树林
	line := protocol.HexLine(from, to)
	mid := line[len(line)/2]
	m.Terrain[mid[1]][mid[0]] = "F"
	if HasLOS(m, from, to) {
		t.Fatal("树林应阻断视线")
	}
	// 起终点自身是树林不算遮挡
	m2 := flatMap(30, 30)
	m2.Terrain[3][3] = "F"
	if !HasLOS(m2, from, protocol.Pos{9, 3}) {
		t.Fatal("起点在树林里不应影响对林外的视线")
	}
}

func TestInSectorWrapsZero(t *testing.T) {
	cases := []struct {
		sector [2]float64
		deg    float64
		want   bool
	}{
		{[2]float64{315, 45}, 0, true},
		{[2]float64{315, 45}, 350, true},
		{[2]float64{315, 45}, 90, false},
		{[2]float64{90, 180}, 135, true},
		{[2]float64{90, 180}, 200, false},
	}
	for _, c := range cases {
		if got := InSector(c.sector, c.deg); got != c.want {
			t.Errorf("InSector(%v, %v) = %v, want %v", c.sector, c.deg, got, c.want)
		}
	}
}

// R-3.1：直射按**回合初位置**结算。目标跑开不能躲掉这一枪。
func TestDirectFireUsesTurnStartPosition(t *testing.T) {
	m := flatMap(30, 30)
	shooter := tankUnit("b-t", protocol.SideBlue, protocol.Pos{10, 10})
	target := squadUnit("r-s", protocol.SideRed, protocol.Pos{10, 14}, 6)
	e := engineWith(m, []*Unit{shooter}, []*Unit{target}, 11)

	// 先让猎人看见目标：开一枪暴露，或者直接把观察记录塞进去
	RefreshSight(e)

	res := step(e,
		&protocol.Orders{Orders: []protocol.Order{{Unit: "b-t", Type: protocol.OrderFire, Target: "r-s", Ammo: "ap"}}},
		&protocol.Orders{Orders: []protocol.Order{{Unit: "r-s", Type: protocol.OrderMove, Path: []protocol.Pos{{10, 14}, {10, 15}, {10, 16}}}}},
	)

	found := false
	for _, ev := range res.Events {
		if ev["type"] == "shot" {
			found = true
			if r, ok := ev["range"].(int); ok && r != 4 {
				t.Errorf("射击距离应为回合初的 4 格，实际 %d", r)
			}
		}
	}
	if !found {
		t.Fatalf("应该有射击事件，实际事件：%v", res.Events)
	}
}

// R-3.2：机会射击能打到移动中的单位，但每单位每回合最多 1 次。
func TestOverwatchFiresOnce(t *testing.T) {
	m := flatMap(30, 30)
	watcher := tankUnit("b-t", protocol.SideBlue, protocol.Pos{10, 10})
	mover := squadUnit("r-s", protocol.SideRed, protocol.Pos{10, 16}, 6)
	e := engineWith(m, []*Unit{watcher}, []*Unit{mover}, 17)
	RefreshSight(e)

	lo, hi := 315.0, 45.0
	res := step(e,
		&protocol.Orders{Orders: []protocol.Order{{Unit: "b-t", Type: protocol.OrderOverwatch, Sector: []float64{lo, hi}}}},
		&protocol.Orders{Orders: []protocol.Order{{Unit: "r-s", Type: protocol.OrderMove, Path: []protocol.Pos{{10, 16}, {10, 15}, {10, 14}}}}},
	)

	ow, direct := 0, 0
	for _, ev := range res.Events {
		if ev["type"] != "shot" {
			continue
		}
		switch ev["cause"] {
		case "overwatch":
			ow++
		case "direct":
			direct++
		}
	}
	if ow != 1 {
		t.Errorf("机会射击应为 1 次，实际 %d", ow)
	}
	if direct != 0 {
		t.Errorf("移动方不能还击，实际 %d 次直射", direct)
	}
}

// R-2.6：开过火的单位本回合不能再移动。
func TestMoveOrFire(t *testing.T) {
	m := flatMap(30, 30)
	shooter := tankUnit("b-t", protocol.SideBlue, protocol.Pos{10, 10})
	target := squadUnit("r-s", protocol.SideRed, protocol.Pos{10, 14}, 6)
	e := engineWith(m, []*Unit{shooter}, []*Unit{target}, 23)
	RefreshSight(e)

	before := e.ByID["b-t"].Pos
	step(e,
		&protocol.Orders{Orders: []protocol.Order{
			{Unit: "b-t", Type: protocol.OrderFire, Target: "r-s", Ammo: "ap"},
			{Unit: "b-t", Type: protocol.OrderMove, Path: []protocol.Pos{{10, 10}, {10, 11}}},
		}},
		nil,
	)
	if !e.ByID["b-t"].Pos.Equal(before) {
		t.Errorf("开火后不应移动，位置从 %v 变到 %v", before, e.ByID["b-t"].Pos)
	}
}

// R-3.5.2：脱离连部覆盖 → 延迟 1 回合；R-3.5.3：部署帧 delay=0。
func TestC2Delay(t *testing.T) {
	m := flatMap(40, 40)
	hq := hqUnit("b-hq", protocol.SideBlue, protocol.Pos{1, 1})
	squad := squadUnit("b-s", protocol.SideBlue, protocol.Pos{35, 35}, 6) // 远离营部
	e := engineWith(m, []*Unit{hq, squad}, nil, 29)
	RefreshSight(e)

	// 第 1 回合是部署帧，delay 必为 0（R-3.5.3）
	e.SubmitOrders(protocol.SideBlue, &protocol.Orders{Orders: []protocol.Order{
		{Unit: "b-s", Type: protocol.OrderPosture, Value: protocol.PostureCombat},
	}})
	if d := e.ByID["b-s"].Pending.Delay; d != 0 {
		t.Errorf("部署帧 delay 应为 0，实际 %d", d)
	}

	// 结算一回合，让 updateNet 把「脱离连部覆盖」算出来
	e.ResolveTurn()
	if e.ByID["b-s"].InNet {
		t.Fatalf("35 格外不该在连部网内")
	}

	// 第 2 回合：脱离覆盖 → 延迟 1
	e.SubmitOrders(protocol.SideBlue, &protocol.Orders{Orders: []protocol.Order{
		{Unit: "b-s", Type: protocol.OrderPosture, Value: protocol.PostureCombat},
	}})
	if d := e.ByID["b-s"].Pending.Delay; d != C2.OutOfNet {
		t.Errorf("脱离覆盖 delay 应为 %d，实际 %d", C2.OutOfNet, d)
	}
}

// R-3.5.4：间瞄不吃 C2 延迟，但吃 T+1 弹道延迟。
func TestIndirectNoC2DelayButTPlusOne(t *testing.T) {
	m := flatMap(30, 30)
	arty := artyUnit("b-arty", protocol.SideBlue, protocol.Pos{5, 5})
	e := engineWith(m, []*Unit{arty}, nil, 31)
	RefreshSight(e)

	target := protocol.Pos{5, 20}
	rounds := 4
	e.SubmitOrders(protocol.SideBlue, &protocol.Orders{Orders: []protocol.Order{{
		Unit: "b-arty", Type: protocol.OrderIndirectFire, TargetPos: &target, Rounds: &rounds,
	}}})
	if e.ByID["b-arty"].Pending.Delay != 0 {
		t.Errorf("间瞄不吃 C2 延迟，实际 delay=%d", e.ByID["b-arty"].Pending.Delay)
	}

	e.ResolveTurn()
	if got := e.ByID["b-arty"].Ammo["he"]; got != 20 {
		t.Errorf("下达并生效后应扣 4 发，剩余应为 20，实际 %d", got)
	}
	if len(e.Missions) != 1 {
		t.Fatalf("应有 1 个待落点任务，实际 %d", len(e.Missions))
	}
	if e.Missions[0].ArriveTurn != 2 {
		t.Errorf("T 下达应 T+1 落点，arriveTurn=%d", e.Missions[0].ArriveTurn)
	}
}

// 弹药：直射扣 1 发，弹尽回执 INSUFFICIENT_AMMO。
func TestAmmoDeductionAndExhaustion(t *testing.T) {
	m := flatMap(30, 30)
	shooter := tankUnit("b-t", protocol.SideBlue, protocol.Pos{10, 10})
	shooter.Ammo = map[string]int{"ap": 1}
	// 营部必须跟着：脱离连部覆盖会让第 2 回合的命令吃 1 回合 C2 延迟（R-3.5.2），
	// 这条测试要验的是弹尽回执，不是延迟。
	hq := hqUnit("b-hq", protocol.SideBlue, protocol.Pos{10, 11})
	target := squadUnit("r-s", protocol.SideRed, protocol.Pos{10, 14}, 6)
	e := engineWith(m, []*Unit{shooter, hq}, []*Unit{target}, 37)
	RefreshSight(e)

	step(e, &protocol.Orders{Orders: []protocol.Order{
		{Unit: "b-t", Type: protocol.OrderFire, Target: "r-s", Ammo: "ap"},
	}}, nil)
	if got := e.ByID["b-t"].Ammo["ap"]; got != 0 {
		t.Fatalf("开火后应剩 0 发，实际 %d", got)
	}

	RefreshSight(e)
	res := step(e, &protocol.Orders{Orders: []protocol.Order{
		{Unit: "b-t", Type: protocol.OrderFire, Target: "r-s", Ammo: "ap"},
	}}, nil)
	rejected := false
	for _, ev := range res.Events {
		if ev["type"] == "reject" && ev["reason"] == protocol.RejectInsufficientAmmo {
			rejected = true
		}
		if ev["type"] == "shot" {
			t.Error("弹尽不应产生射击事件")
		}
	}
	if !rejected {
		t.Error("弹尽应有 INSUFFICIENT_AMMO 回执")
	}
}

// 迷雾：看不见的敌人不进 visible_enemies；过期后转 last_known。
func TestFogOfWar(t *testing.T) {
	m := flatMap(30, 30)
	mine := squadUnit("b-s", protocol.SideBlue, protocol.Pos{5, 5}, 6)
	far := squadUnit("r-far", protocol.SideRed, protocol.Pos{25, 25}, 6)
	e := engineWith(m, []*Unit{mine}, []*Unit{far}, 41)
	RefreshSight(e)

	v := BuildView(e, protocol.SideBlue, true)
	if len(v.VisibleEnemies) != 0 {
		t.Errorf("25 格外不应看见，实际 %d 条", len(v.VisibleEnemies))
	}

	// 拉近到光学发现距离内（5 格）
	e.ByID["r-far"].Pos = protocol.Pos{5, 10}
	RefreshSight(e)
	v = BuildView(e, protocol.SideBlue, true)
	if len(v.VisibleEnemies) != 1 {
		t.Fatalf("5 格内应看见，实际 %d 条", len(v.VisibleEnemies))
	}
}

// R-2.3.2：4 人班拆成两个 2 人小组；重武器归 a 组。
func TestSquadSplitsAtFour(t *testing.T) {
	m := flatMap(30, 30)
	s := squadUnit("b-s", protocol.SideBlue, protocol.Pos{10, 10}, 4)
	s.Ammo["atgm"] = 1
	s.Weapons = append(s.Weapons, Weapon{ID: "w_atgm", Kind: "atgm", Caliber: "127mm", RangeM: 4000, PenMM: intp(900), Count: 1})
	e := engineWith(m, []*Unit{s}, nil, 43)

	phaseSuppression(e)

	u := e.ByID["b-s"]
	if u.Form != protocol.FormTeam || u.Strength != 2 {
		t.Fatalf("a 组应为 2 人小组，实际 form=%s strength=%d", u.Form, u.Strength)
	}
	twin, ok := e.ByID["b-sb"]
	if !ok {
		t.Fatal("应产生 b 组 b-sb")
	}
	if twin.Strength != 2 {
		t.Errorf("b 组应为 2 人，实际 %d", twin.Strength)
	}
	if twin.Ammo["atgm"] != 0 {
		t.Errorf("一次性重武器应整件归 a 组，b 组 atgm=%d", twin.Ammo["atgm"])
	}
	if u.Cohesion != protocol.CohesionShaken {
		t.Errorf("R-2.3.4：解体后一律 shaken，实际 %s", u.Cohesion)
	}
}

// R-2.3.2：5 人仍是班——规则表里没有 5 这一行。
func TestFiveManSquadStaysSquad(t *testing.T) {
	m := flatMap(30, 30)
	s := squadUnit("b-s", protocol.SideBlue, protocol.Pos{10, 10}, 5)
	e := engineWith(m, []*Unit{s}, nil, 47)
	phaseSuppression(e)
	u := e.ByID["b-s"]
	if u.Form != protocol.FormSquad || u.Strength != 5 {
		t.Fatalf("5 人应仍是班，实际 form=%s strength=%d", u.Form, u.Strength)
	}
	if _, ok := e.ByID["b-sb"]; ok {
		t.Error("5 人不该解体")
	}
}

// R-1.3：目标点判定区是本格 + 6 邻格，独占才易主。
func TestObjectiveCapture(t *testing.T) {
	m := flatMap(30, 30, MapObjective{ID: "O1", Pos: protocol.Pos{15, 15}})
	blue := squadUnit("b-s", protocol.SideBlue, protocol.Pos{15, 16}, 6)
	e := engineWith(m, []*Unit{blue}, nil, 53)
	updateObjectives(e)
	if e.Objectives[0].Owner != protocol.SideBlue {
		t.Fatalf("邻格内的蓝方单位应占领，实际 %s", e.Objectives[0].Owner)
	}

	red := squadUnit("r-s", protocol.SideRed, protocol.Pos{16, 15}, 6)
	e.Units = append(e.Units, red)
	e.ByID["r-s"] = red
	updateObjectives(e)
	if e.Objectives[0].Owner != protocol.OwnerNeutral {
		t.Errorf("双方都有有效单位应中立，实际 %s", e.Objectives[0].Owner)
	}
}

// R-3.6：同种子 + 同命令 → 快照一致。
func TestDeterministicSameSeed(t *testing.T) {
	run := func(seed uint32) string {
		sc, err := CreateScenario(ScenarioConfig{MapID: "c01-burghaun", Seed: seed})
		if err != nil {
			t.Fatalf("装配失败：%v", err)
		}
		res, err := RunMatch(MatchInput{
			Engine: sc.Engine,
			Blue:   newAdvanceCommander(), Red: newAdvanceCommander(),
			// 跑够久才会接触并产生随机事件；8 回合两军还在各自进场区走
			MaxTurns: 24,
		})
		if err != nil {
			t.Fatalf("对局失败：%v", err)
		}
		buf, _ := json.Marshal(res.Snapshot)
		return string(buf)
	}

	a := run(7)
	b := run(7)
	c := run(8)
	if a != b {
		t.Error("同种子两次结果应逐字节一致")
	}
	if a == c {
		t.Error("不同种子应走出不同结果（随机确实在起作用）")
	}
}

// 视角：整局每回合的 State 都能通过协议校验。
func TestViewsAlwaysValid(t *testing.T) {
	sc, err := CreateScenario(ScenarioConfig{MapID: "c03-grossentaft", Seed: 61})
	if err != nil {
		t.Fatalf("装配失败：%v", err)
	}
	e := sc.Engine
	for i := 0; i < 12; i++ {
		for _, side := range []string{protocol.SideBlue, protocol.SideRed} {
			v := e.ViewFor(side)
			if r := protocol.ValidateState(v, e.Map.Grid); !r.OK {
				t.Fatalf("第 %d 回合 %s 的 State 校验失败：%v", e.Turn, side, r.Errors)
			}
		}
		step(e, nil, nil)
		if e.Finished {
			break
		}
	}
}

// 地形只在首帧全量下发，之后不再重复发（R-9.1）。
func TestTerrainSentOncePerSide(t *testing.T) {
	sc, err := CreateScenario(ScenarioConfig{MapID: "c01-burghaun", Seed: 67})
	if err != nil {
		t.Fatalf("装配失败：%v", err)
	}
	e := sc.Engine
	first := e.ViewFor(protocol.SideBlue)
	if len(first.Terrain.Cells) != e.Map.Grid.Cols*e.Map.Grid.Rows {
		t.Fatalf("首帧应发全量地形 %d 格，实际 %d", e.Map.Grid.Cols*e.Map.Grid.Rows, len(first.Terrain.Cells))
	}
	second := e.ViewFor(protocol.SideBlue)
	if len(second.Terrain.Cells) != 0 {
		t.Errorf("第二帧不该重复发地形，实际 %d 格", len(second.Terrain.Cells))
	}
	// 另一方仍有自己的首帧
	red := e.ViewFor(protocol.SideRed)
	if len(red.Terrain.Cells) == 0 {
		t.Error("红方的首帧也应带全量地形")
	}
}

// R-4.2：穿深/装甲比值决定穿透率，侧后加成。
func TestPenetrationCurve(t *testing.T) {
	front := PenetrationChance(700, 600, "front")
	side := PenetrationChance(700, 600, "side")
	rear := PenetrationChance(700, 600, "rear")
	if !(side > front) || !(rear > side) {
		t.Errorf("侧后应更高：front=%.3f side=%.3f rear=%.3f", front, side, rear)
	}
	if PenetrationChance(100, 600, "front") >= 0.5 {
		t.Error("穿深远低于装甲时不该过半")
	}
	if PenetrationChance(3000, 100, "front") > Pen.Clamp[1] {
		t.Error("穿透率应被上限截断")
	}
	if PenetrationChance(700, 0, "front") != Pen.Unarmored {
		t.Error("无装甲应直接算穿透")
	}
}

// R-2.7：隐蔽步兵挨穿甲弹不掉人。
func TestConcealedInfantryImmuneToAP(t *testing.T) {
	target := squadUnit("r-s", protocol.SideRed, protocol.Pos{10, 10}, 6)
	target.Concealed = true
	shooter := tankUnit("b-t", protocol.SideBlue, protocol.Pos{10, 6})
	rng := NewRNG(71)
	total := 0
	for i := 0; i < 200; i++ {
		r := ResolveDirectShot(DirectShotInput{
			Shooter: shooter, Target: target, Weapon: &shooter.Weapons[0],
			Ammo: "ap", RangeHex: 4, CoverRank: 3, Visibility: protocol.ConfidenceIdentified, RNG: rng,
		})
		total += r.Casualties
	}
	if total != 0 {
		t.Errorf("隐蔽步兵挨 AP 不该减员，实际 %d 人", total)
	}
}

// 单位域判定：步兵 / 车辆 / 空中。
func TestDomainOf(t *testing.T) {
	inf := squadUnit("i", protocol.SideBlue, protocol.Pos{0, 0}, 6)
	if domainOf(inf) != "inf" {
		t.Error("有 form 的应为步兵")
	}
	veh := tankUnit("v", protocol.SideBlue, protocol.Pos{0, 0})
	if domainOf(veh) != "vehicle" {
		t.Error("有装甲有武器的应为车辆")
	}
	air := &Unit{
		ID: "a", Side: protocol.SideBlue, Kind: "uav", Pos: protocol.Pos{0, 0},
		Class: "recon", Sensor: protocol.SensorAir, SpeedKmh: 200,
	}
	if domainOf(air) != "air" {
		t.Error("无装甲无武器的侦察类应为空中")
	}
	truck := &Unit{
		ID: "t", Side: protocol.SideBlue, Kind: "truck", Pos: protocol.Pos{0, 0},
		Class: "hq", Sensor: protocol.SensorOptic, SpeedKmh: 80,
		Special: []string{"unarmored"},
	}
	if domainOf(truck) != "vehicle" {
		t.Error("带 unarmored 的补给车不该被误判成飞机")
	}
}

// 端到端：跑完一局，事件流与计分都成立。
func TestEndToEndMatch(t *testing.T) {
	sc, err := CreateScenario(ScenarioConfig{MapID: "c01-burghaun", Seed: 20261204})
	if err != nil {
		t.Fatalf("装配失败：%v", err)
	}
	var events []Event
	res, err := RunMatch(MatchInput{
		Engine: sc.Engine,
		Blue:   newAdvanceCommander(), Red: newAdvanceCommander(),
		MaxTurns: 36,
		OnEvent:  func(e Event) { events = append(events, e) },
	})
	if err != nil {
		t.Fatalf("对局失败：%v", err)
	}
	if res.Turns == 0 {
		t.Fatal("应至少结算一回合")
	}
	if len(res.Snapshot) == 0 {
		t.Fatal("快照不应为空")
	}
	if res.Winner != protocol.SideBlue && res.Winner != protocol.SideRed && res.Winner != "draw" {
		t.Errorf("胜者取值非法：%s", res.Winner)
	}
	if len(res.Stages) == 0 {
		t.Fatal("应有阶段结算")
	}
	if len(events) == 0 {
		t.Fatal("应有事件流")
	}
}

// 端到端：多张地图都能跑起来（地形数据没有把引擎卡死）。
func TestMultipleMapsRun(t *testing.T) {
	cases := [][3]string{
		{"c01-burghaun", "CN", "RU"},
		{"d03-stolmir", "US", "RU"},
		{"c11-litol", "RU", "CN"},
	}
	for _, c := range cases {
		sc, err := CreateScenario(ScenarioConfig{MapID: c[0], BlueCountry: c[1], RedCountry: c[2], Seed: 73})
		if err != nil {
			t.Fatalf("%s 装配失败：%v", c[0], err)
		}
		res, err := RunMatch(MatchInput{
			Engine: sc.Engine,
			Blue:   newAdvanceCommander(), Red: newAdvanceCommander(),
			MaxTurns: 12,
		})
		if err != nil {
			t.Fatalf("%s 对局失败：%v", c[0], err)
		}
		if res.Turns == 0 {
			t.Errorf("%s 没跑起来", c[0])
		}
	}
}

// advanceCommander 是一个最小可动的指挥：看得见就打，否则朝目标点走一步。
//
// 端到端测试要的是「引擎在有命令、有交火、有随机的情况下也能自洽」，
// 所以不能只回空命令——那样永远打不起来，也就测不到随机路径。
type advanceCommander struct {
	terrain map[string]string
}

func newAdvanceCommander() *advanceCommander {
	return &advanceCommander{terrain: map[string]string{}}
}

func (a *advanceCommander) Name() string { return "advance" }
func (a *advanceCommander) Close() error { return nil }

func (a *advanceCommander) Plan(v *protocol.State) (*protocol.Orders, error) {
	for _, c := range v.Terrain.Cells {
		a.terrain[c.Pos.Key()] = c.T
	}
	grid := protocol.GridSize{Cols: v.Terrain.Grid[0], Rows: v.Terrain.Grid[1]}

	var orders []protocol.Order
	for _, u := range v.Units {
		if u.Pending != nil {
			continue
		}

		// 看得见就打
		bestID, bestD := "", 1<<30
		for _, e := range v.VisibleEnemies {
			if e.Confidence == protocol.ConfidenceLastKnown {
				continue
			}
			if d := protocol.Distance(u.Pos, e.Pos); d < bestD {
				bestD, bestID = d, e.ID
			}
		}
		if bestID != "" && bestD <= 12 {
			ammo := protocol.AmmoSmallArms
			switch {
			case u.Ammo[protocol.AmmoATGM] > 0:
				ammo = protocol.AmmoATGM
			case u.Ammo[protocol.AmmoAP] > 0:
				ammo = protocol.AmmoAP
			case u.Ammo[protocol.AmmoHE] > 0:
				ammo = protocol.AmmoHE
			}
			orders = append(orders, protocol.Order{
				Unit: u.ID, Type: protocol.OrderFire, Target: bestID, Ammo: ammo,
			})
			continue
		}

		// 朝第一个目标点走一步
		if len(v.Objectives) == 0 {
			continue
		}
		goal := v.Objectives[0].Pos
		cur := protocol.Distance(u.Pos, goal)
		next := u.Pos
		found := false
		for _, p := range protocol.Neighbors(u.Pos) {
			if !p.InBounds(grid) {
				continue
			}
			if code, ok := a.terrain[p.Key()]; ok && (code == "W" || code == "U") {
				continue
			}
			if d := protocol.Distance(p, goal); d < cur {
				cur, next, found = d, p, true
			}
		}
		if found {
			orders = append(orders, protocol.Order{
				Unit: u.ID, Type: protocol.OrderMove, Path: []protocol.Pos{u.Pos, next},
			})
		}
	}
	return &protocol.Orders{Orders: orders}, nil
}

// nullCommander 只回空命令，用于隔离引擎行为。
type nullCommander struct{}

func newNullCommander() *nullCommander { return &nullCommander{} }

func (n *nullCommander) Name() string { return "null" }
func (n *nullCommander) Close() error { return nil }
func (n *nullCommander) Plan(*protocol.State) (*protocol.Orders, error) {
	return emptyOrders(), nil
}

// ---------------------------------------------------------------------------
// 缺陷回归测试
// ---------------------------------------------------------------------------

// R-3.3 第 5 步 / R-3.5.2：rout 单位连续低压制满 RoutRecoverTurns 后恢复 shaken。
func TestRoutRecoversAfterLowSuppressionTurns(t *testing.T) {
	m := flatMap(20, 20)
	s := squadUnit("b-s", protocol.SideBlue, protocol.Pos{5, 5}, 6)
	s.Cohesion = protocol.CohesionRout
	s.Suppression = 0
	s.CohesionTurn = 0
	e := engineWith(m, []*Unit{s}, nil, 101)

	for i := 0; i < Cohesion.RoutRecoverTurns; i++ {
		phaseSuppression(e) // 第 5 步不应清零 RoutTurns
		endOfTurn(e)
		if i < Cohesion.RoutRecoverTurns-1 {
			if got := e.ByID["b-s"].Cohesion; got != protocol.CohesionRout {
				t.Fatalf("低压制第 %d 回合不应提前恢复，实际 %s", i+1, got)
			}
		}
	}
	if got := e.ByID["b-s"].Cohesion; got != protocol.CohesionShaken {
		t.Fatalf("低压制满 %d 回合应恢复为 shaken，实际 %s", Cohesion.RoutRecoverTurns, got)
	}
}

// R-2.3.2：0 人步兵按消灭处理，并计入对方毁伤当量。
func TestZeroStrengthInfantryDestroyed(t *testing.T) {
	m := flatMap(20, 20)
	s := squadUnit("b-s", protocol.SideBlue, protocol.Pos{5, 5}, 6)
	s.Strength = 0
	e := engineWith(m, []*Unit{s}, nil, 103)
	before := e.DefeatedEq[protocol.SideRed]

	maybeBreakUp(e, e.ByID["b-s"])

	u := e.ByID["b-s"]
	if !u.Destroyed {
		t.Fatal("0 人步兵应被消灭")
	}
	if e.DefeatedEq[protocol.SideRed] <= before {
		t.Errorf("消灭后对方 DefeatedEq 应增加，前 %g 后 %g", before, e.DefeatedEq[protocol.SideRed])
	}
}

// R-4.6：abort 撤销间瞄任务后，下达时扣掉的 HE 应原额返还。
func TestAbortIndirectRefundsHE(t *testing.T) {
	m := flatMap(30, 30)
	arty := artyUnit("b-arty", protocol.SideBlue, protocol.Pos{5, 5})
	hq := hqUnit("b-hq", protocol.SideBlue, protocol.Pos{5, 6})
	red := squadUnit("r-s", protocol.SideRed, protocol.Pos{25, 25}, 6)
	e := engineWith(m, []*Unit{arty, hq}, []*Unit{red}, 107)

	target := protocol.Pos{5, 20}
	rounds := 4
	step(e, &protocol.Orders{Orders: []protocol.Order{{
		ID: "m1", Unit: "b-arty", Type: protocol.OrderIndirectFire, TargetPos: &target, Rounds: &rounds,
	}}}, nil)
	if got := e.ByID["b-arty"].Ammo[protocol.AmmoHE]; got != 20 {
		t.Fatalf("下达应扣 4 发，剩余 20，实际 %d", got)
	}
	if len(e.Missions) != 1 {
		t.Fatalf("应有 1 个待落点任务，实际 %d", len(e.Missions))
	}

	step(e, &protocol.Orders{Orders: []protocol.Order{{
		Unit: "b-arty", Type: protocol.OrderAbort, OrderID: "m1",
	}}}, nil)

	if got := e.ByID["b-arty"].Ammo[protocol.AmmoHE]; got != 24 {
		t.Errorf("abort 应返还 4 发，剩余应为 24，实际 %d", got)
	}
	if len(e.Missions) != 0 {
		t.Errorf("abort 后不应留下任务，实际 %d", len(e.Missions))
	}
}

// R-7.2：恰在阶段边界提前结束，该阶段已结算，不再重复补分。
func TestStageBoundaryFinishScoresOnce(t *testing.T) {
	oldStages, oldTurns := Schedule.Stages, Schedule.TurnsPerStage
	Schedule.Stages, Schedule.TurnsPerStage = 3, 1
	defer func() { Schedule.Stages, Schedule.TurnsPerStage = oldStages, oldTurns }()

	m := flatMap(20, 20)
	blue := squadUnit("b-s", protocol.SideBlue, protocol.Pos{5, 5}, 6)
	e := engineWith(m, []*Unit{blue}, nil, 109)

	res, err := RunMatch(MatchInput{Engine: e, Blue: newNullCommander(), Red: newNullCommander()})
	if err != nil {
		t.Fatalf("对局失败：%v", err)
	}
	if !res.Finished {
		t.Fatal("一方无单位，应提前结束")
	}
	if len(res.Stages) != 1 {
		t.Fatalf("恰在阶段边界结束不应重复计分，阶段数应为 1，实际 %d", len(res.Stages))
	}
}

// 间瞄在压制相位之后结算：减员到 4/3 人时必须补做 R-2.3.2，ViewFor 的 State 才合法。
func TestIndirectCasualtyViewStateValid(t *testing.T) {
	oldScatter, oldPk := Indirect.Scatter, Indirect.RoundPk
	Indirect.Scatter, Indirect.RoundPk = 0, 1 // 固定落点、必中，隔离随机性
	defer func() { Indirect.Scatter, Indirect.RoundPk = oldScatter, oldPk }()

	m := flatMap(20, 20)
	s := squadUnit("b-s", protocol.SideBlue, protocol.Pos{5, 5}, 6)
	e := engineWith(m, []*Unit{s}, nil, 113)
	e.Missions = []*Mission{{
		ID: "m1", OrderID: "m1", Side: protocol.SideRed, Shooter: "r-arty",
		Weapon: Weapon{ID: "w_how", Kind: "howitzer", Caliber: "155mm", RangeM: 30000},
		Rounds: 10, Target: protocol.Pos{5, 5}, ArriveTurn: e.Turn, Kind: "indirect",
	}}

	phaseIndirect(e)

	u := e.ByID["b-s"]
	if u.Destroyed {
		t.Fatal("6 人班不应被一次间瞄直接消灭")
	}
	if u.Strength > 4 {
		t.Fatalf("间瞄应造成减员（剩 3~4 人），实际剩 %d", u.Strength)
	}
	if u.Form == protocol.FormSquad {
		t.Fatalf("4/3 人不应仍是班（R-2.3.2），实际 form=%s strength=%d", u.Form, u.Strength)
	}
	if v := e.ViewFor(protocol.SideBlue); !protocol.ValidateState(v, e.Map.Grid).OK {
		t.Fatalf("间瞄减员后 State 应合法：%v", protocol.ValidateState(v, e.Map.Grid).Errors)
	}
}

// R-2.3.4：降级时 formed → shaken、解除隐蔽；rout 保持 rout。
func TestBreakUpInheritsShakenAndReveals(t *testing.T) {
	m := flatMap(20, 20)

	// formed 3 人班 → 3 人组
	s := squadUnit("b-s", protocol.SideBlue, protocol.Pos{5, 5}, 3)
	s.Cohesion = protocol.CohesionFormed
	s.Concealed = true
	e := engineWith(m, []*Unit{s}, nil, 127)
	maybeBreakUp(e, e.ByID["b-s"])
	u := e.ByID["b-s"]
	if u.Form != protocol.FormTeam || u.Strength != 3 {
		t.Fatalf("3 人班应降为 3 人组，实际 form=%s strength=%d", u.Form, u.Strength)
	}
	if u.Cohesion != protocol.CohesionShaken {
		t.Errorf("formed 降级应转 shaken，实际 %s", u.Cohesion)
	}
	if u.Concealed {
		t.Error("降级后应解除隐蔽")
	}

	// rout 3 人班 → 3 人组，凝聚力保持 rout
	r := squadUnit("b-r", protocol.SideBlue, protocol.Pos{6, 6}, 3)
	r.Cohesion = protocol.CohesionRout
	r.Concealed = true
	e2 := engineWith(m, []*Unit{r}, nil, 131)
	maybeBreakUp(e2, e2.ByID["b-r"])
	u2 := e2.ByID["b-r"]
	if u2.Form != protocol.FormTeam {
		t.Fatalf("rout 3 人班也应降为 3 人组，实际 form=%s", u2.Form)
	}
	if u2.Cohesion != protocol.CohesionRout {
		t.Errorf("rout 降级应保持 rout，实际 %s", u2.Cohesion)
	}
	if u2.Concealed {
		t.Error("rout 降级后应解除隐蔽")
	}
}

// R-3.5.2：营部被毁后，全营 C2 延迟 +1。
func TestBattalionLostAddsDelay(t *testing.T) {
	m := flatMap(30, 30)
	order := protocol.Order{Type: protocol.OrderPosture, Value: protocol.PostureCombat}

	withHQ := engineWith(m, []*Unit{
		hqUnit("b-hq", protocol.SideBlue, protocol.Pos{5, 5}),
		squadUnit("b-s", protocol.SideBlue, protocol.Pos{5, 6}, 6),
	}, nil, 137)
	withHQ.Turn = 2 // 跳过部署帧例外

	noHQ := engineWith(m, []*Unit{
		squadUnit("b-s", protocol.SideBlue, protocol.Pos{5, 6}, 6),
	}, nil, 139)
	noHQ.Turn = 2

	dWith := OrderDelay(withHQ, withHQ.ByID["b-s"], order)
	dWithout := OrderDelay(noHQ, noHQ.ByID["b-s"], order)
	if dWithout != dWith+1 {
		t.Fatalf("无营部应多 1 回合延迟：有营部 %d，无营部 %d", dWith, dWithout)
	}
}
