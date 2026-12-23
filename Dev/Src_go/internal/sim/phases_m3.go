package sim

import (
	"sort"
	"strconv"

	"firefight/internal/data"
	"firefight/internal/protocol"
)

// ============================================================================
// M3：电战 / 无人机 / 空袭 / 雷达打击 / 禁盲打 / 两层偏差 / 新计分
// 语义来源：Dev/Exp_js/src/sim/engine.js（逐函数一对一移植）
// ============================================================================

// tickOperators 操作组整备倒计时（R-2.9）。
func tickOperators(e *Engine) {
	for _, u := range sortedUnits(e) {
		if u.Refit > 0 {
			u.Refit--
		}
	}
}

// tickUavs 无人机续航倒计时；归零自动返航，库存保留，操作组进入整备。
func tickUavs(e *Engine) {
	for _, u := range sortedUnits(e) {
		if !u.IsUav || u.Destroyed {
			continue
		}
		left := 0
		if u.EnduranceLeft != nil {
			left = *u.EnduranceLeft
		}
		left--
		u.EnduranceLeft = &left
		if left > 0 {
			continue
		}
		u.Destroyed = true
		if op, ok := e.ByID[u.Operator]; ok && !op.Destroyed {
			op.Refit = UAV.RefitTurns
		}
		pushEvent(e, Event{"type": "uav_return", "unit": u.ID, "operator": u.Operator})
	}
}

// tickUavJamming 已经处在敌方干扰区内的无人机本回合失效（R-2.9）。
// JamPrevTurn 必须保留「本回合开始前」的值：移动相位的被迫外移要据此判断上回合是否被干扰。
func tickUavJamming(e *Engine) {
	for _, u := range sortedUnits(e) {
		if !u.IsUav || u.Destroyed {
			continue
		}
		u.JamPrevTurn = u.JamSeenTurn
		u.Jammed = inEnemyZone(e, u.Side, u.Pos)
		if u.Jammed {
			u.JamSeenTurn = e.Turn
		}
	}
}

// applyEwToggle 电战开关机（R-2.9）。每回合每单位只能切一次。
func applyEwToggle(e *Engine, u *Unit, order protocol.Order) {
	if u.EW == nil {
		return
	}
	if u.EWToggledThisTurn {
		rejectOrder(e, u, order, protocol.RejectEWBusy)
		return
	}
	u.EW.On = order.On != nil && *order.On
	u.EWToggledThisTurn = true
	if u.EW.On {
		u.EWOnSinceTurn = e.Turn
	}
	pushEvent(e, Event{"type": "ew_toggle", "unit": u.ID, "role": u.EW.Role, "on": u.EW.On})
}

// enemyJammers 某方视角下「开机的敌方干扰机」列表，按单位 id 升序。
func enemyJammers(e *Engine, side string) []*Unit {
	out := []*Unit{}
	for _, u := range sortedUnits(e) {
		if u.Side == side || u.EW == nil {
			continue
		}
		if u.EW.Role != protocol.EWRoleJammer || !u.EW.On {
			continue
		}
		out = append(out, u)
	}
	return out
}

// inEnemyZone 该格是否落在敌方开机干扰机的禁飞区内。
func inEnemyZone(e *Engine, side string, pos protocol.Pos) bool {
	for _, j := range enemyJammers(e, side) {
		if protocol.Distance(j.Pos, pos) <= EW.JamRadius {
			return true
		}
	}
	return false
}

// uavSize 由平台目录判定无人机尺寸；缺目录按中型算。
func uavSize(cat *data.Platform) string {
	if cat == nil {
		return "medium"
	}
	if containsStr(UAV.SmallRoles, cat.Role) {
		return "small"
	}
	for _, s := range cat.Special {
		if containsStr(UAV.SmallSpecials, s) {
			return "small"
		}
	}
	return "medium"
}

// fallbackUavPlatform 目录里查不到型号时兜底造一个空中单位（R-2.9）。
func fallbackUavPlatform(model string) *data.Platform {
	return &data.Platform{
		ID:       model,
		Model:    model,
		Class:    "recon",
		Sensor:   "air",
		Role:     "uav",
		Mobility: data.Mobility{SpeedKmh: 200},
		Special:  []string{},
	}
}

