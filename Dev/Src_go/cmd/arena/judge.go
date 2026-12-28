package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"firefight/internal/bots"
	"firefight/internal/judge"
	"firefight/internal/protocol"
	"firefight/internal/rating"
	"firefight/internal/replay"
	"firefight/internal/sim"
)

func cmdJudge(args []string) {
	fs := flag.NewFlagSet("judge", flag.ExitOnError)
	mapID := fs.String("map", "c01-burghaun", "地图 id")
	mapDir := fs.String("map-dir", "", "自定义地图目录（缺省用内置 Maps）")
	blue := fs.String("blue", "CN", "蓝方来源国")
	red := fs.String("red", "RU", "红方来源国")
	seed := fs.Uint("seed", 20261204, "随机种子")
	turns := fs.Int("turns", 12, "最多回合数（0 用完整赛程 60 回合）")
	botBlue := fs.String("bot-blue", "", "蓝方子进程 bot 可执行文件")
	botRed := fs.String("bot-red", "", "红方子进程 bot 可执行文件")
	orbatBluePath := fs.String("orbat-blue", "", "蓝方自定义 orbat.json 路径")
	orbatRedPath := fs.String("orbat-red", "", "红方自定义 orbat.json 路径")
	blueLevel := fs.String("blue-level", "medium", "内置蓝方基准档位 medium|strong")
	redLevel := fs.String("red-level", "medium", "内置红方基准档位 medium|strong")
	blueName := fs.String("blue-name", "", "蓝方参赛身份标签（默认：子进程文件名或 档位-国家）")
	redName := fs.String("red-name", "", "红方参赛身份标签")
	deploymentBoth := fs.String("deployment", "", "赛前部署 JSON（双方合并形或 maps 字典）")
	deploymentBluePath := fs.String("deployment-blue", "", "蓝方 deployment.json 路径")
	deploymentRedPath := fs.String("deployment-red", "", "红方 deployment.json 路径")
	turnTimeout := fs.Duration("turn-timeout", judge.DefaultTurnTimeout, "单回合限时（如 8s / 500ms）")
	maxViolations := fs.Int("max-violations", judge.DefaultMaxViolations, "累计违规上限（超过才判负）")
	maxLineBytes := fs.Int("max-line-bytes", protocol.MaxLineBytes, "单行 JSON 长度上限（字节，不得超过协议上限）")
	noRerun := fs.Bool("no-rerun", false, "关闭同种子重跑确定性复核")
	reportPath := fs.String("report", "", "输出机器可读裁判报告 JSON")
	recordPath := fs.String("record", "", "保存第一跑自包含回放 JSON")
	resultJSONPath := fs.String("result-json", "", "输出最终裁定对应的结果 JSON（供 arena rate / 裁判台入库）")
	_ = fs.Parse(args)

	if *turns < 0 {
		fatal(fmt.Errorf("--turns 不能为负数"))
	}
	if *turnTimeout <= 0 {
		fatal(fmt.Errorf("--turn-timeout 必须大于 0（收到 %s）", *turnTimeout))
	}
	if *maxViolations <= 0 {
		fatal(fmt.Errorf("--max-violations 必须大于 0（收到 %d）", *maxViolations))
	}
	if *maxLineBytes <= 0 {
		fatal(fmt.Errorf("--max-line-bytes 必须大于 0（收到 %d）", *maxLineBytes))
	}
	if *maxLineBytes > protocol.MaxLineBytes {
		fatal(fmt.Errorf("--max-line-bytes 不能超过协议上限 %d（收到 %d）", protocol.MaxLineBytes, *maxLineBytes))
	}
	blueLabel := participantLabel(*blueName, *botBlue, *blueLevel, up(*blue))
	redLabel := participantLabel(*redName, *botRed, *redLevel, up(*red))
	if *resultJSONPath != "" && blueLabel == redLabel {
		fatal(fmt.Errorf("蓝红参赛身份相同（%s），无法输出计分结果；请用 --blue-name/--red-name 区分", blueLabel))
	}
	if *botBlue == "" && *blueLevel != "medium" && *blueLevel != "strong" {
		fatal(fmt.Errorf("--blue-level 只能是 medium 或 strong（收到 %q）", *blueLevel))
	}
	if *botRed == "" && *redLevel != "medium" && *redLevel != "strong" {
		fatal(fmt.Errorf("--red-level 只能是 medium 或 strong（收到 %q）", *redLevel))
	}

	blueOrbatDoc, err := loadOrbatFlag(*orbatBluePath)
	if err != nil {
		fatal(fmt.Errorf("读取蓝方 ORBAT 失败：%w", err))
	}
	redOrbatDoc, err := loadOrbatFlag(*orbatRedPath)
	if err != nil {
		fatal(fmt.Errorf("读取红方 ORBAT 失败：%w", err))
	}
	blueDep, redDep, err := loadDeploymentFlags(*mapID, *deploymentBoth, *deploymentBluePath, *deploymentRedPath)
	if err != nil {
		fatal(err)
	}

	sc, err := sim.CreateScenario(sim.ScenarioConfig{
		MapID:          *mapID,
		MapDir:         *mapDir,
		BlueCountry:    up(*blue),
		RedCountry:     up(*red),
		Seed:           uint32(*seed),
		BlueOrbat:      blueOrbatDoc,
		RedOrbat:       redOrbatDoc,
		BlueDeployment: blueDep,
		RedDeployment:  redDep,
	})
	if err != nil {
		fatal(err)
	}

	policy := judge.DefaultPolicy()
	policy.TurnTimeout = *turnTimeout
	policy.MaxLineBytes = *maxLineBytes
	policy.MaxViolations = *maxViolations
	policy.Rerun = !*noRerun

	displayTurns := *turns
	if displayTurns <= 0 {
		displayTurns = sim.Schedule.Stages * sim.Schedule.TurnsPerStage
	}
	rerunLabel := "开启"
	if !policy.Rerun {
		rerunLabel = "关闭"
	}
	fmt.Printf("地图 %s（%s） · 蓝 %s[%s] vs 红 %s[%s] · 种子 %d · 最多 %d 回合\n",
		sc.Config.MapID, sc.Map.Name, blueLabel, sc.Config.BlueCountry,
		redLabel, sc.Config.RedCountry, sc.Config.Seed, displayTurns)
	fmt.Printf("裁判策略 单回合限时 %s · 违规上限 %d · 行长上限 %d 字节 · 确定性复核 %s\n\n",
		policy.TurnTimeout, policy.MaxViolations, policy.MaxLineBytes, rerunLabel)

	makeFactory := func(side, exe, level, name string) func() (sim.Commander, error) {
		if exe != "" {
			return func() (sim.Commander, error) {
				abs, err := filepath.Abs(exe)
				if err != nil {
					return nil, err
				}
				return judge.StartProcess(judge.ProcessOptions{
					Name: name, Command: abs, Policy: policy,
				})
			}
		}
		return func() (sim.Commander, error) {
			b, err := bots.NewBenchmark(side, level)
			if err != nil {
				return nil, err
			}
			return judge.NewInProcNamedWithPolicy(b, name, policy), nil
		}
	}

	rep, first, err := judge.Run(judge.Config{
		Scenario: sc.Config,
		NewScenario: func() (*sim.Scenario, error) {
			return sim.CreateScenario(sc.Config)
		},
		Blue:     makeFactory(protocol.SideBlue, *botBlue, *blueLevel, blueLabel),
		Red:      makeFactory(protocol.SideRed, *botRed, *redLevel, redLabel),
		BlueName: blueLabel,
		RedName:  redLabel,
		MaxTurns: *turns,
		Policy:   policy,
		OnTurn:   func(s sim.TurnSummary) { fmt.Println(turnLine(s)) },
	})
	if err != nil {
		fatal(err)
	}
	if *recordPath != "" {
		if err := replay.SaveFile(*recordPath, first); err != nil {
			fatal(fmt.Errorf("保存回放失败：%w", err))
		}
	}
	if *reportPath != "" {
		if err := saveJudgeReport(*reportPath, rep); err != nil {
			fatal(fmt.Errorf("保存裁判报告失败：%w", err))
		}
	}
	if *resultJSONPath != "" {
		if rep.Final.Winner != protocol.SideBlue && rep.Final.Winner != protocol.SideRed && rep.Final.Winner != "draw" {
			printJudgeSummary(rep)
			fmt.Fprintf(os.Stderr, "裁定 %s（胜者 %s）不产出计分结果 JSON；理由：%s\n", rep.Final.Verdict, rep.Final.Winner, rep.Final.Reason)
			os.Exit(4)
		}
		mr := rating.MatchRecord{
			Version: 1, MapID: first.Scenario.MapID, MapName: first.Scenario.MapName, Seed: first.Scenario.Seed,
			Blue: blueLabel, Red: redLabel, Winner: rep.Final.Winner, Verdict: rep.Final.Verdict,
			GradeCode: rep.Engine.GradeCode, GradeLabel: rep.Engine.GradeLabel,
			Remaining: rating.FloatPair{Blue: rep.Engine.Remaining.Blue, Red: rep.Engine.Remaining.Red},
			Totals:    rating.FloatPair{Blue: rep.Engine.Totals.Blue, Red: rep.Engine.Totals.Red},
			Turns:     rep.Engine.Turns, Finished: rep.Engine.Finished, Replay: *recordPath,
		}
		if err := rating.SaveMatchRecord(*resultJSONPath, mr); err != nil {
			fatal(fmt.Errorf("保存结果 JSON 失败：%w", err))
		}
	}

	printJudgeSummary(rep)
	if *recordPath != "" {
		fmt.Printf("首跑回放已写入 %s\n", *recordPath)
	}
	if *reportPath != "" {
		fmt.Printf("裁判报告已写入 %s\n", *reportPath)
	}
	if *resultJSONPath != "" {
		fmt.Printf("结果 JSON 已写入 %s（按最终裁定）\n", *resultJSONPath)
	}
}

