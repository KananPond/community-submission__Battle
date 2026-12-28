package bots

import (
	"math"
	"sort"
	"strconv"
	"strings"

	"firefight/internal/protocol"
	"firefight/internal/sim"
)

// SimpleBot 是参考 bot：只用 State 做决策，不读引擎内部。
//
// 它故意写得很朴素——推进到目标点、看得见就打、炮兵照着情报打、补给车贴上去补弹，
// 顺带把 v2 的电战开关、无人机放飞、防空值班、空袭 / 拔雷达都用上。
// 目的是**证明协议够用**：如果这份 bot 能打完一局，说明 State 里的信息足够指挥；
// 如果它频繁因为缺信息而卡住，那是协议的锅，不是 bot 的锅。
//
// 记住的东西只有两样：地形基线（R-1.4.6 地形全知，首帧全量下发、其后只发变化行）
// 与放飞型号的轮换游标（State 不下发 controls，只能靠回执换型号）。

// roughRange 是粗射程上限（格）。步兵武器 800m 上下，车载炮 2~3km，反坦克导弹 3~5km。
var roughRange = map[string]int{
	"inf": 8, "recon": 8, "vehicle": 18, "support": 30, "air": 30,
}

// artyKeywords 用来认炮兵型号。
var artyKeywords = []string{
	"plz", "m109", "2s19", "msta", "pll05", "sr5", "bm30", "m142", "himars", "smerch", "pzh",
}

// samKeywords 用来认防空单位：State 不下发武器表，只能按型号认（和 artyKeywords 一个路子）。
var samKeywords = []string{"fm90", "mshorad", "tor_m2", "pantsir"}

// objectiveBonus 是目标点类别的吸引力（R-1.3 的控点分折半），让 core 优先于边缘点。
var objectiveBonus = map[string]int{
	protocol.ObjectiveCore:   15,
	protocol.ObjectiveEdge:   7,
	protocol.ObjectiveHub:    6,
	protocol.ObjectiveHeight: 4,
}

const (
	// companyStandoff 是连部与本连突击目标的距离——太靠前就是送人头（R-3.5.1「连部是目标」）。
	companyStandoff = 5
	// designateRange 是目视标定的距离上限：步兵光学发现静止目标是 5 格（R-1.4.1），再远会吃 L2_BLOCKED。
	designateRange = 5
	// ffRadius 是友伤预警半径（R-5.2）：瞄准点 1 格内有友军就得显式接受，否则整条命令吃 FF-BLOCKED。
	ffRadius = 1
)

// SimpleBot 是一个进程内的脚本营长。
type SimpleBot struct {
	side string
	name string

	// 地形基线：首帧整体装载，其后按 changed_rows 覆盖对应行（R-9.1 v2）。
	terrain map[string]string // col,row → 地形代码
	roads   map[string]bool   // 道路叠加层，bot 选路不看它（引擎的移动力表也不看），只把基线留着
	rows    int

	// modelCursor：操作组 → 试到第几个型号（State 不下发 controls，只能轮着试）。
	modelCursor map[string]int
	// lastOrderUnit：上一帧 order_id → 单位，放飞被拒时要靠它认领回执。
	lastOrderUnit map[string]string

	planned int
}

// NewSimple 造一个参考 bot。
func NewSimple(side string) *SimpleBot {
	return &SimpleBot{
		side:          side,
		name:          "simple-" + side,
		terrain:       map[string]string{},
		roads:         map[string]bool{},
		modelCursor:   map[string]int{},
		lastOrderUnit: map[string]string{},
	}
}

// Name 返回 bot 名字。
func (b *SimpleBot) Name() string { return b.name }

// Close 无资源可释放。
func (b *SimpleBot) Close() error { return nil }

var _ sim.Commander = (*SimpleBot)(nil)

