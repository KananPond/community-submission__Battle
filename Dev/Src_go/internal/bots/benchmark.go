package bots

import (
	"container/heap"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"firefight/internal/protocol"
	"firefight/internal/sim"
)

// M4 基准 bot：medium 直接复用 SimpleBot；strong 在同一 State-only 接口上做战术改进。
// 算法对齐 Dev/Exp_js/src/bots/benchmark.js。

var (
	strongArtyRe     = regexp.MustCompile(`(?i)plz|m109|2s19|msta|pll05|sr5|bm30|m142|himars|smerch|pzh`)
	strongSAMRe      = regexp.MustCompile(`(?i)fm90|mshorad|tor_m2|pantsir|_sam\b`)
	strongOperatorRe = regexp.MustCompile(`uav_operator`)
	strongHighValRe  = regexp.MustCompile(`ew_jammer|ew_detector|uav_operator|supply`)
)

const (
	marchThreatRadius = 18
	concealSafeRadius = 20
)

var strongMainActions = map[string]bool{
	protocol.OrderMove: true, protocol.OrderFire: true, protocol.OrderOverwatch: true,
	protocol.OrderGuide: true, protocol.OrderConceal: true, protocol.OrderSupply: true,
	protocol.OrderIndirectFire: true, protocol.OrderLaunchUAV: true, protocol.OrderAirDefense: true,
}

var strongObjectiveValue = map[string]int{"core": 30, "edge": 15, "hub": 12, "height": 8}

// NewBenchmark 创建 medium / strong 两档基准 bot。medium 复用参考 bot。
func NewBenchmark(side, level string) (sim.Commander, error) {
	switch level {
	case "", "medium":
		return NewMediumBot(side), nil
	case "strong":
		return NewStrongBot(side), nil
	default:
		return nil, fmt.Errorf("未知基准档位：%s（应为 medium / strong）", level)
	}
}

// NewMediumBot 是中等档基准 bot（复用 SimpleBot）。
func NewMediumBot(side string) *SimpleBot {
	b := NewSimple(side)
	b.name = "benchmark-medium-" + side
	return b
}

// NewStrongBot 是强档基准 bot。
func NewStrongBot(side string) *StrongBot {
	return &StrongBot{
		side: side, name: "benchmark-strong-" + side,
		base: NewSimple(side), fields: map[string]map[string]float64{},
	}
}

// StrongBot 的战术改进全部只读协议 State，不访问引擎内部。
type StrongBot struct {
	side        string
	name        string
	base        *SimpleBot
	cols        int
	rows        int
	terrain     map[string]string
	fields      map[string]map[string]float64
	currentTurn int
	seq         int
	planned     int
}

func (b *StrongBot) Name() string      { return b.name }
func (b *StrongBot) Close() error      { return nil }
func (b *StrongBot) TurnsPlanned() int { return b.planned }

var _ sim.Commander = (*StrongBot)(nil)

func (b *StrongBot) nextOrder(typ, unit string, extra func(*protocol.Order)) protocol.Order {
	b.seq++
	o := protocol.Order{
		ID:   "strong-" + b.side + "-" + strconv.Itoa(b.currentTurn) + "-" + strconv.Itoa(b.seq),
		Unit: unit, Type: typ,
	}
	if extra != nil {
		extra(&o)
	}
	return o
}

// currentTurn 只在单次 Plan 内使用，避免 nextOrder 传参噪音。
// StrongBot 非并发使用（对局回合顺序调用）。

