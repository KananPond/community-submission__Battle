package sim

import (
	"strconv"

	"firefight/internal/protocol"
)

// 目标指示与 intel（R-1.4.7）与落点偏差（R-3.4）的纯算子。
//
// 这一层**不判相位、不改战场**，只做三件事：
//  1. 掷偏差（表 1 概略定位 / 表 2 弹药投送）并按方向位移；
//  2. 维护 intel 列表（生成 / 过期清理 / 命令侧引用校验）；
//  3. 给出「这次远程打击能不能发」的结论。

// ModSet 是偏差修正项（名字 → 格数），只用于求和与写事件。
type ModSet map[string]int

// IntelEntry 是一条目标指示。
type IntelEntry struct {
	ID     string
	Side   string
	Level  string
	Source string
	// TargetID 是被指示的单位（intel 的落点跟着它走）。
	TargetID  string
	ApproxPos protocol.Pos
	// TruePos 是真实格：L2 失效判定与复盘要用，但**不下发到 State**（R-1.4.7 口径修订 N1）。
	TruePos     protocol.Pos
	Deviation   int
	Dir         int
	Roll        *int
	CreatedTurn int
	ExpiresTurn int
}

// DeviationRoll 是一次偏差掷骰的结果。
type DeviationRoll struct {
	Roll      int
	Base      int
	Mod       int
	Deviation int
}

// ImpactResult 是落点结算的结果。
type ImpactResult struct {
	Impact    protocol.Pos
	Deviation int
	Dir       int
	Roll      int
	Mod       int
	Mods      ModSet
}

// IndicationCheck 是命令侧引用校验的结论。
type IndicationCheck struct {
	OK     bool
	Reason string
	Intel  *IntelEntry
}

// IntelParams 是生成一条 intel 的入参。
type IntelParams struct {
	Level    string
	Source   string
	TargetID string
	TruePos  protocol.Pos
	Mods     ModSet
}

// roll1d6 掷 1d6。
func roll1d6(rng *RNG) int { return rng.Int(6) + 1 }

// roll2d6 掷 2d6（2..12）。
func roll2d6(rng *RNG) int { return roll1d6(rng) + roll1d6(rng) }

// dirVector 是方向骰点（1..6）对应的格向量。
//
// 平顶六角 + 奇数列北偏半格（protocol.Neighbors），所以同一个方向在奇偶列上
// 向量不同——必须按**当前所在列**取，不能按起点取，否则走不出直线。
func dirVector(pos protocol.Pos, dir int) [2]int {
	table := HexDirs.Even
	if pos[0]%2 == 1 {
		table = HexDirs.Odd
	}
	if dir < 1 || dir > 6 {
		return [2]int{0, 0}
	}
	return table[dir-1]
}

// displace 从 pos 沿 dir 走 n 格。
//
// R-3.4「边界处理」：偏出地图 → **贴边**（停在最外一圈对应位置），**不重掷**、不回绕。
// 贴边会让实际偏差小于掷出的格数，这是规则允许的。
func displace(m *Map, pos protocol.Pos, dir, n int) protocol.Pos {
	p := pos
	if n <= 0 || dir < 1 || dir > 6 {
		return p
	}
	for i := 0; i < n; i++ {
		v := dirVector(p, dir)
		next := protocol.Pos{p[0] + v[0], p[1] + v[1]}
		if !InMap(m, next) {
			break
		}
		p = next
	}
	return p
}

// rollDeviation 查偏差表并累加修正。修正作用于**格数**，累加后不得小于 0（R-3.4）。
func rollDeviation(rng *RNG, table [11]int, mods ModSet) DeviationRoll {
	roll := roll2d6(rng)
	base := 0
	if roll >= 2 && roll <= 12 {
		base = table[roll-2]
	}
	mod := 0
	for _, v := range mods {
		mod += v
	}
	dev := base + mod
	if dev < 0 {
		dev = 0
	}
	return DeviationRoll{Roll: roll, Base: base, Mod: mod, Deviation: dev}
}

// createIntel 生成一条 intel。
//
// L1 的第一层偏差（表 1）在这里掷出并**固化进 approx_pos**；L2 的 approx_pos 就是目标真实格。
// 掷出 0 偏差时不消耗方向骰——0 格位移没有方向可言，省下的随机数也不会扰动序列。
func createIntel(e *Engine, side string, p IntelParams) *IntelEntry {
	deviation := 0
	dir := 0
	var roll *int
	approx := p.TruePos

	if p.Level == protocol.IntelL1 {
		r := rollDeviation(e.RNG, Deviation.LocateTable, p.Mods)
		deviation = r.Deviation
		v := r.Roll
		roll = &v
		if deviation > 0 {
			dir = roll1d6(e.RNG)
			approx = displace(e.Map, p.TruePos, dir, deviation)
		}
	}

	ttl := Indication.L1TTL
	if p.Level == protocol.IntelL2 {
		ttl = Indication.L2TTL
		if p.Source == protocol.IntelSourceUAVLoss {
			ttl = Indication.UavLossTTL
		}
	}

	e.IntelSeq++
	entry := &IntelEntry{
		ID:          "i-" + strconv.Itoa(e.IntelSeq),
		Side:        side,
		Level:       p.Level,
		Source:      p.Source,
		TargetID:    p.TargetID,
		ApproxPos:   approx,
		TruePos:     p.TruePos,
		Deviation:   deviation,
		Dir:         dir,
		Roll:        roll,
		CreatedTurn: e.Turn,
		ExpiresTurn: e.Turn + ttl,
	}
	e.Intel[side] = append(e.Intel[side], entry)

	// 实际偏差与方向只写进 replay 事件，供复盘与训练用
	ev := Event{
		"type":      "intel_created",
		"side":      side,
		"intel_id":  entry.ID,
		"level":     p.Level,
		"source":    p.Source,
		"target":    p.TargetID,
		"approx_pos": approx,
		"true_pos":  p.TruePos,
		"deviation": deviation,
		"dir":       dir,
		"roll":      roll,
	}
	pushEvent(e, ev)
	return entry
}

