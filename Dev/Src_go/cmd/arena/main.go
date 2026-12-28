// Command arena 是赛事的命令行入口。
//
// 用法：
//
//	arena run     打一局（默认 c01，CN vs RU，12 回合）
//	arena judge   完整裁判：判罚 + 确定性复核 + 用时统计
//	arena check   自检：装备目录 + 地图 + 协议往返 + 跑三回合
//	arena list    列出可用地图
//	arena data    打印装备目录规模
//	arena replay  读取回放、确定性复核并生成单文件 HTML viewer
//	arena rate    从一组对局结果计算 Glicko-2 天梯图
//
// 目前只接进程内参考 bot；子进程 bot 见 --bot-blue/--bot-red（传可执行文件路径）。
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"firefight/internal/bots"
	"firefight/internal/data"
	"firefight/internal/orbat"
	"firefight/internal/protocol"
	"firefight/internal/rating"
	"firefight/internal/replay"
	"firefight/internal/sim"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "run":
		cmdRun(os.Args[2:])
	case "judge":
		cmdJudge(os.Args[2:])
	case "preflight":
		cmdPreflight(os.Args[2:])
	case "check":
		cmdCheck()
	case "list":
		cmdList()
	case "data":
		cmdData()
	case "replay":
		cmdReplay(os.Args[2:])
	case "rate":
		cmdRate(os.Args[2:])
	case "scenario":
		cmdScenario(os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `用法: arena <run|judge|preflight|replay|rate|check|list|data> [选项]

  run     打一局
          --map <id>        地图 id（默认 c01-burghaun）
          --map-dir <dir>   自定义地图目录（缺省用内置 Maps）
          --blue <CN|US|RU> 蓝方来源国（默认 CN）
          --red  <CN|US|RU> 红方来源国（默认 RU）
          --seed <n>        随机种子（默认 20261204）
          --turns <n>       最多打几回合（默认 12）
          --verbose         逐条打印交火事件
          --bot-blue <exe>  蓝方用子进程 bot
          --bot-red  <exe>  红方用子进程 bot
          --blue-name <id>  蓝方参赛身份标签（用于结果 JSON / 回放元数据）
          --red-name <id>   红方参赛身份标签
          --orbat-blue <json> 蓝方自定义 orbat.json（未给则用 --blue 国家编成）
          --orbat-red  <json> 红方自定义 orbat.json（未给则用 --red 国家编成）
          --blue-level <档>  内置蓝方基准档位 medium|strong（默认 medium）
          --red-level  <档>  内置红方基准档位 medium|strong（默认 medium）
          --record <json>   录制自包含回放 JSON（快照 + 事件 + 双方实际 Orders）
          --result-json <json> 输出本局机器可读结果（供 arena rate）
          --deployment <json> 赛前部署文件（双方合并形，或 maps 字典按本图取）
          --deployment-blue <json> / --deployment-red <json> 指定单方 deployment.json
  judge   完整裁判流程（超时/崩溃/违规判罚 + 确定性复核 + 用时统计）
          --map <id> / --map-dir <dir> / --seed <n> / --turns <n>（0 用完整赛程 60 回合）
          --blue/--red、--bot-blue/--bot-red、--blue-level/--red-level、
          --blue-name/--red-name、--orbat-blue/--orbat-red、
          --deployment/--deployment-blue/--deployment-red（含义同 run）
          --turn-timeout <时长>    单回合限时（默认 8s，暂定 TBD 口径）
          --max-violations <n>     累计违规上限（默认 10，超过才判负）
          --max-line-bytes <n>     单行 JSON 上限（默认 1 MiB，协议规定）
          --no-rerun               关闭同种子重跑确定性复核（正式赛应开启）
          --report <json>          输出机器可读裁判报告
          --record <json>          保存第一跑自包含回放
          --result-json <json>     输出最终裁定对应的结果 JSON（非 void 对局，供天梯/裁判台使用）
  preflight  交卷准入预检（蓝/红双侧实跑 + 重跑一致性 + 编制/部署校验）
          --bot <exe> [--orbat f] [--deployment f] [--map-pool id1,id2]
          --probe-turns <n>（默认 4） --turn-timeout <时长>（默认 2s） --out <json>
          退出码：0 准入通过 / 3 选手准入不合格 / 2 参数或引擎故障
  scenario  查看地图推演想定（剧本类型、初始区域多边形、目标点、胜负规则）与单位 ID 列表；
            也可加 --deployment/--deployment-blue/--deployment-red 校验 deployment.json 是否合法
  replay  回放与可视化（不做视频导出）
          --in <json>       回放 JSON 路径（必填）
          --html <html>     输出单文件 HTML viewer（默认同名 .html）
          --verify          用记录的 Orders 确定性重算并逐帧复核
          --no-html         只做加载/复核，不生成 HTML
  rate    Glicko-2 评分与天梯图（R-7.7 / R-1.5）
          --in <路径>       结果 JSON/JSONL/目录/回放，可重复；也可放位置参数
          --out-dir <目录>  输出目录（默认 ladder-out）
          --state <json>    上一轮 ratings.json（多 rating period 续算）
          --unit <对象>     series（小系列，默认）| match（单局）
          --period <周期>   batch（整批统一，默认）| sequential（逐条）
          --tiers <模式>    quantile（默认）| off
          --tier-cuts <列表> S/A/B 结束累计分位（默认 0.1,0.3,0.6）
          --strict-complete 小系列不是 2 局时报错
          --tau <n>         Glicko-2 系统常数（默认 0.5）
  check   自检
  list    列出地图
  data    打印装备目录规模`)
}

