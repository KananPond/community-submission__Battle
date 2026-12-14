package sim

import (
	"testing"

	"firefight/internal/protocol"
)

func hasEvent(events []Event, typ string) bool {
	for _, ev := range events {
		if ev["type"] == typ {
			return true
		}
	}
	return false
}

// R-2.9：已在敌方禁飞区内的无人机，下回合移动相位被迫向外挪 1 格。
func TestUavForcedOutNextTurn(t *testing.T) {
	m := flatMap(20, 20)
	jam := ewUnit("r-jam", protocol.SideRed, protocol.EWRoleJammer, protocol.Pos{12, 10})
	op := operatorUnit("b-op", protocol.SideBlue, protocol.Pos{5, 5}, "test_uav")
	uav := &Unit{
		ID: "b-uav", Side: protocol.SideBlue, Kind: "test_uav", Pos: protocol.Pos{10, 10},
		Class: "recon", Country: "blue", Sensor: protocol.SensorAir, SpeedKmh: 200,
		IsUav: true, Operator: "b-op", EnduranceLeft: intp(6),
		Weapons: []Weapon{}, Ammo: map[string]int{},
	}
	e := engineWith(m, []*Unit{op, uav}, []*Unit{jam}, 7)
	e.ByID["r-jam"].EW.On = true

	step(e, nil, nil) // T1：本回合刚被干扰，尚不移动
	if got := e.ByID["b-uav"].Pos; got != (protocol.Pos{10, 10}) {
		t.Fatalf("T1 不应外推，实际 %v", got)
	}

	res := step(e, nil, nil) // T2：被迫向外 1 格
	if got := e.ByID["b-uav"].Pos; got == (protocol.Pos{10, 10}) {
		t.Fatalf("T2 应被迫外移，实际仍在 %v", got)
	}
	if !hasEvent(res.Events, "uav_forced_out") {
		t.Fatalf("T2 缺少 uav_forced_out 事件：%v", res.Events)
	}
	if d := protocol.Distance(e.ByID["b-uav"].Pos, protocol.Pos{12, 10}); d != 3 {
		t.Fatalf("外移后与干扰机距离应为 3，实际 %d", d)
	}
}

// R-9.3：order_id 由选手自由命名，abort 只能撤销本方的任务。
func TestAbortOnlyOwnMissions(t *testing.T) {
	m := flatMap(10, 10)
	blue := artyUnit("b-arty", protocol.SideBlue, protocol.Pos{2, 2})
	red := artyUnit("r-arty", protocol.SideRed, protocol.Pos{8, 8})
	e := engineWith(m, []*Unit{blue}, []*Unit{red}, 3)

	e.Missions = []*Mission{{
		ID: "b-m1", OrderID: "shared-1", Side: protocol.SideBlue,
		Shooter: "b-arty", Kind: "indirect", Rounds: 3,
	}}
	applyAbort(e, e.ByID["r-arty"], protocol.Order{OrderID: "shared-1"})
	if len(e.Missions) != 1 {
		t.Fatalf("敌方任务不应被撤销，剩余 %d", len(e.Missions))
	}

	applyAbort(e, e.ByID["b-arty"], protocol.Order{OrderID: "shared-1"})
	if len(e.Missions) != 0 {
		t.Fatalf("本方任务应被撤销，剩余 %d", len(e.Missions))
	}
	if got := e.ByID["b-arty"].Ammo[protocol.AmmoHE]; got != 27 {
		t.Fatalf("撤销应返还 3 发 HE，实际 %d", got)
	}
}

