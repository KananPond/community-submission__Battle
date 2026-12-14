package sim

import (
	"math"
	"sort"

	"firefight/internal/protocol"
)

// 战斗核心相位：engine.go 负责时序，这里负责每一步「怎么算」。
// 语义与参考实现 Dev/Exp_js/src/sim/engine.js 一一对应（v2 + M3）。
//
// 间瞄 / 空袭 / 拔雷达 / 电战 / 无人机放飞 / 目标点 / 回合末在 phases_m3.go，
// 这里只负责：命令提升、连部覆盖、直射、移动（含机会射击与对空）、压制与单位存亡。

// ---------------------------------------------------------------------------
// 待生效命令 → 本回合生效（R-3.5.3）
// ---------------------------------------------------------------------------

// promotePending 把到点的主行动提升为本回合生效。
func promotePending(e *Engine) {
	for _, u := range sortedUnits(e) {
		p := u.Pending
		if p == nil || p.ReadyTurn > e.Turn {
			continue
		}
		order := p.Order
		u.Pending = nil

		switch order.Type {
		case protocol.OrderMove:
			// 路径首格必须还在脚下，否则中途被打退/推挤过，这条路径作废
			if len(order.Path) == 0 || !order.Path[0].Equal(u.Pos) {
				rejectOrder(e, u, order, protocol.RejectInvalidPath)
				break
			}
			act := order
			u.Active = &act
			u.MoveQueue = append([]protocol.Pos(nil), order.Path[1:]...)

		case protocol.OrderIndirectFire:
			queueIndirect(e, u, order)

		case protocol.OrderGuide:
			applyGuide(e, u, order)

		case protocol.OrderLaunchUAV:
			applyLaunchUav(e, u, order)

		case protocol.OrderAirDefense:
			act := order
			u.Active = &act
			u.AdActive = true

		case protocol.OrderConceal:
			u.Concealed = canConceal(e, u)
			// 隐蔽失败的原因不是「路径」——早先复用了 INVALID_PATH，回执会误导 bot
			if !u.Concealed {
				rejectOrder(e, u, order, protocol.RejectConcealFailed)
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

		case protocol.OrderSupply:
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

// promoteFree 把到点的自由命令提升为本回合生效。排序按 (unit_id, order_id) 升序，保证确定性。
func promoteFree(e *Engine) {
	var due []*FreeEntry
	rest := make([]*FreeEntry, 0, len(e.FreeQueue))
	for _, en := range e.FreeQueue {
		if en.ReadyTurn <= e.Turn {
			due = append(due, en)
		} else {
			rest = append(rest, en)
		}
	}
	e.FreeQueue = rest

	sort.SliceStable(due, func(i, j int) bool {
		if due[i].UnitID != due[j].UnitID {
			return due[i].UnitID < due[j].UnitID
		}
		return due[i].OrderID < due[j].OrderID
	})

	for _, en := range due {
		u, ok := e.ByID[en.UnitID]
		if !ok || u.Destroyed {
			continue
		}
		switch en.Order.Type {
		case protocol.OrderEWToggle:
			applyEwToggle(e, u, en.Order)
		case protocol.OrderAirStrike:
			queueAirMission(e, u, en.Order)
		case protocol.OrderStrikeRadar:
			queueRadarMission(e, u, en.Order)
		case protocol.OrderPosture:
			u.Posture = en.Order.Value
		case protocol.OrderAbort:
			applyAbort(e, u, en.Order)
		}
	}
}

// updateNet 算连部覆盖 → in_net（R-3.5.1）。未编入机动连的单位挂营部。
func updateNet(e *Engine) {
	for _, u := range sortedUnits(e) {
		if isBattalionHq(u) {
			u.InNet = true
			continue
		}
		var anchor *Unit
		for _, h := range sortedUnits(e) {
			if h.Side != u.Side {
				continue
			}
			if u.Co != "" {
				if h.Co == u.Co && isCompanyHq(h) {
					anchor = h
					break
				}
			} else if isBattalionHq(h) {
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

// pendingShot 是一次待结算的直射。相位内先全部算完再统一应用（R-3.1）。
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
			rejectOrder(e, u, order, protocol.RejectUnitDestroyed)
			continue
		}
		// R-4.4：同格不适用直射，交给压制相位的混战
		if target.Pos.Equal(u.Pos) {
			continue
		}

		vis := VisibilityOf(e, u.Side, target.ID)
		if vis == "" {
			rejectOrder(e, u, order, protocol.RejectNoLOS)
			continue
		}

		// last_known 只能对着**过期位置**做压制射击（R-1.4.5），不能读真实坐标
		aimPos := target.Pos
		if vis == protocol.ConfidenceLastKnown {
			if rec, ok := e.Sight[u.Side][target.ID]; ok && rec != nil {
				aimPos = rec.Pos
			}
		}
		if !HasLOS(e.Map, u.Pos, aimPos) {
			rejectOrder(e, u, order, protocol.RejectNoLOS)
			continue
		}

		ammo := order.Ammo
		if ammo == "" {
			ammo = protocol.AmmoHE // R-4.6：未指定默认 HE
		}
		weapon := SelectWeapon(u, ammo)
		if weapon == nil {
			rejectOrder(e, u, order, protocol.RejectInsufficientAmmo)
			continue
		}
		if u.Ammo[ammo] <= 0 {
			rejectOrder(e, u, order, protocol.RejectInsufficientAmmo)
			continue
		}
		rangeHex := protocol.Distance(u.Pos, aimPos)
		if rangeHex > weapon.RangeM/100 {
			rejectOrder(e, u, order, protocol.RejectOutOfRange)
			continue
		}

		u.Ammo[ammo]--
		u.FiredThisTurn = true
		shots = append(shots, pendingShot{
			shooter: u, target: target, weapon: weapon, ammo: ammo,
			rangeHex: rangeHex, visibility: vis, hasty: false,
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
	if !ok || rec == nil || rank(conf) > rank(rec.Confidence) {
		e.Sight[toSide][u.ID] = &SightRecord{
			Confidence: conf, Pos: u.Pos, LastSeenTurn: e.Turn, Stale: false,
		}
		return
	}
	rec.Pos = u.Pos
	rec.LastSeenTurn = e.Turn
	rec.Stale = false
}

// ---------------------------------------------------------------------------
// 相位 2：移动 + 机会射击 + 对空
// ---------------------------------------------------------------------------

func phaseMovement(e *Engine) {
	for _, u := range sortedUnits(e) {
		u.MP = allowance(u)
	}

	// R-2.9：上回合被干扰的无人机，本回合移动相位被迫向外挪 1 格
	// 用 JamPrevTurn 而不是 JamSeenTurn：后者在 tickUavJamming 里已被刷新成本回合值。
	for _, u := range sortedUnits(e) {
		if !u.IsUav {
			continue
		}
		if u.JamPrevTurn != e.Turn-1 {
			continue
		}
		if !inEnemyZone(e, u.Side, u.Pos) {
			continue
		}
		out := outwardStep(e, u)
		if out[0] < 0 {
			continue
		}
		prev := u.Pos
		u.Pos = out
		u.MovedThisTurn = true
		u.Facing = int(math.Round(Bearing(prev, out)))
		pushEvent(e, Event{"type": "uav_forced_out", "unit": u.ID, "pos": out})
	}

	const maxSteps = 12
	for step := 0; step < maxSteps; step++ {
		var movers []*Unit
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

			if isInf(cost) || math.IsNaN(cost) {
				var act protocol.Order
				if u.Active != nil {
					act = *u.Active
				}
				rejectOrder(e, u, act, protocol.RejectInvalidPath)
				u.MoveQueue = nil
				continue
			}
			// 行军态的机动加成已经在 allowance() 里乘到 MP 上了，这里不能再除一次
			eff := cost
			if eff > u.MP+1e-9 {
				u.MoveQueue = nil // 本回合走不到了，下回合重新下命令
				continue
			}
			// R-2.9 硬边界：无人机在敌方禁飞区边缘终止，不能穿越
			if u.IsUav && inEnemyZone(e, u.Side, next) {
				var act protocol.Order
				if u.Active != nil {
					act = *u.Active
				}
				rejectOrder(e, u, act, protocol.RejectUAVJammed)
				u.MoveQueue = nil
				continue
			}
			if !u.IsUav && stackCount(e, next, u.Side) >= protocol.StackLimit {
				var act protocol.Order
				if u.Active != nil {
					act = *u.Active
				}
				rejectOrder(e, u, act, protocol.RejectStackFull)
				u.MoveQueue = nil
				continue
			}
			if !e.Map.InBounds(next) {
				u.MoveQueue = nil
				continue
			}

			prev := u.Pos
			u.Pos = next
			u.MP -= eff
			u.MoveQueue = u.MoveQueue[1:]
			u.MovedThisTurn = true
			u.Concealed = false // R-2.7 移动即刻解除隐蔽
			u.Facing = int(math.Round(Bearing(prev, next)))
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

	// R-4.5：对空裁决在移动相位结束时做
	phaseAirDefense(e)
}

// outwardStep 让无人机往外挪一格：选离最近敌方干扰组最远、且不在任何禁飞区内的邻格。
// 没有可用邻格时返回 {-1,-1}（地图内不可能出现的坐标）。
func outwardStep(e *Engine, u *Unit) protocol.Pos {
	jammers := enemyJammers(e, u.Side)
	type cand struct {
		p protocol.Pos
		d int
	}
	var cands []cand
	for _, p := range protocol.Neighbors(u.Pos) {
		if !e.Map.InBounds(p) || inEnemyZone(e, u.Side, p) {
			continue
		}
		nearest := math.MaxInt
		for _, j := range jammers {
			if d := protocol.Distance(j.Pos, p); d < nearest {
				nearest = d
			}
		}
		cands = append(cands, cand{p: p, d: nearest})
	}
	if len(cands) == 0 {
		return protocol.Pos{-1, -1}
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].d != cands[j].d {
			return cands[i].d > cands[j].d
		}
		if cands[i].p[0] != cands[j].p[0] {
			return cands[i].p[0] < cands[j].p[0]
		}
		return cands[i].p[1] < cands[j].p[1]
	})
	return cands[0].p
}

// uavMoveMP 是无人机的每回合移动力：小型 6 格 / 中大型 10 格（R-2.9）。
// 小型机判定口径：catalog 的 role / special（RULES 未逐型号给定）。
func uavMoveMP(u *Unit) float64 {
	for _, r := range UAV.SmallRoles {
		if u.Role == r {
			return float64(UAV.MPSmall)
		}
	}
	for _, s := range u.Special {
		for _, want := range UAV.SmallSpecials {
			if s == want {
				return float64(UAV.MPSmall)
			}
		}
	}
	return float64(UAV.MPMedium)
}

// allowance 是单位本回合的移动力（R-1.2 / R-2.5 / R-2.4）。
func allowance(u *Unit) float64 {
	dom := domainOf(u)
	if dom == "air" {
		return uavMoveMP(u)
	}
	var mp float64
	if dom == "inf" {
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

// stepCost 是走进某一格的移动力消耗。空中单位不受地面地形限制（R-2.9）。
func stepCost(e *Engine, u *Unit, p protocol.Pos) float64 {
	if domainOf(u) == "air" {
		return 1
	}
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
		rank int
	}
	var cands []cand
	for _, p := range protocol.Neighbors(u.Pos) {
		if !e.Map.InBounds(p) {
			continue
		}
		c := stepCost(e, u, p)
		if isInf(c) || math.IsNaN(c) {
			continue
		}
		cands = append(cands, cand{pos: p, rank: (p[1] - u.Pos[1]) * dir})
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

// phaseAirDefense 是对空裁决（R-4.5）。
// 防空单位不暴露自身位置——击落事件里不带 shooter 坐标，State 也不因此把它标成 revealed。
func phaseAirDefense(e *Engine) {
	var shooters []*Unit
	for _, u := range sortedUnits(e) {
		if u.AdActive {
			shooters = append(shooters, u)
		}
	}
	if len(shooters) == 0 {
		return
	}
	var uavs []*Unit
	for _, u := range sortedUnits(e) {
		if u.IsUav {
			uavs = append(uavs, u)
		}
	}
	if len(uavs) == 0 {
		return
	}

	adjudicated := map[string]bool{}
	for _, r := range resolveAirDefense(e, shooters, uavs, adjudicated) {
		uav, ok := e.ByID[r.Uav]
		// 友军裁决不占名额，同一架无人机可能被友军与敌方各裁决一次；
		// 若前一发已把它打下来，后一发不该再记一条命中事件。
		if !ok || uav.Destroyed {
			continue
		}
		pushEvent(e, Event{
			"type": "air_defense", "shooter": r.Shooter, "uav": r.Uav,
			"range": r.Range, "hit": r.Hit,
		})
		if !r.Hit {
			continue
		}
		loseUav(e, uav, "shot_down")
	}
}

// ---------------------------------------------------------------------------
// 相位 3：压制
// ---------------------------------------------------------------------------

func phaseSuppression(e *Engine) {
	// 第 1 步：同格混战（R-4.4）。空中单位不进混战
	type hexGroup struct {
		pos       protocol.Pos
		blue, red []*Unit
	}
	groups := map[string]*hexGroup{}
	var keys []string
	for _, u := range sortedUnits(e) {
		if domainOf(u) == "air" {
			continue
		}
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
		applyCqb(e, g.pos, res)
	}

	// 第 2 步：累积压制
	for _, u := range sortedUnits(e) {
		if add := e.suppBuffer[u.ID]; add > 0 {
			u.Suppression = clamp01(u.Suppression + add)
		}
		e.suppBuffer[u.ID] = 0
	}

	// 第 3 步：凝聚力（空中单位没有凝聚力）
	for _, u := range sortedUnits(e) {
		if domainOf(u) == "air" {
			continue
		}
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

	// 第 5 步：溃散后撤（R-3.3 / R-3.5.2：这里只后撤，不清零 routTurns，恢复在回合末判定）
	for _, u := range sortedUnits(e) {
		if u.Cohesion != protocol.CohesionRout || domainOf(u) == "air" {
			continue
		}
		if back, ok := retreatStep(e, u); ok {
			u.Pos = back
		}
	}

	// 目标点控制（R-1.3：压制相位之后结算）
	updateObjectives(e)
}

func applyCqb(e *Engine, pos protocol.Pos, res CQBOutcome) {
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
	// R-2.3.2：0 人步兵已经不是单位，直接判歼灭
	if n <= 0 {
		killUnit(e, u, other(u.Side))
		return
	}
	if n >= 5 {
		return
	}

	switch {
	case n == 4 && u.Form == protocol.FormSquad:
		splitSquad(e, u)
	case n == 3 && u.Form != protocol.FormTeam:
		u.Form = protocol.FormTeam
		u.Parent = u.ID
		u.Strength = 3
		demoteCohesion(e, u)
		pushEvent(e, Event{"type": "reform", "unit": u.ID, "form": "team", "strength": 3})
	case n == 2 && u.Form == protocol.FormSquad:
		u.Form = protocol.FormTeam
		u.Parent = u.ID
		u.Strength = 2
		demoteCohesion(e, u)
		pushEvent(e, Event{"type": "reform", "unit": u.ID, "form": "team", "strength": 2})
	case n == 1 && u.Form != protocol.FormStraggler:
		u.Form = protocol.FormStraggler
		u.Parent = u.ID
		u.Strength = 1
		demoteCohesion(e, u)
		pushEvent(e, Event{"type": "reform", "unit": u.ID, "form": "straggler", "strength": 1})
	}
}

// demoteCohesion 是降级后的凝聚力与隐蔽（R-2.3.4）。
//
// 只有 formed 才会降为 shaken；已经是 rout/shaken 的不再往下掉。
// 无论原状态如何，降级都解除隐蔽——散开的小组不可能还藏着。
func demoteCohesion(e *Engine, u *Unit) {
	if u.Cohesion == protocol.CohesionFormed {
		u.Cohesion = protocol.CohesionShaken
		u.CohesionTurn = e.Turn
	}
	u.Concealed = false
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
	demoteCohesion(e, u) // R-2.3.4：只有 formed 转 shaken，rout 保持 rout；同时解除隐蔽

	// twin 在 u 改完之后才复制，所以凝聚力 / 隐蔽 / 轻武器分配都继承自 a 组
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
	twin.LaunchedThisTurn = false
	twin.AdActive = false

	e.Units = append(e.Units, twin)
	sort.Slice(e.Units, func(i, j int) bool { return e.Units[i].ID < e.Units[j].ID })
	e.ByID[twin.ID] = twin

	pushEvent(e, Event{"type": "split", "unit": u.ID, "into": []string{u.ID, twin.ID}, "strength": 2})

	// R-2.8：解体导致超限 → 把多出来的推到相邻空格
	resolveStackOverflow(e, u.Pos, u.Side)
}

// resolveStackOverflow 把超限的堆叠推到相邻空格（无人机不占地面堆叠）。
func resolveStackOverflow(e *Engine, pos protocol.Pos, side string) {
	var here []*Unit
	for _, x := range sortedUnits(e) {
		if !x.IsUav && x.Side == side && x.Pos.Equal(pos) {
			here = append(here, x)
		}
	}
	if len(here) <= protocol.StackLimit {
		return
	}
	// sortedUnits 已按 id 升序，here 因此有序：前 StackLimit 个留在原格
	for _, u := range here[protocol.StackLimit:] {
		var cands []protocol.Pos
		for _, p := range protocol.Neighbors(pos) {
			if !e.Map.InBounds(p) {
				continue
			}
			if stackCount(e, p, side) >= protocol.StackLimit {
				continue
			}
			c := stepCost(e, u, p)
			if isInf(c) || math.IsNaN(c) {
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
// 工具
// ---------------------------------------------------------------------------

func killUnit(e *Engine, u *Unit, bySide string) {
	if u.Destroyed {
		return
	}
	if u.IsUav {
		loseUav(e, u, "destroyed")
		return
	}
	eq := eqOf(u) // 先算当量再清零人数
	u.Destroyed = true
	if domainOf(u) == "inf" {
		u.Strength = 0
	}
	e.DefeatedEq[other(u.Side)] += eq
	recordLoss(e, u)
	// 操作组被毁 → 其控制的所有在空无人机失控坠毁
	if isOperator(u) {
		crashUavsOf(e, u)
	}
	pushEvent(e, Event{"type": "kill", "unit": u.ID, "by": bySide, "eq": round2(eq)})
}

// recordLoss 是 R-7.4 减分：按**单位**计（不按 eq 当量）。
func recordLoss(e *Engine, u *Unit) {
	l := e.Stats.Losses[u.Side]
	if domainOf(u) == "inf" {
		l.Infantry++
	}
	if u.Class == protocol.ClassArmor {
		l.Armor++
	}
	if HasIndirectCapability(u) {
		l.Battery++
	}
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

// stackCount 数某格某方的堆叠数；无人机不占地面堆叠。
func stackCount(e *Engine, pos protocol.Pos, side string) int {
	n := 0
	for _, u := range e.Units {
		if !u.Destroyed && !u.IsUav && u.Side == side && u.Pos.Equal(pos) {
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