func cmdRun(args []string) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	mapID := fs.String("map", "c01-burghaun", "地图 id")
	mapDir := fs.String("map-dir", "", "自定义地图目录（缺省用内置 Maps）")
	blue := fs.String("blue", "CN", "蓝方来源国")
	red := fs.String("red", "RU", "红方来源国")
	seed := fs.Uint("seed", 20261204, "随机种子")
	turns := fs.Int("turns", 12, "最多回合数")
	verbose := fs.Bool("verbose", false, "逐条打印事件")
	botBlue := fs.String("bot-blue", "", "蓝方子进程 bot 可执行文件")
	botRed := fs.String("bot-red", "", "红方子进程 bot 可执行文件")
	orbatBluePath := fs.String("orbat-blue", "", "蓝方自定义 orbat.json 路径")
	orbatRedPath := fs.String("orbat-red", "", "红方自定义 orbat.json 路径")
	blueLevel := fs.String("blue-level", "medium", "内置蓝方基准档位 medium|strong")
	redLevel := fs.String("red-level", "medium", "内置红方基准档位 medium|strong")
	recordPath := fs.String("record", "", "录制自包含回放 JSON 到指定路径")
	resultJSONPath := fs.String("result-json", "", "输出本局机器可读结果 JSON（供 arena rate 使用）")
	blueName := fs.String("blue-name", "", "蓝方参赛身份标签（默认：子进程文件名或 档位-国家）")
	redName := fs.String("red-name", "", "红方参赛身份标签")
	deploymentBoth := fs.String("deployment", "", "赛前部署 JSON（双方合并形或 maps 字典）")
	deploymentBluePath := fs.String("deployment-blue", "", "蓝方 deployment.json 路径")
	deploymentRedPath := fs.String("deployment-red", "", "红方 deployment.json 路径")
	_ = fs.Parse(args)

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
	e := sc.Engine

	fmt.Printf("地图 %s（%s） · %s vs %s · 种子 %d\n",
		sc.Config.MapID, e.Map.Name, sc.Config.BlueCountry, sc.Config.RedCountry, *seed)
	fmt.Printf("编成 蓝 %d / 红 %d 个单位\n", countSide(e, protocol.SideBlue), countSide(e, protocol.SideRed))
	for _, side := range []string{protocol.SideBlue, protocol.SideRed} {
		if s, ok := sc.OrbatSummary[side]; ok {
			fmt.Printf("ORBAT %s  %s\n", sideLabel(side), s.FormatSummary())
		}
	}
	fmt.Println()

	blueLabel := participantLabel(*blueName, *botBlue, *blueLevel, up(*blue))
	redLabel := participantLabel(*redName, *botRed, *redLevel, up(*red))
	if *resultJSONPath != "" && blueLabel == redLabel {
		fatal(fmt.Errorf("蓝红参赛身份相同（%s），无法进入天梯；请用 --blue-name/--red-name 区分", blueLabel))
	}
	blueRaw, err := makeCommander(protocol.SideBlue, *botBlue, *blueLevel, blueLabel)
	if err != nil {
		fatal(err)
	}
	redRaw, err := makeCommander(protocol.SideRed, *botRed, *redLevel, redLabel)
	if err != nil {
		fatal(err)
	}
	blueCmd := namedCommander{Commander: blueRaw, name: blueLabel}
	redCmd := namedCommander{Commander: redRaw, name: redLabel}
	defer func() { _ = blueCmd.Close() }()
	defer func() { _ = redCmd.Close() }()

	start := time.Now()
	var onEvent func(sim.Event)
	if *verbose {
		onEvent = func(ev sim.Event) {
			t, _ := ev["type"].(string)
			if !printedEvents[t] {
				return
			}
			fmt.Printf("      %s\n", formatEvent(ev))
		}
	}

	matchIn := sim.MatchInput{
		Engine:   e,
		Blue:     blueCmd,
		Red:      redCmd,
		MaxTurns: *turns,
		OnTurn:   func(s sim.TurnSummary) { fmt.Println(turnLine(s)) },
		OnEvent:  onEvent,
	}
	var res *sim.MatchResult
	if *recordPath != "" {
		var rec *replay.File
		rec, res, err = replay.RunAndRecord(sc, matchIn)
		if err == nil {
			err = replay.SaveFile(*recordPath, rec)
		}
		if err == nil {
			fmt.Printf("回放已保存 %s（%d 回合快照 + 初始帧）\n", *recordPath, len(rec.Turns))
		}
	} else {
		res, err = sim.RunMatch(matchIn)
	}
	if err != nil {
		fatal(err)
	}
	if *resultJSONPath != "" {
		mr := rating.MatchRecord{
			Version: 1, MapID: sc.Map.ID, MapName: sc.Map.Name, Seed: sc.Config.Seed,
			Blue: blueLabel, Red: redLabel, Winner: res.Winner, Verdict: res.Verdict,
			GradeCode: res.Grade.Code, GradeLabel: res.Grade.Label,
			Remaining: rating.FloatPair{Blue: res.Remaining.Blue, Red: res.Remaining.Red},
			Totals:    rating.FloatPair{Blue: res.Totals.Blue, Red: res.Totals.Red},
			Turns:     res.Turns, Finished: res.Finished, Replay: *recordPath,
		}
		if err := rating.SaveMatchRecord(*resultJSONPath, mr); err != nil {
			fatal(err)
		}
		fmt.Printf("结果 JSON 已写入 %s（蓝参赛=%s 红参赛=%s）\n", *resultJSONPath, blueLabel, redLabel)
	}
	elapsed := time.Since(start)

	fmt.Println()
	for _, s := range res.Stages {
		fmt.Printf("阶段 %d（至第 %d 回合）  目标点 蓝%d/红%d/中立%d  ·  当期总分 蓝%.2f/红%.2f  ·  剩余战力 蓝%.2f/红%.2f\n",
			s.Stage, s.Turns, s.Objectives.Blue, s.Objectives.Red, s.Objectives.Neutral,
			s.Total.Blue, s.Total.Red, s.Remaining.Blue, s.Remaining.Red)
	}

	// 终局：判定码 + 判定名。V1–V5 / C1 / C2 成立即结束，Grade.Label 本身就是判定名，
	// 不再额外套 R-7.6 的分差等级。
	fmt.Println()
	fmt.Printf("判定 %s · %s\n", res.Verdict, res.Grade.Label)
	fmt.Printf("胜者 %s\n", sideLabel(res.Winner))
	fmt.Printf("总分  蓝 %.2f  :  红 %.2f\n", res.Totals.Blue, res.Totals.Red)
	fmt.Println("分项对账（计数 × 单价 = 得分）")
	printSideScore(res.Blue, "蓝")
	printSideScore(res.Red, "红")
	fmt.Printf("剩余战力  蓝 %.2f  :  红 %.2f\n", res.Remaining.Blue, res.Remaining.Red)
	suffix := ""
	if res.Finished {
		suffix = "（提前结束）"
	}
	fmt.Printf("回合 %d · 用时 %s%s\n", res.Turns, elapsed.Round(time.Millisecond), suffix)
}