func (b *StrongBot) Plan(view *protocol.State) (*protocol.Orders, error) {
	b.currentTurn = view.Turn
	baseOut, err := b.base.Plan(view)
	if err != nil {
		return nil, err
	}
	b.terrain = b.base.terrain
	b.cols, b.rows = view.Terrain.Grid[0], view.Terrain.Grid[1]
	if b.cols <= 0 || b.rows <= 0 {
		for k := range b.terrain {
			p := strings.Split(k, ",")
			c, _ := strconv.Atoi(p[0])
			r, _ := strconv.Atoi(p[1])
			if c+1 > b.cols {
				b.cols = c + 1
			}
			if r+1 > b.rows {
				b.rows = r + 1
			}
		}
	}

	units := view.Units
	byID := make(map[string]protocol.UnitView, len(units))
	for _, u := range units {
		byID[u.ID] = u
	}
	enemies := view.VisibleEnemies
	objectives := view.Objectives
	intel := view.Intel
	inBounds := func(p protocol.Pos) bool { return p[0] >= 0 && p[0] < b.cols && p[1] >= 0 && p[1] < b.rows }

	orders := []protocol.Order{}
	mainByUnit := map[string]string{}
	for _, raw := range baseOut.Orders {
		u, ok := byID[raw.Unit]
		if !ok {
			continue
		}
		if raw.Type == protocol.OrderPosture {
			continue
		}
		if strongIsUAV(u) && strongMainActions[raw.Type] {
			continue
		}
		if strongIsManeuver(u) && (raw.Type == protocol.OrderMove || raw.Type == protocol.OrderOverwatch) {
			continue
		}
		o := raw
		o.Path = append([]protocol.Pos(nil), raw.Path...)
		o.Sector = append([]float64(nil), raw.Sector...)
		o.Targets = append([]string(nil), raw.Targets...)

		switch o.Type {
		case protocol.OrderFire:
			if isCompanyHQ(u) {
				continue
			}
			target, found := b.pickStrongTarget(u, enemies)
			if !found {
				continue
			}
			ammo, found := pickAmmo(u, target)
			if !found {
				continue
			}
			o.Target, o.Ammo = target.ID, ammo
		case protocol.OrderOverwatch:
			if b.canHide(u, enemies) {
				if !boolVal(u.Concealed) {
					o.Type = protocol.OrderConceal
					o.Sector = nil
				} else {
					continue
				}
			} else {
				o.Sector = strongOverwatchSector(u, enemies, b.side)
			}
		case protocol.OrderIndirectFire:
			it, found := b.bestIndication(intel, enemies, units, view.Turn, &u.Pos, float64(roughRange["support"]))
			if !found {
				continue
			}
			o.Indication = &protocol.Indication{Level: it.Level, IntelID: it.ID}
		case protocol.OrderAirStrike:
			it, found := b.bestIndication(intel, enemies, units, view.Turn, nil, math.Inf(1))
			if !found {
				continue
			}
			o.Indication = &protocol.Indication{Level: it.Level, IntelID: it.ID}
		case protocol.OrderSupply:
			sort.SliceStable(o.Targets, func(i, j int) bool {
				ua := byID[o.Targets[i]]
				ub := byID[o.Targets[j]]
				a, b := strongUrgency(ua), strongUrgency(ub)
				if a != b {
					return a > b
				}
				return o.Targets[i] < o.Targets[j]
			})
		}
		orders = append(orders, o)
		if strongMainActions[o.Type] {
			mainByUnit[o.Unit] = o.Type
		}
	}

	goals := []protocol.ObjectiveView{}
	for _, obj := range objectives {
		if obj.Kind == protocol.ObjectiveCore {
			goals = append(goals, obj)
		}
	}
	if len(goals) == 0 && len(objectives) > 0 {
		goals = append(goals, objectives[0])
	}
	load := map[string]int{}
	spotLoad := map[string]int{}
	maneuver := []protocol.UnitView{}
	for _, u := range units {
		if strongIsManeuver(u) {
			maneuver = append(maneuver, u)
		}
	}
	sort.Slice(maneuver, func(i, j int) bool { return maneuver[i].ID < maneuver[j].ID })

	for _, u := range maneuver {
		if u.Pending != nil || u.Cohesion == protocol.CohesionRout || (u.Form != nil && *u.Form == protocol.FormStraggler) {
			continue
		}
		if _, busy := mainByUnit[u.ID]; busy {
			continue
		}
		obj, found := pickStrongCore(u, goals, load)
		if !found {
			continue
		}
		foot := isFoot(u)
		if isCompanyHQ(u) {
			if protocol.Distance(u.Pos, obj.Pos) <= 6 {
				continue
			}
			goal, ok := stagingPos(b.terrain, obj.Pos, foot)
			if !ok {
				continue
			}
			path, ok := b.pathTo(u.Pos, goal, 40, foot)
			if !ok || len(path) <= 7 {
				continue
			}
			trimmed := path[:len(path)-6]
			if len(trimmed) > 1 {
				orders = append(orders, b.nextOrder(protocol.OrderMove, u.ID, func(o *protocol.Order) { o.Path = trimmed }))
				mainByUnit[u.ID] = protocol.OrderMove
			}
			continue
		}

		if protocol.Distance(u.Pos, obj.Pos) <= 1 {
			if b.canHide(u, enemies) {
				if !boolVal(u.Concealed) {
					orders = append(orders, b.nextOrder(protocol.OrderConceal, u.ID, nil))
					mainByUnit[u.ID] = protocol.OrderConceal
				}
			} else {
				sector := strongOverwatchSector(u, enemies, b.side)
				orders = append(orders, b.nextOrder(protocol.OrderOverwatch, u.ID, func(o *protocol.Order) { o.Sector = sector }))
				mainByUnit[u.ID] = protocol.OrderOverwatch
			}
			continue
		}

		if u.Active != nil && u.Active.Type == protocol.OrderMove && u.Active.StepsLeft > 0 {
			continue
		}
		goal, ok := b.pickZoneSpot(u, obj, spotLoad)
		if !ok {
			continue
		}
		path, ok := b.pathTo(u.Pos, goal, 40, foot)
		if ok && len(path) > 1 {
			orders = append(orders, b.nextOrder(protocol.OrderMove, u.ID, func(o *protocol.Order) { o.Path = path }))
			mainByUnit[u.ID] = protocol.OrderMove
		}
	}

	// 无人机前出敌方半场高价值目标。
	for _, u := range units {
		if !strongIsUAV(u) || u.Pending != nil || u.Cohesion == protocol.CohesionRout {
			continue
		}
		if _, busy := mainByUnit[u.ID]; busy {
			continue
		}
		goal, ok := b.uavGoal(u, objectives)
		if !ok {
			continue
		}
		if path, ok := b.airPath(u.Pos, goal, 10, enemies, inBounds); ok {
			orders = append(orders, b.nextOrder(protocol.OrderMove, u.ID, func(o *protocol.Order) { o.Path = path }))
			mainByUnit[u.ID] = protocol.OrderMove
		}
	}

	// 行军/战斗姿态：移动且 18 格内无可见非过期敌情时切 march。
	for _, u := range units {
		if strongIsUAV(u) || u.Pending != nil || u.Cohesion == protocol.CohesionRout || (u.Form != nil && *u.Form == protocol.FormStraggler) {
			continue
		}
		activeMove := u.Active != nil && u.Active.Type == protocol.OrderMove && u.Active.StepsLeft > 0
		moving := mainByUnit[u.ID] == protocol.OrderMove || (mainByUnit[u.ID] == "" && activeMove)
		threat := strongEnemyNear(u.Pos, enemies, marchThreatRadius)
		desired := protocol.PostureCombat
		if moving && !threat {
			desired = protocol.PostureMarch
		}
		if u.Posture != desired {
			val := desired
			orders = append(orders, b.nextOrder(protocol.OrderPosture, u.ID, func(o *protocol.Order) { o.Value = val }))
		}
	}

	b.planned++
	return &protocol.Orders{Orders: orders}, nil
}

