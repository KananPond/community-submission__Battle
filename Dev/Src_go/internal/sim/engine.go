package sim

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"

	"firefight/internal/data"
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
//	→ ② 移动（逐格；触发机会射击；相位末做对空裁决）
//	→ ③ 压制（同格混战 → 累积 → 凝聚力 → 解体 → 溃退 → 目标点）
//	→ ④ 间瞄（结算 T−1 下达的任务；末尾做反炮兵捕获）
//	→ 回合末：压制衰减、迷雾刷新、电磁探测情报、胜负判定、回合数 +1

// Event 是一条结算事件。用 map 保持与参考实现的事件流同构，
// CLI / 回放 / 计分都按 type 取用。
type Event map[string]any

// Mission 是排队中的间瞄 / 空袭 / 拔雷达任务（R-3.4：T 下达、T+1 落点）。
type Mission struct {
	ID      string
	OrderID string
	Side    string
	Shooter string
	// ShooterPos 是开火时所在格，反炮兵捕获要报。
	ShooterPos protocol.Pos
	Fighter    string
	RadarID    string
	Weapon     Weapon
	Rounds     int
	Aim        protocol.Pos
	Level      string
	IntelID    string
	TargetID   string
	ArriveTurn int
	// Kind 是 indirect / smoke / air / radar。
	Kind             string
	Repeat           bool
	AcceptFratricide bool
	AbortIfWarning   bool
}

// FreeEntry 是待生效的自由命令（不占主行动）。
type FreeEntry struct {
	UnitID    string
	Order     protocol.Order
	OrderID   string
	ReadyTurn int
	Delay     int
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
	Kind  string
	Owner string
}

// AirConfig 是一方战机池的想定参数。
type AirConfig struct {
	Fighters int
	Acm      int
}

// RadarConfig 是一座雷达的想定参数（R-4.8：场外资产，点位不下发）。
type RadarConfig struct {
	ID          string
	Side        string
	Name        string
	Mobile      bool
	Camouflaged bool
}

// MixedInfo 是一方混编战备乘数的构成（R-6.3）。
type MixedInfo struct {
	F float64 `json:"F"`
	R float64 `json:"R"`
	M float64 `json:"M"`
	K float64 `json:"K"`
}

// EngineConfig 是想传给引擎的全部外部参数。
type EngineConfig struct {
	// AirControl 是制空归属（R-4.5）：contested / blue / red。
	AirControl string
	AirBlue    AirConfig
	AirRed     AirConfig
	Radars     []RadarConfig
	// UavStock 是 side → 型号 id → 剩余架数。放飞不扣库存，只有损失才扣。
	UavStock map[string]map[string]int
	// UavCatalog 是型号 id → catalog 条目，放飞时要还原域 / 传感器 / 机动。
	UavCatalog map[string]*data.Platform
	Catalog    *data.Catalog
	// Mixed 是 ORBAT 校验后预先算好的每方混编参数（F 含无人机库存来源国）；缺省按上图单位现算。
	Mixed map[string]MixedInfo
}

// InitialCount 是开局快照：胜负判定与 C1/C2 的「初始值」都拿它当分母。
type InitialCount struct {
	Fighters  int
	Radars    int
	Jammers   int
	Detectors int
	Operators int
	HQ        int
	Artillery int
	Combat    int
	UavStock  int
}

// LossCount 是一方的损失计数（R-7.4 减分）。
type LossCount struct {
	Infantry int
	Armor    int
	Fighter  int
	Battery  int
}