// printSideScore 打印一方的分项对账（R-7.4）：五项各自的计数与得分，合计可复核。
func printSideScore(s *sim.SideScore, name string) {
	if s == nil {
		fmt.Printf("  %s  （无分项）\n", name)
		return
	}
	fmt.Printf("  %s  控点 %s = %.2f\n", name, counts(s.Objective), s.ObjectiveScore)
	fmt.Printf("      体系 %s = %.2f\n", counts(s.System), s.SystemScore)
	fmt.Printf("      保存 %s = %.2f\n", counts(s.Preserve), s.PreserveScore)
	fmt.Printf("      情报 %s = %.2f\n", counts(s.Intel), s.IntelScore)
	fmt.Printf("      减分 %s = %.2f\n", counts(s.Penalty), s.PenaltyScore)
	fmt.Printf("      合计 %.2f\n", s.Total)
}

func cmdCheck() {
	bad := 0

	fmt.Println("== 装备目录 ==")
	cat, err := data.Load()
	if err != nil {
		fatal(err)
	}
	if err := cat.Validate(); err != nil {
		fatal(err)
	}
	fmt.Printf("  ok  %s\n", cat.Summary())

	fmt.Println("== 地图 ==")
	dir := sim.DefaultMapsDir()
	maps, err := sim.ListMaps(dir)
	if err != nil {
		fatal(err)
	}
	missing := 0
	for _, m := range maps {
		mp, err := sim.LoadMap(dir, m.ID)
		if err != nil {
			fmt.Printf("  FAIL %s: %v\n", m.ID, err)
			missing++
			continue
		}
		if len(mp.Warnings) > 0 {
			fmt.Printf("  warn %s: %d 处地形代码异常\n", m.ID, len(mp.Warnings))
		}
	}
	fmt.Printf("  ok  %d 张地图解析通过，%d 张失败\n", len(maps)-missing, missing)
	if missing > 0 {
		bad++
	}

	fmt.Println("== 协议往返 ==")
	sample := sampleState()
	if r := protocol.ValidateState(sample, protocol.DefaultGrid); !r.OK {
		fmt.Printf("  FAIL 样例 State 校验不通过：%v\n", r.Errors)
		bad++
	}
	line, err := protocol.EncodeLine(sample)
	if err != nil {
		fatal(err)
	}
	back, err := protocol.DecodeState(line)
	if err != nil {
		fatal(err)
	}
	if back.Turn != sample.Turn || back.Side != sample.Side ||
		back.Terrain.Grid != sample.Terrain.Grid ||
		len(back.Terrain.Rows) != len(sample.Terrain.Rows) ||
		len(back.Terrain.RoadRows) != len(sample.Terrain.RoadRows) ||
		len(back.Units) != len(sample.Units) {
		fmt.Println("  FAIL State 往返不一致")
		bad++
	}
	if r := protocol.ValidateState(back, protocol.DefaultGrid); !r.OK {
		fmt.Printf("  FAIL 往返后校验不通过：%v\n", r.Errors)
		bad++
	}
	fmt.Printf("  ok  State 往返 %d 字节（协议 v%d · 地形 %d×%d 行字符串）\n",
		len(line), protocol.ProtocolVersion, sample.Terrain.Grid[0], sample.Terrain.Grid[1])

	fmt.Println("== 跑三回合 ==")
	sc, err := sim.CreateScenario(sim.ScenarioConfig{MapID: "c01-burghaun", Seed: 7})
	if err != nil {
		fatal(err)
	}
	if _, err := sim.RunMatch(sim.MatchInput{
		Engine:   sc.Engine,
		Blue:     bots.NewSimple(protocol.SideBlue),
		Red:      bots.NewSimple(protocol.SideRed),
		MaxTurns: 3,
	}); err != nil {
		fatal(err)
	}
	fmt.Println("  ok  三回合结算无异常")

	if bad > 0 {
		fmt.Printf("\n%d 项失败\n", bad)
		os.Exit(1)
	}
	fmt.Println("\n全部通过")
}

