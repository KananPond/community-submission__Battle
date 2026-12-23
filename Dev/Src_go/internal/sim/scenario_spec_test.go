package sim_test

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"firefight/internal/bots"
	"firefight/internal/protocol"
	"firefight/internal/replay"
	"firefight/internal/sim"
)

func zonePassableCells(m *sim.Map, side string) []protocol.Pos {
	poly := m.Scenario.InitialZones[side].Polygon
	out := []protocol.Pos{}
	for c := 0; c < m.Grid.Cols; c++ {
		for r := 0; r < m.Grid.Rows; r++ {
			if sim.PointInZone(c, r, poly) &&
				!math.IsInf(m.MoveCost(protocol.Pos{c, r}, sim.MoveOpts{Foot: true}), 1) {
				out = append(out, protocol.Pos{c, r})
			}
		}
	}
	return out
}

func TestAll20MapsHaveValidColdWarScenarios(t *testing.T) {
	dir := sim.DefaultMapsDir()
	maps, err := sim.ListMaps(dir)
	if err != nil || len(maps) != 20 {
		t.Fatalf("地图列表数量异常：%d %v", len(maps), err)
	}
	seenMode := map[string]int{}
	for _, info := range maps {
		m, err := sim.LoadMap(dir, info.ID)
		if err != nil {
			t.Fatalf("加载 %s：%v", info.ID, err)
		}
		if m.Scenario == nil {
			t.Fatalf("%s 缺少 scenario 推演想定", m.ID)
		}
		scen := m.Scenario
		switch scen.Mode {
		case sim.ModeContested, sim.ModeAttackDefense, sim.ModeCounterattack, sim.ModeBreakthrough:
		default:
			t.Fatalf("%s 未知剧本类型 %q", m.ID, scen.Mode)
		}
		seenMode[scen.Mode]++
		if scen.Name == "" || scen.ColdWarRef == "" || len(scen.TaskBrief["blue"]) < 10 || len(scen.TaskBrief["red"]) < 10 {
			t.Fatalf("%s 想定简报/冷战参考缺失", m.ID)
		}
		bp := scen.InitialZones[protocol.SideBlue].Polygon
		rp := scen.InitialZones[protocol.SideRed].Polygon
		if len(bp) < 3 || len(rp) < 3 {
			t.Fatalf("%s 初始区域多边形无效", m.ID)
		}

		sc, err := sim.CreateScenario(sim.ScenarioConfig{MapID: m.ID, MapDir: dir, Seed: 7})
		if err != nil {
			t.Fatalf("默认想定装配失败 %s：%v", m.ID, err)
		}
		e := sc.Engine
		// 所有单位初始位置都在本方初始区域内
		blueCount, redCount := 0, 0
		for _, u := range e.Units {
			poly := scen.InitialZones[u.Side].Polygon
			if !sim.PointInZone(u.Pos[0], u.Pos[1], poly) {
				t.Fatalf("%s 单位 %s 落位 [%v] 不在本方初始区域内", m.ID, u.ID, u.Pos)
			}
			if u.Side == protocol.SideBlue {
				blueCount++
			} else {
				redCount++
			}
		}
		if blueCount == 0 || redCount == 0 {
			t.Fatalf("%s 初始部队数量异常 %d/%d", m.ID, blueCount, redCount)
		}
		if scen.Mode == sim.ModeContested {
			if scen.WinCondition.Type == "objective_threshold" {
				t.Fatalf("%s 争夺剧本不应使用 objective_threshold", m.ID)
			}
			for _, o := range e.Objectives {
				if o.Owner != protocol.OwnerNeutral {
					t.Fatalf("%s 争夺剧本目标 %s 初始归属应为 neutral，实为 %s", m.ID, o.ID, o.Owner)
				}
			}
		} else {
			if scen.WinCondition.Type != "objective_threshold" {
				t.Fatalf("%s 非争夺剧本应配置 objective_threshold", m.ID)
			}
			if scen.WinCondition.OffensiveSide != protocol.SideBlue && scen.WinCondition.OffensiveSide != protocol.SideRed {
				t.Fatalf("%s offensive_side 无效", m.ID)
			}
		}
	}
	for _, m := range []string{sim.ModeContested, sim.ModeAttackDefense, sim.ModeCounterattack, sim.ModeBreakthrough} {
		if seenMode[m] < 2 {
			t.Errorf("剧本类型 %s 覆盖图数过少：%d", m, seenMode[m])
		}
	}
}

