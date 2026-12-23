package sim

import (
	"fmt"
	"math"
	"sort"

	"firefight/internal/protocol"
)

// 对局运行器：两个 commander 轮流看 State、回 Orders，引擎按四相位结算。
//
// commander 就是一个对象：Name() + Plan(view) → Orders。
// 进程内的脚本 bot 与子进程 bot 都适配这一个接口（见 bots 包）。
//
// 胜负与计分按 RULES v0.11（§7 整体替换）：即时胜利 V1–V5 由引擎在回合末判定；
// 打满 60 回合后先查妥协胜利 C1–C3，都不成立才按 R-7.4 算总分、按 R-7.6 定等级。
// 阶段（R-7.1）只是赛程分段——出报告、不重置状态、**不参与计分**。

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
	// AfterTurn 每回合结算后回调（可选）。用于回放记录等需要引擎终态快照与真实提交命令的消费者。
	// 回调发生在 OnTurn 之后；回调内不得再次调用非 skipTerrain 的 ViewFor。
	AfterTurn func(e *Engine, trace TurnTrace)
}

// TurnTrace 是一回合真实提交与结算记录。
type TurnTrace struct {
	Turn       int // 刚结算的回合号（从 1 开始）
	BlueOrders *protocol.Orders
	RedOrders  *protocol.Orders
	BlueSubmit SubmitResult
	RedSubmit  SubmitResult
	Summary    TurnSummary
	Events     []Event
}

// CountPair 是双方的一对整数。
type CountPair struct{ Blue, Red int }

// ScorePair 是双方的一对分数。
type ScorePair struct{ Blue, Red float64 }

// TurnSummary 是一回合的摘要行。
type TurnSummary struct {
	Turn       int
	Units      CountPair
	Objectives CountPair
	Shots      int
	Hits       int
	Kills      int
	CQB        int
	Casualties int
	Splits     int
	Routs      int
	Impacts    int
	// Rejects 是相位内裁决出的回执条数（reject 事件）。
	Rejects int
	// Rejected 是收命令时被入口裁决拒掉的条数。
	Rejected int
	// StructureErrors 是整帧结构错误条数（该方这一回合等于没说话）。
	StructureErrors int
}

// SideScore 是一方的终局总分（R-7.4）。分项全部返回，报告里要能对账。
type SideScore struct {
	Side           string
	Objective      map[string]int
	ObjectiveScore float64
	System         map[string]int
	SystemScore    float64
	Preserve       map[string]int
	PreserveScore  float64
	Intel          map[string]int
	IntelScore     float64
	Penalty        map[string]int
	PenaltyScore   float64
	Total          float64
}

// Grade 是胜负等级（R-7.6）。
type Grade struct {
	Code  string
	Label string
}

// Verdict 是终局判定（R-7.2 的顺序）。
type Verdict struct {
	Totals  ScorePair
	Blue    *SideScore
	Red     *SideScore
	Winner  string
	Verdict string
	Grade   Grade
}