// sampleState 造一帧 v2 协议样例（R-9.1）：首帧全量地形（rows + road_rows 行字符串）、
// intel / 空中 / 雷达 / 目标点齐全，单位带 M3 字段。形状必须能过 ValidateState。
func sampleState() *protocol.State {
	cols, rows := protocol.DefaultGrid.Cols, protocol.DefaultGrid.Rows
	terrain := make([]string, rows)
	roads := make([]string, rows)
	for r := 0; r < rows; r++ {
		terrain[r] = strings.Repeat("O", cols)
		roads[r] = strings.Repeat("0", cols)
	}

	inNet := true
	facing := 90
	form := protocol.FormSquad
	strength := protocol.SquadFullStrength
	jamOn := true
	opOn := false
	launched := false
	refit := 0
	endurance := 3
	operator := "b-op1"
	stale := false
	lastSeen := 1
	expires := 4
	cooldown := 0
	acm := 55.0
	used := false
	enemyCount := 2
	enemyAcm := 55.0
	sorties := 0

	return &protocol.State{
		Version: protocol.ProtocolVersion,
		Turn:    1,
		Phase:   protocol.PhasePlanning,
		Side:    protocol.SideBlue,
		Units: []protocol.UnitView{
			{
				ID: "b-c1-a", Kind: "cn_rifle_squad", Pos: protocol.Pos{10, 20},
				Facing: &facing, Posture: protocol.PostureCombat,
				Suppression: 0, Cohesion: protocol.CohesionFormed, InNet: &inNet,
				Form: &form, Strength: &strength,
				Ammo: map[string]int{protocol.AmmoSmallArms: 120},
			},
			{
				ID: "b-jam", Kind: "cn_ew_jammer", Pos: protocol.Pos{12, 18},
				Suppression: 0, Cohesion: protocol.CohesionFormed, InNet: &inNet,
				EW: &protocol.EWView{Role: protocol.EWRoleJammer, On: &jamOn},
			},
			{
				ID: "b-op1", Kind: "cn_uav_operator_ch4", Pos: protocol.Pos{14, 18},
				Suppression: 0, Cohesion: protocol.CohesionFormed, InNet: &inNet,
				EW:               &protocol.EWView{Role: protocol.EWRoleUAVOperator, On: &opOn},
				LaunchedThisTurn: &launched, Refit: &refit,
			},
			{
				ID: "b-op1-u1", Kind: "cn_ch4", Pos: protocol.Pos{14, 19},
				Suppression: 0, InNet: &inNet,
				EnduranceLeft: &endurance, Operator: &operator,
			},
		},
		VisibleEnemies: []protocol.EnemyView{{
			ID: "r-c1-a", Class: protocol.EnemyClassInf, Pos: protocol.Pos{12, 22},
			Confidence: protocol.ConfidenceDetected, Stale: &stale, LastSeenTurn: &lastSeen,
		}},
		Terrain: protocol.TerrainView{
			Grid:        [2]int{cols, rows},
			Rows:        terrain,
			RoadRows:    roads,
			ChangedRows: map[string]string{},
		},
		Intel: []protocol.IntelView{{
			ID: "i-1", Level: protocol.IntelL1, ApproxPos: protocol.Pos{12, 21},
			ExpiresTurn: &expires, Source: protocol.IntelSourceEWDetect, TargetID: "r-c1-a",
		}},
		UavStock: map[string]int{"cn_ch4": 1},
		Air: &protocol.AirView{
			Fighters:     []protocol.FighterView{{ID: "blue-f1", Status: protocol.FighterReady, CooldownLeft: &cooldown}},
			ACM:          &acm,
			UsedThisTurn: &used,
		},
		EnemyAir: &protocol.EnemyAirView{Count: &enemyCount, ACM: &enemyAcm},
		Radars: []protocol.RadarView{{
			ID: "CBR-B1", Side: protocol.SideBlue, Status: protocol.RadarIntact, Sorties: &sorties,
		}},
		Objectives: []protocol.ObjectiveView{{
			ID: "o1", Pos: protocol.Pos{20, 20}, Kind: protocol.ObjectiveCore, Owner: protocol.OwnerNeutral,
		}},
		FFWarnings: []protocol.FFWarning{},
		Rejections: []protocol.Rejection{},
	}
}

