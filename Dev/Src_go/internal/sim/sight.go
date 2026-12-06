package sim

import (
	"firefight/internal/protocol"
)

// 观察（R-1.4）：谁看得见谁、看到什么级别。

// RefreshSight 统一刷新双方视野（R-1.4.5：四相位全部结算完毕后刷一次）。
func RefreshSight(e *Engine) {
	for _, side := range []string{protocol.SideBlue, protocol.SideRed} {
		prev := e.Sight[side]
		next := map[string]*SightRecord{}

		var observers, targets []*Unit
		for _, u := range e.Units {
			if u.Destroyed {
				continue
			}
			if u.Side == side {
				observers = append(observers, u)
			} else {
				targets = append(targets, u)
			}
		}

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
				if !HasLOS(e.Map, o.Pos, t.Pos) {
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
			if best == "" && hasOld && !old.Stale && old.Confidence != protocol.ConfidenceLastKnown && len(observers) > 0 {
				for _, o := range observers {
					r := DetectRange(e, o, t)
					if r <= 0 {
						continue
					}
					if float64(protocol.Distance(o.Pos, t.Pos)) <= float64(r)*Detection.Hysteresis &&
						HasLOS(e.Map, o.Pos, t.Pos) {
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

		// 已存在但本回合没被重新发现的：转为 last_known，超期丢弃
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
// 0 表示结构上不可见（如雷达对静止步兵）。
func DetectRange(e *Engine, observer, target *Unit) int {
	sensor := observer.Sensor
	if sensor == "" {
		sensor = protocol.SensorOptic
	}
	tgtClass := domainOf(target)
	moving := target.MovedThisTurn

	// 隐蔽：只有光学、且 ≤2 格才有机会（R-2.7）
	if target.Concealed {
		if sensor != protocol.SensorOptic {
			return 0
		}
		return Detection.ConcealedOpticRange
	}

	table, ok := Detection.Range[sensor]
	if !ok {
		table = Detection.Range[protocol.SensorOptic]
	}
	var r int
	switch tgtClass {
	case "inf":
		if moving {
			r = table.InfMove
		} else {
			r = table.InfStill
		}
	case "air":
		// 空中目标不分静动，一律按车辆静止档（16 格）
		r = table.VehStill
	default:
		if moving {
			r = table.VehMove
		} else {
			r = table.VehStill
		}
	}
	if r <= 0 {
		return 0 // 雷达对静止步兵无效
	}

	// R-1.4.2 距离修正：目标在树林 / 建筑群
	switch e.Map.Code(target.Pos) {
	case "F":
		r = int(float64(r) * factorOf(Detection.TargetInForest, sensor))
	case "U":
		r = int(float64(r) * factorOf(Detection.TargetInBuilding, sensor))
	}

	// 观察者在高地 +2 格
	if e.Map.Code(observer.Pos) == "H" {
		r += Detection.ObserverOnHighGround
	}

	// 烟幕（R-1.4.2）
	if _, ok := e.Smoke[target.Pos.Key()]; ok {
		if sensor == protocol.SensorOptic {
			return 0
		}
		r = int(float64(r) * 0.5)
	}

	if r < 0 {
		return 0
	}
	return r
}

func factorOf(m map[string]float64, key string) float64 {
	if v, ok := m[key]; ok {
		return v
	}
	return 1
}
