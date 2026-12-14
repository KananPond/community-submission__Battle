package sim

import (
	"math"
	"sort"

	"firefight/internal/protocol"
)

// 观察层（R-1.4 侦察 / R-2.9 电磁探测）：谁看得见谁、看到什么级别。

// observerSensor 取观察者的传感器等级，缺省按光学算。
func observerSensor(u *Unit) string {
	if u.Sensor == "" {
		return protocol.SensorOptic
	}
	return u.Sensor
}

// RefreshSight 统一刷新双方视野（R-1.4.5：四相位全部结算完毕后刷一次）。
func RefreshSight(e *Engine) {
	for _, side := range []string{protocol.SideBlue, protocol.SideRed} {
		prev := e.Sight[side]
		next := map[string]*SightRecord{}

		// R-2.9：被干扰的无人机本回合不提供观察；目标侧不过滤（被干扰的照样能被打）
		observers := make([]*Unit, 0, len(e.Units))
		targets := make([]*Unit, 0, len(e.Units))
		for _, u := range e.Units {
			if u.Destroyed {
				continue
			}
			if u.Side == side {
				if !u.Jammed {
					observers = append(observers, u)
				}
				continue
			}
			targets = append(targets, u)
		}
		// 滞后判定取「第一个满足条件的观察者」，所以顺序必须确定（R-3.6）
		sort.Slice(observers, func(i, j int) bool { return observers[i].ID < observers[j].ID })
		sort.Slice(targets, func(i, j int) bool { return targets[i].ID < targets[j].ID })

		for _, t := range targets {
			best := ""
			for _, o := range observers {
				r := DetectRange(e, o, t)
				if r <= 0 {
					continue
				}
				dist := protocol.Distance(o.Pos, t.Pos)
				if dist > r {
					continue
				}
				// R-2.9：air 传感器不受地面地形遮蔽影响
				if observerSensor(o) != protocol.SensorAir && !HasLOS(e.Map, o.Pos, t.Pos) {
					continue
				}
				conf := protocol.ConfidenceDetected
				if float64(dist) <= float64(r)*Detection.IdentifyFactor {
					conf = protocol.ConfidenceIdentified
				}
				if best == "" || rank(conf) > rank(best) {
					best = conf
				}
			}

			forced := e.Revealed[side][t.ID]
			old, hasOld := prev[t.ID]

			// 滞后（R-1.4.5）：上回合已发现，本回合即使略微超出 20% 以内仍保持
			held := ""
			if best == "" && hasOld && !old.Stale &&
				old.Confidence != protocol.ConfidenceLastKnown && len(observers) > 0 {
				for _, o := range observers {
					r := DetectRange(e, o, t)
					if r <= 0 {
						continue
					}
					air := observerSensor(o) == protocol.SensorAir
					if float64(protocol.Distance(o.Pos, t.Pos)) <= float64(r)*Detection.Hysteresis &&
						(air || HasLOS(e.Map, o.Pos, t.Pos)) {
						held = protocol.ConfidenceDetected
						break
					}
				}
			}

			switch {
			case best != "":
				next[t.ID] = &SightRecord{Confidence: best, Pos: t.Pos, LastSeenTurn: e.Turn}
			case held != "":
				next[t.ID] = &SightRecord{Confidence: held, Pos: t.Pos, LastSeenTurn: e.Turn}
			case forced:
				next[t.ID] = &SightRecord{Confidence: protocol.ConfidenceDetected, Pos: t.Pos, LastSeenTurn: e.Turn}
			case hasOld && e.Turn-old.LastSeenTurn <= Detection.MemoryTurns:
				next[t.ID] = &SightRecord{
					Confidence: protocol.ConfidenceLastKnown, Pos: old.Pos,
					LastSeenTurn: old.LastSeenTurn, Stale: true,
				}
			}
		}

		// 已存在但本回合没被重新发现的：转为 last_known，超期丢弃。
		// 每条记录独立处理，遍历顺序不影响 next 的内容。
		for id, rec := range prev {
			if _, ok := next[id]; ok {
				continue
			}
			t, ok := e.ByID[id]
			if !ok || t.Destroyed {
				continue
			}
			if e.Turn-rec.LastSeenTurn <= Detection.MemoryTurns {
				next[id] = &SightRecord{
					Confidence: protocol.ConfidenceLastKnown, Pos: rec.Pos,
					LastSeenTurn: rec.LastSeenTurn, Stale: true,
				}
			}
		}

		e.Sight[side] = next
	}
}