// ---------------------------------------------------------------------------
// 决策片段
// ---------------------------------------------------------------------------

func boolVal(p *bool) bool { return p != nil && *p }

func strongIsUAV(u protocol.UnitView) bool { return u.EnduranceLeft != nil || u.Operator != nil }

func strongIsArtillery(u protocol.UnitView) bool {
	return strongArtyRe.MatchString(u.Kind) ||
		(ammoOf(u, protocol.AmmoHE) >= 10 && ammoOf(u, protocol.AmmoAP) == 0 && u.Supply == nil && u.Form == nil)
}

func strongIsManeuver(u protocol.UnitView) bool {
	if strongIsUAV(u) || u.Supply != nil || u.EW != nil || strings.Contains(u.Kind, "battalion_hq") {
		return false
	}
	if strongOperatorRe.MatchString(u.Kind) || strongSAMRe.MatchString(u.Kind) {
		return false
	}
	return !strongIsArtillery(u)
}

func pickStrongCore(u protocol.UnitView, goals []protocol.ObjectiveView, load map[string]int) (protocol.ObjectiveView, bool) {
	if len(goals) == 0 {
		return protocol.ObjectiveView{}, false
	}
	best := goals[0]
	bestScore := math.MaxInt
	found := false
	for _, obj := range goals {
		score := protocol.Distance(u.Pos, obj.Pos) + load[obj.ID]*12
		if !found || score < bestScore || (score == bestScore && obj.ID < best.ID) {
			best, bestScore, found = obj, score, true
		}
	}
	load[best.ID]++
	return best, true
}