func cmdReplay(args []string) {
	fs := flag.NewFlagSet("replay", flag.ExitOnError)
	inPath := fs.String("in", "", "回放 JSON 路径（必填）")
	htmlPath := fs.String("html", "", "输出单文件 HTML viewer 路径（默认同名 .html）")
	verify := fs.Bool("verify", false, "用记录的 Orders 做确定性重算复核")
	noHTML := fs.Bool("no-html", false, "只加载/复核，不生成 HTML")
	_ = fs.Parse(args)
	if *inPath == "" {
		fatal(fmt.Errorf("replay 需要 --in <回放.json>（用 -h 查看帮助）"))
	}

	f, err := replay.LoadFile(*inPath)
	if err != nil {
		fatal(err)
	}
	fmt.Printf("回放 %s：地图 %s · 蓝 %s / 红 %s · 种子 %d · %d 回合 / %d 帧\n",
		*inPath, f.Map.ID, f.Scenario.BlueCountry, f.Scenario.RedCountry, f.Scenario.Seed,
		f.Outcome.Turns, len(f.Turns)+1)

	if *verify {
		vr := replay.Verify(f)
		if !vr.OK {
			fatal(fmt.Errorf("确定性复核未通过（mismatch_frame=%d，已查 %d 帧）：%s", vr.MismatchFrame, vr.CheckedFrames, vr.Reason))
		}
		fmt.Printf("确定性复核通过：%d 帧（含初始帧）逐帧哈希一致，终局判定一致\n", vr.CheckedFrames)
	}

	if !*noHTML {
		out := *htmlPath
		if out == "" {
			out = defaultHTMLPath(*inPath)
		}
		if err := replay.SaveHTML(out, f); err != nil {
			fatal(err)
		}
		fmt.Printf("单文件查看器已生成：%s（可直接用浏览器离线打开）\n", out)
	}
}