// Plan 生成一回合的命令。
func (b *SimpleBot) Plan(view *protocol.State) (*protocol.Orders, error) {
	b.cacheTerrain(view)
	b.learnRejections(view)

	// 单位按 id 升序遍历：命令的内容与顺序都不依赖 State 里的排列
	units := append([]protocol.UnitView(nil), view.Units...)
	sort.SliceStable(units, func(i, j int) bool { return units[i].ID < units[j].ID })
	enemies := view.VisibleEnemies
	assigned := b.assignObjectives(units, view.Objectives)

	orders := []protocol.Order{}
	sortieUsed := false  // 空袭与拔雷达合计每回合 1 架次
	guideIssued := false // 目视标定每回合派一个步兵就够了

	for _, u := range units {
		if u.Pending != nil {
			continue // 命令还在路上，别再改主意（R-3.5.3 替换会重置延迟）
		}
		if u.Cohesion == protocol.CohesionRout || (u.Form != nil && *u.Form == protocol.FormStraggler) {
			continue // rout 与散兵不接受任何命令（R-3.5.2 / R-2.3.7），发了整帧都会被退
		}
		uid := u.ID

		// 0) 营部：空袭 / 拔雷达不占主行动，所以排在补给判断前面——营部自己就带补给能力
		if !sortieUsed && isBattalionHQ(u) {
			if strike, ok := hqStrike(view, units, b.side); ok {
				strike.Unit = uid
				orders = append(orders, strike)
				sortieUsed = true
			}
		}

		// 1) 补给源：先看有没有相邻的、弹不满的友军
		if u.Supply != nil {
			limit := 1
			if u.SupplyMaxTargets != nil {
				limit = *u.SupplyMaxTargets
			}
			var needy []string
			for _, x := range units {
				if x.ID == uid || !adjacent(u.Pos, x.Pos) || !needsAmmo(x) {
					continue
				}
				needy = append(needy, x.ID)
				if len(needy) >= limit {
					break
				}
			}
			if len(needy) > 0 {
				orders = append(orders, protocol.Order{Unit: uid, Type: protocol.OrderSupply, Targets: needy})
				continue
			}
		}

		// 2) 电战组：开机是常态（不占主行动），开机才有禁飞区 / 探测能力（R-2.9）
		if u.EW != nil {
			if u.EW.On == nil || !*u.EW.On {
				on := true
				orders = append(orders, protocol.Order{Unit: uid, Type: protocol.OrderEWToggle, On: &on})
			}
			continue
		}

		// 3) 无人机操作组：有库存、没在空、不在整备就放飞（R-2.9，占主行动）
		if isUavOperator(u) {
			if order, ok := b.launchOrder(u, view.UavStock, units); ok {
				orders = append(orders, order)
			}
			continue
		}

		// 4) 防空：对空值班（R-4.5，占主行动）
		if isSamUnit(u) {
			orders = append(orders, protocol.Order{Unit: uid, Type: protocol.OrderAirDefense})
			continue
		}

		// 5) 炮兵：禁盲打——只打有目标指示的点（R-1.4.7）
		if isArtillery(u) && ammoOf(u, protocol.AmmoHE) >= 2 {
			if it, ok := pickIndication(view, units); ok && protocol.Distance(u.Pos, it.ApproxPos) <= roughRange["support"] {
				rounds := ammoOf(u, protocol.AmmoHE)
				if rounds > 6 {
					rounds = 6
				}
				accept, abort := false, true
				orders = append(orders, protocol.Order{
					Unit: uid, Type: protocol.OrderIndirectFire,
					Indication: &protocol.Indication{Level: it.Level, IntelID: it.ID},
					Rounds:     &rounds, AcceptFratricide: &accept, AbortIfWarning: &abort,
				})
				continue
			}
		}

		// 6) 没有可用 L2 时，让一个步兵去目视标定——L2 只有投送一层偏差，比 L1 准得多
		if !guideIssued && isFoot(u) && !hasFreshL2(view) && hasReadyArtillery(units) {
			if t, ok := pickTarget(u, enemies, b.terrain, designateRange); ok &&
				!blindForL2(b.terrain, t.Pos, protocol.Distance(u.Pos, t.Pos)) {
				orders = append(orders, protocol.Order{Unit: uid, Type: protocol.OrderGuide, Target: t.ID})
				guideIssued = true
				continue
			}
		}

		// 7) 看得见、够得着就打
		if tgt, ok := pickTarget(u, enemies, b.terrain, fireRange(u)); ok {
			if ammo, ok2 := pickAmmo(u, tgt); ok2 {
				orders = append(orders, protocol.Order{
					Unit: uid, Type: protocol.OrderFire,
					Target: tgt.ID, Ammo: ammo,
				})
				continue
			}
		}

		// 8) 连部：跟着本连往前，但要落在后面一点——它得把单位兜在 8 格网里（R-3.5.1）
		if isCompanyHQ(u) {
			a, ok := assigned[uid]
			if ok && protocol.Distance(u.Pos, a.obj) > companyStandoff {
				if path, ok2 := approachPath(b.terrain, u.Pos, a.goal, companyStandoff, isFoot(u)); ok2 {
					orders = append(orders, protocol.Order{Unit: uid, Type: protocol.OrderMove, Path: path})
				}
			}
			continue
		}

		// 9) 营部 / 补给车 / 炮兵：原地待着，别往前凑
		if isSupportRole(u) {
			if u.Posture == protocol.PostureMarch {
				orders = append(orders, protocol.Order{Unit: uid, Type: protocol.OrderPosture, Value: protocol.PostureCombat})
			}
			continue
		}

		// 10) 推进到目标点区域；已进入判定区就架枪
		a, ok := assigned[uid]
		if !ok {
			continue
		}
		if protocol.Distance(u.Pos, a.obj) <= 1 {
			bearing := guessThreatBearing(u.Pos, enemies)
			orders = append(orders, protocol.Order{
				Unit: uid, Type: protocol.OrderOverwatch,
				Sector: []float64{norm(bearing - 60), norm(bearing + 60)},
			})
			continue
		}
		if path, ok2 := bfsPath(b.terrain, u.Pos, a.goal, 40, isFoot(u)); ok2 && len(path) > 1 {
			orders = append(orders, protocol.Order{Unit: uid, Type: protocol.OrderMove, Path: path})
		}
	}

	b.planned++
	b.lastOrderUnit = make(map[string]string, len(orders))
	for i := range orders {
		orders[i].ID = b.side + "-" + strconv.Itoa(view.Turn) + "-" + strconv.Itoa(i)
		b.lastOrderUnit[orders[i].ID] = orders[i].Unit
	}
	return &protocol.Orders{Orders: orders}, nil
}

