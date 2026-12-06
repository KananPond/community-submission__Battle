package sim

import (
	"fmt"
	"math"
	"sort"

	"firefight/internal/protocol"
)

// 回合引擎：把 RULES.md §3 的四相位真正跑起来。
//
// 设计边界：
//   - **不校验协议**：进来之前 orders 已经过 protocol.ValidateOrders，这里只管规则裁决。
//   - **不做 I/O**：不读文件、不开子进程。地图与单位由调用方准备好（见 scenario）。
//   - **确定性**：所有并列按 unit_id 升序；随机只走注入的 RNG（R-3.6）。
//
// 一回合的推进顺序（R-3.0，硬边界）：
//
//	收命令 → C2 延迟入队 → 提升到本回合生效
//	→ ① 直射（回合初位置）
//	→ ② 移动（逐格；触发机会射击）
//	→ ③ 压制（同格混战 → 累积 → 凝聚力 → 解体 → 溃退 → 目标点）
//	→ ④ 间瞄（结算 T−1 下达的任务）
//	→ 回合末：压制衰减、迷雾刷新、回合数 +1

// Event 是一条结算事件。用 map 保持与参考实现的事件流同构，
// CLI / 回放 / 计分都按 type 取用。
type Event map[string]any

// Mission 是排队中的间瞄 / 空袭任务（R-3.4：T 下达、T+1 落点）。
type Mission struct {
	ID               string
	OrderID          string
	Side             string
	Shooter          string
	Weapon           Weapon
	Rounds           int
	Target           protocol.Pos
	ArriveTurn       int
	Kind             string // indirect / air
	AcceptFratricide bool
	AbortIfWarning   bool
}

// SightRecord 是一方对某个敌人的观察结果（R-1.4.3）。
type SightRecord struct {
	Confidence   string
	Pos          protocol.Pos
	LastSeenTurn int
	Stale        bool
}

// Objective 是运行时目标点（R-1.3）。
type Objective struct {
	ID    string
	Pos   protocol.Pos
	Owner string
}

// Engine 是一局对战的全部状态。
type Engine struct {
	Map *Map
	RNG *RNG

	Turn     int
	Resolved int

	Units []*Unit
	ByID  map[string]*Unit

	Objectives []*Objective
	Missions   []*Mission

	// Smoke 是烟幕：hexKey → 剩余回合。
	Smoke map[string]int

	// Sight 是每方对敌方的观察：side → enemyId → 记录。
	Sight map[string]map[string]*SightRecord
	// Revealed 是本回合被直射暴露的单位：side → unitId。
	Revealed map[string]map[string]bool

	Events []Event

	Sorties map[string]int

	Finished bool
	Winner   string

	DefeatedEq map[string]float64

	suppBuffer  map[string]float64
	terrainSent map[string]bool
}

// SubmitResult 是收命令的回执。
type SubmitResult struct {
	Accepted int
	Rejected []protocol.Rejection
	Errors   []protocol.ValidationError
}

// TurnResult 是一次结算的产物。
type TurnResult struct {
	Turn   int
	Events []Event
}

// NewEngine 造引擎。units 会被深拷并排序，调用方之后不要再改原切片。
func NewEngine(m *Map, blue, red []*Unit, seed uint32) *Engine {
	units := make([]*Unit, 0, len(blue)+len(red))
	for _, u := range blue {
		c := u.clone()
		c.hydrate()
		units = append(units, c)
	}
	for _, u := range red {
		c := u.clone()
		c.hydrate()
		units = append(units, c)
	}
	sort.Slice(units, func(i, j int) bool { return units[i].ID < units[j].ID })

	byID := make(map[string]*Unit, len(units))
	for _, u := range units {
		byID[u.ID] = u
	}

	objectives := make([]*Objective, 0, len(m.Objectives))
	for _, o := range m.Objectives {
		objectives = append(objectives, &Objective{ID: o.ID, Pos: o.Pos, Owner: protocol.OwnerNeutral})
	}

	e := &Engine{
		Map:        m,
		RNG:        NewRNG(seed),
		Turn:       1,
		Units:      units,
		ByID:       byID,
		Objectives: objectives,
		Missions:   []*Mission{},
		Smoke:      map[string]int{},
		Sight: map[string]map[string]*SightRecord{
			protocol.SideBlue: {},
			protocol.SideRed:  {},
		},
		Revealed: map[string]map[string]bool{
			protocol.SideBlue: {},
			protocol.SideRed:  {},
		},
		Events:     []Event{},
		Sorties:    map[string]int{protocol.SideBlue: Indirect.AirSorties, protocol.SideRed: Indirect.AirSorties},
		DefeatedEq: map[string]float64{protocol.SideBlue: 0, protocol.SideRed: 0},
		suppBuffer: map[string]float64{},
		terrainSent: map[string]bool{
			protocol.SideBlue: false,
			protocol.SideRed:  false,
		},
	}

	// 初始观察：开局先刷一次，避免第一帧全瞎
	RefreshSight(e)
	applyMixedMultiplier(e)
	return e
}

