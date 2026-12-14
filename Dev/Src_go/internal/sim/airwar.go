package sim

import (
	"strconv"

	"firefight/internal/protocol"
)

// 空袭 / 制空 / 拔雷达 / 对空（R-4.5 / R-4.8 / R-4.9）的纯算子。
//
// 和 combat.go 一样**只算不判**：返回「发生了什么」，由引擎决定什么时候应用、
// 落到哪条事件上。战机池的状态也在这一层读写（engine.Air[side]）。

// Fighter 是战机池里的一架。
type Fighter struct {
	ID           string
	Status       string
	CooldownLeft int
}

// AirSide 是一方的战机池。
type AirSide struct {
	Fighters          []*Fighter
	Acm               int
	UsedThisTurn      bool
	ReservedThisTurn  bool
	AcmPenalty        int
}

// RadarState 是一座反炮兵雷达（R-4.8：场外资产，点位不下发）。
type RadarState struct {
	ID           string
	Side         string
	Name         string
	Mobile       bool
	Camouflaged  bool
	Status       string
	Sorties      int
}

// AirControlResult 是制空检定的结果。
type AirControlResult struct {
	Checked    bool
	OwnRoll    int
	EnemyRoll  int
	OwnAcm     int
	EnemyAcm   int
	Own        int
	Enemy      int
	D          int
	Result     string
	DestroyMod int
}

// RadarDestroyResult 是摧毁雷达检定的结果。
type RadarDestroyResult struct {
	Roll   int
	Mods   ModSet
	Total  int
	Result string
}

// AirDefenseShot 是一次对空裁决。
type AirDefenseShot struct {
	Shooter string
	Uav     string
	Range   int
	Hit     bool
}

// makeAirSide 建一方战机池。
func makeAirSide(side string, fighters, acm int) *AirSide {
	list := make([]*Fighter, 0, fighters)
	for i := 1; i <= fighters; i++ {
		list = append(list, &Fighter{
			ID:           side + "-f" + strconv.Itoa(i),
			Status:       protocol.FighterReady,
			CooldownLeft: 0,
		})
	}
	return &AirSide{Fighters: list, Acm: acm}
}

// airCount 池里还没被打掉的战机数（含冷却中的）。
func airCount(a *AirSide) int {
	n := 0
	for _, f := range a.Fighters {
		if f.Status != protocol.FighterLost {
			n++
		}
	}
	return n
}

// airLost 池里已经损失的战机数。
func airLost(a *AirSide) int {
	n := 0
	for _, f := range a.Fighters {
		if f.Status == protocol.FighterLost {
			n++
		}
	}
	return n
}

// readyFighter 冷却完毕、可以立刻出击的战机（按 id 升序取第一架，保证确定性）。
func readyFighter(a *AirSide) *Fighter {
	for _, f := range a.Fighters {
		if f.Status == protocol.FighterReady && f.CooldownLeft <= 0 {
			return f
		}
	}
	return nil
}

// sendFighter 把一架战机置入冷却：使用当回合 + 之后 3 回合 = 4 回合一轮（R-4.5）。
func sendFighter(f *Fighter) {
	f.Status = protocol.FighterCooling
	f.CooldownLeft = Air.Cooldown + 1
}

// tickAir 回合末统一走冷却；acmPenalty 也在回合末清掉（它是「下次制空检定」的一次性修正）。
func tickAir(e *Engine) {
	for _, side := range []string{protocol.SideBlue, protocol.SideRed} {
		air := e.Air[side]
		for _, f := range air.Fighters {
			if f.Status != protocol.FighterCooling {
				continue
			}
			if f.CooldownLeft > 0 {
				f.CooldownLeft--
			}
			if f.CooldownLeft == 0 {
				f.Status = protocol.FighterReady
			}
		}
		air.UsedThisTurn = false
		air.ReservedThisTurn = false
		air.AcmPenalty = 0
	}
}

