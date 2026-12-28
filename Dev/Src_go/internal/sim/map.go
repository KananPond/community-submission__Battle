package sim

import (
	"container/heap"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"firefight/internal/protocol"
)

// 地图层：把 Dev/Maps 下的真实地形 json 变成引擎能用的查询。
//
// 地图数据结构（见 tools/atlas_build.py）：
//
//	terrain[row][col]，**row 0 = 最南一行**，col 0 = 最西一列（R-1.1）。
//	objectives: [{id, hex:[col,row]}]，装载时 map 成 {id, pos, owner:"neutral"}（R-1.3）。
//
// 这一层只回答「这格是什么、走进去要多少移动力、能不能看穿」，
// 不做裁决——裁决在 engine。

// TerrainInfo 是 R-1.2 的地形类型。
type TerrainInfo struct {
	Name      string
	Cover     string // none / weak / medium / strong
	BlocksLOS bool
	Height    int
	Building  bool
	Water     bool
}

// Terrain 是 R-1.2 的地形代码表。道路是叠加属性，不单独占格。
var Terrain = map[string]TerrainInfo{
	"O": {Name: "开阔地/耕地", Cover: "none", BlocksLOS: false, Height: 0},
	"h": {Name: "缓丘", Cover: "weak", BlocksLOS: false, Height: 0},
	"H": {Name: "高地", Cover: "medium", BlocksLOS: false, Height: 1},
	"F": {Name: "树林", Cover: "strong", BlocksLOS: true, Height: 0},
	"U": {Name: "建筑群", Cover: "strong", BlocksLOS: true, Height: 0, Building: true},
	"u": {Name: "零散建筑", Cover: "medium", BlocksLOS: false, Height: 0, Building: true},
	"W": {Name: "河流/水域", Cover: "none", BlocksLOS: false, Height: 0, Water: true},
}

// CoverRank 是掩体等级 → 数值序号，战斗结算里当索引用。
var CoverRank = map[string]int{"none": 0, "weak": 1, "medium": 2, "strong": 3}

// moveCostRow 是每格移动力消耗（R-1.2「机动」列）。数值【待标定】。
// 用 math.Inf(1) 表示该兵种不能进入。
var moveCostRow = map[string][2]float64{
	// {foot, vehicle}
	"O": {1, 1},
	"h": {1.5, 1.5},
	"H": {2, 2},
	"F": {2, 2.5},
	"U": {2.5, math.Inf(1)}, // 建筑群仅步兵可入
	"u": {1.5, 2},
	"W": {math.Inf(1), math.Inf(1)}, // 除非两栖，见 MoveCost
}

// amphibiousWaterCost 是两栖车辆过水的代价。
const amphibiousWaterCost = 3

// MapObjective 是地图自带的目标点（R-1.3）。InitialOwner 是想定指定的开局归属（缺省 neutral）。
type MapObjective struct {
	ID  string
	Pos protocol.Pos
	// Kind 是四类口径之一（core / edge / hub / height）。地图 json 缺了就自动分类。
	Kind         string
	InitialOwner string
}

// Map 是一张解析好的战场。
type Map struct {
	ID     string
	Name   string
	Tier   string
	Region string
	Theme  string

	Grid protocol.GridSize
	HexM int
	Raw  map[string]any

	// Terrain 是 [row][col] 的地形代码。
	Terrain [][]string
	// Density 是 [row][col] 的建筑密度 0~3。
	Density [][]int
	// Elev 是 [row][col] 的高程（米）。
	Elev [][]float64
	// Roads 是道路叠加层（[row][col]，1 = 有道路）；地图没给就是 nil。
	Roads [][]int

	// Scenario 是推演想定（剧本类型、初始区域多边形、任务简报与胜负条件）。
	Scenario *ScenarioSpec

	Objectives []MapObjective
	Warnings   []string
}

// rawMap 是地图 json 的反序列化目标。
type rawMap struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	Tier            string          `json:"tier"`
	Region          string          `json:"region"`
	Theme           string          `json:"theme"`
	Grid            rawGrid         `json:"grid"`
	Terrain         [][]string      `json:"terrain"`
	BuildingDensity [][]int         `json:"building_density"`
	ElevationM      [][]float64     `json:"elevation_m"`
	Roads           json.RawMessage `json:"roads"`
	Objectives      []rawObjective  `json:"objectives"`
	Scenario        *ScenarioSpec   `json:"scenario"`
}

type rawGrid struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
	HexM int `json:"hex_m"`
}

