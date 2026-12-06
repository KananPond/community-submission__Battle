package sim

import (
	"math"
	"sort"

	"firefight/internal/protocol"
)

// 四相位的具体实现。engine.go 负责时序，这里负责每一步「怎么算」。

// ---------------------------------------------------------------------------
// 待生效命令 → 本回合生效（R-3.5.3）
// ---------------------------------------------------------------------------

func promotePending(e *Engine) {
	for _, u := range sortedUnits(e) {
		p := u.Pending
		if p == nil || p.ReadyTurn > e.Turn {
			continue
		}
		u.Pending = nil
		order := p.Order

		switch order.Type {
		case protocol.OrderMove:
			// 路径首格必须还在脚下，否则中途被打退/推挤过，这条路径作废
			if len(order.Path) == 0 || !order.Path[0].Equal(u.Pos) {
				pushEvent(e, Event{"type": "reject", "unit": u.ID, "reason": protocol.RejectInvalidPath})
				break
			}
			act := order
			u.Active = &act
			u.MoveQueue = append([]protocol.Pos(nil), order.Path[1:]...)

		case protocol.OrderIndirectFire:
			if !HasIndirectCapability(u) {
				pushEvent(e, Event{"type": "reject", "unit": u.ID, "reason": protocol.RejectOutOfRange})
				break
			}
			queueMission(e, u, order, "indirect")

		case protocol.OrderAirStrike:
			if e.Sorties[u.Side] <= 0 {
				pushEvent(e, Event{"type": "reject", "unit": u.ID, "reason": protocol.RejectInsufficientAmmo})
				break
			}
			e.Sorties[u.Side]--
			queueMission(e, u, order, "air")

		case protocol.OrderAbort:
			before := len(e.Missions)
			kept := e.Missions[:0]
			for _, m := range e.Missions {
				if m.OrderID != order.OrderID {
					kept = append(kept, m)
					continue
				}
				// R-4.6：间瞄下达时已出库扣弹，abort 成功则原额返还；空袭不占本单位弹药
				if m.Kind != "air" {
					if shooter, ok := e.ByID[m.Shooter]; ok {
						shooter.Ammo[protocol.AmmoHE] += m.Rounds
					}
				}
			}
			e.Missions = kept
			pushEvent(e, Event{"type": "abort", "unit": u.ID, "cancelled": before - len(e.Missions)})

		case protocol.OrderPosture:
			u.Posture = order.Value
			u.Active = nil

		case protocol.OrderConceal:
			u.Concealed = canConceal(e, u)
			if !u.Concealed {
				// 隐蔽失败的原因不是「路径」——用 INVALID_PATH 会误导 bot 去重算路径
				pushEvent(e, Event{"type": "reject", "unit": u.ID, "reason": protocol.RejectConcealFailed})
			}
			act := order
			u.Active = &act

		case protocol.OrderOverwatch:
			sec := [2]float64{0, 0}
			if len(order.Sector) == 2 {
				sec = [2]float64{order.Sector[0], order.Sector[1]}
			}
			u.Overwatch = &Overwatch{Sector: sec}
			act := order
			u.Active = &act

		case protocol.OrderFire:
			act := order
			u.Active = &act
			u.MoveQueue = nil // R-3.0#2：开火即放弃本回合移动，清掉可能残留的路径

		default:
			act := order
			u.Active = &act
		}
	}
}

// updateNet 算连部覆盖 → in_net（R-3.5.1）。未编入机动连的单位挂营部。
func updateNet(e *Engine) {
	for _, u := range sortedUnits(e) {
		if hasSubstring(u.Kind, "battalion_hq") {
			u.InNet = true
			continue
		}
		var anchor *Unit
		for _, h := range e.Units {
			if h.Destroyed || h.Side != u.Side {
				continue
			}
			if u.Co != "" {
				if h.Co == u.Co && hasSubstring(h.Kind, "company_hq") {
					anchor = h
					break
				}
			} else if hasSubstring(h.Kind, "battalion_hq") {
				anchor = h
				break
			}
		}
		u.InNet = anchor != nil && protocol.Distance(u.Pos, anchor.Pos) <= C2.CompanyRadius
	}
}

// ---------------------------------------------------------------------------
// 相位 1：直射（回合初位置）
// ---------------------------------------------------------------------------

// moveRecord 是一次逐格移动的记录，机会射击按它判射界与视线。
type moveRecord struct {
	unit     *Unit
	from, to protocol.Pos
}

type pendingShot struct {
	shooter    *Unit
	target     *Unit
	weapon     *Weapon
	ammo       string
	rangeHex   int
	visibility string
	hasty      bool
}