func TestDeploymentJSONValidationAndApplication(t *testing.T) {
	dir := sim.DefaultMapsDir()
	mapID := "c02-langenschwarz" // 攻守剧本（红攻蓝守）
	base, err := sim.CreateScenario(sim.ScenarioConfig{MapID: mapID, MapDir: dir, Seed: 11})
	if err != nil {
		t.Fatal(err)
	}
	m := base.Map
	cells := zonePassableCells(m, protocol.SideBlue)
	if len(cells) < 50 {
		t.Fatal("蓝方初始区可通行格过少")
	}

	// 造 5 个单位都不同的合法目标点（不重叠以避免默认位置干扰）
	positions := map[string]protocol.Pos{}
	blueUnits := []*sim.Unit{}
	for _, u := range base.Engine.Units {
		if u.Side == protocol.SideBlue {
			blueUnits = append(blueUnits, u)
		}
	}
	idx := 0
	pi := 0
	for _, u := range blueUnits {
		if idx < 5 {
			short := strings.TrimPrefix(u.ID, "b-")
			positions[short] = cells[pi]
			pi += 7
		}
		idx++
	}

	// 通过 JSON 解析测试部署文件解析器
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf(`{"version":1,"map_id":%q,"side":"blue","deployments":{`, mapID))
	first := true
	for k, p := range positions {
		if !first {
			sb.WriteString(",")
		}
		first = false
		fmt.Fprintf(&sb, "%q:[%d,%d]", k, p[0], p[1])
	}
	sb.WriteString(`}}`)
	dep, err := sim.ParseDeploymentJSON([]byte(sb.String()), mapID, "blue")
	if err != nil {
		t.Fatalf("ParseDeploymentJSON 合法文件被拒：%v", err)
	}

	sc, err := sim.CreateScenario(sim.ScenarioConfig{
		MapID: mapID, MapDir: dir, Seed: 11, BlueDeployment: dep,
	})
	if err != nil {
		t.Fatalf("合法部署被引擎拒绝：%v", err)
	}
	foundSpecified := 0
	for _, u := range sc.Engine.Units {
		if u.Side != protocol.SideBlue {
			continue
		}
		if p, ok := positions[strings.TrimPrefix(u.ID, "b-")]; ok {
			if u.Pos != p {
				t.Errorf("单位 %s 部署位置未生效：期望 %v 实得 %v", u.ID, p, u.Pos)
			}
			foundSpecified++
		}
		// 未指定单位也全部在蓝方初始区内
		if !sim.PointInZone(u.Pos[0], u.Pos[1], m.Scenario.InitialZones["blue"].Polygon) {
			t.Errorf("未指定单位 %s 未落在蓝方初始区内：%v", u.ID, u.Pos)
		}
	}
	if foundSpecified != 5 {
		t.Fatalf("期望验证 5 个指定部署单位，实际命中 %d", foundSpecified)
	}

	// 负例 1：部署点落在初始区域外（用敌方初始区质心附近可通行点）
	redCells := zonePassableCells(m, protocol.SideRed)
	outside := redCells[0]
	_, err = sim.CreateScenario(sim.ScenarioConfig{
		MapID: mapID, MapDir: dir, Seed: 11,
		BlueDeployment: sim.Deployment{"any": outside},
	})
	if err == nil {
		t.Errorf("越区部署未被拒绝（测试键名应该也是不存在的）")
	}
	// 用真实存在的单位 ID 测越界
	var realID string
	for _, u := range sc.Engine.Units {
		if u.Side == protocol.SideBlue {
			realID = u.ID
			break
		}
	}
	_, err = sim.CreateScenario(sim.ScenarioConfig{
		MapID: mapID, MapDir: dir, Seed: 11,
		BlueDeployment: sim.Deployment{realID: outside},
	})
	if err == nil || !strings.Contains(err.Error(), "不在初始区域") {
		t.Errorf("区域外部署拒绝信息不符合预期：%v", err)
	}

	// 负例 2：堆叠超限（4 个单位塞同一格）
	stackPos := cells[10]
	overDep := sim.Deployment{}
	n := 0
	for _, u := range sc.Engine.Units {
		if u.Side == protocol.SideBlue && n < 4 {
			overDep[u.ID] = stackPos
			n++
		}
	}
	if _, err := sim.CreateScenario(sim.ScenarioConfig{MapID: mapID, MapDir: dir, BlueDeployment: overDep}); err == nil {
		t.Error("4 个单位同格堆叠未被拒绝")
	}

	// 负例 3：文件绑定其他地图
	if _, err := sim.ParseDeploymentJSON([]byte(`{"map_id":"other-map","deployments":{}}`), mapID, "blue"); err == nil {
		t.Error("跨地图 deployment.json 未被拒绝")
	}
}