func defaultHTMLPath(in string) string {
	if strings.EqualFold(filepath.Ext(in), ".json") {
		return strings.TrimSuffix(in, filepath.Ext(in)) + ".html"
	}
	return in + ".html"
}

func cmdList() {
	dir := sim.DefaultMapsDir()
	maps, err := sim.ListMaps(dir)
	if err != nil {
		fatal(err)
	}
	for _, m := range maps {
		fmt.Printf("%-22s %-28s %s\n", m.ID, m.Name, m.Region)
	}
}

func cmdData() {
	cat, err := data.Load()
	if err != nil {
		fatal(err)
	}
	fmt.Println(cat.Summary())
	fmt.Printf("权威来源：%s\n", cat.Source)
}

func loadOrbatFlag(path string) (any, error) {
	if path == "" {
		return nil, nil
	}
	return orbat.LoadDoc(path)
}

// namedCommander 在不改变 bot 行为的前提下覆盖 Name()（用于回放元数据的稳定参赛身份）。
type namedCommander struct {
	sim.Commander
	name string
}

func (n namedCommander) Name() string { return n.name }

func participantLabel(explicit, exe, level, country string) string {
	if strings.TrimSpace(explicit) != "" {
		return strings.TrimSpace(explicit)
	}
	if exe != "" {
		base := filepath.Base(exe)
		if ext := filepath.Ext(base); ext != "" {
			base = strings.TrimSuffix(base, ext)
		}
		if base != "" && base != "." {
			return base
		}
	}
	if level == "" || level == "simple" {
		level = "medium"
	}
	return level + "-" + strings.ToUpper(country)
}

