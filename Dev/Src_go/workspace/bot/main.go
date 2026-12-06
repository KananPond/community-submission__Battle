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

	"firefight/internal/protocol"
)

func main() {
	reader := protocol.NewLineReader(os.Stdin)
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()

	// 地形是静态的，只需缓存一次（首帧全量，其后为空）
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
		if r := protocol.ValidateState(state, protocol.DefaultGrid); !r.OK {
			fmt.Fprintf(os.Stderr, "State 校验失败：%v\n", r.Errors)
			os.Exit(1)
		}

		for _, c := range state.Terrain.Cells {
			terrain[c.Pos.Key()] = c.T
		}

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

// plan 生成一回合的命令。换掉这个函数就是换一个营长。
func plan(state *protocol.State, terrain map[string]string) []protocol.Order {
	var orders []protocol.Order
	grid := protocol.GridSize{Cols: state.Terrain.Grid[0], Rows: state.Terrain.Grid[1]}

	for _, u := range state.Units {
		if u.Pending != nil {
			continue // 命令还在路上，别改主意：替换会重置延迟（R-3.5.3）
		}
		if u.Cohesion == protocol.CohesionRout {
			continue // 溃散单位不接受命令（R-3.5.2）
		}

		// 1) 看得见、够得着就打
		if target, d := nearestEnemy(u, state.VisibleEnemies); target != "" && d <= 12 {
			orders = append(orders, protocol.Order{
				Unit: u.ID, Type: protocol.OrderFire, Target: target, Ammo: pickAmmo(u),
			})
			continue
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

func pickAmmo(u protocol.UnitView) string {
	switch {
	case u.Ammo[protocol.AmmoATGM] > 0:
		return protocol.AmmoATGM
	case u.Ammo[protocol.AmmoAP] > 0:
		return protocol.AmmoAP
	case u.Ammo[protocol.AmmoHE] > 0:
		return protocol.AmmoHE
	default:
		return protocol.AmmoSmallArms
	}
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