// StageReport 是阶段报告（R-7.1）：只出态势与当期分数，不参与终局计分。
type StageReport struct {
	Stage      int
	Turns      int
	Objectives struct{ Blue, Red, Neutral int }
	Total      ScorePair
	Remaining  ScorePair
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
	Stages    []StageReport
	Totals    ScorePair
	Blue      *SideScore
	Red       *SideScore
	Verdict   string
	Grade     Grade
	Remaining ScorePair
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

	stages := []StageReport{}
	stageIndex := 0
	var log []TurnSummary

	for !e.Finished && e.Resolved < maxTurns {
		blueOrders := safePlan(in.Blue, e.ViewFor(protocol.SideBlue))
		redOrders := safePlan(in.Red, e.ViewFor(protocol.SideRed))

		subB := e.SubmitOrders(protocol.SideBlue, blueOrders)
		subR := e.SubmitOrders(protocol.SideRed, redOrders)

		res := e.ResolveTurn()
		if in.OnEvent != nil {
			for _, ev := range res.Events {
				in.OnEvent(ev)
			}
		}

		line := summarize(e, res.Turn, res.Events, subB, subR)
		log = append(log, line)
		if in.OnTurn != nil {
			in.OnTurn(line)
		}
		if in.AfterTurn != nil {
			in.AfterTurn(e, TurnTrace{
				Turn: res.Turn, BlueOrders: blueOrders, RedOrders: redOrders,
				BlueSubmit: subB, RedSubmit: subR, Summary: line, Events: res.Events,
			})
		}

		// 阶段报告（R-7.1）：只出态势与当期分数，不参与终局计分
		stageEnd := (stageIndex + 1) * Schedule.TurnsPerStage
		if e.Resolved == stageEnd && stageIndex < Schedule.Stages {
			stages = append(stages, stageReport(e, stageIndex+1))
			stageIndex++
		}
	}

	verdict := Adjudicate(e)
	remaining := ScorePair{
		Blue: remainingStrength(e, protocol.SideBlue),
		Red:  remainingStrength(e, protocol.SideRed),
	}

	return &MatchResult{
		Turns:     e.Resolved,
		Finished:  e.Finished,
		Stages:    stages,
		Totals:    verdict.Totals,
		Blue:      verdict.Blue,
		Red:       verdict.Red,
		Verdict:   verdict.Verdict,
		Grade:     verdict.Grade,
		Remaining: remaining,
		Winner:    verdict.Winner,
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
		case "reject":
			s.Rejects++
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
		case protocol.OwnerBlue:
			s.Objectives.Blue++
		case protocol.OwnerRed:
			s.Objectives.Red++
		}
	}
	s.Rejected = len(subB.Rejected) + len(subR.Rejected)
	s.StructureErrors = len(subB.Errors) + len(subR.Errors)
	return s
}

// ---------------------------------------------------------------------------
// 计分（R-7.4）与判定（R-7.2 / R-7.3 / R-7.5 / R-7.6）
// ---------------------------------------------------------------------------

// ScoreSide 是一方的终局总分（R-7.4）。
func ScoreSide(e *Engine, side string) *SideScore {
	foe := other(side)

	// 控点：取终局那一刻的控制状态，按 kind 计（四类都预置 0，报告里好对账）
	objective := map[string]int{
		protocol.ObjectiveCore:   0,
		protocol.ObjectiveEdge:   0,
		protocol.ObjectiveHub:    0,
		protocol.ObjectiveHeight: 0,
	}
	for _, o := range e.Objectives {
		if o.Owner != side {
			continue
		}
		if _, ok := Scoring.Objective[o.Kind]; !ok {
			continue
		}
		objective[o.Kind]++
	}
	objectiveScore := 0.0
	for k, n := range objective {
		objectiveScore += float64(n) * Scoring.Objective[k]
	}

	// 体系分：摧毁按**被消灭的实体**计数，每个只计一次
	destroyedByRole := func(role string) int {
		n := 0
		for _, u := range e.Units {
			if u.Side == foe && u.Destroyed && u.Role == role {
				n++
			}
		}
		return n
	}
	radars := 0
	for _, r := range e.Radars {
		if r.Side == foe && r.Status == protocol.RadarDestroyed {
			radars++
		}
	}
	system := map[string]int{
		"radar":        radars,
		"jammer":       destroyedByRole(protocol.EWRoleJammer),
		"detector":     destroyedByRole(protocol.EWRoleDetector),
		"operator":     destroyedByRole(protocol.EWRoleUAVOperator),
		"enemyFighter": e.Stats.EnemyFightersShotDown[side],
	}
	systemScore := 0.0
	for k, n := range system {
		systemScore += float64(n) * Scoring.System[k]
	}

	// 资源保存分
	stock := 0
	for _, n := range e.UavStock[side] {
		stock += n
	}
	batteries := 0
	for _, u := range e.Units {
		if !u.Destroyed && u.Side == side && HasIndirectCapability(u) {
			batteries++
		}
	}
	preserve := map[string]int{
		"fighter": airCount(e.Air[side]),
		"battery": batteries,
		"uavPair": stock / 2,
	}
	preserveScore := 0.0
	for k, n := range preserve {
		preserveScore += float64(n) * Scoring.Preserve[k]
	}

	// 情报分
	intel := map[string]int{
		"surveillance":     e.Stats.SurveillanceAwards[side],
		"designatedStrike": e.Stats.DesignatedStrikes[side],
	}
	intelScore := 0.0
	for k, n := range intel {
		intelScore += float64(n) * Scoring.Intel[k]
	}

	// 减分：按单位计，不按 eq 当量
	losses := e.Stats.Losses[side]
	penalty := map[string]int{
		"infantry": losses.Infantry,
		"armor":    losses.Armor,
		"fighter":  losses.Fighter,
		"battery":  losses.Battery,
	}
	penaltyScore := 0.0
	for k, n := range penalty {
		penaltyScore += float64(n) * Scoring.Penalty[k]
	}

	return &SideScore{
		Side:           side,
		Objective:      objective,
		ObjectiveScore: objectiveScore,
		System:         system,
		SystemScore:    systemScore,
		Preserve:       preserve,
		PreserveScore:  preserveScore,
		Intel:          intel,
		IntelScore:     intelScore,
		Penalty:        penalty,
		PenaltyScore:   penaltyScore,
		Total:          objectiveScore + systemScore + preserveScore + intelScore + penaltyScore,
	}
}

