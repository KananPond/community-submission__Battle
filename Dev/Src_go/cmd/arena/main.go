// Command arena 是赛事的命令行入口。
//
// 用法：
//
//	arena run     打一局（默认 c01，CN vs RU，12 回合）
//	arena check   自检：装备目录 + 地图 + 协议往返 + 跑三回合
//	arena list    列出可用地图
//	arena data    打印装备目录规模
//
// 目前只接进程内参考 bot；子进程 bot 见 --bot-blue/--bot-red（传可执行文件路径）。
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"firefight/internal/bots"
	"firefight/internal/data"
	"firefight/internal/protocol"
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
	case "check":
		cmdCheck()
	case "list":
		cmdList()
	case "data":
		cmdData()
	case "build", "plan", "rate":
		fmt.Fprintf(os.Stderr, "%s 还没接（当前阶段只做 M2 模拟核心）\n", os.Args[1])
		os.Exit(1)
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `用法: arena <run|check|list|data> [选项]

  run     打一局
          --map <id>        地图 id（默认 c01-burghaun）
          --blue <CN|US|RU> 蓝方来源国（默认 CN）
          --red  <CN|US|RU> 红方来源国（默认 RU）
          --seed <n>        随机种子（默认 20261204）
          --turns <n>       最多打几回合（默认 12）
          --verbose         逐条打印交火事件
          --bot-blue <exe>  蓝方用子进程 bot
          --bot-red  <exe>  红方用子进程 bot
  check   自检
  list    列出地图
  data    打印装备目录规模`)
}

func cmdRun(args []string) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	mapID := fs.String("map", "c01-burghaun", "地图 id")
	blue := fs.String("blue", "CN", "蓝方来源国")
	red := fs.String("red", "RU", "红方来源国")
	seed := fs.Uint("seed", 20261204, "随机种子")
	turns := fs.Int("turns", 12, "最多回合数")
	verbose := fs.Bool("verbose", false, "逐条打印事件")
	botBlue := fs.String("bot-blue", "", "蓝方子进程 bot 可执行文件")
	botRed := fs.String("bot-red", "", "红方子进程 bot 可执行文件")
	_ = fs.Parse(args)

	sc, err := sim.CreateScenario(sim.ScenarioConfig{
		MapID:       *mapID,
		BlueCountry: up(*blue),
		RedCountry:  up(*red),
		Seed:        uint32(*seed),
	})
	if err != nil {
		fatal(err)
	}
	e := sc.Engine

	fmt.Printf("地图 %s（%s） · %s vs %s · 种子 %d\n",
		sc.Config.MapID, e.Map.Name, sc.Config.BlueCountry, sc.Config.RedCountry, *seed)
	fmt.Printf("编成 蓝 %d / 红 %d 个单位\n\n", countSide(e, protocol.SideBlue), countSide(e, protocol.SideRed))

	blueCmd, err := makeCommander(protocol.SideBlue, *botBlue)
	if err != nil {
		fatal(err)
	}
	redCmd, err := makeCommander(protocol.SideRed, *botRed)
	if err != nil {
		fatal(err)
	}
	defer func() { _ = blueCmd.Close() }()
	defer func() { _ = redCmd.Close() }()

	start := time.Now()
	var onEvent func(sim.Event)
	if *verbose {
		onEvent = func(ev sim.Event) {
			switch ev["type"] {
			case "shot", "kill", "rout", "split", "impact", "objective", "friendly-fire":
				fmt.Printf("      %s\n", formatEvent(ev))
			}
		}
	}

	res, err := sim.RunMatch(sim.MatchInput{
		Engine:   e,
		Blue:     blueCmd,
		Red:      redCmd,
		MaxTurns: *turns,
		OnTurn:   func(s sim.TurnSummary) { fmt.Println(sim.FormatTurn(s)) },
		OnEvent:  onEvent,
	})
	if err != nil {
		fatal(err)
	}
	elapsed := time.Since(start)

	fmt.Println()
	for _, s := range res.Stages {
		fmt.Printf("阶段 %d（权重 ×%d）  目标点 蓝%d/红%d  ·  毁伤当量 蓝%.2f/红%.2f\n",
			s.Stage, s.Weight, s.Objectives.Blue, s.Objectives.Red, s.Killed.Blue, s.Killed.Red)
		for _, g := range s.Goals {
			side := "蓝"
			if g.Side == protocol.SideRed {
				side = "红"
			}
			fmt.Printf("  %s  %s\n", side, g.Name)
		}
		fmt.Printf("  小计  蓝 %d  :  红 %d\n", s.Total.Blue, s.Total.Red)
	}
	fmt.Println()
	fmt.Printf("累计  蓝 %d  :  红 %d\n", res.Totals.Blue, res.Totals.Red)
	fmt.Printf("剩余战力  蓝 %.2f  :  红 %.2f\n", res.Remaining.Blue, res.Remaining.Red)
	suffix := ""
	if res.Finished {
		suffix = "（提前结束）"
	}
	fmt.Printf("回合 %d · 用时 %s · 胜者 %s%s\n", res.Turns, elapsed.Round(time.Millisecond), res.Winner, suffix)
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
	sample := &protocol.State{
		Version: protocol.ProtocolVersion, Turn: 1, Phase: protocol.PhasePlanning,
		Side: protocol.SideBlue, Units: []protocol.UnitView{}, VisibleEnemies: []protocol.EnemyView{},
		Terrain:    protocol.TerrainView{Grid: [2]int{30, 30}, Cells: []protocol.TerrainCell{}},
		Objectives: []protocol.ObjectiveView{}, FFWarnings: []protocol.FFWarning{},
		Rejections: []protocol.Rejection{},
	}
	if r := protocol.ValidateState(sample, protocol.DefaultGrid); !r.OK {
		fmt.Printf("  FAIL 空 State 校验不通过：%v\n", r.Errors)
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
	if back.Turn != sample.Turn || back.Side != sample.Side {
		fmt.Println("  FAIL State 往返不一致")
		bad++
	}
	fmt.Printf("  ok  State 往返 %d 字节\n", len(line))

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

func makeCommander(side, exe string) (sim.Commander, error) {
	if exe == "" {
		return bots.NewSimple(side), nil
	}
	abs, err := filepath.Abs(exe)
	if err != nil {
		return nil, err
	}
	return bots.NewProcess(bots.ProcessOptions{
		Name: side + "-bot", Command: abs, Timeout: 8 * time.Second,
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
		return fmt.Sprintf("间瞄落点 %v（%v，%v 发）", ev["impact"], ev["unit"], ev["rounds"])
	case "objective":
		return fmt.Sprintf("目标点 %v %v → %v", ev["id"], ev["from"], ev["to"])
	case "friendly-fire":
		return fmt.Sprintf("友伤 %v（%v）", ev["unit"], ev["cause"])
	}
	return fmt.Sprint(ev["type"])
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