// Stats 是计分要用的累计量。
type Stats struct {
	Initial               map[string]InitialCount
	Losses                map[string]*LossCount
	EnemyFightersShotDown map[string]int
	Surveillance          map[string]int
	SurveillanceAwards    map[string]int
	DesignatedStrikes     map[string]int
	CoreHold              map[string]int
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
	// FreeQueue 是待生效的自由命令。
	FreeQueue []*FreeEntry

	// Smoke 是烟幕：hexKey → 剩余回合。
	Smoke map[string]int

	// Sight 是每方对敌方的观察：side → enemyId → 记录。
	Sight map[string]map[string]*SightRecord
	// Revealed 是本回合被直射暴露的单位：side → unitId。
	Revealed map[string]map[string]bool

	Events []Event

	Config EngineConfig

	// Intel 是每方持有的全部目标指示（R-1.4.7）。
	Intel    map[string][]*IntelEntry
	IntelSeq int

	// Air 是双方战机池（R-4.5 / R-4.9）。
	Air map[string]*AirSide
	// Radars 是反炮兵雷达（R-4.8）。
	Radars []*RadarState

	UavStock   map[string]map[string]int
	UavCatalog map[string]*data.Platform
	Catalog    *data.Catalog
	// Mixed 是每方生效的混编参数，由 applyMixedMultiplier 填入。
	Mixed map[string]MixedInfo

	// Rejections 是本回合累积的回执；回合末搬到 FrameRejections，下一帧 State 下发。
	Rejections      map[string][]protocol.Rejection
	FrameRejections map[string][]protocol.Rejection

	Finished bool
	Winner   string
	// Verdict 是触发结束的原因码（V1–V5 / C1–C3 / score / SC-ATK / SC-DEF / SC-DRAW）。
	Verdict string

	// ScenarioMode / ScenarioWin 来自推演想定：contested（空）走 R-7.2；其余按 ScenarioWin 判终局。
	ScenarioMode string
	ScenarioWin  *WinCondition

	DefeatedEq map[string]float64

	Stats Stats

	suppBuffer map[string]float64
	// terrainSent 是每方已下发的地形行基线；nil 表示还没发过首帧。
	terrainSent map[string][]string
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

// freeActions 是 R-2.6 之外的自由命令：不占主行动，各有独立次数限制。
var freeActions = map[string]bool{
	protocol.OrderEWToggle:    true,
	protocol.OrderAirStrike:   true,
	protocol.OrderStrikeRadar: true,
	protocol.OrderPosture:     true,
	protocol.OrderAbort:       true,
}

// noC2Delay 是 R-3.5.4：间瞄与空袭任务不吃 C2 延迟，只吃 T+1 弹道延迟。
var noC2Delay = map[string]bool{
	protocol.OrderIndirectFire: true,
	protocol.OrderAirStrike:    true,
	protocol.OrderStrikeRadar:  true,
}

// NewEngine 造引擎。units 会被深拷并排序，调用方之后不要再改原切片。
func NewEngine(m *Map, blue, red []*Unit, seed uint32, cfg EngineConfig) *Engine {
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
		owner := o.InitialOwner
		if owner != protocol.SideBlue && owner != protocol.SideRed {
			owner = protocol.OwnerNeutral
		}
		objectives = append(objectives, &Objective{
			ID: o.ID, Pos: o.Pos, Kind: o.Kind, Owner: owner,
		})
	}

	radars := make([]*RadarState, 0, len(cfg.Radars))
	for _, r := range cfg.Radars {
		name := r.Name
		if name == "" {
			name = r.ID
		}
		radars = append(radars, &RadarState{
			ID: r.ID, Side: r.Side, Name: name,
			Mobile: r.Mobile, Camouflaged: r.Camouflaged,
			Status: protocol.RadarIntact,
		})
	}

	uavStock := map[string]map[string]int{}
	for _, side := range []string{protocol.SideBlue, protocol.SideRed} {
		src := cfg.UavStock[side]
		dst := make(map[string]int, len(src))
		for k, v := range src {
			dst[k] = v
		}
		uavStock[side] = dst
	}

	e := &Engine{
		Map:        m,
		RNG:        NewRNG(seed),
		Turn:       1,
		Units:      units,
		ByID:       byID,
		Objectives: objectives,
		Missions:   []*Mission{},
		FreeQueue:  []*FreeEntry{},
		Smoke:      map[string]int{},
		Sight: map[string]map[string]*SightRecord{
			protocol.SideBlue: {},
			protocol.SideRed:  {},
		},
		Revealed: map[string]map[string]bool{
			protocol.SideBlue: {},
			protocol.SideRed:  {},
		},
		Events: []Event{},
		Config: cfg,
		Intel: map[string][]*IntelEntry{
			protocol.SideBlue: {},
			protocol.SideRed:  {},
		},
		Air: map[string]*AirSide{
			protocol.SideBlue: makeAirSide(protocol.SideBlue, airFighters(cfg.AirBlue), airAcm(cfg.AirBlue)),
			protocol.SideRed:  makeAirSide(protocol.SideRed, airFighters(cfg.AirRed), airAcm(cfg.AirRed)),
		},
		Radars:          radars,
		UavStock:        uavStock,
		UavCatalog:      cfg.UavCatalog,
		Catalog:         cfg.Catalog,
		Mixed:           map[string]MixedInfo{},
		Rejections:      map[string][]protocol.Rejection{protocol.SideBlue: {}, protocol.SideRed: {}},
		FrameRejections: map[string][]protocol.Rejection{protocol.SideBlue: {}, protocol.SideRed: {}},
		DefeatedEq:      map[string]float64{protocol.SideBlue: 0, protocol.SideRed: 0},
		suppBuffer:      map[string]float64{},
		terrainSent:     map[string][]string{protocol.SideBlue: nil, protocol.SideRed: nil},
		Stats: Stats{
			Initial:               map[string]InitialCount{},
			Losses:                map[string]*LossCount{protocol.SideBlue: {}, protocol.SideRed: {}},
			EnemyFightersShotDown: map[string]int{protocol.SideBlue: 0, protocol.SideRed: 0},
			Surveillance:          map[string]int{protocol.SideBlue: 0, protocol.SideRed: 0},
			SurveillanceAwards:    map[string]int{protocol.SideBlue: 0, protocol.SideRed: 0},
			DesignatedStrikes:     map[string]int{protocol.SideBlue: 0, protocol.SideRed: 0},
			CoreHold:              map[string]int{protocol.SideBlue: 0, protocol.SideRed: 0},
		},
	}

	e.Stats.Initial[protocol.SideBlue] = countInitial(e, protocol.SideBlue)
	e.Stats.Initial[protocol.SideRed] = countInitial(e, protocol.SideRed)

	// 初始观察：开局先刷一次，避免第一帧全瞎
	RefreshSight(e)
	applyMixedMultiplier(e)
	return e
}