func makeCommander(side, exe, level string, names ...string) (sim.Commander, error) {
	if exe == "" {
		if level == "simple" {
			level = "medium"
		}
		return bots.NewBenchmark(side, level)
	}
	abs, err := filepath.Abs(exe)
	if err != nil {
		return nil, err
	}
	name := participantLabel("", exe, level, side)
	if len(names) > 0 && strings.TrimSpace(names[0]) != "" {
		name = names[0]
	}
	return bots.NewProcess(bots.ProcessOptions{
		Name: name, Command: abs, Timeout: 8 * time.Second,
	})
}

func countSide(e *sim.Engine, side string) int {
	n := 0
	for _, u := range e.Units {
		if u.Side == side && !u.Destroyed {
			n++
		}
	}
	return n
}

// turnLine 在引擎的一行摘要后补上 v2 的回执统计（相位内拒单 / 入口拒单 / 整帧结构错）。
func turnLine(s sim.TurnSummary) string {
	line := sim.FormatTurn(s)
	if s.Rejects+s.Rejected+s.StructureErrors == 0 {
		return line
	}
	return line + fmt.Sprintf(" · 相位拒 %d · 入口拒 %d · 结构错 %d",
		s.Rejects, s.Rejected, s.StructureErrors)
}

// printedEvents 是 --verbose 会打印的事件类型：交火 / 态势 + M3 的空战·电战·情报·回执。
var printedEvents = map[string]bool{
	"shot": true, "kill": true, "rout": true, "split": true, "impact": true,
	"objective": true, "friendly-fire": true,
	"uav_launch": true, "uav_return": true, "uav_lost": true, "ew_toggle": true,
	"intel_created": true, "air_control": true, "radar_strike": true,
	"surveillance": true, "reject": true,
}

