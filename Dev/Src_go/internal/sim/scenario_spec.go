package sim

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"

	"firefight/internal/protocol"
)

// 推演想定（Cold War 推演剧本）与赛前自选部署（deployment.json）。
//
// 剧本 mode 分四类：
//   - contested      争夺剧本：双方相向争夺要点/渡口/交通枢纽，目标初始中立，沿用 R-7.2 胜负判定。
//   - attack_defense 攻守剧本：攻方从出发地域进攻，守方依托阵地抗击；目标按想定给定初始归属。
//   - counterattack  反击剧本：一方据守、另一方组织反击/解围（攻守的一种，win_condition 判胜负）。
//   - breakthrough   突破-阻截剧本：一方沿走廊穿插突破，另一方机动堵截（win_condition 判胜负）。
//
// 初始区域：每方一个多边形（顶点为 [col,row] 六角格网坐标），初始区域本身不随换边旋转；
// 换边局由双方 bot 交换蓝红身份（从而交换所属初始区域与攻守任务），保持真实冷战地理朝向。
//
// deployment.json：赛前交付文件，指定 unit → [col,row]，引擎校验落在本方初始区域内、可通行、
// 不超堆叠上限；未指定的单位在区域内确定性兜底摆位。部署解析结果写进回放 ScenarioMeta，
// 保证 arena replay --verify 可逐字节重算。

const (
	ModeContested     = "contested"
	ModeAttackDefense = "attack_defense"
	ModeCounterattack = "counterattack"
	ModeBreakthrough  = "breakthrough"
)

// InitialZone 是一方的初始区域（画在地图上的多边形区域）。
type InitialZone struct {
	Label      string       `json:"label"`
	Polygon    [][2]float64 `json:"polygon"`     // 顶点 [col, row]（六角格网坐标，非像素）
	BearingDeg float64      `json:"bearing_deg"` // 该区域向交战方向展开的主朝向（0 北 90 东，顺时针）
}

// WinCondition 是非争夺剧本的胜负判定规则。
type WinCondition struct {
	Type           string `json:"type"`            // "standard" 或 "objective_threshold"
	OffensiveSide  string `json:"offensive_side"`  // blue / red（进攻/突击一方）
	MinControlled  int    `json:"min_controlled"`  // 进攻方终局须控制的战场目标数
	RequireCore    bool   `json:"require_core"`    // 进攻方是否还须控制全部 core 目标
	DrawMinControl int    `json:"draw_min_control"` // 可选：未达胜线但控制数 ≥ 此值则平局（0 表示不设）
}

// ScenarioSpec 是写在地图 json 的 `scenario` 字段里的推演想定。
type ScenarioSpec struct {
	ScenarioID    string                  `json:"scenario_id"`
	Mode          string                  `json:"mode"`
	ModeName      string                  `json:"mode_name"`
	Name          string                  `json:"name"`
	ColdWarRef    string                  `json:"cold_war_ref"`
	GeographyNote string                  `json:"geography_note"`
	AxisDeg       float64                 `json:"axis_deg"` // 主攻轴线方向（0 正北，顺时针）
	Roles         map[string]string       `json:"roles"`    // blue / red → 角色说明码
	Forces        map[string]string       `json:"forces"`   // blue / red → 扮演阵营与假想编成说明
	TaskBrief     map[string]string       `json:"task_brief"` // blue / red 任务简报
	InitialZones  map[string]InitialZone  `json:"initial_zones"`
	InitialOwners map[string]string       `json:"initial_owners"` // objective id → 初始归属（也可写 objectives[].initial_owner）
	WinCondition  WinCondition            `json:"win_condition"`
}

// Deployment 是一组「单位标识 → 初始格 [col,row]」的赛前部署映射。
// key 可以是引擎单位 ID（如 b-c1-a）或去掉蓝红前缀的 ORBAT 单位 ID。
type Deployment map[string]protocol.Pos

// PointInZone 判断六角格 (col,row) 是否落在多边形内（射线法，顶点与格心同用 [col,row] 平面坐标）。
func PointInZone(c, r int, poly [][2]float64) bool {
	if len(poly) < 3 {
		return false
	}
	x, y := float64(c), float64(r)
	inside := false
	for i, j := 0, len(poly)-1; i < len(poly); j, i = i, i+1 {
		xi, yi := poly[i][0], poly[i][1]
		xj, yj := poly[j][0], poly[j][1]
		intersect := ((yi > y) != (yj > y)) && (x < (xj-xi)*(y-yi)/(yj-yi)+xi)
		if intersect {
			inside = !inside
		}
	}
	return inside
}