func TestAttackDefenseWinConditionAndV4Gate(t *testing.T) {
	dir := sim.DefaultMapsDir()
	sc, err := sim.CreateScenario(sim.ScenarioConfig{MapID: "c02-langenschwarz", MapDir: dir, Seed: 3})
	if err != nil {
		t.Fatal(err)
	}
	e := sc.Engine
	// 初始：蓝守方持有核心与大部分目标，红攻方未达成胜利线 → 蓝胜（SC-DEF）
	v := sim.Adjudicate(e)
	if v.Winner != protocol.SideBlue || v.Verdict != "SC-DEF" {
		t.Fatalf("攻守初始态势应判守方蓝胜（SC-DEF），实得 winner=%s verdict=%s", v.Winner, v.Verdict)
	}

	// 红攻方拿下 4 个非核心目标但核心还在蓝手 → 因 require_core=true 仍守方胜
	nonCore := []*sim.Objective{}
	for _, o := range e.Objectives {
		if o.Kind != protocol.ObjectiveCore {
			nonCore = append(nonCore, o)
		}
	}
	for i := 0; i < 4; i++ {
		nonCore[i].Owner = protocol.SideRed
	}
	if v := sim.Adjudicate(e); v.Winner != protocol.SideBlue {
		t.Fatalf("未拿核心时不应判红攻方胜，实得 %s/%s", v.Winner, v.Verdict)
	}

	// 红攻方拿下核心 + 足够目标数 → SC-ATK 红胜
	for _, o := range e.Objectives {
		if o.Kind == protocol.ObjectiveCore {
			o.Owner = protocol.SideRed
		}
	}
	if v := sim.Adjudicate(e); v.Winner != protocol.SideRed || v.Verdict != "SC-ATK" {
		t.Fatalf("红攻方达成阈值后应判红胜 SC-ATK，实得 winner=%s verdict=%s", v.Winner, v.Verdict)
	}

	// 非争夺剧本不触发 V4 核心独占即时胜利
	e.Stats.CoreHold[protocol.SideBlue] = sim.Scoring.Victory.CoreHoldTurns + 10
	// checkVictory 未导出，通过结算一回合验证（用双方都不动或直接验证 Adjudicate 不走 V4）：
	// 直接把核心还给蓝并调用内部一回合太繁琐；改用非导出测试放在 sim 包内见 scenario_win_internal_test.go
	_ = nonCore
}

func TestDeploymentReplayVerifyRoundTrip(t *testing.T) {
	dir := sim.DefaultMapsDir()
	base, err := sim.CreateScenario(sim.ScenarioConfig{MapID: "c01-burghaun", MapDir: dir, Seed: 42})
	if err != nil {
		t.Fatal(err)
	}
	cells := zonePassableCells(base.Map, protocol.SideBlue)
	dep := sim.Deployment{}
	n := 0
	for _, u := range base.Engine.Units {
		if u.Side == protocol.SideBlue && n < 3 {
			dep[u.ID] = cells[n*11]
			n++
		}
	}
	sc, err := sim.CreateScenario(sim.ScenarioConfig{MapID: "c01-burghaun", MapDir: dir, Seed: 42, BlueDeployment: dep})
	if err != nil {
		t.Fatal(err)
	}
	rec, _, err := replay.RunAndRecord(sc, sim.MatchInput{
		Engine: sc.Engine, Blue: bots.NewSimple(protocol.SideBlue), Red: bots.NewSimple(protocol.SideRed), MaxTurns: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	vres := replay.Verify(rec)
	if !vres.OK {
		t.Fatalf("带自定义部署的回放复核失败：%+v", vres)
	}
}