// CheckC1 威慑：敌方雷达全部被毁，**或**敌方炮兵算子损失 ≥ 2/3。
func CheckC1(e *Engine, side string) bool {
	foe := other(side)
	foeRadars := 0
	gone := 0
	for _, r := range e.Radars {
		if r.Side != foe {
			continue
		}
		foeRadars++
		if r.Status == protocol.RadarDestroyed {
			gone++
		}
	}
	radarsGone := foeRadars > 0 && gone == foeRadars

	init := e.Stats.Initial[foe].Artillery
	alive := 0
	for _, u := range e.Units {
		if !u.Destroyed && u.Side == foe && HasIndirectCapability(u) {
			alive++
		}
	}
	ratio := 0.0
	if init > 0 {
		ratio = float64(init-alive) / float64(init)
	}
	return radarsGone || ratio >= Scoring.Compromise.C1ArtyLossRatio
}

// CheckC2 力竭：敌方战机池、无人机库存、炮组**全部**低于初始值的 1/3。
func CheckC2(e *Engine, side string) bool {
	foe := other(side)
	init := e.Stats.Initial[foe]
	ratio := Scoring.Compromise.C2Ratio

	stock := 0
	for _, n := range e.UavStock[foe] {
		stock += n
	}
	batteries := 0
	for _, u := range e.Units {
		if !u.Destroyed && u.Side == foe && HasIndirectCapability(u) {
			batteries++
		}
	}

	below := func(now, start int) bool {
		return start > 0 && float64(now) < float64(start)*ratio
	}
	return below(airCount(e.Air[foe]), init.Fighters) &&
		below(stock, init.UavStock) &&
		below(batteries, init.Artillery)
}

// GradeOf 是 R-7.6 胜负等级：分差 = 己方 − 敌方。
func GradeOf(diff float64) Grade {
	g := Scoring.Grade
	switch {
	case diff >= g.Decisive:
		return Grade{Code: "decisive", Label: "完胜"}
	case diff >= g.Tactical:
		return Grade{Code: "tactical", Label: "战术胜利"}
	case diff >= g.Marginal:
		return Grade{Code: "marginal", Label: "惨胜"}
	case diff >= -g.DrawAbs:
		return Grade{Code: "draw", Label: "平局"}
	}
	return Grade{Code: "defeat", Label: "失败"}
}

// verdictLabel 是非计分胜利的判定名（R-7.3 / R-7.5）。
//
// V1–V5 与 C1 / C2 都是「成立即结束，不再算总分」，所以不能套 R-7.6 的分差等级——
// 套了就会出现「判定 C1 · 胜者 red（平局）」这种自相矛盾的结果。
var verdictLabel = map[string]string{
	"V1": "体系瘫痪",
	"V2": "斩首",
	"V3": "制空碾压",
	"V4": "城镇夺控",
	"V5": "全歼",
	"C1": "战术威慑胜利",
	"C2": "消耗胜利",
}