func (b *StrongBot) pickZoneSpot(u protocol.UnitView, obj protocol.ObjectiveView, load map[string]int) (protocol.Pos, bool) {
	foot := isFoot(u)
	spots := []protocol.Pos{}
	if passable(b.terrain, obj.Pos, foot) {
		spots = append(spots, obj.Pos)
	}
	for _, nb := range protocol.Neighbors(obj.Pos) {
		if passable(b.terrain, nb, foot) {
			spots = append(spots, nb)
		}
	}
	if len(spots) == 0 {
		return stagingPos(b.terrain, obj.Pos, foot)
	}
	best := spots[0]
	bestScore := math.MaxInt
	found := false
	for _, p := range spots {
		k := obj.ID + ":" + p.Key()
		score := protocol.Distance(u.Pos, p) + load[k]*6
		if !found || score < bestScore || (score == bestScore && (p[0] < best[0] || (p[0] == best[0] && p[1] < best[1]))) {
			best, bestScore, found = p, score, true
		}
	}
	load[obj.ID+":"+best.Key()]++
	return best, true
}

func strongEnemyNear(pos protocol.Pos, enemies []protocol.EnemyView, radius int) bool {
	for _, e := range enemies {
		if e.Confidence != protocol.ConfidenceLastKnown && protocol.Distance(pos, e.Pos) <= radius {
			return true
		}
	}
	return false
}

func strongTargetValue(e protocol.EnemyView) int {
	if e.Confidence == protocol.ConfidenceIdentified && e.Kind != "" {
		kind := strings.ToLower(e.Kind)
		if strings.Contains(kind, "battalion_hq") || strings.Contains(kind, "company_hq") {
			return 12
		}
		if strongArtyRe.MatchString(e.Kind) || strongSAMRe.MatchString(e.Kind) {
			return 9
		}
		if strongHighValRe.MatchString(e.Kind) {
			return 7
		}
		if e.Class == "vehicle" {
			return 4
		}
		if e.Class == "air" {
			return 3
		}
	} else if e.Class == "vehicle" {
		return 3
	} else if e.Class == "air" {
		return 2
	}
	return 0
}

func (b *StrongBot) pickStrongTarget(u protocol.UnitView, enemies []protocol.EnemyView) (protocol.EnemyView, bool) {
	limit := roughRange["vehicle"]
	if isFoot(u) {
		limit = roughRange["inf"]
	}
	best := protocol.EnemyView{}
	bestScore := math.MaxInt
	found := false
	for _, e := range enemies {
		if e.Confidence == protocol.ConfidenceLastKnown || protocol.Distance(u.Pos, e.Pos) > limit {
			continue
		}
		if !roughLOS(b.terrain, u.Pos, e.Pos) {
			continue
		}
		if _, ok := pickAmmo(u, e); !ok {
			continue
		}
		score := protocol.Distance(u.Pos, e.Pos)
		if !found || score < bestScore || (score == bestScore && e.ID < best.ID) {
			best, bestScore, found = e, score, true
		}
	}
	return best, found
}

func (b *StrongBot) canHide(u protocol.UnitView, enemies []protocol.EnemyView) bool {
	if !isFoot(u) || (u.Form == nil || (*u.Form != protocol.FormSquad && *u.Form != protocol.FormTeam)) {
		return false
	}
	if b.terrain[u.Pos.Key()] != "U" {
		return false
	}
	return !strongEnemyNear(u.Pos, enemies, concealSafeRadius)
}

func strongOverwatchSector(u protocol.UnitView, enemies []protocol.EnemyView, side string) []float64 {
	center := 0.0
	if side != protocol.SideBlue {
		center = 180
	}
	bestD := math.MaxInt
	visFound := false
	var target protocol.EnemyView
	for _, e := range enemies {
		if e.Confidence == protocol.ConfidenceLastKnown {
			continue
		}
		if d := protocol.Distance(u.Pos, e.Pos); d < bestD {
			bestD, target, visFound = d, e, true
		}
	}
	if visFound {
		center = sim.Bearing(u.Pos, target.Pos)
	}
	return []float64{normStrong(center - 75), normStrong(center + 75)}
}

