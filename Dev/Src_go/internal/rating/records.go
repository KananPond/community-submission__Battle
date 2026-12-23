package rating

import (
	"fmt"
	"sort"
	"strings"
)

// FloatPair 是蓝/红一对浮点数。
type FloatPair struct {
	Blue float64 `json:"blue"`
	Red  float64 `json:"red"`
}

// MatchRecord 是一局可用于 Glicko 排名的机器可读结果。Winner 是规则终局判定的胜方
// （blue/red/draw），不直接由 Totals 分差推断——V/C 类胜利可能“非计分即胜”。
type MatchRecord struct {
	Version    int       `json:"version"`
	ID         string    `json:"id,omitempty"`
	MapID      string    `json:"map_id"`
	MapName    string    `json:"map_name,omitempty"`
	Seed       uint32    `json:"seed"`
	Blue       string    `json:"blue"`   // 蓝方参赛身份（bot/提交标签）
	Red        string    `json:"red"`    // 红方参赛身份
	Winner     string    `json:"winner"` // blue / red / draw
	Verdict    string    `json:"verdict,omitempty"`
	GradeCode  string    `json:"grade_code,omitempty"`
	GradeLabel string    `json:"grade_label,omitempty"`
	Remaining  FloatPair `json:"remaining"` // R-1.5 破平用的剩余战力
	Totals     FloatPair `json:"totals"`    // R-7.4 总分（展示/对账用）
	Turns      int       `json:"turns"`
	Finished   bool      `json:"finished"`
	Replay     string    `json:"replay,omitempty"`
}

// Validate 校验单局结果结构与自洽性。
func (m MatchRecord) Validate() error {
	if m.Version != 0 && m.Version != 1 {
		return fmt.Errorf("不支持的结果 version=%d", m.Version)
	}
	if strings.TrimSpace(m.MapID) == "" {
		return fmt.Errorf("对局缺少 map_id")
	}
	if strings.TrimSpace(m.Blue) == "" || strings.TrimSpace(m.Red) == "" {
		return fmt.Errorf("对局必须给出非空 blue / red 参赛身份")
	}
	if m.Blue == m.Red {
		return fmt.Errorf("参赛身份相同（%s）不能进入天梯计分；请用 --blue-name/--red-name 区分对阵双方", m.Blue)
	}
	switch m.Winner {
	case "blue", "red", "draw":
	default:
		return fmt.Errorf("非法 winner %q（应为 blue / red / draw）", m.Winner)
	}
	if !isFinite(m.Remaining.Blue) || !isFinite(m.Remaining.Red) || m.Remaining.Blue < 0 || m.Remaining.Red < 0 {
		return fmt.Errorf("非法 remaining：%+v", m.Remaining)
	}
	if !isFinite(m.Totals.Blue) || !isFinite(m.Totals.Red) {
		return fmt.Errorf("非法 totals：%+v", m.Totals)
	}
	if m.Turns < 0 {
		return fmt.Errorf("非法 turns=%d", m.Turns)
	}
	return nil
}

func matchScoreA(m MatchRecord) float64 {
	switch m.Winner {
	case "blue":
		return 1
	case "red":
		return 0
	default:
		return 0.5
	}
}

// LegSummary 是小系列里一局的对账摘要（RemainingA/B 已换算到 A 方视角）。
type LegSummary struct {
	Blue       string  `json:"blue"`
	Red        string  `json:"red"`
	Winner     string  `json:"winner"`
	Seed       uint32  `json:"seed"`
	Verdict    string  `json:"verdict,omitempty"`
	RemainingA float64 `json:"remaining_a"`
	RemainingB float64 `json:"remaining_b"`
}

// SeriesResult 是同一对选手在同一张地图的一组对局（通常 R-1.5 为两局换边）。
// 计胜负优先级：①累计胜利分（胜1平0.5负0）②累计剩余战力 ③平局。
type SeriesResult struct {
	MapID      string       `json:"map_id"`
	A          string       `json:"a"` // 字典序较小的参赛身份，保证稳定
	B          string       `json:"b"`
	Legs       int          `json:"legs"`
	Complete   bool         `json:"complete"` // Legs == 2（标准 R-1.5 两局）
	PointsA    float64      `json:"points_a"`
	PointsB    float64      `json:"points_b"`
	RemainingA float64      `json:"remaining_a"`
	RemainingB float64      `json:"remaining_b"`
	Winner     string       `json:"winner"`  // A/B 的参赛 ID，或 "draw"
	ScoreA     float64      `json:"score_a"` // Glicko 输入：1 / 0.5 / 0
	Method     string       `json:"method"`  // points / remaining / draw
	Details    []LegSummary `json:"details"`
}