// ---------------------------------------------------------------------------
// 决策片段
// ---------------------------------------------------------------------------

// assign 是某个单位的目标点落脚点与判定区。
type assign struct {
	goal protocol.Pos
	obj  protocol.Pos
}

// assignObjectives 给每个战斗单位派一个目标点。
//
// 已经在判定区里的就地守住（否则刚占住一点就全员开拔，下回合又丢了）；
// 其余的抢离自己最近的、还不属于己方的点，每个点的人数有上限，免得全挤在一处。
// 单位按 id 升序、目标点按 id 升序遍历，同分取先到者——不依赖任何 map 的遍历顺序。
func (b *SimpleBot) assignObjectives(units []protocol.UnitView, objectives []protocol.ObjectiveView) map[string]assign {
	var combat []protocol.UnitView
	for _, u := range units {
		if !isSupportRole(u) || isCompanyHQ(u) {
			combat = append(combat, u)
		}
	}

	var open []protocol.ObjectiveView
	for _, o := range objectives {
		if o.Owner != b.side {
			open = append(open, o)
		}
	}
	if len(open) == 0 {
		open = objectives
	}
	sort.SliceStable(open, func(i, j int) bool { return open[i].ID < open[j].ID })

	perPoint := 2
	if len(open) > 0 {
		perPoint = (len(combat) + len(open) - 1) / len(open)
		if perPoint < 2 {
			perPoint = 2
		}
	}

	load := make(map[string]int, len(open))
	out := make(map[string]assign, len(combat))
	for _, u := range combat {
		var t *protocol.ObjectiveView
		for i := range objectives {
			if protocol.Distance(u.Pos, objectives[i].Pos) <= 1 {
				t = &objectives[i]
				break
			}
		}
		if t == nil {
			best := 1 << 30
			for i := range open {
				if load[open[i].ID] >= perPoint {
					continue
				}
				score := protocol.Distance(u.Pos, open[i].Pos) - objectiveBonus[open[i].Kind]
				if score < best {
					best, t = score, &open[i]
				}
			}
		}
		if t == nil {
			continue // 没有可抢的点：原地待命
		}
		load[t.ID]++
		// R-1.3 判定区是「本格 + 6 邻格」，不必挤进格子里。
		// 目标点常在村镇（U 建筑群）上，而车辆进不了建筑群——所以车辆取邻格落脚。
		spot, ok := stagingPos(b.terrain, t.Pos, isFoot(u))
		if !ok {
			continue
		}
		out[u.ID] = assign{goal: spot, obj: t.Pos}
	}
	return out
}