func phaseDirectFire(e *Engine) {
	var shots []pendingShot

	for _, u := range sortedUnits(e) {
		if u.Active == nil || u.Active.Type != protocol.OrderFire {
			continue
		}
		order := *u.Active
		u.Active = nil

		target, ok := e.ByID[order.Target]
		if !ok || target.Destroyed || target.Side == u.Side {
			pushEvent(e, Event{"type": "reject", "unit": u.ID, "reason": protocol.RejectUnitDestroyed})
			continue
		}
		// R-4.4：同格不适用直射，交给压制相位的混战
		if target.Pos.Equal(u.Pos) {
			continue
		}

		vis := VisibilityOf(e, u.Side, target.ID)
		if vis == "" {
			pushEvent(e, Event{"type": "reject", "unit": u.ID, "reason": protocol.RejectNoLOS})
			continue
		}

		// last_known 只能对着**过期位置**做压制射击（R-1.4.5），不能读真实坐标
		aimPos := target.Pos
		if vis == protocol.ConfidenceLastKnown {
			aimPos = e.Sight[u.Side][target.ID].Pos
		}
		if !HasLOS(e.Map, u.Pos, aimPos) {
			pushEvent(e, Event{"type": "reject", "unit": u.ID, "reason": protocol.RejectNoLOS})
			continue
		}

		ammo := order.Ammo
		if ammo == "" {
			ammo = protocol.AmmoHE // R-4.6：未指定默认 HE
		}
		weapon := SelectWeapon(u, ammo)
		if weapon == nil {
			pushEvent(e, Event{"type": "reject", "unit": u.ID, "reason": protocol.RejectInsufficientAmmo})
			continue
		}
		if u.Ammo[ammo] <= 0 {
			pushEvent(e, Event{"type": "reject", "unit": u.ID, "reason": protocol.RejectInsufficientAmmo})
			continue
		}
		rangeHex := protocol.Distance(u.Pos, aimPos)
		if rangeHex > weapon.RangeM/100 {
			pushEvent(e, Event{"type": "reject", "unit": u.ID, "reason": protocol.RejectOutOfRange})
			continue
		}

		u.Ammo[ammo]--
		u.FiredThisTurn = true
		shots = append(shots, pendingShot{
			shooter: u, target: target, weapon: weapon, ammo: ammo,
			rangeHex: rangeHex, visibility: vis,
		})
	}

	// 同时结算：先全部算完，再统一应用（R-3.1「先死的人不少打一枪」）
	results := make([]ShotResult, len(shots))
	for i, s := range shots {
		results[i] = ResolveDirectShot(DirectShotInput{
			Shooter: s.shooter, Target: s.target, Weapon: s.weapon, Ammo: s.ammo,
			RangeHex: s.rangeHex, CoverRank: e.Map.Cover(s.target.Pos),
			Visibility: s.visibility, Hasty: s.hasty, RNG: e.RNG,
		})
	}
	for i, s := range shots {
		applyShot(e, s, results[i], "direct")
	}
}

// applyShot 把一次射击结果落到状态上。不在这里判相位——调用方决定时点。
func applyShot(e *Engine, s pendingShot, r ShotResult, cause string) {
	pushEvent(e, Event{
		"type": "shot", "cause": cause,
		"shooter": s.shooter.ID, "target": s.target.ID,
		"ammo": s.ammo, "range": s.rangeHex,
		"shots": r.Shots, "hits": r.Hits, "hit": r.Hit,
		"pen": r.Pen, "face": r.Face, "p": round2(r.P),
	})

	if r.Suppression > 0 {
		addSuppression(e, s.target, r.Suppression)
	}
	if r.Casualties > 0 {
		s.target.Strength -= r.Casualties
		if s.target.Strength < 0 {
			s.target.Strength = 0
		}
		pushEvent(e, Event{"type": "casualty", "unit": s.target.ID, "n": r.Casualties, "left": s.target.Strength})
	}
	if r.Damaged && !s.target.Destroyed {
		s.target.Damaged = true
	}
	if r.Killed {
		killUnit(e, s.target, s.shooter.Side)
	}

	// R-1.4.4：直射开火即暴露，≤3 格直接升到 identified
	if cause == "direct" || cause == "overwatch" {
		markRevealed(e, s.target.Side, s.shooter, protocol.Distance(s.shooter.Pos, s.target.Pos))
	}
}

func markRevealed(e *Engine, toSide string, u *Unit, rng int) {
	e.Revealed[toSide][u.ID] = true
	rec, ok := e.Sight[toSide][u.ID]
	conf := protocol.ConfidenceDetected
	if rng <= 3 {
		conf = protocol.ConfidenceIdentified
	}
	if !ok || rank(conf) > rank(rec.Confidence) {
		e.Sight[toSide][u.ID] = &SightRecord{
			Confidence: conf, Pos: u.Pos, LastSeenTurn: e.Turn,
		}
		return
	}
	rec.Pos = u.Pos
	rec.LastSeenTurn = e.Turn
	rec.Stale = false
}

// ---------------------------------------------------------------------------
// 相位 2：移动 + 机会射击
// ---------------------------------------------------------------------------

const maxMoveSteps = 12

