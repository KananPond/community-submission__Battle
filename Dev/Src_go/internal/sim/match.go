package sim

import (
	"fmt"
	"sort"

	"firefight/internal/protocol"
)

// 对局运行器：两个 commander 轮流看 State、回 Orders，引擎按四相位结算。
//
// commander 就是一个对象：Name() + Plan(view) → Orders。
// 进程内的脚本 bot 与子进程 bot 都适配这一个接口（见 bots 包）。
//
// 计分按 R-7.1 / R-7.2：3 个阶段，每阶段结束结算 6 个战争目标 × 阶段权重。

// Commander 是一个「营长」。
type Commander interface {
	Name() string
	Plan(view *protocol.State) (*protocol.Orders, error)
	Close() error
}

// MatchInput 是 RunMatch 的入参。
type MatchInput struct {
	Engine   *Engine
	Blue     Commander
	Red      Commander
	MaxTurns int
	// OnTurn 每回合回调，用于渲染进度。
	OnTurn func(TurnSummary)
	// OnEvent 每条结算事件回调。
	OnEvent func(Event)
}

// TurnSummary 是一回合的摘要行。
type TurnSummary struct {
	Turn       int
	Units      struct{ Blue, Red int }
	Objectives struct{ Blue, Red int }
	Shots      int
	Hits       int
	Kills      int
	CQB        int
	Casualties int
	Splits     int
	Routs      int
	Impacts    int
	Rejects    int
}

// Goal 是一条达成的战争目标。
type Goal struct {
	Side string
	Name string
}

// StageScore 是一个阶段的比分。
type StageScore struct {
	Stage      int
	Weight     int
	Partial    bool
	Objectives struct{ Blue, Red int }
	Killed     struct{ Blue, Red float64 }
	Routs      struct{ Blue, Red int }
	Goals      []Goal
	Total      struct{ Blue, Red int }
}

// SnapshotUnit 是逐字节可比的单位快照（R-3.6 复核用）。
type SnapshotUnit struct {
	ID   string         `json:"id"`
	Pos  [2]int         `json:"pos"`
	Str  *int           `json:"str"`
	Form string         `json:"form"`
	Sup  float64        `json:"sup"`
	Coh  string         `json:"coh"`
	Ammo map[string]int `json:"ammo"`
	Dead bool           `json:"dead"`
}

// MatchResult 是一局的全部产物。
type MatchResult struct {
	Turns     int
	Finished  bool
	Stages    []StageScore
	Totals    struct{ Blue, Red int }
	Remaining struct{ Blue, Red float64 }
	Winner    string
	Log       []TurnSummary
	Snapshot  []SnapshotUnit
}