// hqStrike 营部这回合的架次给谁：敌雷达还在就拔雷达（R-4.8），否则拿情报打空袭（R-4.5）。
func hqStrike(view *protocol.State, units []protocol.UnitView, side string) (protocol.Order, bool) {
	air := view.Air
	if air == nil || (air.UsedThisTurn != nil && *air.UsedThisTurn) {
		return protocol.Order{}, false // 本回合那 1 架次已经用掉（NO_SORTIE）
	}
	ready := false
	for _, f := range air.Fighters {
		if f.Status == protocol.FighterReady && f.CooldownLeft != nil && *f.CooldownLeft <= 0 {
			ready = true
			break
		}
	}
	if !ready {
		return protocol.Order{}, false // 没有冷却完毕的战机（AIR_COOLDOWN）
	}
	for _, r := range view.Radars {
		if r.Side != side && r.Status != protocol.RadarDestroyed {
			return protocol.Order{Type: protocol.OrderStrikeRadar, RadarID: r.ID}, true
		}
	}
	if it, ok := pickIndication(view, units); ok {
		return protocol.Order{
			Type:       protocol.OrderAirStrike,
			Indication: &protocol.Indication{Level: it.Level, IntelID: it.ID},
		}, true
	}
	return protocol.Order{}, false
}

// launchOrder 操作组这回合能不能放飞、放哪个型号（R-2.9，占主行动）。
func (b *SimpleBot) launchOrder(u protocol.UnitView, stock map[string]int, units []protocol.UnitView) (protocol.Order, bool) {
	if u.Refit != nil && *u.Refit > 0 {
		return protocol.Order{}, false // 整备中（UAV_BUSY）
	}
	if u.LaunchedThisTurn != nil && *u.LaunchedThisTurn {
		return protocol.Order{}, false // 本回合已放飞
	}
	for _, x := range units {
		if x.Operator != nil && *x.Operator == u.ID {
			return protocol.Order{}, false // 已有在空无人机
		}
	}

	models := make([]string, 0, len(stock))
	for m, n := range stock {
		if n > 0 {
			models = append(models, m)
		}
	}
	if len(models) == 0 {
		return protocol.Order{}, false // 库存见底（UAV_STOCK_EMPTY）
	}
	sort.Strings(models) // 型号按 id 定序，别依赖 map 的遍历顺序
	return protocol.Order{
		Unit: u.ID, Type: protocol.OrderLaunchUAV,
		Model: models[b.modelCursor[u.ID]%len(models)],
	}, true
}

// learnRejections 从上一帧的回执里学：放飞型号不对就换下一个型号试（R-9.4）。
func (b *SimpleBot) learnRejections(view *protocol.State) {
	for _, r := range view.Rejections {
		if r.Reason != protocol.RejectUAVModelMismatch {
			continue
		}
		if uid, ok := b.lastOrderUnit[r.OrderID]; ok {
			b.modelCursor[uid]++
		}
	}
}

// pickIndication 挑一条能用的目标指示：未过期、L2 没失效、落点 1 格内没有友军（免得吃 FF-BLOCKED）。
// L2 只有投送一层偏差，优先用它；同级按 State 里的先后取第一条。
func pickIndication(view *protocol.State, units []protocol.UnitView) (protocol.IntelView, bool) {
	best := protocol.IntelView{}
	bestRank := 0
	found := false
	for _, it := range view.Intel {
		if it.ExpiresTurn != nil && *it.ExpiresTurn < view.Turn {
			continue // 已过期（INTEL_EXPIRED）
		}
		if it.Level == protocol.IntelL2 && staleL2(it, view.VisibleEnemies) {
			continue // 目标已经挪窝（L2 立即失效，INTEL_STALE）
		}
		if friendlyNear(units, it.ApproxPos) {
			continue
		}
		rank := 1
		if it.Level == protocol.IntelL2 {
			rank = 2
		}
		if !found || rank > bestRank {
			best, bestRank, found = it, rank, true
		}
	}
	return best, found
}

