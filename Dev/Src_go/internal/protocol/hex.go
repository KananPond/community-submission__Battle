package protocol

import (
	"fmt"
	"math"
	"strings"
)

// 六角格坐标工具。
//
// 约定（与地图生成管线 tools/atlas_build.py 的 hex_m 一致）：
//
//	x = (col + 0.5) * CELL
//	y = (row + 0.5) * CELL + (col % 2) * CELL / 2
//
// 即 **平顶六角、奇数列向北偏半格**；col 向东增大，row 向北增大（R-1.1）。
// 位置在协议里统一写成 `[col, row]`（R-9.1 的 pos）。

// Pos 是一个六角格坐标 [col, row]。
//
// 用定长数组而不是 struct，是为了让它直接序列化成 JSON 的 `[c,r]`，
// 与协议文档、地图文件、JS 参考实现完全一致。
type Pos [2]int

// Col 返回列号（向东为正）。
func (p Pos) Col() int { return p[0] }

// Row 返回行号（向北为正）。
func (p Pos) Row() int { return p[1] }

// String 渲染成 `[c,r]`，用于日志与错误信息。
func (p Pos) String() string { return fmt.Sprintf("[%d,%d]", p[0], p[1]) }

// Key 返回可做 map 键的字符串。
func (p Pos) Key() string {
	return fmt.Sprintf("%d,%d", p[0], p[1])
}

// Equal 判断同格。
func (p Pos) Equal(q Pos) bool { return p[0] == q[0] && p[1] == q[1] }

// InBounds 判断是否在地图内。
func (p Pos) InBounds(g GridSize) bool {
	return p[0] >= 0 && p[0] < g.Cols && p[1] >= 0 && p[1] < g.Rows
}

// 六个方向。奇数列向北偏半格的布局下顺序固定为 N / S / NE / SE / NW / SW，
// 顺序本身是契约——确定性复现依赖它（R-3.6）。
var (
	dirOdd  = [6][2]int{{0, 1}, {0, -1}, {1, 1}, {1, 0}, {-1, 1}, {-1, 0}}
	dirEven = [6][2]int{{0, 1}, {0, -1}, {1, 0}, {1, -1}, {-1, 0}, {-1, -1}}
)

// Neighbors 返回六个相邻格（不做越界过滤）。
func Neighbors(p Pos) [6]Pos {
	var d *[6][2]int
	if p[0]%2 != 0 {
		d = &dirOdd
	} else {
		d = &dirEven
	}
	var out [6]Pos
	for i := range d {
		out[i] = Pos{p[0] + d[i][0], p[1] + d[i][1]}
	}
	return out
}

// IsAdjacent 判断两格是否相邻。
func IsAdjacent(a, b Pos) bool {
	for _, n := range Neighbors(a) {
		if n.Equal(b) {
			return true
		}
	}
	return false
}

// toCube 转轴坐标，用于算距离。
func toCube(p Pos) [3]int {
	q := p[0]
	r := p[1] - floorDiv2(p[0])
	return [3]int{q, r, -q - r}
}

// floorDiv2 是 floor(c/2)。必须用向下取整——Go 的整除对负数向零截断，
// 而 JS 的 Math.floor 向下取整，两者在 c<0 时不同。
func floorDiv2(c int) int {
	if c >= 0 {
		return c / 2
	}
	return -((-c + 1) / 2)
}

// Distance 返回六角格距离（格数）。
func Distance(a, b Pos) int {
	ca, cb := toCube(a), toCube(b)
	m := 0
	for i := 0; i < 3; i++ {
		if d := abs(ca[i] - cb[i]); d > m {
			m = d
		}
	}
	return m
}

// IsContiguousPath 判断路径是否逐格连续（R-9.3 的 move.path 不可跳跃）。
// 不连续时返回 false 与第一处断点的下标。
func IsContiguousPath(path []Pos) (bool, int) {
	for i := 1; i < len(path); i++ {
		if !IsAdjacent(path[i-1], path[i]) {
			return false, i
		}
	}
	return true, -1
}

// HexLine 返回两点之间的六角格连线（含起终点，去重）。
//
// 与 JS 参考实现同一套 cube 线性插值 + 取整，保证 LOS 判定逐格一致。
func HexLine(a, b Pos) []Pos {
	ca, cb := toCube(a), toCube(b)
	n := Distance(a, b)
	if n == 0 {
		return []Pos{a}
	}
	out := make([]Pos, 0, n+1)
	var last Pos
	for i := 0; i <= n; i++ {
		t := float64(i) / float64(n)
		q := float64(ca[0]) + (float64(cb[0])-float64(ca[0]))*t
		r := float64(ca[1]) + (float64(cb[1])-float64(ca[1]))*t
		s := float64(ca[2]) + (float64(cb[2])-float64(ca[2]))*t
		p := cubeRound(q, r, s)
		if i > 0 && p.Equal(last) {
			continue
		}
		out = append(out, p)
		last = p
	}
	return out
}

// cubeRound 把浮点 cube 坐标取整成最近的合法六角格。
//
// 取整必须用 floor(x+0.5)（半值向 +∞），与 JS 的 Math.round 逐位一致；
// math.Round 是半值远离零，cube 的 r/s 常为负，平局时会取到不同的格，
// 导致 LOS 与 JS 参考实现分叉（R-3.6 逐字节一致）。
func cubeRound(q, r, s float64) Pos {
	rq, rr, rs := math.Floor(q+0.5), math.Floor(r+0.5), math.Floor(s+0.5)
	dq, dr, ds := math.Abs(rq-q), math.Abs(rr-r), math.Abs(rs-s)
	switch {
	case dq > dr && dq > ds:
		rq = -rr - rs
	case dr > ds:
		rr = -rq - rs
	default:
		rs = -rq - rr
	}
	_ = rs
	col := int(rq)
	row := int(rr) + floorDiv2(col)
	return Pos{col, row}
}

// ParsePos 解析 `"c,r"` 形式的键，失败返回 false。
func ParsePos(key string) (Pos, bool) {
	parts := strings.Split(key, ",")
	if len(parts) != 2 {
		return Pos{}, false
	}
	var c, r int
	if _, err := fmt.Sscanf(key, "%d,%d", &c, &r); err != nil {
		return Pos{}, false
	}
	return Pos{c, r}, true
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