func airFighters(c AirConfig) int {
	if c.Fighters <= 0 {
		return Air.DefaultPool
	}
	return c.Fighters
}

func airAcm(c AirConfig) int {
	if c.Acm == 0 {
		return Air.DefaultAcm
	}
	return c.Acm
}

// countInitial 记下开局快照。
func countInitial(e *Engine, side string) InitialCount {
	out := InitialCount{
		Fighters: len(e.Air[side].Fighters),
		UavStock: 0,
	}
	for _, r := range e.Radars {
		if r.Side == side {
			out.Radars++
		}
	}
	for _, u := range e.Units {
		if u.Side != side {
			continue
		}
		if u.EW != nil {
			switch u.EW.Role {
			case protocol.EWRoleJammer:
				out.Jammers++
			case protocol.EWRoleDetector:
				out.Detectors++
			}
		}
		if isOperator(u) {
			out.Operators++
		}
		if isBattalionHq(u) {
			out.HQ++
		}
		if HasIndirectCapability(u) {
			out.Artillery++
		}
		if isCombatUnit(u) {
			out.Combat++
		}
	}
	for _, n := range e.UavStock[side] {
		out.UavStock += n
	}
	return out
}

// ViewFor 生成某一方在 planning 阶段看到的 State（迷雾按 R-1.4 裁）。
// 地形首帧全量下发，其后只发变化行（R-1.4.6 / R-9.1），基线由 view 层自己管。
func (e *Engine) ViewFor(side string) *protocol.State {
	return BuildView(e, side, false)
}

