package judge

import (
	"fmt"
	"strings"

	"firefight/internal/protocol"
	"firefight/internal/replay"
	"firefight/internal/sim"
)

// trackedCommander 是裁判可读取运行统计的 commander（ProcessBot / InProc）。
type trackedCommander interface {
	sim.Commander
	Stats() SideStats
}

// Config 是一次裁判运行的入参。
//
// NewScenario / Blue / Red 都是工厂：确定性复核（R-8.5）会用它们创建全新的场景与 bot
// （子进程 bot 会是全新进程），因此每次调用必须返回独立实例。
type Config struct {
	Scenario    sim.ScenarioConfig
	NewScenario func() (*sim.Scenario, error)
	Blue        func() (sim.Commander, error)
	Red         func() (sim.Commander, error)
	BlueName    string // 仅启动失败兜底/报告用；正常取 commander.Name()
	RedName     string
	MaxTurns    int // <=0 用默认赛程 60 回合
	Policy      Policy
	OnTurn      func(sim.TurnSummary)
}

type emptyCommander struct{ name string }

func (e emptyCommander) Name() string { return e.name }
func (e emptyCommander) Plan(*protocol.State) (*protocol.Orders, error) {
	return emptyOrders(), nil
}
func (e emptyCommander) Close() error { return nil }

type runOutput struct {
	file   *replay.File
	result *sim.MatchResult
	blue   SideStats
	red    SideStats
}

// Run 跑完整裁判流程：第一跑 + 回放录制 → replay.Verify →（可选）确定性复核第二跑 →
// 比对归责 → 汇总判罚 → 最终裁定。
//
// 返回的报告即使有判罚/引擎问题也完整生成；error 只用于场景装配或第一跑引擎异常等
// 无法产出报告的基础设施错误。
func Run(cfg Config) (*Report, *replay.File, error) {
	policy := cfg.Policy.normalized()
	maxTurns := cfg.MaxTurns
	if maxTurns <= 0 {
		maxTurns = sim.Schedule.Stages * sim.Schedule.TurnsPerStage
	}

	first, err := runOnce(cfg, policy, maxTurns, cfg.OnTurn)
	if err != nil {
		return nil, nil, err
	}

	rep := &Report{
		Version:   ReportVersion,
		MapID:     first.file.Scenario.MapID,
		MapName:   first.file.Scenario.MapName,
		Seed:      first.file.Scenario.Seed,
		MaxTurns:  maxTurns,
		Policy:    policy.snapshot(),
		Blue:      first.blue,
		Red:       first.red,
		Engine:    &first.file.Outcome,
		Penalties: []Penalty{},
	}

	vr1 := replay.Verify(first.file)
	rep.ReplayVerify = &vr1
	engineIssue := false
	engineReason := ""
	if !vr1.OK {
		engineIssue = true
		engineReason = "第一跑回放确定性复核未通过：" + vr1.Reason
	}
	addStatsPenalties(&rep.Penalties, protocol.SideBlue, 1, first.blue)
	addStatsPenalties(&rep.Penalties, protocol.SideRed, 1, first.red)

	if policy.Rerun {
		rr := &RerunReport{Checked: true}
		rep.Rerun = rr
		second, err := runOnce(cfg, policy, maxTurns, nil)
		if err != nil {
			rr.Identical = false
			rr.EngineIssue = true
			rr.Attribution = "engine"
			rr.Reason = "复核重跑失败：" + err.Error()
			if !engineIssue {
				engineIssue = true
				engineReason = rr.Reason
			}
		} else {
			bs, rs := second.blue, second.red
			rr.Blue = &bs
			rr.Red = &rs
			outcome := second.file.Outcome
			rr.Outcome = &outcome

			vr2 := replay.Verify(second.file)
			rr.Verify = &vr2
			if !vr2.OK {
				rr.EngineIssue = true
				if !engineIssue {
					engineIssue = true
					engineReason = "第二跑回放确定性复核未通过：" + vr2.Reason
				}
			}

			cmp := compareReplays(first.file, second.file)
			rr.Identical = cmp.Identical
			rr.FirstMismatchTurn = cmp.FirstMismatchTurn
			rr.Reason = cmp.Reason
			rr.Attribution = cmp.Attribution
			if cmp.EngineIssue {
				rr.EngineIssue = true
				if !engineIssue {
					engineIssue = true
					engineReason = cmp.Reason
				}
			}

			addStatsPenalties(&rep.Penalties, protocol.SideBlue, 2, second.blue)
			addStatsPenalties(&rep.Penalties, protocol.SideRed, 2, second.red)
			if !cmp.Identical && !cmp.EngineIssue {
				addNondet := func(side string) {
					// 该方第二跑已经因崩溃/违规/启动失败判负时，首差异帧的命令缺失可由它解释，不重复记 NONDET。
					if hasRunPenalty(rep.Penalties, side, 2) {
						return
					}
					rep.Penalties = append(rep.Penalties, Penalty{
						Side: side, Code: CodeNondeterminism, Run: 2, Detail: cmp.Reason,
					})
				}
				switch cmp.Attribution {
				case protocol.SideBlue:
					addNondet(protocol.SideBlue)
				case protocol.SideRed:
					addNondet(protocol.SideRed)
				case "both":
					addNondet(protocol.SideBlue)
					addNondet(protocol.SideRed)
				}
			}
		}
	} else {
		rep.Rerun = &RerunReport{Checked: false, Reason: "R-8.5 正常比赛应开启"}
	}

	rep.Final = decideFinal(rep, engineIssue, engineReason)
	return rep, first.file, nil
}

func (cfg Config) newScenario() (*sim.Scenario, error) {
	if cfg.NewScenario != nil {
		return cfg.NewScenario()
	}
	return sim.CreateScenario(cfg.Scenario)
}