type seriesGroupKey struct {
	MapID, A, B string
}

// BuildSeries 按 (map_id, 无序参赛对) 分组并计算小系列结果。
// 平局/胜利按记录中的 Winner 判定；分组内单局数不为 2 时 Complete=false（由上层决定警告或拒绝）。
func BuildSeries(records []MatchRecord) ([]SeriesResult, error) {
	groups := map[seriesGroupKey][]MatchRecord{}
	for _, rec := range records {
		if err := rec.Validate(); err != nil {
			return nil, err
		}
		a, b := rec.Blue, rec.Red
		if b < a {
			a, b = b, a
		}
		k := seriesGroupKey{MapID: rec.MapID, A: a, B: b}
		groups[k] = append(groups[k], rec)
	}
	keys := make([]seriesGroupKey, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].MapID != keys[j].MapID {
			return keys[i].MapID < keys[j].MapID
		}
		if keys[i].A != keys[j].A {
			return keys[i].A < keys[j].A
		}
		return keys[i].B < keys[j].B
	})

	out := make([]SeriesResult, 0, len(keys))
	for _, k := range keys {
		legs := append([]MatchRecord(nil), groups[k]...)
		// 按稳定键排序，保证输入文件顺序不影响浮点累加顺序与小系列明细顺序
		sort.Slice(legs, func(i, j int) bool { return lessLeg(legs[i], legs[j]) })
		s := SeriesResult{
			MapID: k.MapID, A: k.A, B: k.B, Legs: len(legs), Complete: len(legs) == 2,
			Details: make([]LegSummary, 0, len(legs)),
		}
		for _, rec := range legs {
			aIsBlue := rec.Blue == k.A
			var sA, remA, remB float64
			switch rec.Winner {
			case "blue":
				if aIsBlue {
					sA = 1
				}
			case "red":
				if !aIsBlue {
					sA = 1
				}
			default:
				sA = 0.5
			}
			if aIsBlue {
				remA, remB = rec.Remaining.Blue, rec.Remaining.Red
			} else {
				remA, remB = rec.Remaining.Red, rec.Remaining.Blue
			}
			s.PointsA += sA
			s.PointsB += 1 - sA
			s.RemainingA += remA
			s.RemainingB += remB
			s.Details = append(s.Details, LegSummary{
				Blue: rec.Blue, Red: rec.Red, Winner: rec.Winner, Seed: rec.Seed,
				Verdict: rec.Verdict, RemainingA: remA, RemainingB: remB,
			})
		}
		switch {
		case s.PointsA > s.PointsB+1e-12:
			s.Winner, s.ScoreA, s.Method = s.A, 1, "points"
		case s.PointsB > s.PointsA+1e-12:
			s.Winner, s.ScoreA, s.Method = s.B, 0, "points"
		case s.RemainingA > s.RemainingB+1e-9:
			s.Winner, s.ScoreA, s.Method = s.A, 1, "remaining"
		case s.RemainingB > s.RemainingA+1e-9:
			s.Winner, s.ScoreA, s.Method = s.B, 0, "remaining"
		default:
			s.Winner, s.ScoreA, s.Method = "draw", 0.5, "draw"
		}
		s.ScoreA = round6(s.ScoreA)
		s.RemainingA = round6(s.RemainingA)
		s.RemainingB = round6(s.RemainingB)
		s.PointsA = round6(s.PointsA)
		s.PointsB = round6(s.PointsB)
		out = append(out, s)
	}
	return out, nil
}

func lessLeg(x, y MatchRecord) bool {
	if x.Blue != y.Blue {
		return x.Blue < y.Blue
	}
	if x.Red != y.Red {
		return x.Red < y.Red
	}
	if x.Seed != y.Seed {
		return x.Seed < y.Seed
	}
	if x.Winner != y.Winner {
		return x.Winner < y.Winner
	}
	if x.Verdict != y.Verdict {
		return x.Verdict < y.Verdict
	}
	if x.Remaining.Blue != y.Remaining.Blue {
		return x.Remaining.Blue < y.Remaining.Blue
	}
	if x.Remaining.Red != y.Remaining.Red {
		return x.Remaining.Red < y.Remaining.Red
	}
	if x.Turns != y.Turns {
		return x.Turns < y.Turns
	}
	return x.ID < y.ID
}

func round6(v float64) float64 {
	return float64(int(v*1e6+0.5)) / 1e6
}