// ViewFor 生成某一方在 planning 阶段看到的 State（迷雾按 R-1.4 裁）。
// 地形首帧全量下发，其后只发变化格（R-1.4.6 / R-9.1）。
func (e *Engine) ViewFor(side string) *protocol.State {
	full := !e.terrainSent[side]
	e.terrainSent[side] = true
	return BuildView(e, side, full)
}

// SubmitOrders 收下一方的命令。**含 C2 延迟**——命令不是当回合就执行的（R-3.5）。
func (e *Engine) SubmitOrders(side string, payload *protocol.Orders) SubmitResult {
	view := BuildView(e, side, false)
	res := protocol.ValidateOrders(payload, view, e.Map.Grid)
	if !res.OK {
		// 结构错误整帧退回：宁可这一回合不下命令，也不猜 bot 想干什么
		return SubmitResult{Accepted: 0, Rejected: []protocol.Rejection{}, Errors: res.Errors}
	}

	accepted := 0
	rejected := []protocol.Rejection{}
	for i := range payload.Orders {
		o := payload.Orders[i]
		u, ok := e.ByID[o.Unit]
		if !ok || u.Side != side || u.Destroyed {
			rejected = append(rejected, protocol.Rejection{OrderID: orderIDOf(o), Reason: protocol.RejectUnitDestroyed})
			continue
		}
		if u.Cohesion == protocol.CohesionRout || u.Form == protocol.FormStraggler {
			rejected = append(rejected, protocol.Rejection{OrderID: orderIDOf(o), Reason: protocol.RejectC2Delayed})
			continue
		}

		delay := OrderDelay(e, u, o)
		// R-3.5.3 去重：与待生效命令完全相同 → 丢弃，不刷新 ready_turn
		if u.Pending != nil && sameOrder(u.Pending.Order, o) {
			continue
		}
		id := orderIDOf(o)
		u.Pending = &Pending{
			Order:     o,
			OrderID:   id,
			ReadyTurn: e.Turn + delay,
			Delay:     delay,
		}
		accepted++
	}

	return SubmitResult{Accepted: accepted, Rejected: rejected, Errors: []protocol.ValidationError{}}
}

func orderIDOf(o protocol.Order) string {
	if o.ID != "" {
		return o.ID
	}
	return "-"
}

// OrderDelay 计算 C2 延迟（R-3.5.2）。
func OrderDelay(e *Engine, u *Unit, o protocol.Order) int {
	// R-3.5.4：间瞄与空袭不吃 C2 延迟
	if o.Type == protocol.OrderIndirectFire || o.Type == protocol.OrderAirStrike {
		return 0
	}
	// R-3.5.3 部署帧例外
	if e.Turn == C2.DeploymentTurn {
		return 0
	}

	d := 0
	if !u.InNet {
		d += C2.OutOfNet
	}
	// R-3.5.2：营部被毁，全营 out_of_net 再 +1（与连部状态叠加）
	if battalionLost(e, u.Side) {
		d += C2.BattalionLostPenalty
	}
	if u.Suppression >= C2.SuppressedAt {
		d += C2.SuppressedPenalty
	}
	if u.Cohesion == protocol.CohesionShaken {
		d += C2.ShakenPenalty
	}
	k := u.K
	if k <= 0 {
		k = 1
	}
	if k < C2.LowKAt {
		d += C2.LowKPenalty
	}
	return clampInt(d, 0, C2.MaxDelay)
}

// battalionLost 判断本方是否已无存活营部（R-3.5.2）。
func battalionLost(e *Engine, side string) bool {
	for _, u := range e.Units {
		if u.Side != side || u.Destroyed {
			continue
		}
		if hasSubstring(u.Kind, "battalion_hq") {
			return false
		}
	}
	return true
}

// sameOrder 判断两条命令是否等价（用于 R-3.5.3 去重）。
func sameOrder(a, b protocol.Order) bool {
	return orderSignature(a) == orderSignature(b)
}