// hasFreshL2 本方是否已有可用的 L2 标定——有的话就不用再派步兵去标。
func hasFreshL2(view *protocol.State) bool {
	for _, it := range view.Intel {
		if it.Level != protocol.IntelL2 {
			continue
		}
		if it.ExpiresTurn != nil && *it.ExpiresTurn < view.Turn {
			continue
		}
		if staleL2(it, view.VisibleEnemies) {
			continue
		}
		return true
	}
	return false
}

// staleL2：L2 的 approx_pos 就是标定那一刻的真实格，目标挪了位置就作废。
// 目标还看得见、位置又对不上，就别拿它下命令。
func staleL2(it protocol.IntelView, enemies []protocol.EnemyView) bool {
	for _, e := range enemies {
		if e.ID == it.TargetID && !e.Pos.Equal(it.ApproxPos) {
			return true
		}
	}
	return false
}

// friendlyNear 落点附近有没有友军（间瞄的友伤预警，R-5.2）。
func friendlyNear(units []protocol.UnitView, pos protocol.Pos) bool {
	for _, x := range units {
		if protocol.Distance(x.Pos, pos) <= ffRadius {
			return true
		}
	}
	return false
}

func isArtillery(u protocol.UnitView) bool {
	kind := strings.ToLower(u.Kind)
	for _, k := range artyKeywords {
		if strings.Contains(kind, k) {
			return true
		}
	}
	return ammoOf(u, protocol.AmmoHE) >= 10 && ammoOf(u, protocol.AmmoAP) == 0 &&
		u.Supply == nil && u.Form == nil
}

func isSupportRole(u protocol.UnitView) bool {
	return u.Supply != nil || isBattalionHQ(u) || isArtillery(u) ||
		u.EW != nil || isUavOperator(u) || isSamUnit(u)
}

func isBattalionHQ(u protocol.UnitView) bool {
	return strings.Contains(u.Kind, "battalion_hq")
}

func isCompanyHQ(u protocol.UnitView) bool {
	return strings.Contains(u.Kind, "company_hq")
}

// isUavOperator 认无人机操作组：型号名带 uav_operator，或者引擎给了放飞 / 整备字段（R-9.1）。
// 无人机自己（operator 非空）不算——它由操作组放飞，自己只管飞。
func isUavOperator(u protocol.UnitView) bool {
	if u.Operator != nil {
		return false
	}
	if u.LaunchedThisTurn != nil || u.Refit != nil {
		return true
	}
	return strings.Contains(strings.ToLower(u.Kind), "uav_operator")
}

// isSamUnit 认防空单位：State 不下发武器表，只能按型号猜；认错只吃一条 NO_AD_WEAPON 回执。
func isSamUnit(u protocol.UnitView) bool {
	kind := strings.ToLower(u.Kind)
	for _, k := range samKeywords {
		if strings.Contains(kind, k) {
			return true
		}
	}
	return false
}

func hasReadyArtillery(units []protocol.UnitView) bool {
	for _, x := range units {
		if isArtillery(x) && ammoOf(x, protocol.AmmoHE) >= 2 {
			return true
		}
	}
	return false
}

func needsAmmo(u protocol.UnitView) bool {
	for _, v := range u.Ammo {
		if v <= 2 {
			return true
		}
	}
	return false
}

func ammoOf(u protocol.UnitView, kind string) int {
	if u.Ammo == nil {
		return 0
	}
	return u.Ammo[kind]
}

// isFoot 判断是否步兵——State 里只有步兵班/组带 form，车辆没有。
func isFoot(u protocol.UnitView) bool { return u.Form != nil }

// fireRange 是这个单位的粗射程上限（格）。
func fireRange(u protocol.UnitView) int {
	switch {
	case isFoot(u):
		return roughRange["inf"]
	case strings.Contains(u.Kind, "recon"):
		return roughRange["recon"]
	default:
		return roughRange["vehicle"]
	}
}

// pickTarget 挑一个能打的：优先反装甲打车辆，其次近的。看不见的（被树林/建筑挡）不算。
func pickTarget(u protocol.UnitView, enemies []protocol.EnemyView, terrain map[string]string, limit int) (protocol.EnemyView, bool) {
	best := protocol.EnemyView{}
	bestScore := 1 << 30
	found := false

	for _, e := range enemies {
		if e.Confidence == protocol.ConfidenceLastKnown {
			continue // 过期位置只能压制，先不浪费弹药
		}
		d := protocol.Distance(u.Pos, e.Pos)
		if d > limit {
			continue
		}
		// R-1.2：树林、建筑群阻挡视线。不判这条会白白吃 NO_LOS 回执
		if !roughLOS(terrain, u.Pos, e.Pos) {
			continue
		}
		score := d
		if e.Class == "vehicle" && hasATGM(u) {
			score -= 2
		}
		if score < bestScore {
			bestScore = score
			best = e
			found = true
		}
	}
	return best, found
}