// DetectRange 返回观察者对该目标的有效发现距离（格）。
// 综合传感器、目标状态、地形、隐蔽；0 表示结构上不可见（如雷达对静止步兵）。
func DetectRange(e *Engine, observer, target *Unit) int {
	sensor := observerSensor(observer)
	tgtClass := domainOf(target)
	moving := target.MovedThisTurn

	// 隐蔽：只有光学、且 ≤2 格才有机会（R-2.7）
	if target.Concealed {
		if sensor != protocol.SensorOptic {
			return 0
		}
		return Detection.ConcealedOpticRange
	}

	// R-2.9 顶部遮蔽：air 传感器看不到 U / F 格内部
	if sensor == protocol.SensorAir && containsStr(Detection.AirBlindTerrain, e.Map.Code(target.Pos)) {
		return 0
	}

	table, ok := Detection.Range[sensor]
	if !ok {
		table = Detection.Range[protocol.SensorOptic]
	}
	var r float64
	switch tgtClass {
	case "inf":
		if moving {
			r = float64(table.InfMove)
		} else {
			r = float64(table.InfStill)
		}
	case "air":
		// 空中目标不分静动，一律按车辆静止档（16 格）
		r = float64(table.VehStill)
	default:
		if moving {
			r = float64(table.VehMove)
		} else {
			r = float64(table.VehStill)
		}
	}
	if r <= 0 {
		return 0 // 雷达对静止步兵无效
	}

	// R-1.4.2 距离修正：目标在树林 / 建筑群
	switch e.Map.Code(target.Pos) {
	case "F":
		r *= factorOf(Detection.TargetInForest, sensor)
	case "U":
		r *= factorOf(Detection.TargetInBuilding, sensor)
	}

	// 观察者在高地 +2 格
	if e.Map.Code(observer.Pos) == "H" {
		r += float64(Detection.ObserverOnHighGround)
	}

	// 烟幕（R-1.4.2）
	if _, ok := e.Smoke[target.Pos.Key()]; ok {
		if sensor == protocol.SensorOptic {
			return 0
		}
		r *= 0.5
	}

	v := int(math.Floor(r))
	if v < 0 {
		return 0
	}
	return v
}

// factorOf 取按传感器分档的乘数，表里没有该传感器就按 1 算。
func factorOf(m map[string]float64, key string) float64 {
	if v, ok := m[key]; ok {
		return v
	}
	return 1
}

// generateEwIntel（R-2.9）：开机探测组对 8 格内、开机中的敌方电战单位掷概略偏差，产出 L1。
func generateEwIntel(e *Engine) {
	for _, side := range []string{protocol.SideBlue, protocol.SideRed} {
		detectors := make([]*Unit, 0, len(e.Units))
		for _, u := range e.Units {
			if u.Destroyed || u.Side != side || u.EW == nil {
				continue
			}
			if u.EW.Role == protocol.EWRoleDetector && u.EW.On {
				detectors = append(detectors, u)
			}
		}
		if len(detectors) == 0 {
			continue
		}
		sort.Slice(detectors, func(i, j int) bool { return detectors[i].ID < detectors[j].ID })

		// 对称：探测组本身也可被反探测
		targets := make([]*Unit, 0, len(e.Units))
		for _, u := range e.Units {
			if u.Destroyed || u.Side == side || u.EW == nil || !u.EW.On {
				continue
			}
			if u.EW.Role == protocol.EWRoleJammer || u.EW.Role == protocol.EWRoleDetector {
				targets = append(targets, u)
			}
		}
		// 每条 intel 都要掷骰，生成顺序必须确定（R-3.6）
		sort.Slice(targets, func(i, j int) bool { return targets[i].ID < targets[j].ID })

		for _, t := range targets {
			covering := make([]*Unit, 0, len(detectors))
			for _, d := range detectors {
				if protocol.Distance(d.Pos, t.Pos) <= EW.DetectRange {
					covering = append(covering, d)
				}
			}
			if len(covering) == 0 {
				continue
			}
			sort.Slice(covering, func(i, j int) bool { return covering[i].ID < covering[j].ID })
			nearest := covering[0]

			justEmitted := t.FiredThisTurn || (t.EW.On && t.EWOnSinceTurn == e.Turn)
			weakSignal := !justEmitted && e.Turn-t.LastEmitTurn >= Deviation.WeakSignalTurns
			// R-3.4 表 1「无线电静默 + 机动」以目标不在辐射为前提；本函数的候选目标
			// 全部是开机中的电战单位（R-2.9：关机 = 无信号 = 探测不到），因此该修正不适用。
			silentManeuver := t.MovedThisTurn && !t.EW.On

			createIntel(e, side, IntelParams{
				Level:    protocol.IntelL1,
				Source:   protocol.IntelSourceEWDetect,
				TargetID: t.ID,
				TruePos:  t.Pos,
				Mods: ewDetectMods(EwDetectFlags{
					TerrainMasked:  !HasLOS(e.Map, nearest.Pos, t.Pos),
					JustEmitted:    justEmitted,
					WeakSignal:     weakSignal,
					CrossFix:       len(covering) >= 2,
					SilentManeuver: silentManeuver,
				}),
			})
		}
	}
}