// applyLaunchUav 放飞无人机（R-2.9）。
func applyLaunchUav(e *Engine, u *Unit, order protocol.Order) {
	model := order.Model
	if !controlsModel(u, model) {
		rejectOrder(e, u, order, protocol.RejectUAVModelMismatch)
		return
	}
	if e.UavStock[u.Side][model] <= 0 {
		rejectOrder(e, u, order, protocol.RejectUAVStockEmpty)
		return
	}
	if u.Refit > 0 || u.LaunchedThisTurn || hasAirborneUav(e, u) {
		rejectOrder(e, u, order, protocol.RejectUAVBusy)
		return
	}

	cat := e.UavCatalog[model]
	if cat == nil && e.Catalog != nil {
		if p, ok := e.Catalog.Platform(model); ok {
			cat = p
		}
	}
	if cat == nil {
		cat = fallbackUavPlatform(model)
	}
	size := uavSize(cat)
	endurance := UAV.EnduranceMedium
	if size == "small" {
		endurance = UAV.EnduranceSmall
	}

	u.LaunchCount++
	uavID := u.ID + "-u" + strconv.Itoa(u.LaunchCount)
	uav := &Unit{
		ID:            uavID,
		Side:          u.Side,
		Kind:          model, // 无人机用型号当 kind，损失时按型号扣库存
		Pos:           u.Pos,
		Class:         cat.Class,
		Country:       cat.Country,
		Role:          cat.Role,
		Sensor:        cat.Sensor,
		SpeedKmh:      cat.Mobility.SpeedKmh,
		Amphibious:    cat.Mobility.Amphibious,
		Armor:         cat.ArmorMM,
		Special:       append([]string(nil), cat.Special...),
		Controls:      cat.Controls,
		Weapons:       []Weapon{},
		Ammo:          map[string]int{},
		IsUav:         true,
		Operator:      u.ID,
		EnduranceLeft: &endurance,
	}
	uav.hydrate()
	uav.Facing = u.Facing

	e.Units = append(e.Units, uav)
	// 保持 e.Units 按 id 升序，保证后续所有「按序遍历」的确定性
	sort.Slice(e.Units, func(i, j int) bool { return e.Units[i].ID < e.Units[j].ID })
	e.ByID[uavID] = uav

	u.LaunchedThisTurn = true
	act := order
	u.Active = &act

	pushEvent(e, Event{
		"type": "uav_launch", "unit": u.ID, "uav": uav.ID,
		"model": model, "size": size, "endurance": *uav.EnduranceLeft,
	})
}

// loseUav 无人机损失：库存 -1，敌方获得操作组所在格的 L2 情报（R-2.9）。
func loseUav(e *Engine, u *Unit, cause string) {
	if u.Destroyed {
		return
	}
	u.Destroyed = true
	stock := e.UavStock[u.Side]
	n := stock[u.Kind] - 1
	if n < 0 {
		n = 0
	}
	stock[u.Kind] = n

	if op, ok := e.ByID[u.Operator]; ok && !op.Destroyed {
		createIntel(e, other(u.Side), IntelParams{
			Level:    protocol.IntelL2,
			Source:   protocol.IntelSourceUAVLoss,
			TargetID: op.ID,
			TruePos:  op.Pos,
		})
	}
	pushEvent(e, Event{"type": "uav_lost", "unit": u.ID, "operator": u.Operator, "cause": cause})
}

// crashUavsOf 操作组被毁时，其在空无人机全部坠毁。
func crashUavsOf(e *Engine, operator *Unit) {
	for _, u := range e.Units {
		if !u.IsUav || u.Destroyed || u.Operator != operator.ID {
			continue
		}
		loseUav(e, u, "operator_destroyed")
	}
}

// canDesignate 步兵目视标定条件（R-1.4.7）：成型、有视线、在探测距离内、
// 目标不是「最后已知」残影、不被城镇/森林遮蔽（贴身 1 格豁免）。
func canDesignate(e *Engine, side string, observer, target *Unit) bool {
	if !observer.HasForm() {
		return false
	}
	d := protocol.Distance(observer.Pos, target.Pos)
	if !HasLOS(e.Map, observer.Pos, target.Pos) {
		return false
	}
	r := DetectRange(e, observer, target)
	if r <= 0 || d > r {
		return false
	}
	vis, ok := e.Sight[side][target.ID]
	if !ok || vis.Confidence == protocol.ConfidenceLastKnown {
		return false
	}
	if containsStr(Indication.L2BlindTerrain, e.Map.Code(target.Pos)) && d > Indication.L2BlindExemptRange {
		return false
	}
	return true
}

// applyGuide 步兵目视标定（v0.11）：只产出 L2 情报，不再提供命中加成。
func applyGuide(e *Engine, u *Unit, order protocol.Order) {
	target, ok := e.ByID[order.Target]
	if !ok || target.Destroyed || target.Side == u.Side {
		rejectOrder(e, u, order, protocol.RejectUnitDestroyed)
		return
	}
	if !canDesignate(e, u.Side, u, target) {
		rejectOrder(e, u, order, protocol.RejectL2Blocked)
		return
	}
	act := order
	u.Active = &act
	createIntel(e, u.Side, IntelParams{
		Level:    protocol.IntelL2,
		Source:   protocol.IntelSourceInfDesignate,
		TargetID: target.ID,
		TruePos:  target.Pos,
	})
}