// SubmitOrders 收下一方的命令。**含 C2 延迟**——命令不是当回合就执行的（R-3.5）。
func (e *Engine) SubmitOrders(side string, payload *protocol.Orders) SubmitResult {
	// 命令校验只要单位表与可见敌人；地形让 view 层自己按「首帧全量 / 其后变化行」管
	view := BuildView(e, side, true)
	res := protocol.ValidateOrders(payload, view, e.Map.Grid)
	if !res.OK {
		// 结构错误整帧退回：宁可这一回合不下命令，也不猜 bot 想干什么
		return SubmitResult{Accepted: 0, Rejected: []protocol.Rejection{}, Errors: res.Errors}
	}

	accepted := 0
	rejected := []protocol.Rejection{}
	refuse := func(orderID, reason string) {
		r := protocol.Rejection{OrderID: orderID, Reason: reason}
		rejected = append(rejected, r)
		e.Rejections[side] = append(e.Rejections[side], r)
	}

	for i := range payload.Orders {
		o := payload.Orders[i]
		orderID := o.ID
		if orderID == "" {
			orderID = fmt.Sprintf("%s-%s-%d", side, o.Unit, e.Turn)
		}
		u, ok := e.ByID[o.Unit]
		if !ok || u.Side != side || u.Destroyed {
			refuse(orderID, protocol.RejectUnitDestroyed)
			continue
		}
		if u.Cohesion == protocol.CohesionRout || u.Form == protocol.FormStraggler {
			refuse(orderID, protocol.RejectC2Delayed)
			continue
		}

		// 命令入口的规则裁决：资源类命令（架次 / 冷却 / 库存 / 情报）在这里就判，
		// 免得 bot 等到相位才知道自己白下了一条命令
		ok2, reason, silent := precheck(e, side, u, o)
		if silent {
			continue // 该命令对这个单位不适用，无对应回执码，静默丢弃
		}
		if !ok2 {
			refuse(orderID, reason)
			continue
		}

		delay := OrderDelay(e, u, o)
		o.ID = orderID
		reserve(e, side, u, o)

		if freeActions[o.Type] {
			// R-3.5.3 去重：与待生效命令完全相同 → 丢弃，不刷新 ready_turn
			dup := false
			for _, en := range e.FreeQueue {
				if en.UnitID == u.ID && en.ReadyTurn >= e.Turn && sameOrder(en.Order, o) {
					dup = true
					break
				}
			}
			if dup {
				continue
			}
			e.FreeQueue = append(e.FreeQueue, &FreeEntry{
				UnitID: u.ID, Order: o, OrderID: orderID, ReadyTurn: e.Turn + delay, Delay: delay,
			})
			accepted++
			continue
		}

		// R-3.5.3 去重：与待生效命令完全相同 → 丢弃，不刷新 ready_turn
		if u.Pending != nil && sameOrder(u.Pending.Order, o) {
			continue
		}
		u.Pending = &Pending{
			Order:     o,
			OrderID:   orderID,
			ReadyTurn: e.Turn + delay,
			Delay:     delay,
		}
		accepted++
	}

	return SubmitResult{Accepted: accepted, Rejected: rejected, Errors: []protocol.ValidationError{}}
}

// reserve 命令被接受时立刻占位。
//
// 架次 / 电战切换 / 放飞都是「每回合一次」的资源：bot 可能在同一帧里下两条，
// 只在相位里判就会让第二条白等到结算才被拒。入口先占位，回执当场给出。
func reserve(e *Engine, side string, u *Unit, o protocol.Order) {
	switch o.Type {
	case protocol.OrderAirStrike, protocol.OrderStrikeRadar:
		e.Air[side].ReservedThisTurn = true
	case protocol.OrderEWToggle:
		u.EWQueuedThisTurn = true
	case protocol.OrderLaunchUAV:
		u.LaunchQueuedThisTurn = true
	}
}