// pruneIntel 过期清理：expires_turn < turn 的情报不再可用（R-1.4.7）。
func pruneIntel(e *Engine, turn int) {
	for _, side := range []string{protocol.SideBlue, protocol.SideRed} {
		list := e.Intel[side]
		kept := list[:0]
		for _, it := range list {
			if it.ExpiresTurn >= turn {
				kept = append(kept, it)
			}
		}
		e.Intel[side] = kept
	}
}

// checkIndication 是命令侧引用校验（R-1.4.7 的四行回执表，顺序照表）。
func checkIndication(e *Engine, side string, o protocol.Order, turn int) IndicationCheck {
	ind := o.Indication
	if ind == nil || ind.IntelID == "" {
		return IndicationCheck{Reason: protocol.RejectNoIndication}
	}
	var it *IntelEntry
	for _, x := range e.Intel[side] {
		if x.ID == ind.IntelID {
			it = x
			break
		}
	}
	if it == nil {
		return IndicationCheck{Reason: protocol.RejectNoIndication}
	}
	if it.ExpiresTurn < turn {
		return IndicationCheck{Reason: protocol.RejectIntelExpired}
	}

	// L2 一旦移动或被毁，标定立即失效；L1 本来就是「那一片」，不因移动失效
	if it.Level == protocol.IntelL2 {
		t, ok := e.ByID[it.TargetID]
		if !ok || t.Destroyed {
			return IndicationCheck{Reason: protocol.RejectIntelStale}
		}
		if t.Pos != it.TruePos {
			return IndicationCheck{Reason: protocol.RejectIntelStale}
		}
	}

	if ind.Level != it.Level {
		return IndicationCheck{Reason: protocol.RejectIntelMismatch}
	}
	return IndicationCheck{OK: true, Intel: it}
}

// EwDetectFlags 是表 1 里电磁探测组的修正开关。
type EwDetectFlags struct {
	TerrainMasked  bool
	JustEmitted    bool
	WeakSignal     bool
	CrossFix       bool
	SilentManeuver bool
}

// ewDetectMods 是表 1 修正：电磁探测组（source: ew_detect）。
func ewDetectMods(f EwDetectFlags) ModSet {
	m := Deviation.Locate
	out := ModSet{"ewDetect": m.EWDetect}
	if f.JustEmitted {
		out["justEmitted"] = m.JustEmitted
	}
	if f.WeakSignal {
		out["weakSignal"] = m.WeakSignal
	}
	if f.TerrainMasked {
		out["terrainMasked"] = m.TerrainMasked
	}
	if f.CrossFix {
		out["crossFix"] = m.CrossFix
	}
	if f.SilentManeuver {
		out["silentManeuver"] = m.SilentManeuver
	}
	return out
}

// cbRadarMods 是表 1 修正：反炮兵雷达（source: cb_radar）——R-3.4 只给了来源修正与受损修正两项。
func cbRadarMods(damaged bool) ModSet {
	m := Deviation.Locate
	out := ModSet{"cbRadar": m.CBRadar}
	if damaged {
		out["radarDamaged"] = m.RadarDamaged
	}
	return out
}

// deliveryMods 是表 2 修正（落点结算时掷）。
func deliveryMods(kind string, observerCorrection, interference, repeat bool) ModSet {
	m := Deviation.Delivery
	out := ModSet{}
	if kind == "air" {
		out["airStrike"] = m.AirStrike
	} else {
		out["artillery"] = m.Artillery
	}
	if observerCorrection {
		out["observerCorrection"] = m.ObserverCorrection
	}
	if interference {
		out["interference"] = m.Interference
	}
	if repeat {
		out["repeatFire"] = m.RepeatFire
	} else {
		out["firstFire"] = m.FirstFire
	}
	return out
}

// rollImpact 落点结算：按表 2 掷格数 → 独立掷方向 → 位移。
func rollImpact(e *Engine, aim protocol.Pos, kind string, observerCorrection, interference, repeat bool) ImpactResult {
	mods := deliveryMods(kind, observerCorrection, interference, repeat)
	r := rollDeviation(e.RNG, Deviation.DeliveryTable, mods)
	dir := 0
	impact := aim
	if r.Deviation > 0 {
		dir = roll1d6(e.RNG)
		impact = displace(e.Map, aim, dir, r.Deviation)
	}
	return ImpactResult{
		Impact:    impact,
		Deviation: r.Deviation,
		Dir:       dir,
		Roll:      r.Roll,
		Mod:       r.Mod,
		Mods:      mods,
	}
}