func formatEvent(ev sim.Event) string {
	switch ev["type"] {
	case "shot":
		return fmt.Sprintf("%v → %v %v %v格 命中=%v 穿透=%v [p=%v]",
			ev["shooter"], ev["target"], ev["ammo"], ev["range"], ev["hit"], ev["pen"], ev["p"])
	case "kill":
		return fmt.Sprintf("击毁 %v（当量 %v）", ev["unit"], ev["eq"])
	case "rout":
		return fmt.Sprintf("溃散 %v", ev["unit"])
	case "split":
		return fmt.Sprintf("解体 %v", ev["unit"])
	case "impact":
		return fmt.Sprintf("落点 %v（%v · %v · 瞄准 %v · 偏差 %v 格 · %v 发）",
			ev["impact"], ev["unit"], ev["kind"], ev["aim"], ev["deviation"], ev["rounds"])
	case "objective":
		return fmt.Sprintf("目标点 %v %v → %v", ev["id"], ev["from"], ev["to"])
	case "friendly-fire":
		return fmt.Sprintf("友伤 %v（%v）", ev["unit"], ev["cause"])
	case "uav_launch":
		return fmt.Sprintf("放飞 %v（操作组 %v · 型号 %v · %v · 续航 %v 回合）",
			ev["uav"], ev["unit"], ev["model"], ev["size"], ev["endurance"])
	case "uav_return":
		return fmt.Sprintf("无人机返航 %v（操作组 %v）", ev["unit"], ev["operator"])
	case "uav_lost":
		return fmt.Sprintf("无人机损失 %v（操作组 %v · 原因 %v）", ev["unit"], ev["operator"], ev["cause"])
	case "ew_toggle":
		return fmt.Sprintf("电战 %v（%v）→ 开机=%v", ev["unit"], ev["role"], ev["on"])
	case "intel_created":
		return fmt.Sprintf("情报 %v %v/%v → 目标 %v（概略 %v · 偏差 %v 格 · 方向 %v · 掷 %v）",
			ev["intel_id"], sideLabel(fmt.Sprint(ev["side"])), ev["level"], ev["target"],
			ev["approx_pos"], ev["deviation"], ev["dir"], intOr(ev["roll"]))
	case "air_control":
		if checked, _ := ev["checked"].(bool); !checked {
			return fmt.Sprintf("制空 %v 战机 %v：%v（免检定）",
				sideLabel(fmt.Sprint(ev["side"])), ev["fighter"], ev["result"])
		}
		return fmt.Sprintf("制空 %v 战机 %v：%v（D=%v）",
			sideLabel(fmt.Sprint(ev["side"])), ev["fighter"], ev["result"], intOr(ev["d"]))
	case "radar_strike":
		return fmt.Sprintf("雷达打击 %v → %v：架次 %v · 制空 %v · 摧毁 %v（掷 %v → %v）· 状态 %v · 保底 %v",
			sideLabel(fmt.Sprint(ev["side"])), ev["radar"], ev["sorties"], ev["control"],
			orDash(ev["destroy"]), orDash(ev["roll"]), orDash(ev["total"]),
			ev["status"], ev["guaranteed"])
	case "surveillance":
		return fmt.Sprintf("持续监视达成 %v", sideLabel(fmt.Sprint(ev["side"])))
	case "reject":
		return fmt.Sprintf("回执拒单 %v（命令 %v）：%v", ev["unit"], ev["order_id"], ev["reason"])
	}
	return fmt.Sprint(ev["type"])
}

// sideLabel 把阵营码渲染成中文。
func sideLabel(side string) string {
	switch side {
	case protocol.SideBlue:
		return "蓝"
	case protocol.SideRed:
		return "红"
	case "draw":
		return "平局"
	}
	return side
}

// counts 把「项 → 计数」渲染成按键排序的 "core×1 hub×2"，空表给 "无"。
func counts(m map[string]int) string {
	if len(m) == 0 {
		return "无"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s×%d", k, m[k]))
	}
	return strings.Join(parts, " ")
}

// intOr 渲染事件里的整数或整数指针（掷骰结果），缺失给 "—"。
func intOr(v any) string {
	switch x := v.(type) {
	case int:
		return fmt.Sprintf("%d", x)
	case *int:
		if x != nil {
			return fmt.Sprintf("%d", *x)
		}
	}
	return "—"
}

// orDash 把 nil 渲染成 "—"，其余按 %v。
func orDash(v any) string {
	if v == nil {
		return "—"
	}
	return fmt.Sprintf("%v", v)
}

func up(s string) string {
	out := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' {
			c -= 32
		}
		out[i] = c
	}
	return string(out)
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "错误：%v\n", err)
	os.Exit(1)
}