// sortieTaken 本回合的架次是否已被占用（已出击，或已被同一帧里的另一条命令预定）。
func sortieTaken(a *AirSide) bool { return a.UsedThisTurn || a.ReservedThisTurn }

// precheck 是命令入口的规则裁决（R-9.4）。silent 表示该命令对这个单位不适用。
func precheck(e *Engine, side string, u *Unit, o protocol.Order) (ok bool, reason string, silent bool) {
	switch o.Type {
	case protocol.OrderAirStrike:
		if !isBattalionHq(u) {
			return false, protocol.RejectNotHQ, false
		}
		if sortieTaken(e.Air[side]) {
			return false, protocol.RejectNoSortie, false
		}
		if readyFighter(e.Air[side]) == nil {
			return false, protocol.RejectAirCooldown, false
		}
		chk := checkIndication(e, side, o, e.Turn)
		if !chk.OK {
			return false, chk.Reason, false
		}
		return true, "", false

	case protocol.OrderStrikeRadar:
		if !isBattalionHq(u) {
			return false, protocol.RejectNotHQ, false
		}
		if sortieTaken(e.Air[side]) {
			return false, protocol.RejectNoSortie, false
		}
		if readyFighter(e.Air[side]) == nil {
			return false, protocol.RejectAirCooldown, false
		}
		radar := findRadar(e, o.RadarID)
		// R-4.8 只清除敌方雷达：己方雷达不允许被本方点名（否则会白送对手体系分）
		if radar == nil || radar.Side == side || radar.Status == protocol.RadarDestroyed {
			return false, protocol.RejectRadarGone, false
		}
		return true, "", false

	case protocol.OrderEWToggle:
		// R-9.4 没有「这个单位不是电战单位」的回执码：不适用就静默丢弃，不编造原因
		if u.EW == nil {
			return false, "", true
		}
		if u.EWToggledThisTurn || u.EWQueuedThisTurn {
			return false, protocol.RejectEWBusy, false
		}
		return true, "", false

	case protocol.OrderLaunchUAV:
		if !controlsModel(u, o.Model) {
			return false, protocol.RejectUAVModelMismatch, false
		}
		if e.UavStock[side][o.Model] <= 0 {
			return false, protocol.RejectUAVStockEmpty, false
		}
		if u.Refit > 0 || u.LaunchedThisTurn || u.LaunchQueuedThisTurn || hasAirborneUav(e, u) {
			return false, protocol.RejectUAVBusy, false
		}
		return true, "", false

	case protocol.OrderAirDefense:
		hasSAM := false
		for _, w := range u.Weapons {
			if w.Kind == "sam" && w.Count > 0 {
				hasSAM = true
				break
			}
		}
		if !hasSAM {
			return false, protocol.RejectNoADWeapon, false
		}
		return true, "", false

	case protocol.OrderIndirectFire:
		// 烟幕是禁盲打的唯一例外（R-1.4.7）
		if o.Ammo != "smoke" {
			chk := checkIndication(e, side, o, e.Turn)
			if !chk.OK {
				return false, chk.Reason, false
			}
		}
		return true, "", false
	}
	return true, "", false
}

// findRadar 按 id 找雷达。
func findRadar(e *Engine, id string) *RadarState {
	for _, r := range e.Radars {
		if r.ID == id {
			return r
		}
	}
	return nil
}