func hasATGM(u protocol.UnitView) bool { return ammoOf(u, protocol.AmmoATGM) > 0 }

// pickAmmo 选弹种。
func pickAmmo(u protocol.UnitView, target protocol.EnemyView) (string, bool) {
	if target.Class == "vehicle" || target.Class == "air" {
		for _, a := range []string{protocol.AmmoATGM, protocol.AmmoAP, protocol.AmmoHE, protocol.AmmoSmallArms} {
			if ammoOf(u, a) > 0 {
				return a, true
			}
		}
		return "", false
	}
	for _, a := range []string{protocol.AmmoHE, protocol.AmmoSmallArms, protocol.AmmoATGM} {
		if ammoOf(u, a) > 0 {
			return a, true
		}
	}
	return "", false
}

func guessThreatBearing(pos protocol.Pos, enemies []protocol.EnemyView) float64 {
	if len(enemies) == 0 {
		return 0
	}
	bestD := 1 << 30
	best := enemies[0]
	for _, e := range enemies {
		if d := protocol.Distance(pos, e.Pos); d < bestD {
			bestD = d
			best = e
		}
	}
	ax, ay := sim.HexToPixel(pos)
	bx, by := sim.HexToPixel(best.Pos)
	return norm(math.Atan2(bx-ax, by-ay) * 180 / math.Pi)
}

// ---------------------------------------------------------------------------
// 地形（只用 State 里拿到的地形）
// ---------------------------------------------------------------------------

// cacheTerrain 维护地形基线（R-9.1 v2）。
//
// 首帧给全量 rows / road_rows，其后每帧只给 changed_rows（烟幕生灭、建筑损毁）——
// 引擎不会重发整张图，所以基线必须由 bot 自己养着。
func (b *SimpleBot) cacheTerrain(view *protocol.State) {
	t := view.Terrain
	b.rows = t.Grid[1]

	if len(t.Rows) > 0 {
		b.terrain = make(map[string]string, len(t.Rows)*t.Grid[0])
		b.roads = make(map[string]bool, len(t.RoadRows)*t.Grid[0])
		for r, line := range t.Rows {
			b.loadRow(r, line)
		}
		for r, line := range t.RoadRows {
			for c := 0; c < len(line); c++ {
				if line[c] == '1' {
					b.roads[protocol.Pos{c, r}.Key()] = true
				}
			}
		}
		return
	}

	// 变化行按键排序后覆盖：与 map 的遍历顺序无关，保证同种子可复现
	keys := make([]string, 0, len(t.ChangedRows))
	for k := range t.ChangedRows {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		r, err := strconv.Atoi(k)
		if err != nil || r < 0 || r >= b.rows {
			continue
		}
		b.loadRow(r, t.ChangedRows[k])
	}
}

// loadRow 把一整行地形代码写进基线。代码都是单字节 ASCII，按字节下标取格即可。
func (b *SimpleBot) loadRow(r int, line string) {
	for c := 0; c < len(line); c++ {
		b.terrain[protocol.Pos{c, r}.Key()] = string(line[c])
	}
}

// passable 能不能进这一格。
//
// 必须和 sim 的 MoveCost 对齐，否则 bot 会算出引擎拒收的路径
// （U 建筑群车辆不可入、W 水除非两栖不可入）。
// 两栖信息不在 State 里，所以车辆一律避水——宁可绕路，不要吃 INVALID_PATH。
// 烟幕（S）盖掉了底下的静态地形，看不出是水还是建筑群，也按不可进处理。
func passable(terrain map[string]string, pos protocol.Pos, foot bool) bool {
	switch terrain[pos.Key()] {
	case "O", "h", "H", "F", "u":
		return true
	case "U":
		return foot // 建筑群仅步兵可入（R-1.2）
	default:
		return false // 水域、烟幕、地图外与未知代码：一律不冒险
	}
}