func printJudgeSummary(rep *judge.Report) {
	fmt.Println()
	fmt.Println("== 裁判报告 ==")
	if rep.ReplayVerify != nil {
		if rep.ReplayVerify.OK {
			fmt.Printf("第一跑回放复核：通过（%d 帧逐帧一致）\n", rep.ReplayVerify.CheckedFrames)
		} else {
			fmt.Printf("第一跑回放复核：未通过（mismatch_frame=%d）：%s\n",
				rep.ReplayVerify.MismatchFrame, rep.ReplayVerify.Reason)
		}
	}
	if rep.Rerun != nil {
		switch {
		case !rep.Rerun.Checked:
			fmt.Printf("确定性复核：未启用（%s）\n", rep.Rerun.Reason)
		case rep.Rerun.EngineIssue:
			fmt.Printf("确定性复核：引擎/复核异常（%s）\n", rep.Rerun.Reason)
		case rep.Rerun.Identical:
			fmt.Println("确定性复核：两次逐帧一致")
		default:
			fmt.Printf("确定性复核：不一致 · 首差异帧 %d · 归责 %s（%s）\n",
				rep.Rerun.FirstMismatchTurn, rep.Rerun.Attribution, rep.Rerun.Reason)
		}
	}
	if len(rep.Penalties) == 0 {
		fmt.Println("判罚：无")
	} else {
		fmt.Printf("判罚：%d 条\n", len(rep.Penalties))
		for _, p := range rep.Penalties {
			detail := p.Detail
			if detail == "" {
				detail = p.Code
			}
			fmt.Printf("  - %s 方 · 第 %d 跑 · %s · %s\n", sideLabel(p.Side), p.Run, p.Code, detail)
		}
	}
	fmt.Printf("最终裁定：%s · 胜者 %s · 来源 %s\n", rep.Final.Verdict, sideLabel(rep.Final.Winner), rep.Final.Source)
	if rep.Final.Reason != "" {
		fmt.Printf("裁定理由：%s\n", rep.Final.Reason)
	}
	printJudgeSideStats("蓝", rep.Blue)
	printJudgeSideStats("红", rep.Red)
}