type rawObjective struct {
	ID           string  `json:"id"`
	Hex          *[2]int `json:"hex"`
	Pos          *[2]int `json:"pos"`
	Kind         string  `json:"kind"`
	InitialOwner string  `json:"initial_owner"`
}

// DefaultMapsDir 定位地图目录。
//
// **地图源是 Dev/Maps；Dev/Src_go/Maps 是它的运行时副本**，由 tools/atlas_index.py 同步。
// 两份并存是为了让 Go 侧能独立打包（不依赖 Dev/Maps 的相对位置），
// 代价是必须防漂移——`map_test.go` 会逐字节比对两份 json，不一致直接失败。
//
// 这里逐级向上找 `index.json`：从 Dev/Src_go 运行时命中 `Maps`（副本），
// 从仓库根运行时命中 `Dev/Maps`（源），两处内容相同，行为一致。
func DefaultMapsDir() string {
	cands := []string{"Maps", "../Maps", "../../Maps", "../../../Maps", "../../../../Maps"}
	for _, d := range cands {
		if _, err := os.Stat(filepath.Join(d, "index.json")); err == nil {
			return d
		}
	}
	return "Maps"
}

// LoadMap 读一张地图。id 形如 `c01-burghaun`；也接受唯一匹配的 `c01` 前缀。
func LoadMap(dir, id string) (*Map, error) {
	if id == "" || id == "." || filepath.Base(id) != id || strings.ContainsAny(id, `/\`) {
		return nil, fmt.Errorf("非法地图 id %q", id)
	}
	path := filepath.Join(dir, id+".json")
	if _, err := os.Stat(path); err != nil {
		matches, globErr := filepath.Glob(filepath.Join(dir, id+"-*.json"))
		if globErr != nil || len(matches) != 1 {
			if len(matches) > 1 {
				return nil, fmt.Errorf("地图前缀 %q 不唯一（匹配到 %d 张图）", id, len(matches))
			}
			return nil, fmt.Errorf("读地图 %s 失败：找不到地图文件", path)
		}
		path = matches[0]
	}
	buf, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读地图 %s 失败：%w", path, err)
	}
	return ParseMap(buf)
}

// ParseMap 由 json 造地图，测试里用得上（不必碰磁盘）。
func ParseMap(buf []byte) (*Map, error) {
	var raw rawMap
	if err := json.Unmarshal(buf, &raw); err != nil {
		return nil, fmt.Errorf("地图 json 解析失败：%w", err)
	}

	g := protocol.DefaultGrid
	if raw.Grid.Cols > 0 {
		g.Cols = raw.Grid.Cols
	}
	if raw.Grid.Rows > 0 {
		g.Rows = raw.Grid.Rows
	}
	hexM := raw.Grid.HexM
	if hexM == 0 {
		hexM = protocol.GridHexM
	}

	if len(raw.Terrain) != g.Rows {
		return nil, fmt.Errorf("%s: terrain 必须是 %d 行，收到 %d", raw.ID, g.Rows, len(raw.Terrain))
	}
	for r, row := range raw.Terrain {
		if len(row) != g.Cols {
			return nil, fmt.Errorf("%s: terrain[%d] 应为 %d 列，收到 %d", raw.ID, r, g.Cols, len(row))
		}
	}

	m := &Map{
		ID:      raw.ID,
		Name:    raw.Name,
		Tier:    raw.Tier,
		Region:  raw.Region,
		Theme:   raw.Theme,
		Grid:    g,
		HexM:    hexM,
		Terrain: raw.Terrain,
		Density: raw.BuildingDensity,
		Elev:    raw.ElevationM,
		Roads:   parseRoads(raw.Roads),
	}
	if m.Name == "" {
		m.Name = raw.ID
	}
	// 原始 json 留一份：想定的 `config` 覆盖项要从这里读。
	_ = json.Unmarshal(buf, &m.Raw)

	// 未知地形代码一律按开阔地处理，但在 Warnings 里留痕，不静默吞掉。
	for r := 0; r < g.Rows; r++ {
		for c := 0; c < g.Cols; c++ {
			v := raw.Terrain[r][c]
			if _, ok := Terrain[v]; !ok {
				m.Warnings = append(m.Warnings,
					fmt.Sprintf("未知地形代码 %q @ [%d,%d]，按开阔地处理", v, c, r))
				raw.Terrain[r][c] = "O"
			}
		}
	}

	for _, o := range raw.Objectives {
		h := o.Hex
		if h == nil {
			h = o.Pos
		}
		if h == nil {
			continue
		}
		m.Objectives = append(m.Objectives, MapObjective{
			ID:           o.ID,
			Pos:          protocol.Pos{(*h)[0], (*h)[1]},
			Kind:         o.Kind,
			InitialOwner: o.InitialOwner,
		})
	}
	classifyObjectives(m)
	m.Scenario = raw.Scenario
	if m.Scenario != nil {
		for i := range m.Objectives {
			if v, ok := m.Scenario.InitialOwners[m.Objectives[i].ID]; ok && v != "" {
				m.Objectives[i].InitialOwner = v
			}
			if m.Objectives[i].InitialOwner == "" {
				m.Objectives[i].InitialOwner = protocol.OwnerNeutral
			}
		}
	}

	return m, nil
}

// parseRoads 解析道路叠加层。地图可以给 `[[0,1,...], ...]`，也可以直接给行字符串。
func parseRoads(raw json.RawMessage) [][]int {
	if len(raw) == 0 {
		return nil
	}
	var grid [][]int
	if err := json.Unmarshal(raw, &grid); err == nil {
		return grid
	}
	var lines []string
	if err := json.Unmarshal(raw, &lines); err != nil {
		return nil
	}
	out := make([][]int, 0, len(lines))
	for _, line := range lines {
		row := make([]int, 0, len(line))
		for _, ch := range line {
			if ch == '0' {
				row = append(row, 0)
			} else {
				row = append(row, 1)
			}
		}
		out = append(out, row)
	}
	return out
}

// classifyObjectives 给缺 `kind` 的目标点补四类口径（R-1.3）。
//
// 地图 json 里带 kind 就直接用；缺了才按规则口径自动分类。
// 「建筑密度 ≥26%」「该格有道路且 3 格内有桥梁」「2 格内道路格 ≥4」在现有地图数据里
// 没有可直接读的字段——这里用 building_density 分档（0~3）与高程归一做代理。
func classifyObjectives(m *Map) {
	if len(m.Objectives) == 0 {
		return
	}
	all := true
	for _, o := range m.Objectives {
		if o.Kind == "" {
			all = false
			break
		}
	}
	if all {
		return
	}

	lo, hi := math.Inf(1), math.Inf(-1)
	for _, row := range m.Elev {
		for _, v := range row {
			if v < lo {
				lo = v
			}
			if v > hi {
				hi = v
			}
		}
	}
	span := 0.0
	if hi > lo {
		span = hi - lo
	}
	elevNorm := func(p protocol.Pos) float64 {
		if span == 0 {
			return 0
		}
		return (m.Elevation(p) - lo) / span
	}
	dens := func(p protocol.Pos) float64 { return float64(m.BuildingDensity(p)) / 3 }
	score := func(o MapObjective) float64 { return dens(o.Pos)*6 + elevNorm(o.Pos)*10 }

	ranked := append([]MapObjective(nil), m.Objectives...)
	sort.SliceStable(ranked, func(i, j int) bool {
		si, sj := score(ranked[i]), score(ranked[j])
		if si != sj {
			return si > sj
		}
		return ranked[i].ID < ranked[j].ID
	})

	// core：建筑密度最高者，恰好 1 个
	core := ranked[0]
	for _, o := range ranked {
		if dens(o.Pos) > dens(core.Pos) ||
			(dens(o.Pos) == dens(core.Pos) && score(o) > score(core)) ||
			(dens(o.Pos) == dens(core.Pos) && score(o) == score(core) && o.ID < core.ID) {
			core = o
		}
	}
	setKind(m, core.ID, protocol.ObjectiveCore)

	// height：高程归一 ≥ 0.7；其余先按 edge，再补齐四类各至少 1 个
	for _, o := range ranked {
		if kindOf(m, o.ID) != "" {
			continue
		}
		if elevNorm(o.Pos) >= 0.7 {
			setKind(m, o.ID, protocol.ObjectiveHeight)
		} else {
			setKind(m, o.ID, protocol.ObjectiveEdge)
		}
	}
	for _, kind := range []string{protocol.ObjectiveHub, protocol.ObjectiveHeight, protocol.ObjectiveEdge} {
		if hasKind(m, kind) {
			continue
		}
		for _, o := range ranked {
			if kindOf(m, o.ID) == protocol.ObjectiveEdge {
				setKind(m, o.ID, kind)
				break
			}
		}
	}
}

func kindOf(m *Map, id string) string {
	for _, o := range m.Objectives {
		if o.ID == id {
			return o.Kind
		}
	}
	return ""
}

func setKind(m *Map, id, kind string) {
	for i := range m.Objectives {
		if m.Objectives[i].ID == id {
			m.Objectives[i].Kind = kind
			return
		}
	}
}

func hasKind(m *Map, kind string) bool {
	for _, o := range m.Objectives {
		if o.Kind == kind {
			return true
		}
	}
	return false
}

// ListMaps 读 index.json 列出全部地图（不逐张打开）。
func ListMaps(dir string) ([]MapSummary, error) {
	path := filepath.Join(dir, "index.json")
	buf, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读地图索引 %s 失败：%w", path, err)
	}
	var idx struct {
		Maps []MapSummary `json:"maps"`
	}
	if err := json.Unmarshal(buf, &idx); err != nil {
		return nil, fmt.Errorf("地图索引解析失败：%w", err)
	}
	sort.Slice(idx.Maps, func(i, j int) bool { return idx.Maps[i].ID < idx.Maps[j].ID })
	return idx.Maps, nil
}

// MapSummary 是索引里的一条。
type MapSummary struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Tier   string `json:"tier"`
	Region string `json:"region"`
	Theme  string `json:"theme"`
}

// Code 返回某格的地形代码。越界与未知一律按开阔地。
func (m *Map) Code(p protocol.Pos) string {
	if p[1] < 0 || p[1] >= len(m.Terrain) {
		return "O"
	}
	row := m.Terrain[p[1]]
	if p[0] < 0 || p[0] >= len(row) {
		return "O"
	}
	c := row[p[0]]
	if _, ok := Terrain[c]; !ok {
		return "O"
	}
	return c
}

// Cell 返回某格的地形信息。
func (m *Map) Cell(p protocol.Pos) TerrainInfo {
	info, ok := Terrain[m.Code(p)]
	if !ok {
		return Terrain["O"]
	}
	return info
}

// Cover 返回掩体等级序号 0~3。
func (m *Map) Cover(p protocol.Pos) int {
	if r, ok := CoverRank[m.Cell(p).Cover]; ok {
		return r
	}
	return 0
}

// BlocksLOS 判断该格是否阻挡视线。
func (m *Map) BlocksLOS(p protocol.Pos) bool { return m.Cell(p).BlocksLOS }

// Elevation 返回高程（米），拿不到就按 0 算。
func (m *Map) Elevation(p protocol.Pos) float64 {
	if p[1] < 0 || p[1] >= len(m.Elev) {
		return 0
	}
	row := m.Elev[p[1]]
	if p[0] < 0 || p[0] >= len(row) {
		return 0
	}
	return row[p[0]]
}

// BuildingDensity 返回建筑密度分级 0~3，U/u 才有意义。
func (m *Map) BuildingDensity(p protocol.Pos) int {
	if p[1] < 0 || p[1] >= len(m.Density) {
		return 0
	}
	row := m.Density[p[1]]
	if p[0] < 0 || p[0] >= len(row) {
		return 0
	}
	return row[p[0]]
}

// MoveOpts 是移动代价的附加条件。
type MoveOpts struct {
	Amphibious bool
	Foot       bool
}

// MoveCost 返回走进这一格的移动力消耗。+Inf 表示不能进入。
func (m *Map) MoveCost(p protocol.Pos, o MoveOpts) float64 {
	t := m.Code(p)
	if t == "W" {
		if o.Amphibious {
			return amphibiousWaterCost
		}
		return math.Inf(1)
	}
	row, ok := moveCostRow[t]
	if !ok {
		row = moveCostRow["O"]
	}
	if o.Foot {
		return row[0]
	}
	return row[1]
}

// InBounds 判断是否在地图内。
func (m *Map) InBounds(p protocol.Pos) bool { return p.InBounds(m.Grid) }

// HasLOS 判断视线是否被地形挡断。
//
// 规则依据：R-1.2「树林 阻挡（格内不可见）、建筑群 阻挡」。
// 高地（H）不挡视线——R-1.4.2 说它有「越顶观察」的能力，简单起见按不挡处理。
// 起终点自身不算遮挡（站在树林边能看见林外）。
func HasLOS(m *Map, from, to protocol.Pos) bool {
	line := protocol.HexLine(from, to)
	for i := 1; i < len(line)-1; i++ {
		if m.BlocksLOS(line[i]) {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// 几何：像素坐标、方位角、射界
// ---------------------------------------------------------------------------

// cellM 是每格 100m（R-1.1）。
const cellM = 100.0

// HexToPixel 返回六角格中心像素坐标，与 tools 管线一致：奇数列向北偏半格。
func HexToPixel(p protocol.Pos) (x, y float64) {
	c := float64(p[0])
	r := float64(p[1])
	x = (c + 0.5) * cellM
	y = (r+0.5)*cellM + float64(p[0]%2)*(cellM/2)
	return x, y
}

// Bearing 返回方位角：0° = 正北，90° = 正东，顺时针。
func Bearing(from, to protocol.Pos) float64 {
	ax, ay := HexToPixel(from)
	bx, by := HexToPixel(to)
	return NormDeg(math.Atan2(bx-ax, by-ay) * 180 / math.Pi)
}

// NormDeg 把角度归一到 [0,360)。
func NormDeg(d float64) float64 {
	v := math.Mod(d, 360)
	if v < 0 {
		v += 360
	}
	return v
}

// AngleBetween 返回两个方位角之间的最小夹角（0~180）。
func AngleBetween(a, b float64) float64 {
	d := math.Mod(math.Abs(NormDeg(a)-NormDeg(b)), 360)
	if d > 180 {
		return 360 - d
	}
	return d
}

// InSector 判断方位是否落在射界内。sector = [起始, 结束]，跨越 0° 时（如 [315,45]）也能正确判断。
func InSector(sector [2]float64, deg float64) bool {
	x := NormDeg(deg)
	lo := NormDeg(sector[0])
	hi := NormDeg(sector[1])
	if lo <= hi {
		return x >= lo && x <= hi
	}
	return x >= lo || x <= hi // 跨 0°
}

// ---------------------------------------------------------------------------
// 寻路
// ---------------------------------------------------------------------------

// PathOpts 是 A* 的约束。
type PathOpts struct {
	MaxCost    float64
	Amphibious bool
	Foot       bool
}

type astarNode struct {
	pos protocol.Pos
	g   float64
	f   float64
}

type astarQueue []astarNode

func (q astarQueue) Len() int { return len(q) }
func (q astarQueue) Less(i, j int) bool {
	// f 更小的优先；f 相同按坐标字典序——这是确定性复现的要求（R-3.6）。
	if q[i].f != q[j].f {
		return q[i].f < q[j].f
	}
	if q[i].pos[0] != q[j].pos[0] {
		return q[i].pos[0] < q[j].pos[0]
	}
	return q[i].pos[1] < q[j].pos[1]
}
func (q astarQueue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *astarQueue) Push(x any)   { *q = append(*q, x.(astarNode)) }
func (q *astarQueue) Pop() any {
	old := *q
	n := len(old)
	it := old[n-1]
	*q = old[:n-1]
	return it
}

// FindPath 用六角格 A* 求一条最省移动力的连续路径（含起点）。
//
// 代价用移动力而不是格数——树林、上坡更贵。
// **不做堆叠裁决**：路能不能走进去由引擎在执行时判（R-2.8），这里只给几何可行的一条路。
// 不可达返回 nil。
func FindPath(m *Map, from, to protocol.Pos, o PathOpts) []protocol.Pos {
	if !m.InBounds(from) || !m.InBounds(to) {
		return nil
	}
	if from.Equal(to) {
		return []protocol.Pos{from}
	}
	maxCost := o.MaxCost
	if maxCost == 0 {
		maxCost = math.Inf(1)
	}

	best := map[string]float64{from.Key(): 0}
	came := make(map[string]protocol.Pos)
	q := &astarQueue{{pos: from, g: 0, f: 0}}
	heap.Init(q)

	for q.Len() > 0 {
		cur := heap.Pop(q).(astarNode)
		curKey := cur.pos.Key()
		if curKey == to.Key() {
			path := []protocol.Pos{cur.pos}
			k := curKey
			for {
				prev, ok := came[k]
				if !ok {
					break
				}
				path = append([]protocol.Pos{prev}, path...)
				k = prev.Key()
			}
			return path
		}
		if cur.g > best[curKey] {
			continue
		}

		for _, nb := range protocol.Neighbors(cur.pos) {
			if !m.InBounds(nb) {
				continue
			}
			cost := m.MoveCost(nb, MoveOpts{Amphibious: o.Amphibious, Foot: o.Foot})
			if math.IsInf(cost, 1) {
				continue
			}
			g := cur.g + cost
			if g > maxCost {
				continue
			}
			nbKey := nb.Key()
			if prev, ok := best[nbKey]; ok && g >= prev {
				continue
			}
			best[nbKey] = g
			came[nbKey] = cur.pos
			heap.Push(q, astarNode{pos: nb, g: g, f: g + float64(protocol.Distance(nb, to))})
		}
	}
	return nil
}

// InMap 判断坐标是否在地图内（保留给调用方做可读性更好的表达）。
func InMap(m *Map, p protocol.Pos) bool { return m.InBounds(p) }
