package bots

import (
	"math"
	"sort"
	"strings"

	"firefight/internal/protocol"
	"firefight/internal/sim"
)

// SimpleBot 是参考 bot：只用 State 做决策，不读引擎内部。
//
// 它故意写得很朴素——推进到目标点、看得见就打、炮兵提前一轮呼叫、补给车贴上去补弹。
// 目的是**证明协议够用**：如果这份 bot 能打完一局，说明 State 里的信息足够指挥；
// 如果它频繁因为缺信息而卡住，那是协议的锅，不是 bot 的锅。
//
// 唯一记住的东西是地形（R-1.4.6 地形全知，首帧全量下发，之后缓存）。

// roughRange 是粗射程上限（格）。步兵武器 800m 上下，车载炮 2~3km，反坦克导弹 3~5km。
var roughRange = map[string]int{
	"inf": 8, "recon": 8, "vehicle": 18, "support": 30, "air": 30,
}

// artyKeywords 用来认炮兵型号。
var artyKeywords = []string{
	"plz", "m109", "2s19", "msta", "pll05", "sr5", "bm30", "m142", "himars", "smerch", "pzh",
}

// companyStandoff 是连部与本连突击目标的距离——太靠前就是送人头（R-3.5.1「连部是目标」）。
const companyStandoff = 5

// SimpleBot 是一个进程内的脚本营长。
type SimpleBot struct {
	side    string
	name    string
	terrain map[string]string
	planned int
}

// NewSimple 造一个参考 bot。
func NewSimple(side string) *SimpleBot {
	return &SimpleBot{
		side:    side,
		name:    "simple-" + side,
		terrain: map[string]string{},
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
	units := view.Units
	enemies := view.VisibleEnemies
	objectives := view.Objectives

	var orders []protocol.Order

	// 目标点分配：优先抢**不属于自己**的点；全占了才驻守。
	// 不然一半单位在自家点上待着，另一半在对面点上待着，两边永远碰不上。
	var targets []protocol.ObjectiveView
	for _, o := range objectives {
		if o.Owner != b.side {
			targets = append(targets, o)
		}
	}
	if len(targets) == 0 {
		targets = objectives
	}

	type assign struct {
		goal protocol.Pos
		obj  protocol.Pos
	}
	assigned := map[string]assign{}

	var combat []protocol.UnitView
	for _, u := range units {
		if !isSupportRole(u) || isCompanyHQ(u) {
			combat = append(combat, u)
		}
	}
	sort.SliceStable(combat, func(i, j int) bool { return combat[i].ID < combat[j].ID })
	for i, u := range combat {
		if len(targets) == 0 {
			break
		}
		t := targets[i%len(targets)]
		// R-1.3 判定区是「本格 + 6 邻格」，不必挤进格子里。
		// 目标点常在村镇（U 建筑群）上，而车辆进不了建筑群——所以车辆取邻格落脚。
		spot, ok := stagingPos(b.terrain, t.Pos, isFoot(u))
		if !ok {
			continue
		}
		assigned[u.ID] = assign{goal: spot, obj: t.Pos}
	}

	for _, u := range units {
		if u.Pending != nil {
			continue // 命令还在路上，别再改主意（R-3.5.3 替换会重置延迟）
		}
		if u.Cohesion == protocol.CohesionRout || (u.Form != nil && *u.Form == protocol.FormStraggler) {
			continue
		}
		uid := u.ID

		// 1) 补给源：先看有没有相邻的、弹不满的友军
		if u.Supply != nil {
			cap := 1
			if u.SupplyMaxTargets != nil {
				cap = *u.SupplyMaxTargets
			}
			var needy []string
			for _, x := range units {
				if x.ID == uid || !adjacent(u.Pos, x.Pos) || !needsAmmo(x) {
					continue
				}
				needy = append(needy, x.ID)
				if len(needy) >= cap {
					break
				}
			}
			if len(needy) > 0 {
				orders = append(orders, protocol.Order{Unit: uid, Type: protocol.OrderSupply, Targets: needy})
				continue
			}
		}

		// 2) 炮兵：有可见目标就提前一轮呼叫（T 下达、T+1 落点）
		if isArtillery(u) && ammoOf(u, protocol.AmmoHE) >= 2 {
			spot, ok := pickBombardPoint(enemies, units)
			if ok && protocol.Distance(u.Pos, spot) <= roughRange["support"] {
				rounds := ammoOf(u, protocol.AmmoHE)
				if rounds > 6 {
					rounds = 6
				}
				accept := false
				abort := true
				orders = append(orders, protocol.Order{
					Unit: uid, Type: protocol.OrderIndirectFire,
					TargetPos: &spot, Rounds: &rounds,
					AcceptFratricide: &accept, AbortIfWarning: &abort,
				})
				continue
			}
		}

		// 3) 看得见、够得着就打
		if tgt, ok := pickTarget(u, enemies, b.terrain); ok {
			if ammo, ok2 := pickAmmo(u, tgt); ok2 {
				orders = append(orders, protocol.Order{
					Unit: uid, Type: protocol.OrderFire,
					Target: tgt.ID, Ammo: ammo,
				})
				continue
			}
		}

		// 4) 连部：跟着本连往前，但要落在后面一点——它得把单位兜在 8 格网里（R-3.5.1）
		if isCompanyHQ(u) {
			a, ok := assigned[uid]
			if ok && protocol.Distance(u.Pos, a.obj) > companyStandoff {
				if path, ok2 := approachPath(b.terrain, u.Pos, a.goal, companyStandoff, isFoot(u)); ok2 {
					orders = append(orders, protocol.Order{Unit: uid, Type: protocol.OrderMove, Path: path})
				}
			}
			continue
		}

		// 5) 营部 / 补给车 / 炮兵：原地待着，别往前凑
		if isSupportRole(u) {
			if u.Posture == protocol.PostureMarch {
				orders = append(orders, protocol.Order{Unit: uid, Type: protocol.OrderPosture, Value: protocol.PostureCombat})
			}
			continue
		}

		// 6) 推进到目标点区域；已进入判定区就架枪
		a, ok := assigned[uid]
		if !ok {
			continue
		}
		if protocol.Distance(u.Pos, a.obj) <= 1 {
			bearing := guessThreatBearing(u.Pos, enemies)
			lo := norm(bearing - 60)
			hi := norm(bearing + 60)
			orders = append(orders, protocol.Order{
				Unit: uid, Type: protocol.OrderOverwatch,
				Sector: []float64{lo, hi},
			})
			continue
		}
		if path, ok2 := bfsPath(b.terrain, u.Pos, a.goal, 40, isFoot(u)); ok2 && len(path) > 1 {
			orders = append(orders, protocol.Order{Unit: uid, Type: protocol.OrderMove, Path: path})
		}
	}

	b.planned++
	for i := range orders {
		orders[i].ID = b.side + "-" + itoa(view.Turn) + "-" + itoa(i)
	}
	return &protocol.Orders{Orders: orders}, nil
}

// ---------------------------------------------------------------------------
// 决策片段
// ---------------------------------------------------------------------------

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
	return u.Supply != nil || strings.Contains(u.Kind, "battalion_hq") || isArtillery(u)
}