func phaseMovement(e *Engine) {
	for _, u := range sortedUnits(e) {
		u.MP = allowance(u)
	}

	for step := 0; step < maxMoveSteps; step++ {
		movers := make([]*Unit, 0, len(e.Units))
		for _, u := range sortedUnits(e) {
			// R-3.0#2 / R-3.2：开过火的单位本回合不能再移动（move-or-fire，不可绕过）
			if !u.FiredThisTurn && len(u.MoveQueue) > 0 && u.MP > 0 && u.Cohesion != protocol.CohesionRout {
				movers = append(movers, u)
			}
		}
		if len(movers) == 0 {
			break
		}

		movedNow := make([]moveRecord, 0, len(movers))

		for _, u := range movers {
			next := u.MoveQueue[0]
			cost := stepCost(e, u, next)

			if isInf(cost) {
				pushEvent(e, Event{"type": "reject", "unit": u.ID, "reason": protocol.RejectInvalidPath})
				u.MoveQueue = nil
				continue
			}
			// 行军态的机动加成已经在 allowance() 里乘到 MP 上了，这里不能再除一次
			if cost > u.MP+1e-9 {
				u.MoveQueue = nil // 本回合走不到了，下回合重新下命令
				continue
			}
			if stackCount(e, next, u.Side) >= protocol.StackLimit {
				pushEvent(e, Event{"type": "reject", "unit": u.ID, "reason": protocol.RejectStackFull})
				u.MoveQueue = nil
				continue
			}
			if !e.Map.InBounds(next) {
				u.MoveQueue = nil
				continue
			}

			prev := u.Pos
			u.Pos = next
			u.MP -= cost
			u.MoveQueue = u.MoveQueue[1:]
			u.MovedThisTurn = true
			u.Concealed = false // R-2.7 移动即刻解除隐蔽
			u.Facing = int(math.Round(NormDeg(Bearing(prev, next))))
			if u.Active == nil || u.Active.Type != protocol.OrderMove {
				u.Active = &protocol.Order{Type: protocol.OrderMove, Path: []protocol.Pos{prev, next}}
			}
			movedNow = append(movedNow, moveRecord{unit: u, from: prev, to: next})
		}

		if len(movedNow) == 0 {
			break
		}
		opportunityFire(e, movedNow)
	}

	// 散兵自动后撤（R-2.3.7）
	for _, u := range sortedUnits(e) {
		if u.Form != protocol.FormStraggler {
			continue
		}
		if back, ok := retreatStep(e, u); ok {
			u.Pos = back
			u.MovedThisTurn = true
		}
	}
}

func allowance(u *Unit) float64 {
	var mp float64
	if domainOf(u) == "inf" {
		mp = Movement.FootMP
	} else {
		speed := u.SpeedKmh
		if speed == 0 {
			speed = 60
		}
		mp = clamp(math.Round(float64(speed)/Movement.VehicleMPDivisor),
			Movement.VehicleMPMin, Movement.VehicleMPMax)
	}
	if u.Posture == protocol.PostureMarch {
		mp *= Movement.MarchBonus
	}
	if u.Damaged {
		mp *= Movement.DamagedPenalty
	}
	mp *= 1 - Movement.SuppressionPenalty*clamp01(u.Suppression)
	return mp
}

func stepCost(e *Engine, u *Unit, p protocol.Pos) float64 {
	return e.Map.MoveCost(p, MoveOpts{
		Amphibious: u.Amphibious,
		Foot:       domainOf(u) == "inf",
	})
}

func isInf(v float64) bool {
	return v > 1e300
}

// opportunityFire 是机会射击（R-3.2）：待机射击姿态、预置射界、敌方进入即触发，
// 每单位每回合最多 1 次。
func opportunityFire(e *Engine, movedNow []moveRecord) {
	for _, watcher := range sortedUnits(e) {
		if watcher.Overwatch == nil || watcher.OWUsed || watcher.FiredThisTurn {
			continue
		}
		for _, mv := range movedNow {
			if mv.unit.Side == watcher.Side || mv.unit.Destroyed {
				continue
			}
			if !InSector(watcher.Overwatch.Sector, Bearing(watcher.Pos, mv.to)) {
				continue
			}
			vis := VisibilityOf(e, watcher.Side, mv.unit.ID)
			if vis == "" {
				continue
			}
			if !HasLOS(e.Map, watcher.Pos, mv.to) {
				continue
			}
			rangeHex := protocol.Distance(watcher.Pos, mv.to)

			ammo := pickAmmoFor(watcher, mv.unit)
			if ammo == "" {
				continue
			}
			weapon := SelectWeapon(watcher, ammo)
			if weapon == nil || watcher.Ammo[ammo] <= 0 {
				continue
			}
			if rangeHex > weapon.RangeM/100 {
				continue
			}

			watcher.Ammo[ammo]--
			watcher.OWUsed = true
			watcher.FiredThisTurn = true

			r := ResolveDirectShot(DirectShotInput{
				Shooter: watcher, Target: mv.unit, Weapon: weapon, Ammo: ammo,
				RangeHex: rangeHex, CoverRank: e.Map.Cover(mv.to),
				Visibility: vis, Hasty: true, RNG: e.RNG,
			})
			applyShot(e, pendingShot{
				shooter: watcher, target: mv.unit, weapon: weapon,
				ammo: ammo, rangeHex: rangeHex,
			}, r, "overwatch")

			if mv.unit.Destroyed {
				break
			}
			if watcher.OWUsed {
				break // R-3.2：每单位每回合最多 1 次机会射击
			}
		}
	}
}