// queueIndirect 排队间瞄 / 烟幕任务（R-1.4.7 禁盲打 + R-4.6 下达即出库）。
func queueIndirect(e *Engine, u *Unit, order protocol.Order) {
	if !HasIndirectCapability(u) {
		rejectOrder(e, u, order, protocol.RejectOutOfRange)
		return
	}

	isSmoke := order.Ammo == protocol.AmmoSmoke
	var intel *IntelEntry
	if isSmoke {
		// 烟幕不走 checkIndication，但 v2 协议没有 target_pos，瞄准点仍只能取情报的 approx_pos
		if order.Indication != nil {
			for _, x := range e.Intel[u.Side] {
				if x.ID == order.Indication.IntelID {
					intel = x
					break
				}
			}
		}
		if intel == nil {
			rejectOrder(e, u, order, protocol.RejectNoIndication)
			return
		}
	} else {
		chk := checkIndication(e, u.Side, order, e.Turn)
		if !chk.OK {
			rejectOrder(e, u, order, chk.Reason)
			return
		}
		intel = chk.Intel
	}

	aim := intel.ApproxPos

	// 取射程最远的间瞄武器；并列时保持 u.Weapons 的原始顺序（与 JS 稳定排序一致）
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
		rejectOrder(e, u, order, protocol.RejectOutOfRange)
		return
	}

	ammoType := protocol.AmmoHE
	if isSmoke {
		ammoType = protocol.AmmoSmoke
	}
	rounds := 1
	if order.Rounds != nil {
		rounds = *order.Rounds
	}
	if have := u.Ammo[ammoType]; rounds > have {
		rounds = have
	}
	if rounds <= 0 {
		rejectOrder(e, u, order, protocol.RejectInsufficientAmmo)
		return
	}
	if protocol.Distance(u.Pos, aim) > weapon.RangeM/100 {
		rejectOrder(e, u, order, protocol.RejectOutOfRange)
		return
	}

	// R-5.2 友伤预警：瞄准点半径内有友军且未显式接受 → 拒绝
	if !isSmoke {
		accept := order.AcceptFratricide != nil && *order.AcceptFratricide
		blocked := false
		for _, x := range e.Units {
			if x.Destroyed || x.Side != u.Side {
				continue
			}
			if protocol.Distance(x.Pos, aim) <= Indirect.FFWarningRadius {
				blocked = true
				break
			}
		}
		if blocked && !accept {
			rejectOrder(e, u, order, protocol.RejectFFBlocked)
			return
		}
	}

	// R-4.6：全部校验通过后才出库扣除并占用主行动；被拒绝的命令不消耗 move-or-fire
	u.Ammo[ammoType] -= rounds
	u.FiredThisTurn = true

	repeat := u.LastAimKey == aim.Key()
	u.LastAimKey = aim.Key()

	kind := "indirect"
	if isSmoke {
		kind = "smoke"
	}
	e.Missions = append(e.Missions, &Mission{
		ID:               u.ID + "-m" + strconv.Itoa(e.Turn),
		OrderID:          order.ID,
		Side:             u.Side,
		Shooter:          u.ID,
		ShooterPos:       u.Pos,
		Weapon:           *weapon,
		Rounds:           rounds,
		Aim:              aim,
		Level:            intel.Level,
		IntelID:          intel.ID,
		TargetID:         intel.TargetID,
		ArriveTurn:       e.Turn + 1,
		Kind:             kind,
		Repeat:           repeat,
		AcceptFratricide: order.AcceptFratricide != nil && *order.AcceptFratricide,
		AbortIfWarning:   order.AbortIfWarning == nil || *order.AbortIfWarning,
	})
	pushEvent(e, Event{
		"type": "mission-queued", "unit": u.ID, "aim": aim, "rounds": rounds,
		"arrive": e.Turn + 1, "kind": kind, "level": intel.Level,
	})
}