// OrderDelay 计算 C2 延迟（R-3.5.2）。
func OrderDelay(e *Engine, u *Unit, o protocol.Order) int {
	// R-3.5.4：间瞄与空袭任务不吃 C2 延迟
	if noC2Delay[o.Type] {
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
	// R-3.5.2：营部被毁，全营 out_of_net 再 +1（与连部状态叠加）
	if battalionLost(e, u.Side) {
		d += C2.BattalionLostPenalty
	}
	return clampInt(d, 0, C2.MaxDelay)
}

// battalionLost 判断本方是否已无存活营部（R-3.5.2）。
func battalionLost(e *Engine, side string) bool {
	for _, u := range e.Units {
		if u.Side == side && !u.Destroyed && isBattalionHq(u) {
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
	norm := []any{
		o.Type, o.Target, o.Path, o.Sector, o.Targets, o.Value,
		o.Indication, o.RadarID, o.Model, o.On, o.Ammo, o.OrderID,
	}
	b, err := json.Marshal(norm)
	if err != nil {
		return fmt.Sprintf("%v", norm)
	}
	return string(b)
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

	pruneIntel(e, e.Turn)
	tickOperators(e)
	tickUavs(e)

	promotePending(e)
	promoteFree(e)
	updateNet(e)
	tickUavJamming(e)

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

// rejectOrder 记一条命令回执（相位内的裁决用）。
func rejectOrder(e *Engine, u *Unit, o protocol.Order, reason string) {
	orderID := o.ID
	if orderID == "" {
		orderID = fmt.Sprintf("%s-%d", u.ID, e.Turn)
	}
	e.Rejections[u.Side] = append(e.Rejections[u.Side], protocol.Rejection{OrderID: orderID, Reason: reason})
	pushEvent(e, Event{"type": "reject", "unit": u.ID, "order_id": orderID, "reason": reason})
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

// isBattalionHq / isCompanyHq / isOperator / isCombatUnit 是编制身份判定。
func isBattalionHq(u *Unit) bool {
	return u.Role == "battalion_hq" || hasSubstring(u.Kind, "battalion_hq")
}

func isCompanyHq(u *Unit) bool {
	return u.Role == "company_hq" || hasSubstring(u.Kind, "company_hq")
}

func isOperator(u *Unit) bool {
	return u.Role == protocol.EWRoleUAVOperator || u.Controls != ""
}

func isCombatUnit(u *Unit) bool {
	if u.IsUav {
		return false
	}
	switch u.Class {
	case "recon", "infantry", "armor", "support":
		return true
	}
	return false
}

// controlsModel 判断操作组能不能放飞这个型号。
func controlsModel(u *Unit, model string) bool {
	return u.Controls != "" && u.Controls == model
}

// hasAirborneUav 判断操作组是否已有在空无人机。
func hasAirborneUav(e *Engine, operator *Unit) bool {
	for _, x := range e.Units {
		if x.IsUav && !x.Destroyed && x.Operator == operator.ID {
			return true
		}
	}
	return false
}

// applyMixedMultiplier 算混编乘数 K（R-6.3）。
// 只作用于软因素，落到「命中率 ×K」与「C2 延迟 +1」两处。
// 注意是**每方各算一份**——混编是编制决策，不跨阵营传染。
func applyMixedMultiplier(e *Engine) {
	if e.Mixed == nil {
		e.Mixed = map[string]MixedInfo{}
	}
	for _, side := range []string{protocol.SideBlue, protocol.SideRed} {
		var list []*Unit
		for _, u := range e.Units {
			if u.Side == side {
				list = append(list, u)
			}
		}
		var info MixedInfo
		if preset, ok := e.Config.Mixed[side]; ok {
			info = preset
		} else {
			countries := map[string]bool{}
			supportish := 0
			for _, u := range list {
				if u.Country != "" {
					countries[u.Country] = true
				}
				if u.Class == "support" || u.Class == "hq" {
					supportish++
				}
			}
			r := 0.0
			if len(list) > 0 {
				r = float64(supportish) / float64(len(list))
			}
			f := float64(len(countries))
			m := 0.0
			if f > 1 {
				m = (f - 1) * (1 + Mixed.Beta*r)
			}
			k := 1 - Mixed.M*m
			if k < Mixed.Floor {
				k = Mixed.Floor
			}
			info = MixedInfo{F: f, R: r, M: m, K: k}
		}
		if info.K <= 0 {
			info.K = 1
		}
		e.Mixed[side] = info
		for _, u := range list {
			u.K = info.K
		}
	}
}