// RunMatch 跑一整局。
func RunMatch(in MatchInput) (*MatchResult, error) {
	e := in.Engine
	maxTurns := in.MaxTurns
	if maxTurns <= 0 {
		maxTurns = Schedule.Stages * Schedule.TurnsPerStage
	}

	stages := []StageScore{}
	stageIndex := 0
	stageStartKills := struct{ Blue, Red float64 }{}
	stageRouts := struct{ Blue, Red int }{}
	totals := struct{ Blue, Red int }{}
	var log []TurnSummary

	for !e.Finished && e.Resolved < maxTurns {
		blueView := e.ViewFor(protocol.SideBlue)
		redView := e.ViewFor(protocol.SideRed)

		blueOrders := safePlan(in.Blue, blueView)
		redOrders := safePlan(in.Red, redView)

		subB := e.SubmitOrders(protocol.SideBlue, blueOrders)
		subR := e.SubmitOrders(protocol.SideRed, redOrders)

		res := e.ResolveTurn()
		for _, ev := range res.Events {
			if ev["type"] == "rout" {
				if id, ok := ev["unit"].(string); ok {
					if u, ok := e.ByID[id]; ok {
						if u.Side == protocol.SideBlue {
							stageRouts.Red++ // 红方致蓝方溃散
						} else {
							stageRouts.Blue++
						}
					}
				}
			}
			if in.OnEvent != nil {
				in.OnEvent(ev)
			}
		}

		line := summarize(e, res.Turn, res.Events, subB, subR)
		log = append(log, line)
		if in.OnTurn != nil {
			in.OnTurn(line)
		}

		// 阶段结算
		stageEnd := (stageIndex + 1) * Schedule.TurnsPerStage
		if e.Resolved == stageEnd && stageIndex < Schedule.Stages {
			score := ScoreStage(e, stageIndex, stageStartKills, stageRouts, false)
			stages = append(stages, score)
			totals.Blue += score.Total.Blue
			totals.Red += score.Total.Red
			stageStartKills.Blue = e.DefeatedEq[protocol.SideBlue]
			stageStartKills.Red = e.DefeatedEq[protocol.SideRed]
			stageRouts.Blue = 0
			stageRouts.Red = 0
			stageIndex++
		}
	}

	// 没打满 3 阶段就结束（提前判胜）：补一个即时结算，比分照记。
	// 恰在阶段边界结束时该阶段已结算（stageIndex 已自增），不再重复补分（R-7.2）。
	if len(stages) == 0 || (e.Finished && stageIndex < Schedule.Stages &&
		e.Resolved > stageIndex*Schedule.TurnsPerStage) {
		score := ScoreStage(e, stageIndex, stageStartKills, stageRouts, e.Finished)
		stages = append(stages, score)
		totals.Blue += score.Total.Blue
		totals.Red += score.Total.Red
	}

	var remaining struct{ Blue, Red float64 }
	remaining.Blue = remainingStrength(e, protocol.SideBlue)
	remaining.Red = remainingStrength(e, protocol.SideRed)

	winner := e.Winner
	if winner == "" {
		switch {
		case totals.Blue != totals.Red:
			if totals.Blue > totals.Red {
				winner = protocol.SideBlue
			} else {
				winner = protocol.SideRed
			}
		case remaining.Blue != remaining.Red:
			if remaining.Blue > remaining.Red {
				winner = protocol.SideBlue
			} else {
				winner = protocol.SideRed
			}
		default:
			winner = "draw"
		}
	}

	return &MatchResult{
		Turns:     e.Resolved,
		Finished:  e.Finished,
		Stages:    stages,
		Totals:    totals,
		Remaining: remaining,
		Winner:    winner,
		Log:       log,
		Snapshot:  Snapshot(e),
	}, nil
}

// safePlan 保证 bot 抛错不能把整局带崩——记一次空命令，等价于「这回合它没说话」。
func safePlan(c Commander, view *protocol.State) *protocol.Orders {
	if c == nil {
		return &protocol.Orders{Orders: []protocol.Order{}}
	}
	out, err := c.Plan(view)
	if err != nil || out == nil {
		return &protocol.Orders{Orders: []protocol.Order{}}
	}
	if out.Orders == nil {
		out.Orders = []protocol.Order{}
	}
	return out
}

func summarize(e *Engine, turn int, events []Event, subB, subR SubmitResult) TurnSummary {
	s := TurnSummary{Turn: turn}
	for _, ev := range events {
		switch ev["type"] {
		case "shot":
			s.Shots++
			if b, _ := ev["hit"].(bool); b {
				s.Hits++
			}
		case "kill":
			s.Kills++
		case "rout":
			s.Routs++
		case "split":
			s.Splits++
		case "cqb":
			s.CQB++
		case "impact":
			s.Impacts++
		case "casualty":
			if n, ok := ev["n"].(int); ok {
				s.Casualties += n
			}
		}
	}
	for _, u := range e.Units {
		if u.Destroyed {
			continue
		}
		if u.Side == protocol.SideBlue {
			s.Units.Blue++
		} else {
			s.Units.Red++
		}
	}
	for _, o := range e.Objectives {
		switch o.Owner {
		case protocol.SideBlue:
			s.Objectives.Blue++
		case protocol.SideRed:
			s.Objectives.Red++
		}
	}
	s.Rejects = len(subB.Rejected) + len(subR.Rejected)
	return s
}