// queueAirMission 排队空袭任务（R-4.5）：营部、架次、指示都齐才放行。
func queueAirMission(e *Engine, u *Unit, order protocol.Order) {
	if !isBattalionHq(u) {
		rejectOrder(e, u, order, protocol.RejectNotHQ)
		return
	}
	air := e.Air[u.Side]
	if air.UsedThisTurn {
		rejectOrder(e, u, order, protocol.RejectNoSortie)
		return
	}
	fighter := readyFighter(air)
	if fighter == nil {
		rejectOrder(e, u, order, protocol.RejectAirCooldown)
		return
	}
	chk := checkIndication(e, u.Side, order, e.Turn)
	if !chk.OK {
		rejectOrder(e, u, order, chk.Reason)
		return
	}

	sendFighter(fighter)
	air.UsedThisTurn = true

	intel := chk.Intel
	pen := 90
	m := &Mission{
		ID:      u.ID + "-air" + strconv.Itoa(e.Turn),
		OrderID: order.ID,
		Side:    u.Side,
		Shooter: u.ID,
		Fighter: fighter.ID,
		// 空袭是离场支援：不占本单位弹药，只耗架次；威力按航空炸弹算
		Weapon: Weapon{
			ID: "air_bomb", Kind: "rocket", Model: "航空炸弹",
			Caliber: "250mm", RangeM: 999999, PenMM: &pen,
		},
		Rounds:           1,
		Aim:              intel.ApproxPos,
		Level:            intel.Level,
		IntelID:          intel.ID,
		TargetID:         intel.TargetID,
		ArriveTurn:       e.Turn + 1,
		Kind:             "air",
		AcceptFratricide: order.AcceptFratricide != nil && *order.AcceptFratricide,
		AbortIfWarning:   order.AbortIfWarning == nil || *order.AbortIfWarning,
	}
	e.Missions = append(e.Missions, m)
	pushEvent(e, Event{
		"type": "mission-queued", "unit": u.ID, "aim": m.Aim, "rounds": 1,
		"arrive": e.Turn + 1, "kind": "air", "level": intel.Level, "fighter": fighter.ID,
	})
}

// queueRadarMission 排队雷达打击任务（R-4.8）：只需要架次与就绪战机，不要求指示。
func queueRadarMission(e *Engine, u *Unit, order protocol.Order) {
	if !isBattalionHq(u) {
		rejectOrder(e, u, order, protocol.RejectNotHQ)
		return
	}
	air := e.Air[u.Side]
	// 这里只看「已经真的出击过」：入口的 reservedThisTurn 正是本条命令自己占的位
	if air.UsedThisTurn {
		rejectOrder(e, u, order, protocol.RejectNoSortie)
		return
	}
	fighter := readyFighter(air)
	if fighter == nil {
		rejectOrder(e, u, order, protocol.RejectAirCooldown)
		return
	}
	radar := findRadar(e, order.RadarID)
	if radar == nil || radar.Status == protocol.RadarDestroyed || radar.Side == u.Side {
		rejectOrder(e, u, order, protocol.RejectRadarGone)
		return
	}

	sendFighter(fighter)
	air.UsedThisTurn = true

	e.Missions = append(e.Missions, &Mission{
		ID:         u.ID + "-radar" + strconv.Itoa(e.Turn),
		OrderID:    order.ID,
		Side:       u.Side,
		Shooter:    u.ID,
		Fighter:    fighter.ID,
		RadarID:    radar.ID,
		ArriveTurn: e.Turn + 1,
		Kind:       "radar",
	})
	pushEvent(e, Event{
		"type": "mission-queued", "unit": u.ID, "radar": radar.ID,
		"arrive": e.Turn + 1, "kind": "radar", "fighter": fighter.ID,
	})
}

// applyAbort 撤销尚未结算的任务（R-4.6）：间瞄返还已出库弹药，空袭只耗架次不返。
func applyAbort(e *Engine, u *Unit, order protocol.Order) {
	kept := make([]*Mission, 0, len(e.Missions))
	cancelled := 0
	for _, m := range e.Missions {
		// R-9.3：order_id 由选手自由命名，只在本方任务内匹配，避免跨方撤销
		if m.Side != u.Side || m.OrderID != order.OrderID {
			kept = append(kept, m)
			continue
		}
		cancelled++
		if m.Kind == "indirect" || m.Kind == "smoke" {
			if shooter, ok := e.ByID[m.Shooter]; ok {
				ammoType := protocol.AmmoHE
				if m.Kind == "smoke" {
					ammoType = protocol.AmmoSmoke
				}
				shooter.Ammo[ammoType] += m.Rounds
			}
		}
	}
	e.Missions = kept
	pushEvent(e, Event{"type": "abort", "unit": u.ID, "cancelled": cancelled})
}

// phaseIndirect 结算 T-1 排队的任务：空袭 / 间瞄 / 烟幕 / 雷达打击，末尾做反炮兵捕获。
func phaseIndirect(e *Engine) {
	var due []*Mission
	rest := make([]*Mission, 0, len(e.Missions))
	for _, m := range e.Missions {
		if m.ArriveTurn == e.Turn {
			due = append(due, m)
		} else if m.ArriveTurn > e.Turn {
			rest = append(rest, m)
		}
	}
	e.Missions = rest

	sort.Slice(due, func(i, j int) bool { return due[i].ID < due[j].ID })

	var shots []*Mission
	for _, m := range due {
		if m.Kind == "radar" {
			resolveRadarMission(e, m)
			continue
		}
		fired := resolveStrike(e, m)
		if fired && m.Kind != "air" {
			shots = append(shots, m)
		}
	}

	// 间瞄在压制相位之后结算，补做一次 R-2.3.2 溃散判定
	if len(due) > 0 {
		for _, u := range sortedUnits(e) {
			if domainOf(u) != "inf" {
				continue
			}
			maybeBreakUp(e, u)
		}
	}

	// R-3.4「反炮兵捕获（本相位末尾）」
	for _, m := range shots {
		counterBatteryCapture(e, m)
	}
}