func printJudgeSideStats(side string, st judge.SideStats) {
	fmt.Printf("%s %s：回合 %d · 响应 %d · 超时 %d · 违规 %d（非法命令 %d） · 用时 合计 %.1fms / 最大 %.1fms / 平均 %.1fms",
		side, st.Name, st.Turns, st.Responses, st.Timeouts, st.Violations, st.InvalidOrders,
		st.TotalMS, st.MaxMS, st.AvgMS)
	if st.Forfeited {
		detail := st.ForfeitDetail
		if detail == "" {
			detail = st.ExitDetail
		}
		fmt.Printf(" · 判负 %s（%s）", st.ForfeitCode, detail)
	} else if st.Crashed {
		fmt.Printf(" · 崩溃 %s", st.ExitDetail)
	}
	fmt.Println()
	if len(st.ViolationLog) == 0 {
		return
	}
	start := 0
	if len(st.ViolationLog) > 3 {
		start = len(st.ViolationLog) - 3
	}
	for _, v := range st.ViolationLog[start:] {
		fmt.Printf("    违规 回合%d %s：%s\n", v.Turn, v.Kind, v.Detail)
	}
	if start > 0 {
		fmt.Printf("    …共 %d 条，详见裁判报告 JSON\n", len(st.ViolationLog))
	}
}

func saveJudgeReport(path string, rep *judge.Report) error {
	buf, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	buf = append(buf, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".judge-report-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(buf); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