func (b *StrongBot) bestIndication(intel []protocol.IntelView, enemies []protocol.EnemyView, units []protocol.UnitView, turn int, origin *protocol.Pos, maxRange float64) (protocol.IntelView, bool) {
	best := protocol.IntelView{}
	bestScore := math.Inf(-1)
	found := false
	for _, it := range intel {
		if it.ExpiresTurn != nil && *it.ExpiresTurn < turn {
			continue
		}
		if origin != nil && float64(protocol.Distance(*origin, it.ApproxPos)) > maxRange {
			continue
		}
		tooClose := false
		for _, u := range units {
			if protocol.Distance(u.Pos, it.ApproxPos) <= 1 {
				tooClose = true
				break
			}
		}
		if tooClose {
			continue
		}
		var target *protocol.EnemyView
		for i := range enemies {
			if enemies[i].ID == it.TargetID {
				target = &enemies[i]
				break
			}
		}
		if it.Level == protocol.IntelL2 && target != nil && protocol.Distance(target.Pos, it.ApproxPos) > 0 {
			continue
		}
		score := 20.0
		if it.Level == protocol.IntelL2 {
			score = 80
		}
		if target != nil {
			score += float64(12 + strongTargetValue(*target)*2)
		}
		for _, e := range enemies {
			if e.Confidence != protocol.ConfidenceLastKnown && protocol.Distance(e.Pos, it.ApproxPos) <= 2 {
				score += 8
			}
		}
		if !found || score > bestScore || (score == bestScore && it.ID < best.ID) {
			best, bestScore, found = it, score, true
		}
	}
	return best, found
}

func strongUrgency(u protocol.UnitView) int {
	n := 0
	for _, v := range u.Ammo {
		if v <= 2 {
			n += 2
		} else if v <= 4 {
			n++
		}
	}
	if ammoOf(u, protocol.AmmoHE) == 0 && strongIsArtillery(u) {
		n += 3
	}
	return n
}

func (b *StrongBot) uavGoal(u protocol.UnitView, objectives []protocol.ObjectiveView) (protocol.Pos, bool) {
	if b.cols == 0 || b.rows == 0 {
		return protocol.Pos{}, false
	}
	pool := []protocol.ObjectiveView{}
	for _, obj := range objectives {
		if b.side == protocol.SideBlue && float64(obj.Pos[1]) >= float64(b.rows)/2 ||
			b.side != protocol.SideBlue && float64(obj.Pos[1]) <= float64(b.rows)/2 {
			pool = append(pool, obj)
		}
	}
	if len(pool) == 0 {
		pool = append(pool, objectives...)
	}
	if len(pool) == 0 {
		return protocol.Pos{}, false
	}
	sort.SliceStable(pool, func(i, j int) bool {
		a, b := pool[i], pool[j]
		va, vb := strongObjectiveValue[a.Kind], strongObjectiveValue[b.Kind]
		if va != vb {
			return va > vb
		}
		da, db := protocol.Distance(u.Pos, a.Pos), protocol.Distance(u.Pos, b.Pos)
		if da != db {
			return da < db
		}
		return a.ID < b.ID
	})
	return pool[0].Pos, true
}

func (b *StrongBot) airPath(from, to protocol.Pos, maxSteps int, enemies []protocol.EnemyView, inBounds func(protocol.Pos) bool) ([]protocol.Pos, bool) {
	sams := []protocol.Pos{}
	for _, e := range enemies {
		if e.Confidence != protocol.ConfidenceLastKnown && e.Kind != "" && strongSAMRe.MatchString(e.Kind) {
			sams = append(sams, e.Pos)
		}
	}
	path := []protocol.Pos{from}
	seen := map[string]bool{from.Key(): true}
	cur := from
	for i := 0; i < maxSteps; i++ {
		if protocol.Distance(cur, to) == 0 {
			break
		}
		type cand struct {
			p            protocol.Pos
			danger, dist int
		}
		cands := []cand{}
		for _, nb := range protocol.Neighbors(cur) {
			if !inBounds(nb) || seen[nb.Key()] {
				continue
			}
			danger := 0
			for _, s := range sams {
				if protocol.Distance(nb, s) <= 6 {
					danger++
				}
			}
			cands = append(cands, cand{p: nb, danger: danger, dist: protocol.Distance(nb, to)})
		}
		if len(cands) == 0 {
			break
		}
		sort.Slice(cands, func(i, j int) bool {
			a, b := cands[i], cands[j]
			if a.danger != b.danger {
				return a.danger < b.danger
			}
			if a.dist != b.dist {
				return a.dist < b.dist
			}
			if a.p[0] != b.p[0] {
				return a.p[0] < b.p[0]
			}
			return a.p[1] < b.p[1]
		})
		next := cands[0].p
		path = append(path, next)
		seen[next.Key()] = true
		cur = next
	}
	return path, len(path) > 1
}