func resolveCommander(factory func() (sim.Commander, error), fallbackName string, policy Policy) (sim.Commander, *SideStats) {
	fail := func(detail string) (sim.Commander, *SideStats) {
		st := blankSideStats(fallbackName)
		st.Forfeited = true
		st.ForfeitCode = CodeStartup
		st.ForfeitDetail = detail
		return emptyCommander{name: fallbackName}, &st
	}
	if factory == nil {
		return fail("启动失败：未提供 bot 工厂")
	}
	raw, err := factory()
	if err != nil {
		return fail("启动失败：" + err.Error())
	}
	if raw == nil {
		return fail("启动失败：工厂返回空 commander")
	}
	if _, ok := raw.(trackedCommander); !ok {
		raw = NewInProcWithPolicy(raw, policy)
	}
	return raw, nil
}

func collectStats(c sim.Commander, startup *SideStats) SideStats {
	if t, ok := c.(trackedCommander); ok {
		return t.Stats()
	}
	if startup != nil {
		return *startup
	}
	return blankSideStats(c.Name())
}

func runOnce(cfg Config, policy Policy, maxTurns int, onTurn func(sim.TurnSummary)) (*runOutput, error) {
	sc, err := cfg.newScenario()
	if err != nil {
		return nil, err
	}
	blueName := strings.TrimSpace(cfg.BlueName)
	if blueName == "" {
		blueName = protocol.SideBlue
	}
	redName := strings.TrimSpace(cfg.RedName)
	if redName == "" {
		redName = protocol.SideRed
	}
	blue, blueStartup := resolveCommander(cfg.Blue, blueName, policy)
	red, redStartup := resolveCommander(cfg.Red, redName, policy)

	file, res, runErr := replay.RunAndRecord(sc, sim.MatchInput{
		Engine:   sc.Engine,
		Blue:     blue,
		Red:      red,
		MaxTurns: maxTurns,
		OnTurn:   onTurn,
	})
	_ = blue.Close()
	_ = red.Close()
	if runErr != nil {
		return nil, runErr
	}
	return &runOutput{
		file:   file,
		result: res,
		blue:   collectStats(blue, blueStartup),
		red:    collectStats(red, redStartup),
	}, nil
}

func addStatsPenalties(out *[]Penalty, side string, run int, st SideStats) {
	if !st.Forfeited && !st.Crashed {
		return
	}
	code := st.ForfeitCode
	if code == "" {
		if st.Crashed {
			code = CodeCrash
		} else {
			code = CodeViolations
		}
	}
	detail := st.ForfeitDetail
	if detail == "" {
		detail = st.ExitDetail
	}
	*out = append(*out, Penalty{Side: side, Code: code, Run: run, Detail: detail})
}

func hasRunPenalty(penalties []Penalty, side string, run int) bool {
	for _, p := range penalties {
		if p.Side == side && p.Run == run {
			return true
		}
	}
	return false
}

func decideFinal(rep *Report, engineIssue bool, engineReason string) FinalVerdict {
	if engineIssue {
		reason := engineReason
		if reason == "" {
			reason = "引擎/回放复核异常，按 R-8.6 由组织方裁定重赛"
		}
		return FinalVerdict{Winner: SideVoid, Verdict: VerdictVoid, Source: "void", Reason: reason}
	}
	bluePenalized := false
	redPenalized := false
	for _, p := range rep.Penalties {
		switch p.Side {
		case protocol.SideBlue:
			bluePenalized = true
		case protocol.SideRed:
			redPenalized = true
		}
	}
	if bluePenalized && redPenalized {
		return FinalVerdict{
			Winner: SideVoid, Verdict: VerdictVoid, Source: "void",
			Reason: "双方均触发判罚：" + penaltySummary(rep.Penalties),
		}
	}
	if bluePenalized || redPenalized {
		loser := protocol.SideBlue
		winner := protocol.SideRed
		if redPenalized {
			loser, winner = protocol.SideRed, protocol.SideBlue
		}
		verdict := VerdictForfeit
		if onlyNondeterminism(rep.Penalties, loser) {
			verdict = VerdictNondet
		}
		return FinalVerdict{
			Winner: winner, Verdict: verdict, Source: "penalty",
			Reason: fmt.Sprintf("%s 方判罚：%s", loser, penaltySummaryFor(rep.Penalties, loser)),
		}
	}
	if rep.Engine == nil {
		return FinalVerdict{Winner: SideVoid, Verdict: VerdictVoid, Source: "void", Reason: "缺少引擎结果"}
	}
	return FinalVerdict{Winner: rep.Engine.Winner, Verdict: rep.Engine.Verdict, Source: "engine"}
}

func onlyNondeterminism(penalties []Penalty, side string) bool {
	found := false
	for _, p := range penalties {
		if p.Side != side {
			continue
		}
		found = true
		if p.Code != CodeNondeterminism {
			return false
		}
	}
	return found
}

func penaltySummary(penalties []Penalty) string {
	parts := make([]string, 0, len(penalties))
	for _, p := range penalties {
		parts = append(parts, fmt.Sprintf("%s run%d %s", p.Side, p.Run, p.Code))
	}
	return strings.Join(parts, "；")
}

func penaltySummaryFor(penalties []Penalty, side string) string {
	parts := make([]string, 0, len(penalties))
	for _, p := range penalties {
		if p.Side != side {
			continue
		}
		detail := p.Detail
		if detail == "" {
			detail = p.Code
		}
		parts = append(parts, fmt.Sprintf("run%d %s（%s）", p.Run, p.Code, detail))
	}
	return strings.Join(parts, "；")
}