// pickAmmoFor 是机会射击的选弹：按目标类型排优先级，**只挑这个单位真的有的弹种**。
func pickAmmoFor(shooter, target *Unit) string {
	avail := func(a string) bool {
		return shooter.Ammo[a] > 0 && SelectWeapon(shooter, a) != nil
	}
	order := []string{"he", "small_arms", "ap", "atgm"}
	if domainOf(target) != "inf" {
		order = []string{"atgm", "ap", "he", "small_arms"}
	}
	for _, a := range order {
		if avail(a) {
			return a
		}
	}
	return ""
}

// retreatStep 给一个安全的后撤格：蓝方往南（row−1），红方往北（row+1）。
func retreatStep(e *Engine, u *Unit) (protocol.Pos, bool) {
	dir := 1
	if u.Side == protocol.SideBlue {
		dir = -1
	}
	type cand struct {
		pos  protocol.Pos
		rank float64
	}
	var cands []cand
	for _, p := range protocol.Neighbors(u.Pos) {
		if !e.Map.InBounds(p) || isInf(stepCost(e, u, p)) {
			continue
		}
		cands = append(cands, cand{pos: p, rank: float64((p[1] - u.Pos[1]) * dir)})
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].rank != cands[j].rank {
			return cands[i].rank > cands[j].rank
		}
		if cands[i].pos[0] != cands[j].pos[0] {
			return cands[i].pos[0] < cands[j].pos[0]
		}
		return cands[i].pos[1] < cands[j].pos[1]
	})
	for _, c := range cands {
		if stackCount(e, c.pos, u.Side) < protocol.StackLimit {
			return c.pos, true
		}
	}
	return protocol.Pos{}, false
}

// ---------------------------------------------------------------------------
// 相位 3：压制
// ---------------------------------------------------------------------------