// ---------------------------------------------------------------------------
// 按移动力代价的 Dijkstra 寻路（对齐 JS pathTo / fieldFor）
// ---------------------------------------------------------------------------

type costItem struct {
	cost float64
	pos  protocol.Pos
}

type costHeap []costItem

func (h costHeap) Len() int { return len(h) }
func (h costHeap) Less(i, j int) bool {
	if h[i].cost != h[j].cost {
		return h[i].cost < h[j].cost
	}
	if h[i].pos[0] != h[j].pos[0] {
		return h[i].pos[0] < h[j].pos[0]
	}
	return h[i].pos[1] < h[j].pos[1]
}
func (h costHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *costHeap) Push(x any)   { *h = append(*h, x.(costItem)) }
func (h *costHeap) Pop() any {
	old := *h
	n := len(old)
	v := old[n-1]
	*h = old[:n-1]
	return v
}

func stepCost(terrain map[string]string, pos protocol.Pos, foot bool) float64 {
	switch terrain[pos.Key()] {
	case "O":
		return 1
	case "h":
		return 1.5
	case "H":
		return 2
	case "F":
		if foot {
			return 2
		}
		return 2.5
	case "U":
		if foot {
			return 2.5
		}
		return math.Inf(1)
	case "u":
		if foot {
			return 1.5
		}
		return 2
	default:
		return math.Inf(1)
	}
}

func (b *StrongBot) fieldFor(goal protocol.Pos, foot bool) map[string]float64 {
	fk := "f"
	if !foot {
		fk = "v"
	}
	cacheKey := goal.Key() + "|" + fk
	if hit := b.fields[cacheKey]; hit != nil {
		return hit
	}
	if len(b.fields) >= 32 {
		b.fields = map[string]map[string]float64{}
	}
	dist := map[string]float64{goal.Key(): 0}
	h := &costHeap{{cost: 0, pos: goal}}
	heap.Init(h)
	for h.Len() > 0 {
		item := heap.Pop(h).(costItem)
		curKey := item.pos.Key()
		if known, ok := dist[curKey]; ok && item.cost > known {
			continue
		}
		for _, nb := range protocol.Neighbors(item.pos) {
			step := stepCost(b.terrain, nb, foot)
			if math.IsInf(step, 1) {
				continue
			}
			nd := item.cost + step
			k := nb.Key()
			if prev, ok := dist[k]; !ok || nd < prev {
				dist[k] = nd
				heap.Push(h, costItem{cost: nd, pos: nb})
			}
		}
	}
	b.fields[cacheKey] = dist
	return dist
}

func (b *StrongBot) pathTo(from, to protocol.Pos, maxLen int, foot bool) ([]protocol.Pos, bool) {
	field := b.fieldFor(to, foot)
	_, ok := field[from.Key()]
	if !ok {
		type nbCand struct {
			p protocol.Pos
			d int
		}
		cands := []nbCand{}
		for _, nb := range protocol.Neighbors(from) {
			if passable(b.terrain, nb, foot) {
				cands = append(cands, nbCand{p: nb, d: protocol.Distance(nb, to)})
			}
		}
		sort.Slice(cands, func(i, j int) bool {
			if cands[i].d != cands[j].d {
				return cands[i].d < cands[j].d
			}
			if cands[i].p[0] != cands[j].p[0] {
				return cands[i].p[0] < cands[j].p[0]
			}
			return cands[i].p[1] < cands[j].p[1]
		})
		if len(cands) == 0 {
			return nil, false
		}
		return []protocol.Pos{from, cands[0].p}, true
	}

	path := []protocol.Pos{from}
	cur := from
	for len(path) <= maxLen {
		curD, exists := field[cur.Key()]
		if !exists || curD == 0 {
			break
		}
		nextFound := false
		next := protocol.Pos{}
		nextD := 0.0
		for _, nb := range protocol.Neighbors(cur) {
			nd, exists := field[nb.Key()]
			if !exists || nd >= curD {
				continue
			}
			if !nextFound || nd < nextD || (nd == nextD && (nb[0] < next[0] || (nb[0] == next[0] && nb[1] < next[1]))) {
				next, nextD, nextFound = nb, nd, true
			}
		}
		if !nextFound {
			break
		}
		path = append(path, next)
		cur = next
	}
	return path, len(path) > 1
}

func normStrong(deg float64) float64 {
	v := math.Mod(math.Round(deg), 360)
	if v < 0 {
		v += 360
	}
	return v
}