// resolveStrike 结算一次打击；返回是否真的落地（被拦截 / 中止 / 自摔都算未落地）。
func resolveStrike(e *Engine, m *Mission) bool {
	if m.Kind == "air" {
		control := airSuperiority()
		if needsAirControl(e, m.Side) {
			control = resolveAirControl(e, m.Side)
		}
		var d any
		if control.Checked {
			d = control.D
		}
		pushEvent(e, Event{
			"type": "air_control", "side": m.Side, "fighter": m.Fighter,
			"checked": control.Checked, "d": d, "result": control.Result,
		})
		if control.Result == "own_fumble" {
			markFighterLost(e, m.Side, m.Fighter)
			return false
		}
		if control.Result == "intercepted" {
			return false
		}
		if control.Result == "enemy_fumble" {
			loseEnemyFighter(e, m.Side)
		}
	}

	// R-5.2：落地前再查一次友伤预警
	if m.Kind != "smoke" && m.AbortIfWarning {
		blocked := false
		for _, x := range e.Units {
			if x.Destroyed || x.Side != m.Side {
				continue
			}
			if protocol.Distance(x.Pos, m.Aim) <= Indirect.FFWarningRadius {
				blocked = true
				break
			}
		}
		if blocked && !m.AcceptFratricide {
			pushEvent(e, Event{"type": "mission-aborted", "unit": m.Shooter, "reason": protocol.RejectFFBlocked})
			return false
		}
	}

	kind := "indirect"
	if m.Kind == "air" {
		kind = "air"
	}
	roll := rollImpact(e, m.Aim, kind, hasObserverCorrection(e, m), hasInterference(e, m), m.Repeat)
	impact := roll.Impact

	pushEvent(e, Event{
		"type": "impact", "unit": m.Shooter, "kind": m.Kind, "aim": m.Aim, "impact": impact,
		"deviation": roll.Deviation, "dir": roll.Dir, "roll": roll.Roll,
		"rounds": m.Rounds, "level": m.Level,
	})

	if m.Kind == "smoke" {
		e.Smoke[impact.Key()] = Indirect.SmokeTurns
		pushEvent(e, Event{"type": "smoke", "pos": impact, "turns": Indirect.SmokeTurns})
		return true
	}

	radius := Indirect.SplashRadius
	if m.Kind == "air" {
		radius = Indirect.AirSuppressionRadius
	}
	designatedHit := false

	for _, u := range sortedUnits(e) {
		d := protocol.Distance(u.Pos, impact)
		if d > radius {
			continue
		}
		center := d == 0
		splashFactor := Indirect.SplashFactor
		if center {
			splashFactor = 1
		}

		pk := Indirect.RoundPk
		if m.Kind == "air" {
			pk = Indirect.AirRoundPk
			// R-3.4：空袭毁伤仅中心格，邻格只吃压制；中心格再吃列偏移
			if center {
				pk *= columnShift(u)
			} else {
				pk = 0
			}
		}

		r := ResolveIndirectHit(IndirectInput{
			Target:       u,
			Weapon:       &m.Weapon,
			Rounds:       m.Rounds,
			Pk:           pk,
			SplashFactor: splashFactor,
			CoverRank:    e.Map.Cover(u.Pos),
			RNG:          e.RNG,
		})

		friendly := u.Side == m.Side
		if friendly {
			cause := protocol.FFIndirect
			if m.Kind == "air" {
				cause = protocol.FFAir
			}
			pushEvent(e, Event{"type": "friendly-fire", "unit": u.ID, "cause": cause})
		}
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
		// R-7.4「有效标定后成功打击」
		if !friendly && m.Level == protocol.IntelL2 && r.Hit && u.ID == m.TargetID {
			designatedHit = true
		}
	}

	if designatedHit {
		e.Stats.DesignatedStrikes[m.Side]++
		pushEvent(e, Event{"type": "designated_strike", "side": m.Side, "target": m.TargetID})
	}
	return true
}

// hasObserverCorrection 瞄准点附近有己方观察员可修正偏差（表 2 修正）。
func hasObserverCorrection(e *Engine, m *Mission) bool {
	for _, x := range e.Units {
		if x.Destroyed || x.Side != m.Side || x.ID == m.Shooter {
			continue
		}
		if protocol.Distance(x.Pos, m.Aim) > Deviation.ObserverRadius {
			continue
		}
		if !HasLOS(e.Map, x.Pos, m.Aim) {
			continue
		}
		return true
	}
	return false
}