// ScoreStage 做阶段结算（R-7.2）。6 个战争目标，每个达成 = 1 分 × 阶段权重。
func ScoreStage(e *Engine, stageIndex int, killsBefore struct{ Blue, Red float64 }, routs struct{ Blue, Red int }, partial bool) StageScore {
	weight := Schedule.StageWeight[len(Schedule.StageWeight)-1]
	if stageIndex < len(Schedule.StageWeight) {
		weight = Schedule.StageWeight[stageIndex]
	}

	obj := struct{ Blue, Red int }{}
	for _, o := range e.Objectives {
		switch o.Owner {
		case protocol.SideBlue:
			obj.Blue++
		case protocol.SideRed:
			obj.Red++
		}
	}

	killed := struct{ Blue, Red float64 }{
		Blue: e.DefeatedEq[protocol.SideBlue] - killsBefore.Blue,
		Red:  e.DefeatedEq[protocol.SideRed] - killsBefore.Red,
	}

	var goals []Goal
	award := func(side, name string) { goals = append(goals, Goal{Side: side, Name: name}) }

	// 占领 1/2/3
	if obj.Blue >= Scoring.ObjectiveMajority {
		award(protocol.SideBlue, "占领 1：控制过半")
	}
	if obj.Red >= Scoring.ObjectiveMajority {
		award(protocol.SideRed, "占领 1：控制过半")
	}
	if obj.Blue > obj.Red {
		award(protocol.SideBlue, "占领 2：控制领先")
	}
	if obj.Red > obj.Blue {
		award(protocol.SideRed, "占领 2：控制领先")
	}
	if len(e.Objectives) > 0 && obj.Blue == len(e.Objectives) {
		award(protocol.SideBlue, "占领 3：全部控制")
	}
	if len(e.Objectives) > 0 && obj.Red == len(e.Objectives) {
		award(protocol.SideRed, "占领 3：全部控制")
	}

	// 歼敌 1/2/3（按当量）
	if killed.Blue >= Scoring.KillEqThreshold {
		award(protocol.SideBlue, "歼敌 1：毁伤达标")
	}
	if killed.Red >= Scoring.KillEqThreshold {
		award(protocol.SideRed, "歼敌 1：毁伤达标")
	}
	if killed.Blue-killed.Red >= Scoring.KillLeadThreshold {
		award(protocol.SideBlue, "歼敌 2：毁伤领先")
	}
	if killed.Red-killed.Blue >= Scoring.KillLeadThreshold {
		award(protocol.SideRed, "歼敌 2：毁伤领先")
	}
	if routs.Blue >= Scoring.RoutThreshold {
		award(protocol.SideBlue, "歼敌 3：致溃散达标")
	}
	if routs.Red >= Scoring.RoutThreshold {
		award(protocol.SideRed, "歼敌 3：致溃散达标")
	}

	var total struct{ Blue, Red int }
	for _, g := range goals {
		if g.Side == protocol.SideBlue {
			total.Blue += weight
		} else {
			total.Red += weight
		}
	}

	return StageScore{
		Stage:      stageIndex + 1,
		Weight:     weight,
		Partial:    partial,
		Objectives: obj,
		Killed:     struct{ Blue, Red float64 }{round2(killed.Blue), round2(killed.Red)},
		Routs:      routs,
		Goals:      goals,
		Total:      total,
	}
}

// remainingStrength 计算剩余战力 = 单位点数 × 凝聚力系数（R-7.4）。
func remainingStrength(e *Engine, side string) float64 {
	var s float64
	for _, u := range e.Units {
		if u.Destroyed || u.Side != side {
			continue
		}
		base := 1.0
		if u.HasForm() {
			base = float64(u.Strength) / 6
		}
		f := Scoring.CohesionFactor[u.Cohesion]
		if f == 0 {
			f = 1
		}
		s += base * f
	}
	return round2(s)
}

// Snapshot 返回逐字节可比的快照，用于确定性复核（R-3.6）。
func Snapshot(e *Engine) []SnapshotUnit {
	out := make([]SnapshotUnit, 0, len(e.Units))
	for _, u := range e.Units {
		su := SnapshotUnit{
			ID: u.ID, Pos: [2]int{u.Pos[0], u.Pos[1]},
			Form: u.Form, Sup: round2(u.Suppression),
			Coh: u.Cohesion, Ammo: copyAmmo(u.Ammo), Dead: u.Destroyed,
		}
		if u.HasForm() {
			s := u.Strength
			su.Str = &s
		}
		out = append(out, su)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// FormatTurn 是 CLI 用的一行摘要。
func FormatTurn(s TurnSummary) string {
	extra := ""
	if s.CQB > 0 {
		extra += fmt.Sprintf(" · 混战 %d", s.CQB)
	}
	if s.Impacts > 0 {
		extra += fmt.Sprintf(" · 间瞄 %d", s.Impacts)
	}
	return fmt.Sprintf("T%02d  单位 %d:%d  目标点 %d:%d  交火 %d发/%d中 · 亡 %d · 毁 %d%s",
		s.Turn, s.Units.Blue, s.Units.Red, s.Objectives.Blue, s.Objectives.Red,
		s.Shots, s.Hits, s.Casualties, s.Kills, extra)
}