func phaseSuppression(e *Engine) {
	// 第 1 步：同格混战（R-4.4）
	type hexGroup struct {
		pos       protocol.Pos
		blue, red []*Unit
	}
	groups := map[string]*hexGroup{}
	var keys []string
	for _, u := range sortedUnits(e) {
		k := u.Pos.Key()
		g, ok := groups[k]
		if !ok {
			g = &hexGroup{pos: u.Pos}
			groups[k] = g
			keys = append(keys, k)
		}
		if u.Side == protocol.SideBlue {
			g.blue = append(g.blue, u)
		} else {
			g.red = append(g.red, u)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		g := groups[k]
		if len(g.blue) == 0 || len(g.red) == 0 {
			continue
		}
		res := ResolveCQB(g.blue, g.red, e.Map.Cover(g.pos), e.RNG)
		applyCQB(e, g.pos, res)
	}

	// 第 2 步：累积压制
	for _, u := range sortedUnits(e) {
		if add := e.suppBuffer[u.ID]; add > 0 {
			u.Suppression = clamp01(u.Suppression + add)
		}
		e.suppBuffer[u.ID] = 0
	}

	// 第 3 步：凝聚力
	for _, u := range sortedUnits(e) {
		s := u.Suppression
		if s >= Suppression.RoutAt && u.Cohesion != protocol.CohesionRout {
			u.Cohesion = protocol.CohesionRout
			u.CohesionTurn = e.Turn
			u.Concealed = false
			u.RoutTurns = 0
			pushEvent(e, Event{"type": "rout", "unit": u.ID})
		} else if s >= Suppression.ShakenAt && u.Cohesion == protocol.CohesionFormed {
			u.Cohesion = protocol.CohesionShaken
			u.CohesionTurn = e.Turn
			pushEvent(e, Event{"type": "shaken", "unit": u.ID})
		}
	}

	// 第 4 步：解体 / 降级
	for _, u := range sortedUnits(e) {
		if domainOf(u) != "inf" {
			continue
		}
		maybeBreakUp(e, u)
	}

	// 第 5 步：溃散后撤。恢复计数只在回合末维护（R-3.3 第 5 步 / R-3.5.2），
	// 这里清零会让 rout 单位永远攒不满 RoutRecoverTurns。
	for _, u := range sortedUnits(e) {
		if u.Cohesion != protocol.CohesionRout {
			continue
		}
		if back, ok := retreatStep(e, u); ok {
			u.Pos = back
		}
	}

	// 目标点控制（R-1.3：压制相位之后结算）
	updateObjectives(e)

	// 提前判胜（R-7.3）
	checkEarlyVictory(e)
}

func applyCQB(e *Engine, pos protocol.Pos, res CQBOutcome) {
	apply := func(side string, list []CQBResult) {
		for _, r := range list {
			u := r.Unit
			if u.Destroyed {
				continue
			}
			addSuppression(e, u, r.Suppression)
			if r.Casualties > 0 {
				u.Strength -= r.Casualties
				if u.Strength < 0 {
					u.Strength = 0
				}
				pushEvent(e, Event{
					"type": "casualty", "unit": u.ID, "n": r.Casualties,
					"left": u.Strength, "cause": "cqb",
				})
			}
			if r.Killed {
				killUnit(e, u, other(side))
			}
		}
	}
	apply(protocol.SideBlue, res.Blue)
	apply(protocol.SideRed, res.Red)
	pushEvent(e, Event{
		"type": "cqb", "pos": pos,
		"power": map[string]any{"blue": round2(res.Power.Blue), "red": round2(res.Power.Red)},
	})
}

// maybeBreakUp 处理解体（R-2.3.2）。只看当前人数，不追溯累计伤亡。
//
// 注意 **5 人不解体**——规则表里没有 5 这一行，协议里 squad 允许 5~6 人，
// 所以 5 人仍是班。这一点以前在文档里是缺口，引擎里明确处理。
func maybeBreakUp(e *Engine, u *Unit) {
	n := u.Strength
	// R-2.3.2：0 人即消灭
	if n <= 0 {
		killUnit(e, u, other(u.Side))
		return
	}
	if n >= 5 {
		return
	}
	// R-2.3.4：降级时 formed 一律转 shaken，rout/shaken 保持原状态；隐蔽立即解除
	demote := func() {
		if u.Cohesion == protocol.CohesionFormed {
			u.Cohesion = protocol.CohesionShaken
			u.CohesionTurn = e.Turn
		}
		u.Concealed = false
	}
	switch {
	case n == 4 && u.Form == protocol.FormSquad:
		splitSquad(e, u)
	case n == 3 && u.Form != protocol.FormTeam:
		u.Form = protocol.FormTeam
		u.Parent = u.ID
		u.Strength = 3
		demote()
		pushEvent(e, Event{"type": "reform", "unit": u.ID, "form": "team", "strength": 3})
	case n == 2 && u.Form == protocol.FormSquad:
		u.Form = protocol.FormTeam
		u.Parent = u.ID
		u.Strength = 2
		demote()
		pushEvent(e, Event{"type": "reform", "unit": u.ID, "form": "team", "strength": 2})
	case n == 1 && u.Form != protocol.FormStraggler:
		u.Form = protocol.FormStraggler
		u.Parent = u.ID
		u.Strength = 1
		demote()
		pushEvent(e, Event{"type": "reform", "unit": u.ID, "form": "straggler", "strength": 1})
	}
}

// splitSquad 把 4 人班拆成两个 2 人小组（R-2.3.2 / R-2.3.3 / R-2.3.5）。
func splitSquad(e *Engine, u *Unit) {
	light := u.Ammo[protocol.AmmoSmallArms]
	a := light/2 + light%2 // 余数归 a 组
	b := light - a

	u.Form = protocol.FormTeam
	u.Parent = u.ID
	u.Strength = 2
	u.Ammo[protocol.AmmoSmallArms] = a
	u.Concealed = false
	// R-2.3.4：只有 formed 才转 shaken，rout 保持 rout
	if u.Cohesion == protocol.CohesionFormed {
		u.Cohesion = protocol.CohesionShaken
		u.CohesionTurn = e.Turn
	}

	twin := u.clone()
	twin.ID = u.ID + "b"
	twin.Strength = 2
	// R-2.3.5：轻武器按比例、余数归 a 组；一次性重武器（ATGM/火箭筒）整件归 a 组
	twin.Ammo[protocol.AmmoSmallArms] = b
	twin.Ammo[protocol.AmmoATGM] = 0
	for i := range twin.Weapons {
		if twin.Weapons[i].Kind == "atgm" || twin.Weapons[i].Kind == "rpg" {
			twin.Weapons[i].Count = 0
		}
	}
	twin.Pending = nil
	twin.Active = nil
	twin.MoveQueue = nil
	twin.Overwatch = nil
	twin.OWUsed = false
	twin.MovedThisTurn = false
	twin.FiredThisTurn = false

	e.Units = append(e.Units, twin)
	sort.Slice(e.Units, func(i, j int) bool { return e.Units[i].ID < e.Units[j].ID })
	e.ByID[twin.ID] = twin

	pushEvent(e, Event{"type": "split", "unit": u.ID, "into": []string{u.ID, twin.ID}, "strength": 2})

	// R-2.8：解体导致超限 → 把多出来的推到相邻空格
	resolveStackOverflow(e, u.Pos, u.Side)
}

func resolveStackOverflow(e *Engine, pos protocol.Pos, side string) {
	var here []*Unit
	for _, x := range e.Units {
		if !x.Destroyed && x.Side == side && x.Pos.Equal(pos) {
			here = append(here, x)
		}
	}
	if len(here) <= protocol.StackLimit {
		return
	}
	sort.Slice(here, func(i, j int) bool { return here[i].ID < here[j].ID })
	for _, u := range here[protocol.StackLimit:] {
		var cands []protocol.Pos
		for _, p := range protocol.Neighbors(pos) {
			if !e.Map.InBounds(p) {
				continue
			}
			if stackCount(e, p, side) >= protocol.StackLimit {
				continue
			}
			if isInf(stepCost(e, u, p)) {
				continue
			}
			cands = append(cands, p)
		}
		if len(cands) == 0 {
			continue
		}
		sort.Slice(cands, func(i, j int) bool {
			if cands[i][0] != cands[j][0] {
				return cands[i][0] < cands[j][0]
			}
			return cands[i][1] < cands[j][1]
		})
		u.Pos = cands[0]
	}
}

// ---------------------------------------------------------------------------
// 相位 4：间瞄 / 空袭（结算 T−1 下达的任务）
// ---------------------------------------------------------------------------

func queueMission(e *Engine, u *Unit, order protocol.Order, kind string) {
	target := protocol.Pos{}
	if order.TargetPos != nil {
		target = *order.TargetPos
	}

	if kind == "air" {
		// 空袭是离场支援（R-4.5）：不占本单位弹药，只耗架次；威力按航空炸弹算
		pen := 90
		id := u.ID + "-air" + itoa(e.Turn)
		e.Missions = append(e.Missions, &Mission{
			ID: id, OrderID: firstNonEmpty(order.ID, id), Side: u.Side, Shooter: u.ID,
			Weapon: Weapon{
				ID: "air_bomb", Kind: "rocket", Model: "航空炸弹",
				Caliber: "250mm", RangeM: 999999, PenMM: &pen, Count: 1,
			},
			Rounds: 1, Target: target, ArriveTurn: e.Turn + 1, Kind: kind,
			AcceptFratricide: order.AcceptFratricide != nil && *order.AcceptFratricide,
			AbortIfWarning:   order.AbortIfWarning == nil || *order.AbortIfWarning,
		})
		u.FiredThisTurn = true
		pushEvent(e, Event{
			"type": "mission-queued", "unit": u.ID, "target": target,
			"rounds": 1, "arrive": e.Turn + 1, "kind": kind,
		})
		return
	}

	// 挑射程最远的间瞄武器
	var weapon *Weapon
	for i := range u.Weapons {
		w := &u.Weapons[i]
		if w.Kind != "howitzer" && w.Kind != "mortar" && w.Kind != "rocket" {
			continue
		}
		if weapon == nil || w.RangeM > weapon.RangeM {
			weapon = w
		}
	}
	if weapon == nil {
		return
	}

	rounds := 1
	if order.Rounds != nil {
		rounds = *order.Rounds
	}
	if max := u.Ammo[protocol.AmmoHE]; rounds > max {
		rounds = max
	}
	if rounds <= 0 {
		pushEvent(e, Event{"type": "reject", "unit": u.ID, "reason": protocol.RejectInsufficientAmmo})
		return
	}
	// R-4.6：下达时即出库扣除，abort 成功则返还
	u.Ammo[protocol.AmmoHE] -= rounds
	u.FiredThisTurn = true

	rangeHex := protocol.Distance(u.Pos, target)

	// 友伤预警（R-5.2）：默认 accept_fratricide=false → 半径内有友军就拒绝
	accept := order.AcceptFratricide != nil && *order.AcceptFratricide
	if !accept {
		radius := Indirect.FFWarningRadius
		for _, x := range e.Units {
			if x.Destroyed || x.Side != u.Side {
				continue
			}
			if protocol.Distance(x.Pos, target) <= radius {
				u.Ammo[protocol.AmmoHE] += rounds // 返还
				pushEvent(e, Event{"type": "reject", "unit": u.ID, "reason": protocol.RejectFFBlocked})
				return
			}
		}
	}

	if rangeHex > weapon.RangeM/100 {
		u.Ammo[protocol.AmmoHE] += rounds
		pushEvent(e, Event{"type": "reject", "unit": u.ID, "reason": protocol.RejectOutOfRange})
		return
	}

	id := u.ID + "-m" + itoa(e.Turn)
	e.Missions = append(e.Missions, &Mission{
		ID: id, OrderID: firstNonEmpty(order.ID, id), Side: u.Side, Shooter: u.ID,
		Weapon: *weapon, Rounds: rounds, Target: target,
		ArriveTurn:       e.Turn + 1, // R-3.4：T 下达、T+1 落点
		Kind:             kind,
		AcceptFratricide: accept,
		AbortIfWarning:   order.AbortIfWarning == nil || *order.AbortIfWarning,
	})
	pushEvent(e, Event{
		"type": "mission-queued", "unit": u.ID, "target": target,
		"rounds": rounds, "arrive": e.Turn + 1, "kind": kind,
	})
}

func phaseIndirect(e *Engine) {
	var due []*Mission
	rest := make([]*Mission, 0, len(e.Missions))
	for _, m := range e.Missions {
		if m.ArriveTurn == e.Turn {
			due = append(due, m)
		} else {
			rest = append(rest, m)
		}
	}
	e.Missions = rest

	sort.Slice(due, func(i, j int) bool { return due[i].ID < due[j].ID })

	for _, m := range due {
		radius := Indirect.SplashRadius
		if m.Kind == "air" {
			radius = Indirect.AirSplashRadius
		}

		// abort_if_warning：结算前一刻有友军进入半径则自动撤销（R-5.2）
		if m.AbortIfWarning {
			blocked := false
			for _, x := range e.Units {
				if x.Destroyed || x.Side != m.Side {
					continue
				}
				if protocol.Distance(x.Pos, m.Target) <= radius {
					blocked = true
					break
				}
			}
			if blocked && !m.AcceptFratricide {
				pushEvent(e, Event{"type": "mission-aborted", "unit": m.Shooter, "reason": protocol.RejectFFBlocked})
				continue
			}
		}

		impact := scatter(e, m)
		pk := Indirect.RoundPk
		if m.Kind == "air" {
			pk = Indirect.AirRoundPk
		}
		pk *= guideBonus(e, m)
		pushEvent(e, Event{
			"type": "impact", "unit": m.Shooter, "target": m.Target,
			"impact": impact, "rounds": m.Rounds, "kind": m.Kind,
		})

		for _, u := range sortedUnits(e) {
			d := protocol.Distance(u.Pos, impact)
			if d > radius {
				continue
			}
			splashFactor := Indirect.SplashFactor
			if d == 0 {
				splashFactor = 1
			}
			r := ResolveIndirectHit(IndirectInput{
				Target: u, Weapon: &m.Weapon, Rounds: m.Rounds,
				Pk: pk, SplashFactor: splashFactor,
				CoverRank: e.Map.Cover(u.Pos), RNG: e.RNG,
			})
			friendly := u.Side == m.Side
			if friendly {
				// R-5.3：友伤照打，但不算敌方得分；这里只处理伤害与压制
				cause := protocol.FFIndirect
				if m.Kind == "air" {
					cause = protocol.FFAir
				}
				pushEvent(e, Event{"type": "friendly-fire", "unit": u.ID, "cause": cause})
			}
			// 间瞄在压制相位之后结算，所以不能走 suppBuffer（那批已经在第 3 相位应用完了）
			if r.Suppression > 0 {
				u.Suppression = clamp01(u.Suppression + r.Suppression)
			}
			if r.Casualties > 0 {
				u.Strength -= r.Casualties
				if u.Strength < 0 {
					u.Strength = 0
				}
				pushEvent(e, Event{
					"type": "casualty", "unit": u.ID, "n": r.Casualties,
					"left": u.Strength, "cause": "indirect",
				})
			}
			if r.Damaged {
				u.Damaged = true
			}
			if r.Killed {
				by := other(m.Side)
				if friendly {
					by = m.Side
				}
				killUnit(e, u, by)
			}
		}
	}

	// 间瞄在压制相位之后结算，补做一次 R-2.3.2 判定，避免下一帧 State 出现 squad 3 人这类非法组合。
	if len(due) > 0 {
		for _, u := range sortedUnits(e) {
			if domainOf(u) != "inf" {
				continue
			}
			maybeBreakUp(e, u)
		}
	}
}

// scatter 处理落点散布（R-3.4）。
func scatter(e *Engine, m *Mission) protocol.Pos {
	if Indirect.Scatter <= 0 {
		return m.Target
	}
	if e.RNG.Chance(Indirect.ScatterBias) {
		return m.Target
	}
	var around []protocol.Pos
	for _, p := range protocol.Neighbors(m.Target) {
		if e.Map.InBounds(p) {
			around = append(around, p)
		}
	}
	if len(around) == 0 {
		return m.Target
	}
	return around[e.RNG.Int(len(around))]
}

// guideBonus 是前观修正：落点 3 格内有己方 guide 单位则精度提升（R-2.6）。TBD。
func guideBonus(e *Engine, m *Mission) float64 {
	for _, u := range e.Units {
		if u.Destroyed || u.Side != m.Side || u.Active == nil {
			continue
		}
		if u.Active.Type == protocol.OrderGuide && protocol.Distance(u.Pos, m.Target) <= 3 {
			return 1.25
		}
	}
	return 1
}

// ---------------------------------------------------------------------------
// 回合末
// ---------------------------------------------------------------------------

func endOfTurn(e *Engine) {
	for _, u := range sortedUnits(e) {
		if u.Cohesion == protocol.CohesionRout {
			// R-3.3 第 5 步 / R-3.5.2：压制未降到恢复门槛以下就重新累计
			if u.Suppression >= Suppression.RecoverBelow {
				u.RoutTurns = 0
			} else {
				u.RoutTurns++
				if u.RoutTurns >= Cohesion.RoutRecoverTurns && u.CohesionTurn != e.Turn {
					u.Cohesion = protocol.CohesionShaken
					u.CohesionTurn = e.Turn
					pushEvent(e, Event{"type": "recover", "unit": u.ID, "to": "shaken"})
				}
			}
		} else if u.Cohesion == protocol.CohesionShaken &&
			u.Suppression < Suppression.RecoverBelow && u.CohesionTurn != e.Turn {
			// 当回合刚被打散的班组不能立刻恢复——刚散就重组，等于没散
			u.Cohesion = protocol.CohesionFormed
			u.CohesionTurn = e.Turn
			pushEvent(e, Event{"type": "recover", "unit": u.ID, "to": "formed"})
		}

	}

	// 烟幕消散
	for k, t := range e.Smoke {
		if t <= 1 {
			delete(e.Smoke, k)
		} else {
			e.Smoke[k] = t - 1
		}
	}

	// R-1.4.5：视野刷新依赖本回合的 MovedThisTurn（移动暴露修正），
	// 必须先刷视野再清回合标志，否则"移动"侦测档永远按静止算。
	RefreshSight(e)
	for _, u := range e.Units {
		u.MovedThisTurn = false
		u.FiredThisTurn = false
		u.OWUsed = false
	}
	checkEarlyVictory(e)
}

// ---------------------------------------------------------------------------
// 目标点与胜负
// ---------------------------------------------------------------------------

func updateObjectives(e *Engine) {
	for _, o := range e.Objectives {
		nb := protocol.Neighbors(o.Pos)
		zone := make([]protocol.Pos, 0, 7)
		zone = append(zone, o.Pos)
		zone = append(zone, nb[:]...)
		count := map[string]int{protocol.SideBlue: 0, protocol.SideRed: 0}
		for _, u := range e.Units {
			if u.Destroyed {
				continue
			}
			// R-1.3 有效战斗单位
			if u.Cohesion == protocol.CohesionRout || u.Form == protocol.FormStraggler {
				continue
			}
			inZone := false
			for _, p := range zone {
				if p.Equal(u.Pos) {
					inZone = true
					break
				}
			}
			if inZone {
				count[u.Side]++
			}
		}
		owner := protocol.OwnerNeutral
		if count[protocol.SideBlue] > 0 && count[protocol.SideRed] == 0 {
			owner = protocol.SideBlue
		} else if count[protocol.SideRed] > 0 && count[protocol.SideBlue] == 0 {
			owner = protocol.SideRed
		}
		if owner != o.Owner {
			pushEvent(e, Event{"type": "objective", "id": o.ID, "from": o.Owner, "to": owner})
			o.Owner = owner
		}
	}
}

func checkEarlyVictory(e *Engine) {
	alive := func(side string) []*Unit {
		var out []*Unit
		for _, u := range e.Units {
			if !u.Destroyed && u.Side == side {
				out = append(out, u)
			}
		}
		return out
	}

	for _, side := range []string{protocol.SideBlue, protocol.SideRed} {
		if len(alive(side)) == 0 {
			e.Finished = true
			e.Winner = other(side)
			return
		}
	}

	// R-7.3：一方同时控制全部目标点 → 立即获胜
	// 注意目标点为空时必须先判非空，否则没有目标点的地图开局就"赢了"
	if len(e.Objectives) > 0 {
		for _, side := range []string{protocol.SideBlue, protocol.SideRed} {
			all := true
			for _, o := range e.Objectives {
				if o.Owner != side {
					all = false
					break
				}
			}
			if all {
				e.Finished = true
				e.Winner = side
				return
			}
		}
	}

	// R-7.3：全营凝聚力崩溃 → 判负
	for _, side := range []string{protocol.SideBlue, protocol.SideRed} {
		list := alive(side)
		var effective []*Unit
		for _, u := range list {
			if u.Form != protocol.FormStraggler {
				effective = append(effective, u)
			}
		}
		if len(effective) == 0 {
			continue
		}
		allRout := true
		for _, u := range effective {
			if u.Cohesion != protocol.CohesionRout {
				allRout = false
				break
			}
		}
		if allRout {
			e.Finished = true
			e.Winner = other(side)
			return
		}
	}
}

// ---------------------------------------------------------------------------
// 工具
// ---------------------------------------------------------------------------

func killUnit(e *Engine, u *Unit, bySide string) {
	if u.Destroyed {
		return
	}
	eq := eqOf(u) // 先算当量再清零人数
	u.Destroyed = true
	if domainOf(u) == "inf" {
		u.Strength = 0
	}
	e.DefeatedEq[other(u.Side)] += eq
	pushEvent(e, Event{"type": "kill", "unit": u.ID, "by": bySide, "eq": round2(eq)})
}

// eqOf 是歼灭当量（R-2.3.6）：步兵按人数/6，其余 1。
func eqOf(u *Unit) float64 {
	if domainOf(u) == "inf" {
		s := u.Strength
		if s < 1 {
			s = 1
		}
		return mathMax(1.0/6.0, float64(s)/6.0)
	}
	return 1
}

func mathMax(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func addSuppression(e *Engine, u *Unit, n float64) {
	if n <= 0 || u.Destroyed {
		return
	}
	e.suppBuffer[u.ID] += n
}

func stackCount(e *Engine, pos protocol.Pos, side string) int {
	n := 0
	for _, u := range e.Units {
		if !u.Destroyed && u.Side == side && u.Pos.Equal(pos) {
			n++
		}
	}
	return n
}

func canConceal(e *Engine, u *Unit) bool {
	if domainOf(u) != "inf" {
		return false
	}
	if u.MovedThisTurn {
		return false
	}
	return e.Map.Code(u.Pos) == "U" // R-2.7：只有建筑群，零散建筑不行
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
