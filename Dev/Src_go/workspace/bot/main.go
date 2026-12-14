// Command bot 是选手包里的模板 bot。
//
// 从 stdin 逐行读取引擎下发的回合状态 JSON，向 stdout 写一行本回合命令 JSON。
// 字段定义见 internal/protocol 与 workspace/RULES.md。
//
// 它只做一件最朴素的事：每个单位朝最近的目标点走一格；看得见敌人就开火。
// 拿它当起点改，比从空白文件开始省事——协议怎么读、命令怎么写、
// 为什么必须每帧回一行，这里都有现成的例子。
//
// 注意：**每读一行 State 就必须回一行 Orders**，即使这一回合什么都不下，
// 也要回 {"orders":[]}。不回的话引擎会按超时处理，命令永久落后一帧。
package main

import (
	"bufio"
	"fmt"
	"os"
	"sort"
	"strconv"

	"firefight/internal/protocol"
)

func main() {
	reader := protocol.NewLineReader(os.Stdin)
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()

	// 地形基线：v2 首帧给全量 rows / road_rows，其后每帧只给 changed_rows，
	// 引擎不会重发整张图——基线得由 bot 自己养着（R-9.1）。
	terrain := map[string]string{}

	for {
		line, ok := reader.Next()
		if !ok {
			if err := reader.Err(); err != nil {
				fmt.Fprintf(os.Stderr, "读 stdin 失败：%v\n", err)
				os.Exit(1)
			}
			return // 正常结束
		}

		state, err := protocol.DecodeState(line)
		if err != nil {
			fmt.Fprintf(os.Stderr, "解析 State 失败：%v\n", err)
			os.Exit(1)
		}
		// 地图规模以 State 给的 grid 为准，别写死 150×150
		grid := protocol.GridSize{Cols: state.Terrain.Grid[0], Rows: state.Terrain.Grid[1]}
		if grid.Cols == 0 || grid.Rows == 0 {
			grid = protocol.DefaultGrid
		}
		if r := protocol.ValidateState(state, grid); !r.OK {
			fmt.Fprintf(os.Stderr, "State 校验失败：%v\n", r.Errors)
			os.Exit(1)
		}

		cacheTerrain(terrain, state.Terrain)

		orders := plan(state, terrain)
		payload, err := protocol.EncodeLine(&protocol.Orders{Orders: orders})
		if err != nil {
			fmt.Fprintf(os.Stderr, "编码 Orders 失败：%v\n", err)
			os.Exit(1)
		}
		fmt.Fprintf(out, "%s\n", payload)
		out.Flush()
	}
}

// cacheTerrain 维护地形基线：首帧整体装载，其后按 changed_rows 覆盖对应行。
func cacheTerrain(terrain map[string]string, t protocol.TerrainView) {
	if len(t.Rows) > 0 {
		clear(terrain) // 整帧重发：旧基线整体作废
		for r, row := range t.Rows {
			loadRow(terrain, r, row)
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
		if err != nil || r < 0 || r >= t.Grid[1] {
			continue
		}
		loadRow(terrain, r, t.ChangedRows[k])
	}
}

// loadRow 把一整行地形代码写进基线。代码都是单字节 ASCII，按字节下标取格即可。
func loadRow(terrain map[string]string, r int, row string) {
	for c := 0; c < len(row); c++ {
		terrain[protocol.Pos{c, r}.Key()] = string(row[c])
	}
}

// plan 生成一回合的命令。换掉这个函数就是换一个营长。
func plan(state *protocol.State, terrain map[string]string) []protocol.Order {
	orders := []protocol.Order{}
	grid := protocol.GridSize{Cols: state.Terrain.Grid[0], Rows: state.Terrain.Grid[1]}

	// 单位按 id 升序遍历：命令的内容与顺序不依赖 State 里的排列
	units := append([]protocol.UnitView(nil), state.Units...)
	sort.SliceStable(units, func(i, j int) bool { return units[i].ID < units[j].ID })

	for _, u := range units {
		if u.Pending != nil {
			continue // 命令还在路上，别改主意：替换会重置延迟（R-3.5.3）
		}
		if u.Cohesion == protocol.CohesionRout {
			continue // 溃散单位不接受命令（R-3.5.2）
		}
		if u.Form != nil && *u.Form == protocol.FormStraggler {
			continue // 散兵不接受命令也不能开火（R-2.3.7）——发了整帧都会被退
		}

		// 1) 看得见、够得着、还有弹就打
		if target, d := nearestEnemy(u, state.VisibleEnemies); target != "" && d <= 12 {
			if ammo, ok := pickAmmo(u); ok {
				orders = append(orders, protocol.Order{
					Unit: u.ID, Type: protocol.OrderFire, Target: target, Ammo: ammo,
				})
				continue
			}
		}

		// 2) 否则朝最近的目标点走一格
		if len(state.Objectives) == 0 {
			continue
		}
		goal := nearestObjective(u.Pos, state.Objectives)
		if next, ok := stepToward(u.Pos, goal, grid, terrain); ok {
			orders = append(orders, protocol.Order{
				Unit: u.ID, Type: protocol.OrderMove,
				Path: []protocol.Pos{u.Pos, next},
			})
		}
	}
	return orders
}

func nearestEnemy(u protocol.UnitView, enemies []protocol.EnemyView) (string, int) {
	bestID, bestD := "", 1<<30
	for _, e := range enemies {
		if e.Confidence == protocol.ConfidenceLastKnown {
			continue // 过期位置只能压制，先不浪费弹药（R-1.4.5）
		}
		if d := protocol.Distance(u.Pos, e.Pos); d < bestD {
			bestD, bestID = d, e.ID
		}
	}
	return bestID, bestD
}

// pickAmmo 选弹种：反装甲 → 破甲 → 高爆 → 轻武器，取第一样还有的。
func pickAmmo(u protocol.UnitView) (string, bool) {
	for _, a := range []string{protocol.AmmoATGM, protocol.AmmoAP, protocol.AmmoHE, protocol.AmmoSmallArms} {
		if u.Ammo[a] > 0 {
			return a, true
		}
	}
	return "", false // 没弹就别下 fire，免得白吃一条 INSUFFICIENT_AMMO 回执
}

func nearestObjective(from protocol.Pos, list []protocol.ObjectiveView) protocol.Pos {
	best := list[0].Pos
	bestD := protocol.Distance(from, best)
	for _, o := range list[1:] {
		if d := protocol.Distance(from, o.Pos); d < bestD {
			bestD, best = d, o.Pos
		}
	}
	return best
}

// stepToward 朝目标走一格。避开水面与建筑群——车辆进不去，
// 步兵能进建筑群但这里简化处理（想做得更好就查 MOVE_COST）。
func stepToward(from, goal protocol.Pos, grid protocol.GridSize, terrain map[string]string) (protocol.Pos, bool) {
	cur := protocol.Distance(from, goal)
	next := from
	found := false
	for _, p := range protocol.Neighbors(from) {
		if !p.InBounds(grid) {
			continue
		}
		if code, ok := terrain[p.Key()]; ok && (code == "W" || code == "U") {
			continue
		}
		if d := protocol.Distance(p, goal); d < cur {
			cur, next, found = d, p, true
		}
	}
	return next, found
}