func orderSignature(o protocol.Order) string {
	path := ""
	for i, p := range o.Path {
		if i > 0 {
			path += ";"
		}
		path += fmt.Sprintf("%d,%d", p[0], p[1])
	}
	sector := ""
	if len(o.Sector) == 2 {
		sector = fmt.Sprintf("%g,%g", o.Sector[0], o.Sector[1])
	}
	targets := ""
	for i, t := range o.Targets {
		if i > 0 {
			targets += ";"
		}
		targets += t
	}
	tp := ""
	if o.TargetPos != nil {
		tp = fmt.Sprintf("%d,%d", o.TargetPos[0], o.TargetPos[1])
	}
	return fmt.Sprintf("%s|%s|%s|%s|%s|%s|%s",
		o.Type, o.Target, path, sector, targets, tp, o.Value)
}

// ResolveTurn 结算一回合。
func (e *Engine) ResolveTurn() TurnResult {
	if e.Finished {
		return TurnResult{Turn: e.Turn, Events: []Event{}}
	}
	startTurn := e.Turn
	e.suppBuffer = map[string]float64{}
	e.Revealed = map[string]map[string]bool{
		protocol.SideBlue: {},
		protocol.SideRed:  {},
	}

	promotePending(e)
	updateNet(e)

	// 压制衰减放在回合**开始**：R-3.3 末注说本回合累积的效果主要作用在下一回合。
	// 若放在回合末，刚加上的压制会立刻被乘掉一次，永远到不了溃散阈值。
	for _, u := range sortedUnits(e) {
		u.Suppression = clamp01(u.Suppression * Suppression.Decay)
	}

	phaseDirectFire(e)
	phaseMovement(e)
	phaseSuppression(e)
	phaseIndirect(e)

	endOfTurn(e)

	e.Resolved++
	e.Turn++

	out := make([]Event, 0, len(e.Events))
	rest := make([]Event, 0, len(e.Events))
	for _, ev := range e.Events {
		if t, _ := ev["turn"].(int); t == startTurn {
			out = append(out, ev)
		} else {
			rest = append(rest, ev)
		}
	}
	e.Events = rest
	return TurnResult{Turn: startTurn, Events: out}
}

// VisibilityOf 返回某一方对某目标的可见级别；空串 = 看不见。
func VisibilityOf(e *Engine, side, targetID string) string {
	if rec, ok := e.Sight[side][targetID]; ok {
		return rec.Confidence
	}
	return ""
}

// sortedUnits 返回按 id 升序的存活单位。所有并列都靠它定序（R-3.6）。
func sortedUnits(e *Engine) []*Unit {
	out := make([]*Unit, 0, len(e.Units))
	for _, u := range e.Units {
		if !u.Destroyed {
			out = append(out, u)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func pushEvent(e *Engine, ev Event) {
	ev["turn"] = e.Turn
	e.Events = append(e.Events, ev)
}

func other(side string) string {
	if side == protocol.SideBlue {
		return protocol.SideRed
	}
	return protocol.SideBlue
}

func rank(conf string) int {
	switch conf {
	case protocol.ConfidenceIdentified:
		return 3
	case protocol.ConfidenceDetected:
		return 2
	case protocol.ConfidenceLastKnown:
		return 1
	}
	return 0
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

// applyMixedMultiplier 算混编乘数 K（R-6.3）。
// 只作用于软因素，落到「命中率 ×K」与「C2 延迟 +1」两处。
// 注意是**每方各算一份**——混编是编制决策，不跨阵营传染。
func applyMixedMultiplier(e *Engine) {
	for _, side := range []string{protocol.SideBlue, protocol.SideRed} {
		var list []*Unit
		for _, u := range e.Units {
			if u.Side == side {
				list = append(list, u)
			}
		}
		if len(list) == 0 {
			continue
		}
		countries := map[string]bool{}
		for _, u := range list {
			if u.Country != "" {
				countries[u.Country] = true
			}
		}
		f := len(countries)
		if f <= 1 {
			for _, u := range list {
				u.K = 1
			}
			continue
		}
		supportish := 0
		for _, u := range list {
			if u.Class == "support" || u.Class == "hq" {
				supportish++
			}
		}
		r := float64(supportish) / float64(len(list))
		m := float64(f-1) * (1 + Mixed.Beta*r)
		k := 1 - Mixed.M*m
		if k < Mixed.Floor {
			k = Mixed.Floor
		}
		for _, u := range list {
			u.K = k
		}
	}
}