// loseFighter 打掉池里一架战机（按 id 升序取第一架还在的）。返回被击落的战机或 nil。
func loseFighter(a *AirSide) *Fighter {
	for _, f := range a.Fighters {
		if f.Status == protocol.FighterLost {
			continue
		}
		f.Status = protocol.FighterLost
		f.CooldownLeft = 0
		return f
	}
	return nil
}

// effectiveAcm 是当前生效的 ACM。
//
//   - 重载对地挂载 −5：**只挂在出击方**（空袭与拔雷达都是对地挂载，恒定生效）；
//     拦截方是空战挂载，不吃这条。
//   - 每损失 1 架战机 −5（R-4.9，拦截机与战机同池）。
//   - acmPenalty 是上一发「摧毁 + 附带战果」留下的一次性 −5。
func effectiveAcm(e *Engine, side string, groundLoad bool) int {
	air := e.Air[side]
	acm := air.Acm + Air.AcmPerLostInterceptor*airLost(air) - air.AcmPenalty
	if groundLoad {
		acm += Air.GroundLoadMod
	}
	return acm
}

// publishedAcm 是下发给 State 的 ACM：基础值减去已损失战机的永久惩罚
// （一次性惩罚与挂载修正都不下发）。
func publishedAcm(e *Engine, side string) int {
	air := e.Air[side]
	return air.Acm + Air.AcmPerLostInterceptor*airLost(air)
}

// needsAirControl 判断该方出击是否要过制空检定（R-4.5）。
// contested（默认）双方都检；blue / red 时掌握制空的一方**免检定**。
func needsAirControl(e *Engine, side string) bool {
	mode := e.Config.AirControl
	if mode == "" {
		mode = "contested"
	}
	if mode == "contested" {
		return true
	}
	return mode != side
}

// resolveAirControl 阶段一：制空检定（R-4.9）。
//
// 我方总分 = 1d100 + 我方 ACM（对地挂载 −5 恒定生效）
// 敌方总分 = 1d100 + 敌方 ACM
// D = 敌方 − 我方，分档见 Air.ControlBands（照抄 5.4 表）。
func resolveAirControl(e *Engine, side string) AirControlResult {
	ownRoll := e.RNG.Int(100) + 1
	enemyRoll := e.RNG.Int(100) + 1
	ownAcm := effectiveAcm(e, side, true)
	enemyAcm := effectiveAcm(e, other(side), false)
	own := ownRoll + ownAcm
	enemy := enemyRoll + enemyAcm
	d := enemy - own

	band := Air.ControlBands[3]
	for _, b := range Air.ControlBands {
		if float64(d) >= b.Min && float64(d) <= b.Max {
			band = b
			break
		}
	}
	return AirControlResult{
		Checked:    true,
		OwnRoll:    ownRoll,
		EnemyRoll:  enemyRoll,
		OwnAcm:     ownAcm,
		EnemyAcm:   enemyAcm,
		Own:        own,
		Enemy:      enemy,
		D:          d,
		Result:     band.Result,
		DestroyMod: band.DestroyMod,
	}
}

// airSuperiority 是免检定时的占位结果：任务照常进行，摧毁检定不吃制空修正。
func airSuperiority() AirControlResult {
	return AirControlResult{Checked: false, Result: "superiority", DestroyMod: 0}
}