// R-4.8：只能清除敌方雷达，本方雷达不接受 strike_radar。
func TestStrikeRadarRejectsOwnRadar(t *testing.T) {
	m := flatMap(10, 10)
	hq := hqUnit("b-hq", protocol.SideBlue, protocol.Pos{2, 2})
	e := NewEngine(m, []*Unit{hq}, nil, 5, EngineConfig{
		Radars: []RadarConfig{
			{ID: "CBR-B1", Side: protocol.SideBlue},
			{ID: "CBR-R1", Side: protocol.SideRed},
		},
	})

	ok, reason, _ := precheck(e, protocol.SideBlue, e.ByID["b-hq"], protocol.Order{
		Type: protocol.OrderStrikeRadar, RadarID: "CBR-B1",
	})
	if ok || reason != protocol.RejectRadarGone {
		t.Fatalf("本方雷达应被拒绝（RADAR_GONE），实际 ok=%v reason=%q", ok, reason)
	}

	ok, reason, _ = precheck(e, protocol.SideBlue, e.ByID["b-hq"], protocol.Order{
		Type: protocol.OrderStrikeRadar, RadarID: "CBR-R1",
	})
	if !ok {
		t.Fatalf("敌方雷达应放行，实际 reason=%q", reason)
	}
}

// R-4.6：被拒绝的间瞄命令不扣弹、不占用本回合的主行动（move-or-fire）。
func TestRejectedIndirectKeepsAction(t *testing.T) {
	m := flatMap(40, 40)
	arty := artyUnit("b-arty", protocol.SideBlue, protocol.Pos{2, 2})
	arty.Weapons[0].RangeM = 1000 // 10 格，目标在 36 格外
	e := engineWith(m, []*Unit{arty}, nil, 3)
	intel := seedIntel(e, protocol.SideBlue, protocol.IntelL1, protocol.IntelSourceEWDetect, "r-x", protocol.Pos{38, 38})

	queueIndirect(e, e.ByID["b-arty"], protocol.Order{
		Indication: indication(protocol.IntelL1, intel.ID),
		Rounds:     intp(2),
		Ammo:       protocol.AmmoHE,
	})

	u := e.ByID["b-arty"]
	if u.FiredThisTurn {
		t.Fatal("命令被拒后不应标记 FiredThisTurn")
	}
	if got := u.Ammo[protocol.AmmoHE]; got != 24 {
		t.Fatalf("命令被拒后弹药不应变化，实际 %d", got)
	}
	if len(e.Missions) != 0 {
		t.Fatalf("命令被拒后不应产生任务，实际 %d", len(e.Missions))
	}
	if len(e.Rejections[protocol.SideBlue]) != 1 || e.Rejections[protocol.SideBlue][0].Reason != protocol.RejectOutOfRange {
		t.Fatalf("应回执 OUT_OF_RANGE，实际 %v", e.Rejections[protocol.SideBlue])
	}
}

// R-3.4 表 1：开机中的电战目标不满足「无线电静默 + 机动」，不应额外吃到 +1 偏差。
func TestEwIntelSkipsSilentManeuverWhileEmitting(t *testing.T) {
	build := func(moved bool) *Engine {
		m := flatMap(30, 30)
		det := ewUnit("b-det", protocol.SideBlue, protocol.EWRoleDetector, protocol.Pos{11, 10})
		jam := ewUnit("r-jam", protocol.SideRed, protocol.EWRoleJammer, protocol.Pos{10, 10})
		e := engineWith(m, []*Unit{det}, []*Unit{jam}, 11)
		e.ByID["b-det"].EW.On = true
		e.ByID["r-jam"].EW.On = true
		e.ByID["r-jam"].MovedThisTurn = moved
		generateEwIntel(e)
		return e
	}

	static := build(false)
	moving := build(true)
	ia := static.Intel[protocol.SideBlue]
	ib := moving.Intel[protocol.SideBlue]
	if len(ia) != 1 || len(ib) != 1 {
		t.Fatalf("应各产生 1 条 L1，实际 %d / %d", len(ia), len(ib))
	}
	if ia[0].Deviation != ib[0].Deviation || ia[0].Dir != ib[0].Dir {
		t.Fatalf("开机目标移动不应影响偏差：静止 dev=%d dir=%d，移动 dev=%d dir=%d",
			ia[0].Deviation, ia[0].Dir, ib[0].Deviation, ib[0].Dir)
	}
}