func isCompanyHQ(u protocol.UnitView) bool {
	return strings.Contains(u.Kind, "company_hq")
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

// pickTarget 挑一个能打的：优先反装甲打车辆，其次近的。看不见的（被树林/建筑挡）不算。
func pickTarget(u protocol.UnitView, enemies []protocol.EnemyView, terrain map[string]string) (protocol.EnemyView, bool) {
	limit := roughRange["vehicle"]
	if isFoot(u) {
		limit = roughRange["inf"]
	} else if u.Kind != "" && strings.Contains(u.Kind, "recon") {
		limit = roughRange["recon"]
	}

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

// pickBombardPoint 挑炮击点：只打看得见的敌人，挑扎堆的。看不见就不浪费弹药。
func pickBombardPoint(enemies []protocol.EnemyView, units []protocol.UnitView) (protocol.Pos, bool) {
	safe := func(pos protocol.Pos) bool {
		for _, x := range units {
			if protocol.Distance(x.Pos, pos) <= 1 {
				return false
			}
		}
		return true
	}

	best := protocol.Pos{}
	bestN := 0
	found := false
	for _, e := range enemies {
		if !safe(e.Pos) {
			continue
		}
		n := 0
		for _, o := range enemies {
			if protocol.Distance(o.Pos, e.Pos) <= 1 {
				n++
			}
		}
		if n > bestN {
			bestN = n
			best = e.Pos
			found = true
		}
	}
	return best, found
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

func (b *SimpleBot) cacheTerrain(view *protocol.State) {
	for _, c := range view.Terrain.Cells {
		b.terrain[c.Pos.Key()] = c.T
	}
}

// passable 能不能进这一格。
//
// 必须和 sim 的 MoveCost 对齐，否则 bot 会算出引擎拒收的路径
// （U 建筑群车辆不可入、W 水除非两栖不可入）。
// 两栖信息不在 State 里，所以车辆一律避水——宁可绕路，不要吃 INVALID_PATH。
func passable(terrain map[string]string, pos protocol.Pos, foot bool) bool {
	t, ok := terrain[pos.Key()]
	if !ok {
		return false // 没地形数据就不冒险
	}
	if t == "W" {
		return false
	}
	if t == "U" && !foot {
		return false // 建筑群仅步兵可入（R-1.2）
	}
	return true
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