func zonePolygonOf(m *Map, side string) [][2]float64 {
	if m == nil || m.Scenario == nil || m.Scenario.InitialZones == nil {
		return nil
	}
	return m.Scenario.InitialZones[side].Polygon
}

func sideCentroidOfZone(cells []protocol.Pos) protocol.Pos {
	if len(cells) == 0 {
		return protocol.Pos{}
	}
	var sx, sy float64
	for _, p := range cells {
		sx += float64(p[0])
		sy += float64(p[1])
	}
	return protocol.Pos{int(math.Round(sx / float64(len(cells)))), int(math.Round(sy / float64(len(cells))))}
}

func zoneCells(m *Map, poly [][2]float64) []protocol.Pos {
	out := []protocol.Pos{}
	if len(poly) == 0 {
		return out
	}
	for c := 0; c < m.Grid.Cols; c++ {
		for r := 0; r < m.Grid.Rows; r++ {
			if PointInZone(c, r, poly) {
				out = append(out, protocol.Pos{c, r})
			}
		}
	}
	return out
}

func otherSide(side string) string {
	if side == protocol.SideBlue {
		return protocol.SideRed
	}
	return protocol.SideBlue
}

// ParseDeploymentJSON 解析 deployment.json 为给定地图、给定方（blue/red）的部署映射。
//
// 支持三种文件外形（都带可选 version=1）：
//  1. 单方标准形：{"map_id":"c01-burghaun"?, "side":"blue"?, "deployments":{"u-id":[c,r], ...}}
//  2. 双方合并形：{"map_id":"...","blue":{...},"red":{...}}
//  3. 多地图字典：{"maps":{"c01-burghaun":{"blue":{...},"red":{...}}, "*":{...}}}
func ParseDeploymentJSON(data []byte, mapID, side string) (Deployment, error) {
	if side != protocol.SideBlue && side != protocol.SideRed {
		return nil, fmt.Errorf("部署 side 必须是 blue 或 red，收到 %q", side)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var root map[string]any
	if err := dec.Decode(&root); err != nil || root == nil {
		return nil, fmt.Errorf("deployment.json 解析失败：%v", err)
	}
	return selectDeploymentMap(root, mapID, side, 0)
}

func selectDeploymentMap(m map[string]any, mapID, side string, depth int) (Deployment, error) {
	if depth > 4 {
		return nil, fmt.Errorf("deployment.json 嵌套层级过深")
	}
	if maps, ok := m["maps"].(map[string]any); ok {
		var sub map[string]any
		if v, ok := maps[mapID].(map[string]any); ok {
			sub = v
		} else if v, ok := maps["*"].(map[string]any); ok {
			sub = v
		} else {
			return nil, fmt.Errorf("deployment.json 的 maps 中没有地图 %s 的条目（也无 \"*\" 通配）", mapID)
		}
		return selectDeploymentMap(sub, mapID, side, depth+1)
	}
	if rawMID, ok := m["map_id"].(string); ok && strings.TrimSpace(rawMID) != "" && rawMID != "*" && rawMID != mapID {
		return nil, fmt.Errorf("deployment.json 绑定地图 %s，与当前地图 %s 不一致", rawMID, mapID)
	}
	// 双方合并形
	bObj, hasB := m["blue"].(map[string]any)
	rObj, hasR := m["red"].(map[string]any)
	if hasB || hasR {
		obj := bObj
		if side == protocol.SideRed {
			obj = rObj
		}
		if obj == nil {
			return Deployment{}, nil
		}
		return parseDeploymentEntries(obj)
	}
	if rawSide, ok := m["side"].(string); ok && strings.TrimSpace(rawSide) != "" && rawSide != side {
		return nil, fmt.Errorf("deployment.json 声明的 side=%s 与请求的 %s 不一致", rawSide, side)
	}
	if deps, ok := m["deployments"].(map[string]any); ok {
		return parseDeploymentEntries(deps)
	}
	// 允许直接就是 {unit_id: [c,r]} 的裸字典
	return parseDeploymentEntries(m)
}

func parseDeploymentEntries(obj map[string]any) (Deployment, error) {
	out := Deployment{}
	for k, v := range obj {
		if k == "version" || k == "side" || k == "map_id" {
			continue
		}
		var pos protocol.Pos
		switch arr := v.(type) {
		case []any:
			if len(arr) != 2 {
				return nil, fmt.Errorf("单位 %s 的坐标必须是 [col,row]，收到 %v", k, v)
			}
			c, ok1 := numToInt(arr[0])
			r, ok2 := numToInt(arr[1])
			if !ok1 || !ok2 {
				return nil, fmt.Errorf("单位 %s 的坐标必须是整数 [col,row]，收到 %v", k, v)
			}
			pos = protocol.Pos{c, r}
		case map[string]any:
			if pArr, ok := arr["pos"].([]any); ok && len(pArr) == 2 {
				c, ok1 := numToInt(pArr[0])
				r, ok2 := numToInt(pArr[1])
				if !ok1 || !ok2 {
					return nil, fmt.Errorf("单位 %s 的 pos 必须是整数 [col,row]", k)
				}
				pos = protocol.Pos{c, r}
			} else {
				return nil, fmt.Errorf("单位 %s 的部署对象缺少 pos: [col,row]", k)
			}
		default:
			return nil, fmt.Errorf("单位 %s 的部署格式不正确：%v", k, v)
		}
		out[k] = pos
	}
	return out, nil
}

func numToInt(v any) (int, bool) {
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	case float64:
		if n == math.Trunc(n) {
			return int(n), true
		}
		return 0, false
	case int:
		return n, true
	}
	return 0, false
}