// roughLOS 判断树林 / 建筑群是否挡视线（R-1.2）。只看中间格，起终点本身不算。
func roughLOS(terrain map[string]string, from, to protocol.Pos) bool {
	line := protocol.HexLine(from, to)
	if len(line) <= 2 {
		return true
	}
	for i := 1; i < len(line)-1; i++ {
		code, ok := terrain[line[i].Key()]
		if !ok {
			return true // 没数据的格不阻断，交给引擎判
		}
		if code == "F" || code == "U" {
			return false
		}
	}
	return true
}

// blindForL2 目标躲在树林 / 建筑群里时，1 格以外标不出来（R-1.4.7 ④）；烟幕里的目标光学根本看不见。
// 硬发只会吃 L2_BLOCKED。
func blindForL2(terrain map[string]string, pos protocol.Pos, d int) bool {
	if d <= 1 {
		return false
	}
	switch terrain[pos.Key()] {
	case "F", "U", "S":
		return true
	}
	return false
}

// bfsPath 找一条连续路径（bot 自己算，不依赖引擎的 A*）。
func bfsPath(terrain map[string]string, from, to protocol.Pos, maxLen int, foot bool) ([]protocol.Pos, bool) {
	startKey := from.Key()
	goalKey := to.Key()
	if startKey == goalKey {
		return []protocol.Pos{from}, true
	}

	prev := map[string]protocol.Pos{}
	visited := map[string]bool{startKey: true}
	queue := []protocol.Pos{from}
	head := 0

	for head < len(queue) {
		cur := queue[head]
		head++
		if len(queue) > maxLen*40 {
			break
		}
		for _, nb := range protocol.Neighbors(cur) {
			k := nb.Key()
			if visited[k] || !passable(terrain, nb, foot) {
				continue
			}
			visited[k] = true
			prev[k] = cur
			if k == goalKey {
				// 回溯
				path := []protocol.Pos{nb}
				curKey := k
				for {
					pr, ok := prev[curKey]
					if !ok {
						break
					}
					path = append([]protocol.Pos{pr}, path...)
					curKey = pr.Key()
				}
				if len(path) > maxLen {
					path = path[:maxLen]
				}
				return path, true
			}
			queue = append(queue, nb)
		}
	}

	// 到不了就退回一步朝目标的贪心走法
	best := protocol.Pos{}
	bestD := 1 << 30
	found := false
	for _, p := range protocol.Neighbors(from) {
		if !passable(terrain, p, foot) {
			continue
		}
		d := protocol.Distance(p, to)
		if d < bestD || (d == bestD && found && (p[0] < best[0] || (p[0] == best[0] && p[1] < best[1]))) {
			bestD = d
			best = p
			found = true
		}
	}
	if !found {
		return nil, false
	}
	return []protocol.Pos{from, best}, true
}

// approachPath 走到离目标 standoff 格就停——连部不该顶到最前面。
func approachPath(terrain map[string]string, from, to protocol.Pos, standoff int, foot bool) ([]protocol.Pos, bool) {
	path, ok := bfsPath(terrain, from, to, 40, foot)
	if !ok || len(path) <= standoff+2 {
		return nil, false
	}
	trimmed := path[:len(path)-standoff]
	if len(trimmed) <= 1 {
		return nil, false
	}
	return trimmed, true
}

// stagingPos 落脚点：目标格本身能走就用它；走不进去（建筑群对车辆封闭）
// 就取 6 邻格里第一个可走的。R-1.3 的判定区是本格 + 邻格，停在邻格同样算占领。
func stagingPos(terrain map[string]string, objPos protocol.Pos, foot bool) (protocol.Pos, bool) {
	if passable(terrain, objPos, foot) {
		return objPos, true
	}
	var ring []protocol.Pos
	for _, p := range protocol.Neighbors(objPos) {
		if passable(terrain, p, foot) {
			ring = append(ring, p)
		}
	}
	if len(ring) == 0 {
		return protocol.Pos{}, false
	}
	sort.Slice(ring, func(i, j int) bool {
		if ring[i][0] != ring[j][0] {
			return ring[i][0] < ring[j][0]
		}
		return ring[i][1] < ring[j][1]
	})
	return ring[0], true
}

func adjacent(a, b protocol.Pos) bool { return protocol.IsAdjacent(a, b) }

func norm(deg float64) float64 {
	v := float64(int(deg) % 360)
	if v < 0 {
		v += 360
	}
	return v
}
