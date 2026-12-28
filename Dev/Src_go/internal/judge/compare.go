package judge

import (
	"bytes"
	"encoding/json"
	"fmt"

	"firefight/internal/protocol"
	"firefight/internal/replay"
)

type compareResult struct {
	Identical         bool
	FirstMismatchTurn int
	Reason            string
	Attribution       string // blue / red / both / engine
	EngineIssue       bool
}

// compareReplays 比较固定种子下的两跑回放（R-8.5）。
//
// 首差异帧若双方 Orders 相同却快照不同（或回合数/终局不同），归为引擎问题；
// 否则按命令差异归责到蓝 / 红 / 双方（同一回合两边都变则双方都有非确定性）。
func compareReplays(a, b *replay.File) compareResult {
	if a == nil || b == nil {
		return compareResult{Reason: "复核缺少可比较的回放", Attribution: "engine", EngineIssue: true}
	}
	if a.Initial.CoreDigest() != b.Initial.CoreDigest() {
		return compareResult{
			FirstMismatchTurn: 0,
			Reason:            "初始帧不一致（场景或引擎装配不确定）",
			Attribution:       "engine", EngineIssue: true,
		}
	}
	limit := len(a.Turns)
	if len(b.Turns) < limit {
		limit = len(b.Turns)
	}
	for i := 0; i < limit; i++ {
		da := a.Turns[i].CoreDigest()
		db := b.Turns[i].CoreDigest()
		if da == db {
			continue
		}
		blueDiff := !ordersJSONEqual(a.Turns[i].BlueOrders, b.Turns[i].BlueOrders)
		redDiff := !ordersJSONEqual(a.Turns[i].RedOrders, b.Turns[i].RedOrders)
		attr := "engine"
		engineIssue := false
		switch {
		case blueDiff && redDiff:
			attr = "both"
		case blueDiff:
			attr = "blue"
		case redDiff:
			attr = "red"
		default:
			attr = "engine"
			engineIssue = true
		}
		reason := fmt.Sprintf("第 %d 回合快照不一致（%s vs %s）", i+1, prefix(da), prefix(db))
		if attr == "engine" {
			reason += "：双方 Orders 相同，差异来自引擎"
		} else {
			changed := ""
			if blueDiff {
				changed += "蓝方 Orders "
			}
			if redDiff {
				changed += "红方 Orders "
			}
			reason += "：" + changed + "不同"
		}
		return compareResult{
			FirstMismatchTurn: i + 1,
			Reason:            reason,
			Attribution:       attr,
			EngineIssue:       engineIssue,
		}
	}
	if len(a.Turns) != len(b.Turns) {
		return compareResult{
			FirstMismatchTurn: limit + 1,
			Reason:            fmt.Sprintf("两跑回合数不一致（%d vs %d）", len(a.Turns), len(b.Turns)),
			Attribution:       "engine", EngineIssue: true,
		}
	}
	oa, errA := json.Marshal(a.Outcome)
	ob, errB := json.Marshal(b.Outcome)
	if errA != nil || errB != nil || !bytes.Equal(oa, ob) {
		return compareResult{
			FirstMismatchTurn: -1,
			Reason:            "逐帧快照一致但终局结果不一致",
			Attribution:       "engine", EngineIssue: true,
		}
	}
	return compareResult{Identical: true}
}

func ordersJSONEqual(a, b *protocol.Orders) bool {
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		return false
	}
	return bytes.Equal(ja, jb)
}

func prefix(digest string) string {
	if len(digest) > 12 {
		return digest[:12]
	}
	if digest == "" {
		return "-"
	}
	return digest
}