// Adjudicate 是终局判定（R-7.2 的顺序）。
func Adjudicate(e *Engine) Verdict {
	blue := ScoreSide(e, protocol.SideBlue)
	red := ScoreSide(e, protocol.SideRed)
	v := Verdict{
		Totals: ScorePair{Blue: blue.Total, Red: red.Total},
		Blue:   blue,
		Red:    red,
	}
	byScore := func() string {
		switch {
		case v.Totals.Blue == v.Totals.Red:
			return "draw"
		case v.Totals.Blue > v.Totals.Red:
			return protocol.SideBlue
		}
		return protocol.SideRed
	}
	labelOf := func(code string) Grade {
		if l, ok := verdictLabel[code]; ok {
			return Grade{Code: code, Label: l}
		}
		return Grade{Code: code, Label: code}
	}
	diffOf := func(winner string) float64 {
		if winner == "draw" {
			return 0
		}
		if winner == protocol.SideBlue {
			return v.Totals.Blue - v.Totals.Red
		}
		return v.Totals.Red - v.Totals.Blue
	}

	// ① 即时触发胜利（引擎在回合末已判）
	if e.Finished && e.Verdict != "" {
		v.Winner = e.Winner
		v.Verdict = e.Verdict
		if e.Verdict == "draw" {
			v.Winner = "draw"
			v.Grade = GradeOf(0)
			return v
		}
		v.Grade = labelOf(e.Verdict)
		return v
	}

	// ② 非争夺剧本：按想定 win_condition（目标控制阈值）判定胜负；V 类即时胜利已在 ① 处理
	if e.ScenarioMode != "" && e.ScenarioMode != ModeContested && e.ScenarioWin != nil && e.ScenarioWin.Type == "objective_threshold" {
		winner, code, label := EvaluateScenarioWin(e, e.ScenarioWin)
		v.Winner = winner
		v.Verdict = code
		v.Grade = Grade{Code: code, Label: label}
		return v
	}

	// ③ 妥协胜利 C1 / C2
	c1 := map[string]bool{protocol.SideBlue: CheckC1(e, protocol.SideBlue), protocol.SideRed: CheckC1(e, protocol.SideRed)}
	c2 := map[string]bool{protocol.SideBlue: CheckC2(e, protocol.SideBlue), protocol.SideRed: CheckC2(e, protocol.SideRed)}
	claim := func(side string) bool { return c1[side] || c2[side] }
	if claim(protocol.SideBlue) && claim(protocol.SideRed) {
		// 双方同时满足时按总分定胜负（R-7.5）——只有这一支要算等级
		v.Winner = byScore()
		v.Verdict = "C1"
		v.Grade = GradeOf(diffOf(v.Winner))
		return v
	}
	if claim(protocol.SideBlue) || claim(protocol.SideRed) {
		winner := protocol.SideBlue
		if !claim(protocol.SideBlue) {
			winner = protocol.SideRed
		}
		code := "C1"
		if !c1[winner] {
			code = "C2"
		}
		v.Winner = winner
		v.Verdict = code
		v.Grade = labelOf(code)
		return v
	}

	// ③ C3 僵持：控点分差 < 10 → 平局
	if math.Abs(blue.ObjectiveScore-red.ObjectiveScore) < Scoring.Compromise.C3ObjectiveDiff {
		v.Winner = "draw"
		v.Verdict = "C3"
		v.Grade = GradeOf(0)
		return v
	}

	// ④ 总分定胜负
	v.Winner = byScore()
	v.Verdict = "score"
	v.Grade = GradeOf(diffOf(v.Winner))
	return v
}

// stageReport 出阶段报告（R-7.1）。
func stageReport(e *Engine, stage int) StageReport {
	blue := ScoreSide(e, protocol.SideBlue)
	red := ScoreSide(e, protocol.SideRed)
	out := StageReport{
		Stage: stage,
		Turns: e.Resolved,
		Total: ScorePair{Blue: blue.Total, Red: red.Total},
		Remaining: ScorePair{
			Blue: remainingStrength(e, protocol.SideBlue),
			Red:  remainingStrength(e, protocol.SideRed),
		},
	}
	for _, o := range e.Objectives {
		switch o.Owner {
		case protocol.OwnerBlue:
			out.Objectives.Blue++
		case protocol.OwnerRed:
			out.Objectives.Red++
		default:
			out.Objectives.Neutral++
		}
	}
	return out
}

// remainingStrength 剩余战力 = 单位点数 × 凝聚力系数（仅用于展示，不参与 R-7.4 计分）。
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
