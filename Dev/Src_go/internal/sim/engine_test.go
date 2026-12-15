package sim

import (
	"encoding/json"
	"fmt"
	"strconv"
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
	// v2：目标点必须带 kind，缺了协议校验会直接判非法。
	for i := range objectives {
		if objectives[i].Kind == "" {
			objectives[i].Kind = protocol.ObjectiveEdge
		}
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

func boolp(v bool) *bool { return &v }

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

// ewUnit 造一个电战单位（role 决定 hydrate 是否自动挂 EWState）。
func ewUnit(id, side, role string, pos protocol.Pos) *Unit {
	return &Unit{
		ID: id, Side: side, Kind: "test_ew", Pos: pos,
		Class: "support", Country: side, Role: role,
		Sensor: protocol.SensorOptic, SpeedKmh: 40,
	}
}

// operatorUnit 造一个无人机操作组。
func operatorUnit(id, side string, pos protocol.Pos, model string) *Unit {
	return &Unit{
		ID: id, Side: side, Kind: "test_operator", Pos: pos,
		Class: "support", Country: side, Role: protocol.EWRoleUAVOperator,
		Sensor: protocol.SensorOptic, SpeedKmh: 40, Controls: model,
	}
}

func armorOf(front, side, rear int) *data.Armor {
	f, sd, r := [2]int{front, front}, [2]int{side, side}, [2]int{rear, rear}
	return &data.Armor{Front: &f, Side: &sd, Rear: &r}
}

func engineWith(m *Map, blue, red []*Unit, seed uint32) *Engine {
	return NewEngine(m, blue, red, seed, EngineConfig{})
}

// seedIntel 直接往某方情报库里塞一条，省得每条测试都去摆观察员。
func seedIntel(e *Engine, side, level, source, targetID string, pos protocol.Pos) *IntelEntry {
	return createIntel(e, side, IntelParams{
		Level: level, Source: source, TargetID: targetID, TruePos: pos,
	})
}

func indication(level, intelID string) *protocol.Indication {
	return &protocol.Indication{Level: level, IntelID: intelID}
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

// hasReject 判断一次结算的事件流里有没有指定回执码。
func hasReject(events []Event, reason string) bool {
	for _, ev := range events {
		if ev["type"] == "reject" && ev["reason"] == reason {
			return true
		}
	}
	return false
}

// hasErrorCode 判断整帧结构错误里有没有指定 code。
func hasErrorCode(errs []protocol.ValidationError, code string) bool {
	for _, e := range errs {
		if e.Code == code {
			return true
		}
	}
	return false
}

// hasRejection 判断收命令回执里有没有指定原因码。
func hasRejection(rs []protocol.Rejection, reason string) bool {
	for _, r := range rs {
		if r.Reason == reason {
			return true
		}
	}
	return false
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

// R-2.6：一个单位每回合只能选一项主行动。v2 起这条在**命令入口**就判，
// 命中即整帧结构错误退回——不是「先开火后移动」被静默丢弃。
func TestMoveOrFire(t *testing.T) {
	m := flatMap(30, 30)
	shooter := tankUnit("b-t", protocol.SideBlue, protocol.Pos{10, 10})
	target := squadUnit("r-s", protocol.SideRed, protocol.Pos{10, 14}, 6)
	e := engineWith(m, []*Unit{shooter}, []*Unit{target}, 23)
	RefreshSight(e)

	before := e.ByID["b-t"].Pos
	sub := e.SubmitOrders(protocol.SideBlue, &protocol.Orders{Orders: []protocol.Order{
		{Unit: "b-t", Type: protocol.OrderFire, Target: "r-s", Ammo: "ap"},
		{Unit: "b-t", Type: protocol.OrderMove, Path: []protocol.Pos{{10, 10}, {10, 11}}},
	}})
	if len(sub.Errors) == 0 {
		t.Fatal("fire + move 同帧应整帧结构错误退回")
	}
	if !hasErrorCode(sub.Errors, protocol.ErrInconsistent) {
		t.Errorf("应报 INCONSISTENT（R-2.6 主行动互斥），实际 %v", sub.Errors)
	}
	if sub.Accepted != 0 {
		t.Errorf("整帧退回时不应有任何命令被接受，实际 %d", sub.Accepted)
	}

	e.ResolveTurn()
	if !e.ByID["b-t"].Pos.Equal(before) {
		t.Errorf("开火后不应移动，位置从 %v 变到 %v", before, e.ByID["b-t"].Pos)
	}
	if got := e.ByID["b-t"].Ammo["ap"]; got != 12 {
		t.Errorf("整帧退回不该扣弹药，剩余应为 12，实际 %d", got)
	}
}

// R-3.5.2：脱离连部覆盖 → 延迟 1 回合；R-3.5.3：部署帧 delay=0。
//
// v2 起 posture 是自由命令（进 FreeQueue，不占 u.Pending），
// 要验 C2 延迟必须挑一条主行动。
func TestC2Delay(t *testing.T) {
	m := flatMap(40, 40)
	hq := hqUnit("b-hq", protocol.SideBlue, protocol.Pos{1, 1})
	squad := squadUnit("b-s", protocol.SideBlue, protocol.Pos{35, 35}, 6) // 远离营部
	e := engineWith(m, []*Unit{hq, squad}, nil, 29)
	RefreshSight(e)

	overwatch := &protocol.Orders{Orders: []protocol.Order{
		{Unit: "b-s", Type: protocol.OrderOverwatch, Sector: []float64{0, 90}},
	}}

	// 第 1 回合是部署帧，delay 必为 0（R-3.5.3）
	e.SubmitOrders(protocol.SideBlue, overwatch)
	if e.ByID["b-s"].Pending == nil {
		t.Fatal("主行动应进 u.Pending")
	}
	if d := e.ByID["b-s"].Pending.Delay; d != 0 {
		t.Errorf("部署帧 delay 应为 0，实际 %d", d)
	}

	// 结算一回合，让 updateNet 把「脱离连部覆盖」算出来
	e.ResolveTurn()
	if e.ByID["b-s"].InNet {
		t.Fatalf("35 格外不该在连部网内")
	}

	// 第 2 回合：脱离覆盖 → 延迟 1
	e.SubmitOrders(protocol.SideBlue, overwatch)
	if e.ByID["b-s"].Pending == nil {
		t.Fatal("第 2 回合主行动应进 u.Pending")
	}
	if d := e.ByID["b-s"].Pending.Delay; d != C2.OutOfNet {
		t.Errorf("脱离覆盖 delay 应为 %d，实际 %d", C2.OutOfNet, d)
	}
}

// R-3.5.4：间瞄不吃 C2 延迟，但吃 T+1 弹道延迟。
// v2 起瞄准点只能来自 indication 指向的情报（R-1.4.7 禁盲打）。
func TestIndirectNoC2DelayButTPlusOne(t *testing.T) {
	m := flatMap(30, 30)
	arty := artyUnit("b-arty", protocol.SideBlue, protocol.Pos{5, 5})
	red := squadUnit("r-s", protocol.SideRed, protocol.Pos{5, 20}, 6)
	e := engineWith(m, []*Unit{arty}, []*Unit{red}, 31)
	RefreshSight(e)

	it := seedIntel(e, protocol.SideBlue, protocol.IntelL2, protocol.IntelSourceInfDesignate, "r-s", red.Pos)
	rounds := 4
	sub := e.SubmitOrders(protocol.SideBlue, &protocol.Orders{Orders: []protocol.Order{{
		ID: "m1", Unit: "b-arty", Type: protocol.OrderIndirectFire,
		Indication: indication(protocol.IntelL2, it.ID), Rounds: &rounds,
	}}})
	if sub.Accepted != 1 {
		t.Fatalf("带合法 indication 的间瞄应被接受，实际 %+v", sub)
	}
	if e.ByID["b-arty"].Pending == nil || e.ByID["b-arty"].Pending.Delay != 0 {
		t.Errorf("间瞄不吃 C2 延迟，实际 pending=%+v", e.ByID["b-arty"].Pending)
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
	if !e.Missions[0].Aim.Equal(red.Pos) {
		t.Errorf("L2 情报的瞄准点应等于目标真实格 %v，实际 %v", red.Pos, e.Missions[0].Aim)
	}
	if e.Missions[0].Level != protocol.IntelL2 || e.Missions[0].TargetID != "r-s" {
		t.Errorf("任务应带上情报级别与目标：%+v", e.Missions[0])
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
	if !hasReject(res.Events, protocol.RejectInsufficientAmmo) {
		t.Error("弹尽应有 INSUFFICIENT_AMMO 回执")
	}
	for _, ev := range res.Events {
		if ev["type"] == "shot" {
			t.Error("弹尽不应产生射击事件")
		}
	}
}

// 迷雾：看不见的敌人不进 visible_enemies。
func TestFogOfWar(t *testing.T) {
	m := flatMap(30, 30)
	mine := squadUnit("b-s", protocol.SideBlue, protocol.Pos{5, 5}, 6)
	far := squadUnit("r-far", protocol.SideRed, protocol.Pos{25, 25}, 6)
	e := engineWith(m, []*Unit{mine}, []*Unit{far}, 41)
	RefreshSight(e)

	v := e.ViewFor(protocol.SideBlue)
	if len(v.VisibleEnemies) != 0 {
		t.Errorf("25 格外不应看见，实际 %d 条", len(v.VisibleEnemies))
	}

	// 拉近到光学发现距离内（5 格）
	e.ByID["r-far"].Pos = protocol.Pos{5, 10}
	RefreshSight(e)
	v = e.ViewFor(protocol.SideBlue)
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

// contactEngine 在一张小图上摆好两支已经贴脸的部队，几回合内必定交火。
//
// 150×150 的真实图上两军从南北进场区走到接触要一百多个回合，
// 靠它碰运气既慢又脆；真实图的装配与解析由 TestMultipleMapsRun / TestViewsAlwaysValid 覆盖。
func contactEngine(seed uint32) *Engine {
	m := flatMap(24, 24, MapObjective{
		ID: "obj1", Pos: protocol.Pos{12, 12}, Kind: protocol.ObjectiveCore,
	})
	blue := []*Unit{
		tankUnit("b-t1", protocol.SideBlue, protocol.Pos{8, 11}),
		squadUnit("b-s1", protocol.SideBlue, protocol.Pos{8, 12}, 6),
		squadUnit("b-s2", protocol.SideBlue, protocol.Pos{9, 13}, 6),
	}
	red := []*Unit{
		tankUnit("r-t1", protocol.SideRed, protocol.Pos{15, 11}),
		squadUnit("r-s1", protocol.SideRed, protocol.Pos{15, 12}, 6),
		squadUnit("r-s2", protocol.SideRed, protocol.Pos{14, 13}, 6),
	}
	return engineWith(m, blue, red, seed)
}

// R-3.6：同种子 + 同命令 → 快照一致。
func TestDeterministicSameSeed(t *testing.T) {
	run := func(seed uint32) string {
		res, err := RunMatch(MatchInput{
			Engine: contactEngine(seed),
			Blue:   newAdvanceCommander(), Red: newAdvanceCommander(),
			MaxTurns: 20,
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

// R-9.1 v2：地形按行字符串下发，首帧全量（rows + road_rows），其后只发 changed_rows。
func TestTerrainSentOncePerSide(t *testing.T) {
	sc, err := CreateScenario(ScenarioConfig{MapID: "c01-burghaun", Seed: 67})
	if err != nil {
		t.Fatalf("装配失败：%v", err)
	}
	e := sc.Engine
	rows, cols := e.Map.Grid.Rows, e.Map.Grid.Cols

	first := e.ViewFor(protocol.SideBlue)
	if len(first.Terrain.Rows) != rows {
		t.Fatalf("首帧应发 %d 行地形，实际 %d 行", rows, len(first.Terrain.Rows))
	}
	if len(first.Terrain.RoadRows) != rows {
		t.Fatalf("首帧应同时发 %d 行道路层，实际 %d 行", rows, len(first.Terrain.RoadRows))
	}
	for r, row := range first.Terrain.Rows {
		if len([]rune(row)) != cols {
			t.Fatalf("第 %d 行应为 %d 个字符，实际 %d", r, cols, len([]rune(row)))
		}
	}
	if len(first.Terrain.ChangedRows) != 0 {
		t.Errorf("首帧不该带变化行，实际 %d 行", len(first.Terrain.ChangedRows))
	}
	if first.Terrain.Cells != nil {
		t.Error("v2 起 cells 已作废，不应下发")
	}

	second := e.ViewFor(protocol.SideBlue)
	if len(second.Terrain.Rows) != 0 || len(second.Terrain.RoadRows) != 0 {
		t.Errorf("第二帧不该重复发全量地形，rows=%d road_rows=%d",
			len(second.Terrain.Rows), len(second.Terrain.RoadRows))
	}
	if len(second.Terrain.ChangedRows) != 0 {
		t.Errorf("地形没变就不该有变化行，实际 %d 行", len(second.Terrain.ChangedRows))
	}

	// 另一方仍有自己的首帧
	red := e.ViewFor(protocol.SideRed)
	if len(red.Terrain.Rows) != rows {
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
	var events []Event
	res, err := RunMatch(MatchInput{
		Engine: contactEngine(20261204),
		Blue:   newAdvanceCommander(), Red: newAdvanceCommander(),
		MaxTurns: 20,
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
	// R-7.1：阶段报告只在「已结算回合数 = 阶段边界」时出，且只出一次。
	want := res.Turns / Schedule.TurnsPerStage
	if want > Schedule.Stages {
		want = Schedule.Stages
	}
	if len(res.Stages) != want {
		t.Fatalf("阶段报告数应为 %d（跑了 %d 回合），实际 %d", want, res.Turns, len(res.Stages))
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

// absorbRows 把一帧地形并进本地缓存。v2 地形是行字符串：首帧给 rows，其后只给 changed_rows。
func (a *advanceCommander) absorbRows(rowIndex int, row string) {
	for c, ch := range []rune(row) {
		a.terrain[protocol.Pos{c, rowIndex}.Key()] = string(ch)
	}
}

func (a *advanceCommander) Plan(v *protocol.State) (*protocol.Orders, error) {
	for r, row := range v.Terrain.Rows {
		a.absorbRows(r, row)
	}
	for k, row := range v.Terrain.ChangedRows {
		r, err := strconv.Atoi(k)
		if err != nil {
			continue
		}
		a.absorbRows(r, row)
	}
	grid := protocol.GridSize{Cols: v.Terrain.Grid[0], Rows: v.Terrain.Grid[1]}

	var orders []protocol.Order
	for _, u := range v.Units {
		if u.Pending != nil {
			continue
		}
		// v2：rout / 散兵在命令入口就被整帧判非法，bot 自己先跳过，别把整帧带崩
		if u.Cohesion == protocol.CohesionRout {
			continue
		}
		if u.Form != nil && *u.Form == protocol.FormStraggler {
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

	it := seedIntel(e, protocol.SideBlue, protocol.IntelL2, protocol.IntelSourceInfDesignate, "r-s", red.Pos)
	rounds := 4
	step(e, &protocol.Orders{Orders: []protocol.Order{{
		ID: "m1", Unit: "b-arty", Type: protocol.OrderIndirectFire,
		Indication: indication(protocol.IntelL2, it.ID), Rounds: &rounds,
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

// R-7.1：阶段报告按 Schedule 的边界出，一次边界只出一份，且回合数对得上。
//
// v2 起阶段报告只是态势快照，不再「结算分数」，也不再有「一方无单位就提前结束」——
// 提前结束只由 R-7.3 的 V1–V5 触发。
func TestStageReportCountMatchesSchedule(t *testing.T) {
	oldStages, oldTurns := Schedule.Stages, Schedule.TurnsPerStage
	Schedule.Stages, Schedule.TurnsPerStage = 3, 2
	defer func() { Schedule.Stages, Schedule.TurnsPerStage = oldStages, oldTurns }()

	m := flatMap(20, 20)
	blue := squadUnit("b-s", protocol.SideBlue, protocol.Pos{5, 5}, 6)
	red := squadUnit("r-s", protocol.SideRed, protocol.Pos{15, 15}, 6)
	e := engineWith(m, []*Unit{blue}, []*Unit{red}, 109)

	res, err := RunMatch(MatchInput{
		Engine: e, Blue: newNullCommander(), Red: newNullCommander(), MaxTurns: 6,
	})
	if err != nil {
		t.Fatalf("对局失败：%v", err)
	}
	if res.Turns != 6 {
		t.Fatalf("双方都活着且无 V1–V5 触发时应跑满 6 回合，实际 %d", res.Turns)
	}
	if len(res.Stages) != 3 {
		t.Fatalf("阶段数应为 3，实际 %d", len(res.Stages))
	}
	for i, st := range res.Stages {
		if st.Stage != i+1 {
			t.Errorf("第 %d 份报告的 stage 应为 %d，实际 %d", i, i+1, st.Stage)
		}
		if st.Turns != (i+1)*Schedule.TurnsPerStage {
			t.Errorf("第 %d 份报告应在第 %d 回合出，实际 %d", i, (i+1)*Schedule.TurnsPerStage, st.Turns)
		}
	}
}

// 间瞄在压制相位之后结算：减员到 4/3 人时必须补做 R-2.3.2，ViewFor 的 State 才合法。
func TestIndirectCasualtyViewStateValid(t *testing.T) {
	oldPk, oldArty := Indirect.RoundPk, Deviation.Delivery.Artillery
	Indirect.RoundPk = 1               // 必中
	Deviation.Delivery.Artillery = -10 // 表 2 修正压到 0 → 落点 = 瞄准点，隔离随机
	defer func() {
		Indirect.RoundPk = oldPk
		Deviation.Delivery.Artillery = oldArty
	}()

	m := flatMap(20, 20)
	s := squadUnit("b-s", protocol.SideBlue, protocol.Pos{5, 5}, 6)
	e := engineWith(m, []*Unit{s}, nil, 113)
	e.Missions = []*Mission{{
		ID: "m1", OrderID: "m1", Side: protocol.SideRed, Shooter: "r-arty",
		ShooterPos: protocol.Pos{15, 15},
		Weapon:     Weapon{ID: "w_how", Kind: "howitzer", Caliber: "155mm", RangeM: 30000},
		Rounds:     10, Aim: protocol.Pos{5, 5}, ArriveTurn: e.Turn, Kind: "indirect",
		AbortIfWarning: false,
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
	v := e.ViewFor(protocol.SideBlue)
	if r := protocol.ValidateState(v, e.Map.Grid); !r.OK {
		t.Fatalf("间瞄减员后 State 应合法：%v", r.Errors)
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

// ===========================================================================
// M3 新机制
// ===========================================================================

// R-1.4.7：情报的生成、有效期与命令侧四行回执表。
func TestIntelLifecycle(t *testing.T) {
	old := Deviation.LocateTable
	Deviation.LocateTable = [11]int{} // 表 1 全 0 → L1 偏差必为 0，隔离随机
	defer func() { Deviation.LocateTable = old }()

	m := flatMap(20, 20)
	red := squadUnit("r-s", protocol.SideRed, protocol.Pos{10, 10}, 6)
	e := engineWith(m, nil, []*Unit{red}, 5)
	turn := e.Turn

	l1 := createIntel(e, protocol.SideBlue, IntelParams{
		Level: protocol.IntelL1, Source: protocol.IntelSourceCBRadar,
		TargetID: "r-s", TruePos: red.Pos, Mods: cbRadarMods(false),
	})
	if l1.ExpiresTurn != turn+Indication.L1TTL {
		t.Errorf("L1 有效期应为 %d，实际 %d", turn+Indication.L1TTL, l1.ExpiresTurn)
	}
	if !l1.ApproxPos.Equal(red.Pos) || l1.Deviation != 0 {
		t.Errorf("表 1 全 0 时 L1 不该有偏差：approx=%v dev=%d", l1.ApproxPos, l1.Deviation)
	}
	if l1.Roll == nil {
		t.Error("L1 应记录掷骰结果")
	}

	l2 := seedIntel(e, protocol.SideBlue, protocol.IntelL2, protocol.IntelSourceInfDesignate, "r-s", red.Pos)
	if l2.ExpiresTurn != turn+Indication.L2TTL {
		t.Errorf("L2 有效期应为 %d，实际 %d", turn+Indication.L2TTL, l2.ExpiresTurn)
	}
	if !l2.ApproxPos.Equal(red.Pos) || l2.Deviation != 0 || l2.Roll != nil {
		t.Errorf("L2 的 approx_pos 就是真实格且不掷骰：%+v", l2)
	}

	l2u := seedIntel(e, protocol.SideBlue, protocol.IntelL2, protocol.IntelSourceUAVLoss, "r-s", red.Pos)
	if l2u.ExpiresTurn != turn+Indication.UavLossTTL {
		t.Errorf("uav_loss 的 L2 有效期应为 %d，实际 %d", turn+Indication.UavLossTTL, l2u.ExpiresTurn)
	}

	// —— 四行回执表，顺序照表 ——
	if chk := checkIndication(e, protocol.SideBlue,
		protocol.Order{Indication: indication(protocol.IntelL2, l2.ID)}, turn); !chk.OK || chk.Intel != l2 {
		t.Errorf("合法引用应通过：%+v", chk)
	}
	if chk := checkIndication(e, protocol.SideBlue, protocol.Order{}, turn); chk.Reason != protocol.RejectNoIndication {
		t.Errorf("缺 indication 应 NO_INDICATION，实际 %q", chk.Reason)
	}
	if chk := checkIndication(e, protocol.SideBlue,
		protocol.Order{Indication: indication(protocol.IntelL2, "i-999")}, turn); chk.Reason != protocol.RejectNoIndication {
		t.Errorf("intel_id 不存在应 NO_INDICATION，实际 %q", chk.Reason)
	}
	if chk := checkIndication(e, protocol.SideBlue,
		protocol.Order{Indication: indication(protocol.IntelL2, l2.ID)}, l2.ExpiresTurn+1); chk.Reason != protocol.RejectIntelExpired {
		t.Errorf("过期应 INTEL_EXPIRED，实际 %q", chk.Reason)
	}
	if chk := checkIndication(e, protocol.SideBlue,
		protocol.Order{Indication: indication(protocol.IntelL1, l2.ID)}, turn); chk.Reason != protocol.RejectIntelMismatch {
		t.Errorf("级别不符应 INTEL_MISMATCH，实际 %q", chk.Reason)
	}

	// L2 目标一动，标定立即失效
	e.ByID["r-s"].Pos = protocol.Pos{11, 10}
	if chk := checkIndication(e, protocol.SideBlue,
		protocol.Order{Indication: indication(protocol.IntelL2, l2.ID)}, turn); chk.Reason != protocol.RejectIntelStale {
		t.Errorf("L2 目标移动应 INTEL_STALE，实际 %q", chk.Reason)
	}

	// —— 过期清理 ——
	pruneIntel(e, turn+Indication.L1TTL)
	if len(e.Intel[protocol.SideBlue]) != 3 {
		t.Errorf("T+1 时三条都还该在，实际 %d", len(e.Intel[protocol.SideBlue]))
	}
	pruneIntel(e, turn+Indication.L2TTL)
	if len(e.Intel[protocol.SideBlue]) != 1 || e.Intel[protocol.SideBlue][0].ID != l2.ID {
		t.Errorf("T+2 时只剩 L2 那条，实际 %+v", e.Intel[protocol.SideBlue])
	}
}

// R-1.4.7 禁盲打：远程打击必须带 indication，瞄准点只能取情报的 approx_pos。
func TestIndirectRequiresIndication(t *testing.T) {
	m := flatMap(30, 30)
	arty := artyUnit("b-arty", protocol.SideBlue, protocol.Pos{5, 5})
	red := squadUnit("r-s", protocol.SideRed, protocol.Pos{5, 20}, 6)
	e := engineWith(m, []*Unit{arty}, []*Unit{red}, 7)
	rounds := 4

	// ① 不带 indication → 整帧结构错误
	sub := e.SubmitOrders(protocol.SideBlue, &protocol.Orders{Orders: []protocol.Order{{
		ID: "a", Unit: "b-arty", Type: protocol.OrderIndirectFire, Rounds: &rounds,
	}}})
	if len(sub.Errors) == 0 {
		t.Fatal("不带 indication 的间瞄应整帧退回")
	}
	if !hasErrorCode(sub.Errors, protocol.ErrMissing) {
		t.Errorf("应报 MISSING（缺 indication），实际 %v", sub.Errors)
	}

	// ② 仍然发 target_pos → SCHEMA
	sub = e.SubmitOrders(protocol.SideBlue, &protocol.Orders{Orders: []protocol.Order{{
		ID: "b", Unit: "b-arty", Type: protocol.OrderIndirectFire, Rounds: &rounds,
		TargetPos:  json.RawMessage(`[5,20]`),
		Indication: indication(protocol.IntelL2, "i-1"),
	}}})
	if !hasErrorCode(sub.Errors, protocol.ErrSchema) {
		t.Errorf("v2 已移除 target_pos，应报 SCHEMA，实际 %v", sub.Errors)
	}

	// ③ 结构合法但 intel_id 不存在 → 引擎回执 NO_INDICATION
	sub = e.SubmitOrders(protocol.SideBlue, &protocol.Orders{Orders: []protocol.Order{{
		ID: "c", Unit: "b-arty", Type: protocol.OrderIndirectFire, Rounds: &rounds,
		Indication: indication(protocol.IntelL2, "i-999"),
	}}})
	if sub.Accepted != 0 || !hasRejection(sub.Rejected, protocol.RejectNoIndication) {
		t.Errorf("未知 intel_id 应回执 NO_INDICATION，实际 %+v", sub)
	}

	// ④ 烟幕是禁盲打的唯一例外：结构校验放行，但解析不到情报仍在相位里回执
	sub = e.SubmitOrders(protocol.SideBlue, &protocol.Orders{Orders: []protocol.Order{{
		ID: "d", Unit: "b-arty", Type: protocol.OrderIndirectFire,
		Ammo: protocol.AmmoSmoke, Rounds: &rounds,
	}}})
	if sub.Accepted != 1 {
		t.Fatalf("烟幕不带 indication 应能进队列，实际 %+v", sub)
	}
	res := e.ResolveTurn()
	if !hasReject(res.Events, protocol.RejectNoIndication) {
		t.Errorf("烟幕解析不到情报应回执 NO_INDICATION，事件：%v", res.Events)
	}
	if got := e.ByID["b-arty"].Ammo["he"]; got != 24 {
		t.Errorf("被拒的间瞄不该扣弹药，剩余应为 24，实际 %d", got)
	}
	if len(e.Missions) != 0 {
		t.Errorf("被拒的间瞄不该留下任务，实际 %d", len(e.Missions))
	}
}

// R-1.4.7（v0.11）：guide 是步兵目视标定，成功即产出 L2 intel。
func TestGuideProducesL2Intel(t *testing.T) {
	guide := func(m *Map, obsPos, tgtPos protocol.Pos, seed uint32) (*Engine, TurnResult) {
		obs := squadUnit("b-s", protocol.SideBlue, obsPos, 6)
		tgt := squadUnit("r-s", protocol.SideRed, tgtPos, 6)
		e := engineWith(m, []*Unit{obs}, []*Unit{tgt}, seed)
		RefreshSight(e)
		sub := e.SubmitOrders(protocol.SideBlue, &protocol.Orders{Orders: []protocol.Order{{
			ID: "g1", Unit: "b-s", Type: protocol.OrderGuide, Target: "r-s",
		}}})
		if sub.Accepted != 1 {
			t.Fatalf("guide 应被接受，实际 %+v", sub)
		}
		return e, e.ResolveTurn()
	}

	// ① 开阔地 2 格：可标定
	e, res := guide(flatMap(20, 20), protocol.Pos{5, 5}, protocol.Pos{5, 7}, 13)
	if hasReject(res.Events, protocol.RejectL2Blocked) {
		t.Fatalf("开阔地 2 格应可标定，事件：%v", res.Events)
	}
	list := e.Intel[protocol.SideBlue]
	if len(list) != 1 {
		t.Fatalf("应产出 1 条 intel，实际 %d", len(list))
	}
	it := list[0]
	if it.Level != protocol.IntelL2 || it.Source != protocol.IntelSourceInfDesignate || it.TargetID != "r-s" {
		t.Errorf("intel 字段不对：%+v", it)
	}
	if !it.ApproxPos.Equal(protocol.Pos{5, 7}) || !it.TruePos.Equal(protocol.Pos{5, 7}) {
		t.Errorf("L2 的 approx_pos 应等于目标真实格：%+v", it)
	}

	// ② 目标在建筑群里且距离 > 1：L2_BLOCKED
	m2 := flatMap(20, 20)
	m2.Terrain[7][5] = "U" // row=7, col=5
	_, res = guide(m2, protocol.Pos{5, 5}, protocol.Pos{5, 7}, 17)
	if !hasReject(res.Events, protocol.RejectL2Blocked) {
		t.Errorf("目标在 U 格且距离 > 1 应 L2_BLOCKED，事件：%v", res.Events)
	}

	// ③ 贴身 1 格豁免：仍可标定
	m3 := flatMap(20, 20)
	m3.Terrain[6][5] = "U"
	e3, res3 := guide(m3, protocol.Pos{5, 5}, protocol.Pos{5, 6}, 19)
	if hasReject(res3.Events, protocol.RejectL2Blocked) {
		t.Errorf("贴身 1 格应豁免遮蔽，事件：%v", res3.Events)
	}
	if len(e3.Intel[protocol.SideBlue]) != 1 {
		t.Errorf("贴身标定应产出 1 条 intel，实际 %d", len(e3.Intel[protocol.SideBlue]))
	}
}

// R-2.9：无人机放飞、续航倒计时、返航后操作组整备。
func TestUavLaunchLoiterAndRefit(t *testing.T) {
	const model = "uav-m1"
	m := flatMap(20, 20)
	op := operatorUnit("b-op", protocol.SideBlue, protocol.Pos{5, 5}, model)
	hq := hqUnit("b-hq", protocol.SideBlue, protocol.Pos{5, 6})
	e := NewEngine(m, []*Unit{op, hq}, nil, 23, EngineConfig{
		UavStock: map[string]map[string]int{protocol.SideBlue: {model: 1}},
	})

	launch := func(id string) SubmitResult {
		return e.SubmitOrders(protocol.SideBlue, &protocol.Orders{Orders: []protocol.Order{{
			ID: id, Unit: "b-op", Type: protocol.OrderLaunchUAV, Model: model,
		}}})
	}

	if sub := launch("l1"); sub.Accepted != 1 {
		t.Fatalf("首次放飞应被接受，实际 %+v", sub)
	}
	e.ResolveTurn()

	uav, ok := e.ByID["b-op-u1"]
	if !ok {
		t.Fatal("应产生无人机 b-op-u1")
	}
	if !uav.IsUav || uav.Operator != "b-op" {
		t.Errorf("无人机字段不对：IsUav=%v Operator=%q", uav.IsUav, uav.Operator)
	}
	if uav.EnduranceLeft == nil || *uav.EnduranceLeft != UAV.EnduranceMedium {
		t.Errorf("目录缺型号时按中型算，续航应为 %d，实际 %v", UAV.EnduranceMedium, uav.EnduranceLeft)
	}
	if e.UavStock[protocol.SideBlue][model] != 1 {
		t.Error("放飞不该扣库存（只有损失才扣）")
	}

	// 已有在空无人机 → UAV_BUSY
	if sub := launch("l2"); sub.Accepted != 0 || !hasRejection(sub.Rejected, protocol.RejectUAVBusy) {
		t.Errorf("已有在空无人机应回执 UAV_BUSY，实际 %+v", sub)
	}

	// 续航逐回合递减，归零自动返航
	returned := false
	for i := 0; i < UAV.EnduranceMedium; i++ {
		res := step(e, nil, nil)
		for _, ev := range res.Events {
			if ev["type"] == "uav_return" {
				returned = true
			}
		}
	}
	if !returned {
		t.Fatal("续航耗尽应有 uav_return 事件")
	}
	if !e.ByID["b-op-u1"].Destroyed {
		t.Error("续航耗尽的无人机应标记为已毁")
	}
	if got := e.ByID["b-op"].Refit; got != UAV.RefitTurns {
		t.Fatalf("返航后操作组应进入整备 %d 回合，实际 %d", UAV.RefitTurns, got)
	}

	// 整备中不能再放飞
	if sub := launch("l3"); sub.Accepted != 0 || !hasRejection(sub.Rejected, protocol.RejectUAVBusy) {
		t.Errorf("整备中应回执 UAV_BUSY，实际 %+v", sub)
	}
	step(e, nil, nil)
	if got := e.ByID["b-op"].Refit; got != 0 {
		t.Fatalf("整备应已结束，实际剩 %d", got)
	}

	// 整备结束后可以再放飞一架
	if sub := launch("l4"); sub.Accepted != 1 {
		t.Fatalf("整备结束后应能再放飞，实际 %+v", sub)
	}
	e.ResolveTurn()
	if _, ok := e.ByID["b-op-u2"]; !ok {
		t.Error("第二次放飞应产生 b-op-u2")
	}
}

// R-4.5：每方每回合 1 架次；单机冷却 3 回合（用当回合 + 之后 3 回合）。
func TestAirStrikeSortieCooldown(t *testing.T) {
	m := flatMap(30, 30)
	hq := hqUnit("b-hq", protocol.SideBlue, protocol.Pos{5, 5})
	tgt := squadUnit("r-s", protocol.SideRed, protocol.Pos{20, 20}, 6)
	e := NewEngine(m, []*Unit{hq}, []*Unit{tgt}, 29, EngineConfig{
		AirControl: protocol.SideBlue, // 蓝方掌制空：出击免检定
		AirBlue:    AirConfig{Fighters: 1, Acm: Air.DefaultAcm},
	})

	strike := func(id string) SubmitResult {
		// L2 只有 2 回合有效期，每回合补一条
		it := seedIntel(e, protocol.SideBlue, protocol.IntelL2, protocol.IntelSourceInfDesignate, "r-s", tgt.Pos)
		return e.SubmitOrders(protocol.SideBlue, &protocol.Orders{Orders: []protocol.Order{{
			ID: id, Unit: "b-hq", Type: protocol.OrderAirStrike,
			Indication: indication(protocol.IntelL2, it.ID),
		}}})
	}

	// 第 1 回合：同帧两条，第二条 NO_SORTIE
	it := seedIntel(e, protocol.SideBlue, protocol.IntelL2, protocol.IntelSourceInfDesignate, "r-s", tgt.Pos)
	ind := indication(protocol.IntelL2, it.ID)
	sub := e.SubmitOrders(protocol.SideBlue, &protocol.Orders{Orders: []protocol.Order{
		{ID: "a1", Unit: "b-hq", Type: protocol.OrderAirStrike, Indication: ind},
		{ID: "a2", Unit: "b-hq", Type: protocol.OrderAirStrike, Indication: ind},
	}})
	if sub.Accepted != 1 || !hasRejection(sub.Rejected, protocol.RejectNoSortie) {
		t.Fatalf("同帧第二条空袭应 NO_SORTIE，实际 %+v", sub)
	}
	e.ResolveTurn()
	if len(e.Missions) != 1 || e.Missions[0].Kind != "air" {
		t.Fatalf("应排队 1 个空袭任务，实际 %+v", e.Missions)
	}
	if e.Air[protocol.SideBlue].Fighters[0].Status != protocol.FighterCooling {
		t.Error("出击的战机应进入冷却")
	}

	// 第 2~4 回合：唯一的战机还在冷却
	for turn := 2; turn <= 4; turn++ {
		sub = strike(fmt.Sprintf("a%d", turn))
		if sub.Accepted != 0 || !hasRejection(sub.Rejected, protocol.RejectAirCooldown) {
			t.Fatalf("第 %d 回合应 AIR_COOLDOWN，实际 %+v", turn, sub)
		}
		e.ResolveTurn()
	}

	// 第 5 回合：冷却完毕
	sub = strike("a5")
	if sub.Accepted != 1 {
		t.Fatalf("第 5 回合冷却完毕应被接受，实际 %+v", sub)
	}
}

// R-4.8：拔雷达不要求指示；累计满 4 架次必摧毁。
func TestRadarStrikeGuarantee(t *testing.T) {
	oldMiss := Air.DestroyBands.Miss
	Air.DestroyBands.Miss = 100 // 摧毁检定必 miss，把随机隔离掉，只验保底
	defer func() { Air.DestroyBands.Miss = oldMiss }()

	m := flatMap(30, 30)
	hq := hqUnit("b-hq", protocol.SideBlue, protocol.Pos{5, 5})
	e := NewEngine(m, []*Unit{hq}, nil, 31, EngineConfig{
		AirControl: protocol.SideBlue,
		AirBlue:    AirConfig{Fighters: 4, Acm: Air.DefaultAcm},
		Radars:     []RadarConfig{{ID: "CBR-R1", Side: protocol.SideRed, Name: "红方反炮兵雷达"}},
	})
	radar := findRadar(e, "CBR-R1")
	if radar == nil || radar.Status != protocol.RadarIntact {
		t.Fatalf("开局雷达应完好：%+v", radar)
	}

	// 任务 T 下达、T+1 落地：4 次提交 + 4 次结算后只有前 3 架次落地
	for i := 1; i <= 4; i++ {
		sub := e.SubmitOrders(protocol.SideBlue, &protocol.Orders{Orders: []protocol.Order{{
			ID: fmt.Sprintf("r%d", i), Unit: "b-hq", Type: protocol.OrderStrikeRadar, RadarID: "CBR-R1",
		}}})
		if sub.Accepted != 1 {
			t.Fatalf("第 %d 架次应被接受，实际 %+v", i, sub)
		}
		e.ResolveTurn()
	}
	if radar.Sorties != 3 || radar.Status != protocol.RadarIntact {
		t.Fatalf("前 3 架次落地后应仍完好：sorties=%d status=%s", radar.Sorties, radar.Status)
	}

	// 第 4 架次落地 → 累计满 4 → 保底摧毁
	e.ResolveTurn()

	if radar.Sorties != Radar.GuaranteeSorties {
		t.Errorf("累计架次应为 %d，实际 %d", Radar.GuaranteeSorties, radar.Sorties)
	}
	if radar.Status != protocol.RadarDestroyed {
		t.Fatalf("满 %d 架次应保底摧毁，实际 %s", Radar.GuaranteeSorties, radar.Status)
	}

	// 已毁雷达再打 → RADAR_GONE
	sub := e.SubmitOrders(protocol.SideBlue, &protocol.Orders{Orders: []protocol.Order{{
		ID: "r5", Unit: "b-hq", Type: protocol.OrderStrikeRadar, RadarID: "CBR-R1",
	}}})
	if sub.Accepted != 0 || !hasRejection(sub.Rejected, protocol.RejectRadarGone) {
		t.Errorf("已毁雷达应回执 RADAR_GONE，实际 %+v", sub)
	}
}

// R-4.5：对空裁决**敌方优先**。己方无人机通常在本阵地上空放飞、离己方防空更近，
// 若按距离挑会先把自己的无人机裁决掉，占掉「每架无人机每回合最多被裁决 1 次」的名额，
// 敌方无人机反而当回合免疫——友伤就从代价变成了护盾。
func TestAirDefensePrefersEnemy(t *testing.T) {
	m := flatMap(30, 30)
	sam := 500
	ad := tankUnit("b-ad", protocol.SideBlue, protocol.Pos{10, 10})
	ad.Weapons = []Weapon{{ID: "w_sam", Kind: "sam", RangeM: 6000, PenMM: &sam, Count: 1}}
	op := operatorUnit("b-op", protocol.SideBlue, protocol.Pos{2, 2}, "uav-m1")
	rop := operatorUnit("r-op", protocol.SideRed, protocol.Pos{28, 28}, "uav-m1")
	end := 6
	mkUav := func(id, side string, pos protocol.Pos, operator string) *Unit {
		return &Unit{
			ID: id, Side: side, Kind: "uav-m1", Pos: pos, Class: "recon",
			IsUav: true, Operator: operator, Weapons: []Weapon{}, Ammo: map[string]int{},
			EnduranceLeft: &end,
		}
	}
	// 己方无人机 1 格，敌方无人机 3 格——都在 6 格覆盖半径内
	own := mkUav("b-op-u1", protocol.SideBlue, protocol.Pos{10, 11}, "b-op")
	foe := mkUav("r-op-u1", protocol.SideRed, protocol.Pos{10, 13}, "r-op")

	e := NewEngine(m, []*Unit{ad, op, own}, []*Unit{rop, foe}, 5, EngineConfig{
		UavStock: map[string]map[string]int{
			protocol.SideBlue: {"uav-m1": 1}, protocol.SideRed: {"uav-m1": 1},
		},
	})

	shots := resolveAirDefense(e,
		[]*Unit{e.ByID["b-ad"]},
		[]*Unit{e.ByID["b-op-u1"], e.ByID["r-op-u1"]},
		map[string]bool{})
	if len(shots) != 1 {
		t.Fatalf("每单位每回合最多裁决 1 次，实际 %d 次", len(shots))
	}
	if shots[0].Uav != "r-op-u1" {
		t.Errorf("应优先裁决敌方无人机 r-op-u1（3 格），实际 %s（%d 格）", shots[0].Uav, shots[0].Range)
	}

	// 覆盖半径内只有友军无人机 → 仍会误伤（友伤保留为设计的一部分）
	only := resolveAirDefense(e, []*Unit{e.ByID["b-ad"]}, []*Unit{e.ByID["b-op-u1"]}, map[string]bool{})
	if len(only) != 1 || only[0].Uav != "b-op-u1" {
		t.Errorf("无敌方目标时应裁决友军无人机，实际 %+v", only)
	}
}

// R-4.5：**友军裁决不占名额**。己方防空打过一架己方无人机之后，敌方防空照样能裁决它——
// 否则己方防空仍能靠抢先开火把它"护"下来（友伤从代价变成护盾）。
func TestFriendlyAdjudicationTakesNoSlot(t *testing.T) {
	m := flatMap(30, 30)
	sam := 500
	mkAD := func(id, side string, pos protocol.Pos) *Unit {
		u := tankUnit(id, side, pos)
		u.Weapons = []Weapon{{ID: "w_sam", Kind: "sam", RangeM: 6000, PenMM: &sam, Count: 1}}
		return u
	}
	end := 6
	mkUav := func(id, side string, pos protocol.Pos, operator string) *Unit {
		return &Unit{
			ID: id, Side: side, Kind: "uav-m1", Pos: pos, Class: "recon",
			IsUav: true, Operator: operator, Weapons: []Weapon{}, Ammo: map[string]int{},
			EnduranceLeft: &end,
		}
	}
	bad := mkAD("b-ad", protocol.SideBlue, protocol.Pos{10, 10})
	rad := mkAD("r-ad", protocol.SideRed, protocol.Pos{10, 12})
	bop := operatorUnit("b-op", protocol.SideBlue, protocol.Pos{2, 2}, "uav-m1")
	rop := operatorUnit("r-op", protocol.SideRed, protocol.Pos{28, 28}, "uav-m1")
	// 蓝方无人机在两台防空射程内；红方无人机在很远的地方（谁都不打它）
	buav := mkUav("b-op-u1", protocol.SideBlue, protocol.Pos{10, 11}, "b-op")
	ruav := mkUav("r-op-u1", protocol.SideRed, protocol.Pos{25, 25}, "r-op")

	e := NewEngine(m, []*Unit{bad, bop, buav}, []*Unit{rad, rop, ruav}, 5, EngineConfig{
		UavStock: map[string]map[string]int{
			protocol.SideBlue: {"uav-m1": 1}, protocol.SideRed: {"uav-m1": 1},
		},
	})

	adjudicated := map[string]bool{}
	shots := resolveAirDefense(e,
		[]*Unit{e.ByID["b-ad"], e.ByID["r-ad"]},
		[]*Unit{e.ByID["b-op-u1"], e.ByID["r-op-u1"]},
		adjudicated)

	byShooter := map[string]string{}
	for _, s := range shots {
		byShooter[s.Shooter] = s.Uav
	}
	// 蓝方防空范围内无敌方无人机 → 打己方无人机
	if byShooter["b-ad"] != "b-op-u1" {
		t.Fatalf("蓝方防空应裁决己方无人机 b-op-u1，实际 %q", byShooter["b-ad"])
	}
	// 关键：红方防空仍能裁决这架已被友军打过的无人机
	if byShooter["r-ad"] != "b-op-u1" {
		t.Errorf("友军裁决不该占名额：红方防空应仍能裁决 b-op-u1，实际 %q", byShooter["r-ad"])
	}
	if !adjudicated["b-op-u1"] {
		t.Error("敌方裁决应写入 adjudicated 名额")
	}
	if adjudicated["r-op-u1"] {
		t.Error("没被裁决的无人机不该出现在 adjudicated")
	}

	// 友军之间仍去重：两台蓝方防空不会围着同一架己方无人机打
	e2 := NewEngine(m,
		[]*Unit{mkAD("b-ad1", protocol.SideBlue, protocol.Pos{10, 10}),
			mkAD("b-ad2", protocol.SideBlue, protocol.Pos{10, 12}),
			bop, mkUav("b-op-u1", protocol.SideBlue, protocol.Pos{10, 11}, "b-op")},
		nil, 5, EngineConfig{UavStock: map[string]map[string]int{protocol.SideBlue: {"uav-m1": 1}}})
	twice := resolveAirDefense(e2,
		[]*Unit{e2.ByID["b-ad1"], e2.ByID["b-ad2"]},
		[]*Unit{e2.ByID["b-op-u1"]}, map[string]bool{})
	if len(twice) != 1 {
		t.Errorf("友军之间应去重，两台防空只该打 1 次，实际 %d 次", len(twice))
	}
}

// R-2.9：开机干扰机对敌方形成半径 EW.JamRadius 的禁飞区；每回合只能切一次。
func TestEwNoFlyZone(t *testing.T) {
	m := flatMap(30, 30)
	jam := ewUnit("r-jam", protocol.SideRed, protocol.EWRoleJammer, protocol.Pos{15, 15})
	blue := squadUnit("b-s", protocol.SideBlue, protocol.Pos{5, 5}, 6)
	e := engineWith(m, []*Unit{blue}, []*Unit{jam}, 37)

	// 关机时没有禁飞区
	if inEnemyZone(e, protocol.SideBlue, jam.Pos) {
		t.Fatal("关机时不该有禁飞区")
	}

	on := boolp(true)
	sub := e.SubmitOrders(protocol.SideRed, &protocol.Orders{Orders: []protocol.Order{
		{ID: "e1", Unit: "r-jam", Type: protocol.OrderEWToggle, On: on},
		{ID: "e2", Unit: "r-jam", Type: protocol.OrderEWToggle, On: on},
	}})
	if sub.Accepted != 1 || !hasRejection(sub.Rejected, protocol.RejectEWBusy) {
		t.Fatalf("同帧第二条切换应 EW_BUSY，实际 %+v", sub)
	}
	e.ResolveTurn()

	j := e.ByID["r-jam"]
	if j.EW == nil || !j.EW.On {
		t.Fatalf("干扰机应已开机：%+v", j.EW)
	}
	if j.EWToggledThisTurn {
		t.Error("回合末应清掉 EWToggledThisTurn")
	}

	// 禁飞区 = 距离 ≤ EW.JamRadius 的所有格
	for r := 0; r < m.Grid.Rows; r++ {
		for c := 0; c < m.Grid.Cols; c++ {
			p := protocol.Pos{c, r}
			want := protocol.Distance(j.Pos, p) <= EW.JamRadius
			if got := inEnemyZone(e, protocol.SideBlue, p); got != want {
				t.Fatalf("格 %v 距离 %d：inEnemyZone=%v，期望 %v",
					p, protocol.Distance(j.Pos, p), got, want)
			}
		}
	}

	// 非电战单位下 ew_toggle：静默丢弃，不编造回执码
	sub = e.SubmitOrders(protocol.SideBlue, &protocol.Orders{Orders: []protocol.Order{
		{ID: "e3", Unit: "b-s", Type: protocol.OrderEWToggle, On: on},
	}})
	if sub.Accepted != 0 || len(sub.Rejected) != 0 {
		t.Errorf("非电战单位的 ew_toggle 应静默丢弃，实际 %+v", sub)
	}
}

// R-7.4：终局总分按 控点 / 体系 / 保存 / 情报 / 减分 五项合成。
func TestScoreSideComponents(t *testing.T) {
	m := flatMap(30, 30, MapObjective{ID: "O1", Pos: protocol.Pos{15, 15}, Kind: protocol.ObjectiveCore})
	blue := squadUnit("b-s", protocol.SideBlue, protocol.Pos{15, 16}, 6)
	arty := artyUnit("b-arty", protocol.SideBlue, protocol.Pos{5, 5})
	red := squadUnit("r-s", protocol.SideRed, protocol.Pos{25, 25}, 6)
	e := NewEngine(m, []*Unit{blue, arty}, []*Unit{red}, 41, EngineConfig{
		AirBlue:  AirConfig{Fighters: 3, Acm: Air.DefaultAcm},
		AirRed:   AirConfig{Fighters: 1, Acm: Air.DefaultAcm},
		Radars:   []RadarConfig{{ID: "CBR-R1", Side: protocol.SideRed}},
		UavStock: map[string]map[string]int{protocol.SideBlue: {"uav-m1": 4}},
	})

	updateObjectives(e) // 蓝方独占核心目标点
	findRadar(e, "CBR-R1").Status = protocol.RadarDestroyed
	e.Stats.SurveillanceAwards[protocol.SideBlue] = 1
	e.Stats.DesignatedStrikes[protocol.SideBlue] = 1
	e.Stats.Losses[protocol.SideBlue].Infantry = 2

	s := ScoreSide(e, protocol.SideBlue)

	if s.Objective[protocol.ObjectiveCore] != 1 || s.ObjectiveScore != Scoring.Objective["core"] {
		t.Errorf("控点分不对：%v → %g", s.Objective, s.ObjectiveScore)
	}
	if s.System["radar"] != 1 || s.SystemScore != Scoring.System["radar"] {
		t.Errorf("体系分不对：%v → %g", s.System, s.SystemScore)
	}
	wantPreserve := 3*Scoring.Preserve["fighter"] + 1*Scoring.Preserve["battery"] + 2*Scoring.Preserve["uavPair"]
	if s.PreserveScore != wantPreserve {
		t.Errorf("保存分应为 %g，实际 %g（%v）", wantPreserve, s.PreserveScore, s.Preserve)
	}
	wantIntel := Scoring.Intel["surveillance"] + Scoring.Intel["designatedStrike"]
	if s.IntelScore != wantIntel {
		t.Errorf("情报分应为 %g，实际 %g（%v）", wantIntel, s.IntelScore, s.Intel)
	}
	wantPenalty := 2 * Scoring.Penalty["infantry"]
	if s.PenaltyScore != wantPenalty {
		t.Errorf("减分应为 %g，实际 %g（%v）", wantPenalty, s.PenaltyScore, s.Penalty)
	}
	want := s.ObjectiveScore + s.SystemScore + s.PreserveScore + s.IntelScore + s.PenaltyScore
	if s.Total != want {
		t.Errorf("总分应为五项之和 %g，实际 %g", want, s.Total)
	}
}

// R-7.5：力竭——敌方战机池、无人机库存、炮组**全部**低于初始值的 1/3。
func TestCheckC2(t *testing.T) {
	m := flatMap(30, 30)
	e := NewEngine(m, nil, []*Unit{
		artyUnit("r-a1", protocol.SideRed, protocol.Pos{10, 10}),
		artyUnit("r-a2", protocol.SideRed, protocol.Pos{11, 10}),
		artyUnit("r-a3", protocol.SideRed, protocol.Pos{12, 10}),
	}, 43, EngineConfig{
		AirRed:   AirConfig{Fighters: 3, Acm: Air.DefaultAcm},
		UavStock: map[string]map[string]int{protocol.SideRed: {"uav-m1": 3}},
	})

	if CheckC2(e, protocol.SideBlue) {
		t.Fatal("开局不该满足 C2")
	}
	if CheckC2(e, protocol.SideRed) {
		t.Fatal("蓝方三项初始为 0，不该满足 C2（start > 0 才算）")
	}

	// 只打掉 1/3 的炮组：仍不满足（要求严格低于 1/3）
	e.ByID["r-a1"].Destroyed = true
	if CheckC2(e, protocol.SideBlue) {
		t.Fatal("只损失 1/3 炮组不该满足 C2")
	}

	for _, u := range e.Units {
		u.Destroyed = true
	}
	for _, f := range e.Air[protocol.SideRed].Fighters {
		f.Status = protocol.FighterLost
		f.CooldownLeft = 0
	}
	e.UavStock[protocol.SideRed]["uav-m1"] = 0

	if !CheckC2(e, protocol.SideBlue) {
		t.Fatal("战机 / 库存 / 炮组三项全归零应满足 C2")
	}
}

// R-7.2 / R-7.3 / R-7.5 / R-7.6：终局判定的四步顺序。
func TestAdjudicateOrder(t *testing.T) {
	m := flatMap(20, 20)

	// ① 即时触发胜利优先，不再算总分
	e1 := engineWith(m,
		[]*Unit{squadUnit("b-s", protocol.SideBlue, protocol.Pos{5, 5}, 6)},
		[]*Unit{squadUnit("r-s", protocol.SideRed, protocol.Pos{15, 15}, 6)}, 47)
	e1.Finished = true
	e1.Winner = protocol.SideBlue
	e1.Verdict = "V5"
	v := Adjudicate(e1)
	if v.Winner != protocol.SideBlue || v.Verdict != "V5" || v.Grade.Label != "全歼" {
		t.Errorf("即时胜利应优先：%+v", v)
	}

	// ② 妥协胜利 C1：敌方炮兵算子损失 ≥ 2/3
	e2 := engineWith(m, nil, []*Unit{
		artyUnit("r-a1", protocol.SideRed, protocol.Pos{10, 10}),
		artyUnit("r-a2", protocol.SideRed, protocol.Pos{11, 10}),
		artyUnit("r-a3", protocol.SideRed, protocol.Pos{12, 10}),
	}, 53)
	e2.ByID["r-a1"].Destroyed = true
	e2.ByID["r-a2"].Destroyed = true
	v = Adjudicate(e2)
	if v.Winner != protocol.SideBlue || v.Verdict != "C1" || v.Grade.Label != "战术威慑胜利" {
		t.Errorf("炮兵损失 2/3 应判 C1：%+v", v)
	}

	// ③ C3 僵持：双方控点分差 < 10 → 平局
	e3 := engineWith(m,
		[]*Unit{squadUnit("b-s", protocol.SideBlue, protocol.Pos{5, 5}, 6)},
		[]*Unit{squadUnit("r-s", protocol.SideRed, protocol.Pos{15, 15}, 6)}, 59)
	v = Adjudicate(e3)
	if v.Winner != "draw" || v.Verdict != "C3" {
		t.Errorf("无控点应判 C3 平局：%+v", v)
	}

	// ④ 控点分差 ≥ 10 → 走总分，分差决定等级
	m4 := flatMap(20, 20, MapObjective{ID: "O1", Pos: protocol.Pos{10, 10}, Kind: protocol.ObjectiveCore})
	e4 := engineWith(m4,
		[]*Unit{squadUnit("b-s", protocol.SideBlue, protocol.Pos{10, 11}, 6)},
		[]*Unit{squadUnit("r-s", protocol.SideRed, protocol.Pos{18, 18}, 6)}, 61)
	updateObjectives(e4)
	v = Adjudicate(e4)
	if v.Verdict != "score" || v.Winner != protocol.SideBlue {
		t.Fatalf("独占核心目标应走总分判蓝方胜：%+v", v)
	}
	if v.Grade.Code != "tactical" {
		t.Errorf("分差 %g 应为战术胜利，实际 %s", v.Totals.Blue-v.Totals.Red, v.Grade.Code)
	}
}

// R-3.5.3 惯性：已生效的命令在下一帧 State 里以 units[].active 下发。
func TestActiveOrderInView(t *testing.T) {
	m := flatMap(20, 20)
	e := engineWith(m, []*Unit{squadUnit("b-s", protocol.SideBlue, protocol.Pos{5, 5}, 6)}, nil, 11)

	if v := e.ViewFor(protocol.SideBlue); v.Units[0].Active != nil {
		t.Fatalf("没执行过命令时不该有 active，实际 %+v", v.Units[0].Active)
	}

	e.SubmitOrders(protocol.SideBlue, &protocol.Orders{Orders: []protocol.Order{{
		ID: "o-1", Unit: "b-s", Type: protocol.OrderMove,
		Path: []protocol.Pos{{5, 5}, {6, 5}, {7, 5}},
	}}})

	var v *protocol.State
	for i := 0; i < 4; i++ {
		e.ResolveTurn()
		v = e.ViewFor(protocol.SideBlue)
		if v.Units[0].Active != nil {
			break
		}
	}
	act := v.Units[0].Active
	if act == nil {
		t.Fatal("命令生效后应下发 active")
	}
	if act.Type != protocol.OrderMove || act.OrderID != "o-1" {
		t.Errorf("active 应为 move/o-1，实际 %s/%s", act.Type, act.OrderID)
	}
	if act.StepsLeft != len(e.ByID["b-s"].MoveQueue) {
		t.Errorf("steps_left 应等于剩余路径格数，实际 %d", act.StepsLeft)
	}
	if r := protocol.ValidateState(v, e.Map.Grid); !r.OK {
		t.Errorf("带 active 的 State 应过协议校验：%v", r.Errors)
	}

	e.SubmitOrders(protocol.SideBlue, &protocol.Orders{Orders: []protocol.Order{{
		ID: "o-2", Unit: "b-s", Type: protocol.OrderOverwatch, Sector: []float64{0, 120},
	}}})
	for i := 0; i < 4; i++ {
		e.ResolveTurn()
		v = e.ViewFor(protocol.SideBlue)
		if v.Units[0].Active != nil && v.Units[0].Active.Type == protocol.OrderOverwatch {
			break
		}
	}
	act = v.Units[0].Active
	if act == nil || act.Type != protocol.OrderOverwatch {
		t.Fatalf("非移动命令同样应下发 active，实际 %+v", act)
	}
	if act.StepsLeft != 0 {
		t.Errorf("非移动命令没有剩余路径，steps_left 应为 0，实际 %d", act.StepsLeft)
	}
}