// hasInterference 瞄准点被烟幕或敌方开机干扰机遮蔽（表 2 修正）。
func hasInterference(e *Engine, m *Mission) bool {
	if _, ok := e.Smoke[m.Aim.Key()]; ok {
		return true
	}
	for _, x := range e.Units {
		if x.Destroyed || x.Side == m.Side || x.EW == nil {
			continue
		}
		if x.EW.Role != protocol.EWRoleJammer || !x.EW.On {
			continue
		}
		if protocol.Distance(x.Pos, m.Aim) <= Deviation.JamRadius {
			return true
		}
	}
	return false
}

// columnShift 空袭毁伤的纵队类型偏移（R-3.4）。
func columnShift(u *Unit) float64 {
	if containsStr(Air.FacilityRoles, u.Role) {
		return Air.ColumnShift.Facility
	}
	a := u.Armor
	if a != nil && !(a.Front == nil && a.Side == nil && a.Rear == nil) {
		return Air.ColumnShift.Hard
	}
	if domainOf(u) == "inf" {
		return Air.ColumnShift.Soft
	}
	return 1
}

// counterBatteryCapture 反炮兵捕获（R-4.8）：敌方每部未毁雷达给出一份 L1 情报。
func counterBatteryCapture(e *Engine, m *Mission) {
	foe := other(m.Side)
	for _, radar := range e.Radars {
		if radar.Side != foe || radar.Status == protocol.RadarDestroyed {
			continue
		}
		createIntel(e, foe, IntelParams{
			Level:    protocol.IntelL1,
			Source:   protocol.IntelSourceCBRadar,
			TargetID: m.Shooter,
			TruePos:  m.ShooterPos,
			Mods:     cbRadarMods(radar.Status == protocol.RadarDamaged),
		})
	}
}

// resolveRadarMission 结算雷达打击（R-4.8）：制空 → 摧毁判定 → 4 架次保底。
func resolveRadarMission(e *Engine, m *Mission) {
	radar := findRadar(e, m.RadarID)
	if radar == nil || radar.Status == protocol.RadarDestroyed {
		pushEvent(e, Event{"type": "mission-aborted", "unit": m.Shooter, "reason": protocol.RejectRadarGone})
		return
	}

	// Q7：制空失败时架次照常消耗，且计入 4 架次进度
	priorSorties := radar.Sorties
	radar.Sorties = priorSorties + 1
	if radar.Sorties > Radar.GuaranteeSorties {
		radar.Sorties = Radar.GuaranteeSorties
	}

	control := airSuperiority()
	if needsAirControl(e, m.Side) {
		control = resolveAirControl(e, m.Side)
	}
	var d any
	if control.Checked {
		d = control.D
	}
	pushEvent(e, Event{
		"type": "air_control", "side": m.Side, "fighter": m.Fighter,
		"checked": control.Checked, "d": d, "result": control.Result,
	})

	terminated := false
	switch control.Result {
	case "own_fumble":
		markFighterLost(e, m.Side, m.Fighter)
		terminated = true
	case "intercepted":
		terminated = true
	case "enemy_fumble":
		loseEnemyFighter(e, m.Side)
	}

	var destroy *RadarDestroyResult
	if !terminated {
		res := resolveRadarDestroy(e, radar, control.DestroyMod, priorSorties)
		destroy = &res
		switch res.Result {
		case "miss":
			// 雷达完好
		case "damaged":
			radar.Status = protocol.RadarDamaged
		default:
			radar.Status = protocol.RadarDestroyed
			if res.Result == "destroyed_bonus" {
				e.Air[other(m.Side)].AcmPenalty += Air.BonusAcmPenalty
			}
		}
	}

	// 4 架次保底
	guaranteed := guaranteeReached(radar)
	if guaranteed {
		radar.Status = protocol.RadarDestroyed
	}

	var destroyResult, rollV, totalV any
	if destroy != nil {
		destroyResult, rollV, totalV = destroy.Result, destroy.Roll, destroy.Total
	}
	pushEvent(e, Event{
		"type": "radar_strike", "side": m.Side, "radar": radar.ID, "sorties": radar.Sorties,
		"control": control.Result, "destroy": destroyResult, "roll": rollV, "total": totalV,
		"status": radar.Status, "guaranteed": guaranteed,
	})
}