// LoadDeploymentFile 从文件读取指定地图与方的部署映射。
func LoadDeploymentFile(path, mapID, side string) (Deployment, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseDeploymentJSON(data, mapID, side)
}

// zonePlacementContext 缓存一个初始区域的多边形格集与质心，供整队摆位与兜底共用。
type zonePlacementContext struct {
	poly         [][2]float64
	cells        []protocol.Pos
	centroid     protocol.Pos
	enemyCent    protocol.Pos
	axisX        float64 // 本方 → 敌方方向的单位向量（在 (col,row) 平面）
	axisY        float64
	projMin      float64
	projMax      float64
	perpMin      float64
	perpMax      float64
}

func newZonePlacementContext(m *Map, side string) *zonePlacementContext {
	poly := zonePolygonOf(m, side)
	if len(poly) < 3 {
		return nil
	}
	cells := zoneCells(m, poly)
	cent := sideCentroidOfZone(cells)
	ecent := protocol.Pos{m.Grid.Cols / 2, m.Grid.Rows / 2}
	efoe := zonePolygonOf(m, otherSide(side))
	if len(efoe) >= 3 {
		ecent = sideCentroidOfZone(zoneCells(m, efoe))
	}
	dx, dy := float64(ecent[0]-cent[0]), float64(ecent[1]-cent[1])
	n := math.Hypot(dx, dy)
	if n == 0 {
		dx, dy, n = 0, 1, 1
	}
	ux, uy := dx/n, dy/n
	ctx := &zonePlacementContext{poly: poly, cells: cells, centroid: cent, enemyCent: ecent, axisX: ux, axisY: uy}
	ctx.projMin, ctx.projMax = math.Inf(1), math.Inf(-1)
	ctx.perpMin, ctx.perpMax = math.Inf(1), math.Inf(-1)
	for _, p := range cells {
		relx, rely := float64(p[0]-cent[0]), float64(p[1]-cent[1])
		proj := relx*ux + rely*uy
		perp := -relx*uy + rely*ux
		ctx.projMin = math.Min(ctx.projMin, proj)
		ctx.projMax = math.Max(ctx.projMax, proj)
		ctx.perpMin = math.Min(ctx.perpMin, perp)
		ctx.perpMax = math.Max(ctx.perpMax, perp)
	}
	return ctx
}

// placeInZone 在初始区域多边形内按兵种深度确定性选格（避开已占堆叠与不可通行格）。
func placeInZone(m *Map, u *Unit, ctx *zonePlacementContext, depth, index, total int, used map[string]int) protocol.Pos {
	total = maxInt(total, 1)
	targetProj := ctx.projMin + (ctx.projMax-ctx.projMin)*(float64(depth)+0.6)/3.2
	latSpan := ctx.perpMax - ctx.perpMin
	targetPerp := ctx.perpMin + latSpan*(0.15+0.7*(float64(index)+0.5)/float64(total))
	foot, amphibious := u.HasForm(), u.Amphibious

	type cand struct {
		p            protocol.Pos
		d1, d2       float64
	}
	cands := make([]cand, 0, len(ctx.cells))
	for _, p := range ctx.cells {
		if used[p.Key()] >= protocol.StackLimit {
			continue
		}
		if math.IsInf(m.MoveCost(p, MoveOpts{Amphibious: amphibious, Foot: foot}), 1) {
			continue
		}
		relx, rely := float64(p[0]-ctx.centroid[0]), float64(p[1]-ctx.centroid[1])
		proj := relx*ctx.axisX + rely*ctx.axisY
		perp := -relx*ctx.axisY + rely*ctx.axisX
		cands = append(cands, cand{p: p, d1: math.Abs(proj - targetProj), d2: math.Abs(perp - targetPerp)})
	}
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if math.Abs(a.d1-b.d1) > 1e-9 {
			return a.d1 < b.d1
		}
		if math.Abs(a.d2-b.d2) > 1e-9 {
			return a.d2 < b.d2
		}
		if a.p[0] != b.p[0] {
			return a.p[0] < b.p[0]
		}
		return a.p[1] < b.p[1]
	})
	if len(cands) > 0 {
		return cands[0].p
	}
	return ctx.centroid
}