// resolveRadarDestroy 阶段二：摧毁雷达检定（R-4.9）。基础目标值 8+，掷 2d6 + 修正。
//
// priorSorties 是本架次之前的累计架次；「已被攻击 n 次」按它算，不能用已加过 1 的现值。
func resolveRadarDestroy(e *Engine, r *RadarState, controlMod, priorSorties int) RadarDestroyResult {
	m := Air.DestroyMods
	roll := roll2d6(e.RNG)
	mods := ModSet{"antiRadiation": m.AntiRadiation}
	switch controlMod {
	case m.Advantage:
		mods["advantage"] = m.Advantage
	case m.EnemyFumble:
		mods["enemyFumble"] = m.EnemyFumble
	case m.Scrape:
		mods["scrape"] = m.Scrape
	}

	// 同一雷达已被攻击 1 次 → +1，2 次及以上 → +2
	if priorSorties == 1 {
		mods["repeat1"] = m.Repeat1
	} else if priorSorties >= 2 {
		mods["repeat2"] = m.Repeat2
	}
	if r.Mobile {
		mods["mobile"] = m.Mobile
	}
	if r.Camouflaged {
		mods["camouflaged"] = m.Camouflaged
	}

	total := roll
	for _, v := range mods {
		total += v
	}
	result := "destroyed_bonus"
	switch {
	case total <= Air.DestroyBands.Miss:
		result = "miss"
	case total <= Air.DestroyBands.Damaged:
		result = "damaged"
	case total <= Air.DestroyBands.Destroyed:
		result = "destroyed"
	}
	return RadarDestroyResult{Roll: roll, Mods: mods, Total: total, Result: result}
}

// resolveAirDefense 对空裁决（R-4.5）：移动相位结束时，每个 air_defense 单位对范围内的一架
// 无人机掷一次。
//
// **目标优先级：敌方优先**。只要射程内有敌方无人机，就一定打敌方；射程内没有敌方目标时，
// 才可能误伤己方无人机（友伤保留为设计的一部分）。
//
// 为什么不能只按距离挑：己方无人机通常在**本阵地上空**放飞，离己方防空车更近。
// 若按距离选目标，己方防空会先把自己的无人机裁决掉，占掉「每架无人机每回合最多被裁决 1 次」
// 的名额，敌方无人机反而当回合完全免疫——友伤就从代价变成了护盾。
//
// **友军裁决不占名额**：`adjudicated` 只记敌方裁决。己方防空打过一架己方无人机之后，
// 敌方防空照样能裁决它——否则己方防空仍能靠抢先开火把它"护"下来。
// 友军之间另用 `friendlyDone` 去重，保证同一架己方无人机不会被多台己方防空反复打。
//
// 「每单位每回合最多裁决 1 次」不变；「每架无人机每回合最多被裁决 1 次」按**敌我各算一次**。
func resolveAirDefense(e *Engine, shooters, uavs []*Unit, adjudicated map[string]bool) []AirDefenseShot {
	out := []AirDefenseShot{}
	// friendlyDone 只约束友军之间的重复裁决，不进 adjudicated、不占名额。
	friendlyDone := map[string]bool{}
	for _, s := range shooters {
		var best *Unit
		bestD := 0
		bestRank := 0
		for _, u := range uavs {
			enemy := u.Side != s.Side
			// 敌方裁决占名额；友军裁决只防友军自己重复打同一架
			if enemy {
				if adjudicated[u.ID] {
					continue
				}
			} else if friendlyDone[u.ID] || adjudicated[u.ID] {
				// 已被己方防空打过，或敌方已经裁决过（不必再补一发）→ 跳过
				continue
			}
			d := protocol.Distance(s.Pos, u.Pos)
			if d > Air.DefenseRadius {
				continue
			}
			// rank 越小越优先：0 = 敌方，1 = 友军
			rank := 1
			if enemy {
				rank = 0
			}
			better := false
			switch {
			case best == nil:
				better = true
			case rank != bestRank:
				better = rank < bestRank
			case d != bestD:
				better = d < bestD
			default:
				better = u.ID < best.ID
			}
			if better {
				best = u
				bestD = d
				bestRank = rank
			}
		}
		if best == nil {
			continue
		}
		if best.Side != s.Side {
			adjudicated[best.ID] = true
		} else {
			friendlyDone[best.ID] = true
		}
		out = append(out, AirDefenseShot{
			Shooter: s.ID,
			Uav:     best.ID,
			Range:   bestD,
			Hit:     e.RNG.Chance(Air.DefensePk),
		})
	}
	return out
}

// guaranteeReached 判断累计架次是否已触发 4 架次保底（R-4.8）。
func guaranteeReached(r *RadarState) bool { return r.Sorties >= Radar.GuaranteeSorties }