// markFighterLost 己方大失败：自己掉一架，不算击落敌机。
func markFighterLost(e *Engine, side, fighterID string) {
	air := e.Air[side]
	var f *Fighter
	for _, x := range air.Fighters {
		if x.ID == fighterID && x.Status != protocol.FighterLost {
			f = x
			break
		}
	}
	if f == nil {
		f = loseFighter(air)
	}
	if f == nil {
		return
	}
	f.Status = protocol.FighterLost
	f.CooldownLeft = 0
	e.Stats.Losses[side].Fighter++
	pushEvent(e, Event{"type": "fighter_lost", "side": side, "fighter": f.ID, "cause": "own_fumble"})
}

// loseEnemyFighter 敌方大失败：敌方掉一架，我方记一次击落。
func loseEnemyFighter(e *Engine, side string) {
	foe := other(side)
	f := loseFighter(e.Air[foe])
	if f == nil {
		return
	}
	e.Stats.Losses[foe].Fighter++
	e.Stats.EnemyFightersShotDown[side]++
	pushEvent(e, Event{"type": "fighter_lost", "side": foe, "fighter": f.ID, "cause": "enemy_fumble"})
}

// endOfTurn 回合收尾（顺序与 JS 一致）。
func endOfTurn(e *Engine) {
	// 1. 凝聚恢复
	for _, u := range sortedUnits(e) {
		if domainOf(u) == "air" {
			continue
		}
		if u.Cohesion == protocol.CohesionRout {
			if u.Suppression >= Suppression.RecoverBelow {
				u.RoutTurns = 0 // 压制没降下来，恢复计数清零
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
			u.Cohesion = protocol.CohesionFormed
			u.CohesionTurn = e.Turn
			pushEvent(e, Event{"type": "recover", "unit": u.ID, "to": "formed"})
		}
	}

	// 2. 烟幕消散
	for k, t := range e.Smoke {
		if t <= 1 {
			delete(e.Smoke, k)
		} else {
			e.Smoke[k] = t - 1
		}
	}

	// 3. R-1.4.5：视野刷新依赖本回合的 MovedThisTurn，必须先刷再清回合标志
	RefreshSight(e)

	// 4. R-2.9：开机探测组对 8 格内、开机中的敌方电战单位掷概略偏差
	generateEwIntel(e)

	// 5. 表 1 的弱信号判定要「距上次发射 / 开机多久」，先记账再清标志
	for _, u := range e.Units {
		if u.Destroyed {
			continue
		}
		if u.FiredThisTurn || (u.EW != nil && u.EW.On) {
			u.LastEmitTurn = e.Turn
		}
	}

	// 6. 清回合标志
	for _, u := range e.Units {
		u.MovedThisTurn = false
		u.FiredThisTurn = false
		u.OWUsed = false
		u.EWToggledThisTurn = false
		u.EWQueuedThisTurn = false
		u.LaunchedThisTurn = false
		u.LaunchQueuedThisTurn = false
		u.AdActive = false
	}

	// 7. 空中 / 计分 / 胜负
	tickAir(e)
	trackSurveillance(e)
	trackCoreHold(e)
	checkVictory(e)

	// 8. 本回合的拒单交给 frame 快照
	e.FrameRejections = e.Rejections
	e.Rejections = map[string][]protocol.Rejection{protocol.SideBlue: {}, protocol.SideRed: {}}
}

// trackSurveillance 持续监视计分（R-7.4）：未受干扰的无人机覆盖敌方初始区域连续若干回合。
func trackSurveillance(e *Engine) {
	for _, side := range []string{protocol.SideBlue, protocol.SideRed} {
		zone := enemyEntryRows(e, side)
		poly := zonePolygonOf(e.Map, other(side))
		covering := false
		for _, u := range e.Units {
			if !u.IsUav || u.Destroyed || u.Side != side || u.Jammed {
				continue
			}
			inZone := false
			if len(poly) >= 3 {
				inZone = PointInZone(u.Pos[0], u.Pos[1], poly)
			} else {
				inZone = u.Pos[1] >= zone[0] && u.Pos[1] <= zone[1]
			}
			if inZone {
				covering = true
				break
			}
		}
		if !covering {
			e.Stats.Surveillance[side] = 0
			continue
		}
		e.Stats.Surveillance[side]++
		if float64(e.Stats.Surveillance[side]) >= Scoring.Intel["surveillanceTurns"] {
			e.Stats.SurveillanceAwards[side]++
			e.Stats.Surveillance[side] = 0
			pushEvent(e, Event{"type": "surveillance", "side": side})
		}
	}
}

// enemyEntryRows 该方视角下敌方进场区的行区间 [lo, hi]。
func enemyEntryRows(e *Engine, side string) [2]int {
	rows := e.Map.Grid.Rows
	if side == protocol.SideBlue {
		// 蓝方的敌人（红方）从北缘进场
		return [2]int{rows - Deploy.EntryRows, rows - 1}
	}
	return [2]int{0, Deploy.EntryRows - 1}
}

// trackCoreHold 核心目标独占连续回合计数（R-7.3 V4）。
func trackCoreHold(e *Engine) {
	var cores []*Objective
	for _, o := range e.Objectives {
		if o.Kind == protocol.ObjectiveCore {
			cores = append(cores, o)
		}
	}
	if len(cores) == 0 {
		return
	}
	for _, side := range []string{protocol.SideBlue, protocol.SideRed} {
		all := true
		for _, o := range cores {
			if o.Owner != side {
				all = false
				break
			}
		}
		if all {
			e.Stats.CoreHold[side]++
		} else {
			e.Stats.CoreHold[side] = 0
		}
	}
}

// updateObjectives 目标点归属（R-1.3）：目标格 + 6 邻格，剔除无人机 / 溃散 / 掉队。
func updateObjectives(e *Engine) {
	for _, o := range e.Objectives {
		zone := make([]protocol.Pos, 0, 7)
		zone = append(zone, o.Pos)
		nb := protocol.Neighbors(o.Pos)
		zone = append(zone, nb[:]...)

		blue, red := 0, 0
		for _, u := range e.Units {
			if u.Destroyed || u.IsUav {
				continue // 无人机不占地面目标点
			}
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
			if !inZone {
				continue
			}
			if u.Side == protocol.SideBlue {
				blue++
			} else {
				red++
			}
		}

		owner := protocol.OwnerNeutral
		if blue > 0 && red == 0 {
			owner = protocol.SideBlue
		} else if red > 0 && blue == 0 {
			owner = protocol.SideRed
		}
		if owner != o.Owner {
			pushEvent(e, Event{"type": "objective", "id": o.ID, "from": o.Owner, "to": owner})
			o.Owner = owner
		}
	}
}

// checkVictory V1–V5 即时胜利（R-7.3）。
func checkVictory(e *Engine) {
	if e.Finished {
		return
	}
	triggered := map[string][]string{protocol.SideBlue: {}, protocol.SideRed: {}}

	for _, side := range []string{protocol.SideBlue, protocol.SideRed} {
		foe := other(side)
		foeInit := e.Stats.Initial[foe]

		// V1 体系瘫痪：敌方雷达全毁且干扰机全灭
		if foeInit.Radars > 0 && foeInit.Jammers > 0 {
			radarsGone := true
			for _, r := range e.Radars {
				if r.Side == foe && r.Status != protocol.RadarDestroyed {
					radarsGone = false
					break
				}
			}
			jammersGone := true
			for _, u := range e.Units {
				if !u.Destroyed && u.Side == foe && u.EW != nil && u.EW.Role == protocol.EWRoleJammer {
					jammersGone = false
					break
				}
			}
			if radarsGone && jammersGone {
				triggered[side] = append(triggered[side], "V1")
			}
		}

		// V2 斩首：敌方营部全灭
		if foeInit.HQ > 0 {
			alive := false
			for _, u := range e.Units {
				if !u.Destroyed && u.Side == foe && isBattalionHq(u) {
					alive = true
					break
				}
			}
			if !alive {
				triggered[side] = append(triggered[side], "V2")
			}
		}

		// V3 制空碾压：敌机清零且己方仍有保底架数
		if foeInit.Fighters > 0 && airCount(e.Air[foe]) == 0 &&
			airCount(e.Air[side]) >= Scoring.Victory.MinOwnFighters {
			triggered[side] = append(triggered[side], "V3")
		}

		// V4 城镇夺控：全部核心目标独占若干回合（仅争夺剧本启用；攻守/反击/突破局由想定 win_condition 判胜负）
		isContested := e.ScenarioMode == "" || e.ScenarioMode == ModeContested
		if isContested && e.Stats.CoreHold[side] >= Scoring.Victory.CoreHoldTurns {
			triggered[side] = append(triggered[side], "V4")
		}

		// V5 全歼：敌方战斗单位全灭
		if foeInit.Combat > 0 {
			alive := false
			for _, u := range e.Units {
				if !u.Destroyed && u.Side == foe && isCombatUnit(u) {
					alive = true
					break
				}
			}
			if !alive {
				triggered[side] = append(triggered[side], "V5")
			}
		}
	}

	blue := len(triggered[protocol.SideBlue]) > 0
	red := len(triggered[protocol.SideRed]) > 0
	if !blue && !red {
		return
	}

	e.Finished = true
	if blue && red {
		e.Winner = "draw"
		e.Verdict = "draw"
	} else {
		side := protocol.SideBlue
		if !blue {
			side = protocol.SideRed
		}
		e.Winner = side
		e.Verdict = triggered[side][0]
	}
	pushEvent(e, Event{"type": "victory", "winner": e.Winner, "verdict": e.Verdict, "triggered": triggered})
}