// resolveDeploymentTargets 把 deploy 的 key 解析为引擎 unit.ID，并校验目标格本身合法（不含相互堆叠计数）。
// 返回按 unit.ID 升序排列的指定目标映射；空 deploy 返回空 map。
func resolveDeploymentTargets(units []*Unit, side, prefix string, deploy Deployment) (map[string]protocol.Pos, error) {
	out := map[string]protocol.Pos{}
	if len(deploy) == 0 {
		return out, nil
	}
	byKey := map[string]*Unit{}
	for _, u := range units {
		byKey[u.ID] = u
	}
	// 再允许用去掉前缀的 ORBAT id 匹配（只在不冲突时）
	for _, u := range units {
		short := strings.TrimPrefix(u.ID, prefix+"-")
		if _, exists := byKey[short]; !exists {
			byKey[short] = u
		}
	}
	mapped := map[string]protocol.Pos{}
	for k, pos := range deploy {
		u := byKey[k]
		if u == nil {
			return nil, fmt.Errorf("deployment.json 引用了不存在的 %s 方单位 %q（应填 ORBAT 单位 id 或场景单位 id）", side, k)
		}
		if prev, dup := mapped[u.ID]; dup && prev != pos {
			return nil, fmt.Errorf("单位 %s 在 deployment.json 中被重复指定了不同位置", u.ID)
		}
		mapped[u.ID] = pos
	}
	for id, pos := range mapped {
		out[id] = pos
	}
	return out, nil
}

func validateZoneTarget(m *Map, side string, u *Unit, pos protocol.Pos, ctx *zonePlacementContext) error {
	if ctx == nil {
		return fmt.Errorf("第 %s 方地图没有初始区域多边形，无法校验赛前部署文件", side)
	}
	if !m.InBounds(pos) || !PointInZone(pos[0], pos[1], ctx.poly) {
		return fmt.Errorf("%s 方单位 %s 的部署位置 [%d,%d] 不在初始区域多边形内", side, u.ID, pos[0], pos[1])
	}
	if math.IsInf(m.MoveCost(pos, MoveOpts{Amphibious: u.Amphibious, Foot: u.HasForm()}), 1) {
		return fmt.Errorf("%s 方单位 %s 的部署位置 [%d,%d] 地形不可通行（如水域/禁入建筑）", side, u.ID, pos[0], pos[1])
	}
	return nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// EvaluateScenarioWin 按非争夺剧本的 win_condition（目标控制阈值）判定胜负。
// 返回 winner（blue/red/draw）、verdict 码、等级标签。
func EvaluateScenarioWin(e *Engine, wc *WinCondition) (string, string, string) {
	if wc == nil || wc.Type == "" || wc.Type == "standard" {
		return "draw", "score", "平局"
	}
	side := wc.OffensiveSide
	if side != protocol.SideBlue && side != protocol.SideRed {
		side = protocol.SideRed
	}
	controlled := 0
	coreTotal, coreHeld := 0, 0
	for _, o := range e.Objectives {
		if o.Owner == side {
			controlled++
		}
		if o.Kind == protocol.ObjectiveCore {
			coreTotal++
			if o.Owner == side {
				coreHeld++
			}
		}
	}
	foe := protocol.SideBlue
	if side == protocol.SideBlue {
		foe = protocol.SideRed
	}
	coreOK := !wc.RequireCore || (coreTotal > 0 && coreHeld == coreTotal)
	if controlled >= wc.MinControlled && coreOK {
		return side, "SC-ATK", "进攻目标达成"
	}
	if wc.DrawMinControl > 0 && controlled >= wc.DrawMinControl {
		return "draw", "SC-DRAW", "攻守未分"
	}
	return foe, "SC-DEF", "防守目标达成"
}
