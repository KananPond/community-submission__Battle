package main

import (
	"flag"
	"fmt"
	"path/filepath"
	"strings"

	"firefight/internal/rating"
)

// stringListFlag 支持重复 --in，也支持单个 --in 里用逗号分隔多个路径。
type stringListFlag []string

func (s *stringListFlag) String() string { return strings.Join(*s, ",") }
func (s *stringListFlag) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			*s = append(*s, part)
		}
	}
	return nil
}

type rateOptions struct {
	Inputs         []string
	OutDir         string
	StatePath      string
	Unit           string
	Period         string
	TiersMode      string
	TierCuts       string
	Rating         float64
	RD             float64
	Vol            float64
	Tau            float64
	MaxRD          float64
	StrictComplete bool
}

func runRate(o rateOptions) (*rating.Evaluation, error) {
	prior := map[string]rating.Player{}
	cfg := rating.DefaultConfig()
	if o.StatePath != "" {
		var err error
		prior, cfg, err = rating.LoadStateFile(o.StatePath)
		if err != nil {
			return nil, fmt.Errorf("读取 --state 失败：%w", err)
		}
	}
	// 非零 CLI 参数覆盖 state 配置；0 表示沿用 state/默认
	if o.Rating != 0 {
		cfg.DefaultRating = o.Rating
	}
	if o.RD != 0 {
		cfg.DefaultRD = o.RD
	}
	if o.Vol != 0 {
		cfg.DefaultVolatility = o.Vol
	}
	if o.Tau != 0 {
		cfg.Tau = o.Tau
	}
	if o.MaxRD != 0 {
		cfg.MaxRD = o.MaxRD
	}

	tiersEnabled := true
	switch o.TiersMode {
	case "", "quantile":
		tiersEnabled = true
	case "off":
		tiersEnabled = false
	default:
		return nil, fmt.Errorf("未知 --tiers %q（应为 quantile / off）", o.TiersMode)
	}
	cutsStr := o.TierCuts
	if cutsStr == "" {
		cutsStr = "0.1,0.3,0.6"
	}
	cuts, err := rating.ParseTierCuts(cutsStr)
	if err != nil {
		return nil, err
	}
	recs, err := rating.LoadMatchRecords(o.Inputs)
	if err != nil {
		return nil, err
	}
	opts := rating.DefaultLadderOptions()
	opts.Unit = o.Unit
	if opts.Unit == "" {
		opts.Unit = "series"
	}
	opts.Period = o.Period
	if opts.Period == "" {
		opts.Period = "batch"
	}
	opts.TiersEnabled = tiersEnabled
	opts.TierCuts = cuts
	opts.StrictComplete = o.StrictComplete

	ev, err := rating.Evaluate(recs, prior, opts, cfg)
	if err != nil {
		return nil, err
	}
	outDir := o.OutDir
	if outDir == "" {
		outDir = "ladder-out"
	}
	if err := rating.SaveEvaluation(outDir, ev); err != nil {
		return nil, fmt.Errorf("写天梯产物失败：%w", err)
	}
	return ev, nil
}

func cmdRate(args []string) {
	fs := flag.NewFlagSet("rate", flag.ContinueOnError)
	var ins stringListFlag
	fs.Var(&ins, "in", "结果 JSON/JSONL/目录/回放路径（可重复；也可写逗号分隔）")
	outDir := fs.String("out-dir", "ladder-out", "天梯产物输出目录")
	statePath := fs.String("state", "", "上一轮 ratings.json（用于多 rating period 续算）")
	unit := fs.String("unit", "series", "计分对象：series（R-1.5 小系列）| match（单局）")
	period := fs.String("period", "batch", "Glicko 更新周期：batch（一批统一）| sequential（逐条顺序）")
	tiers := fs.String("tiers", "quantile", "分档开关：quantile | off")
	tierCuts := fs.String("tier-cuts", "0.1,0.3,0.6", "S/A/B 档结束累计分位（10% / 20% / 30% / 40%）")
	strictComplete := fs.Bool("strict-complete", false, "小系列不是恰好 2 局时报错（默认警告并照常输出）")
	ratingVal := fs.Float64("rating", 0, "新参赛者的初始评分（默认 1500）")
	rdVal := fs.Float64("rd", 0, "新参赛者初始 RD（默认 350）")
	volVal := fs.Float64("vol", 0, "初始波动率 σ（默认 0.06）")
	tauVal := fs.Float64("tau", 0, "系统常数 τ（默认 0.5）")
	maxRDVal := fs.Float64("max-rd", 0, "RD 上限（默认 350）")
	_ = fs.Parse(args)
	// flag 遇到第一个位置参数会停止解析；位置参数请放在选项之后，或用 --in
	inputs := append([]string(nil), ins...)
	inputs = append(inputs, fs.Args()...)

	ev, err := runRate(rateOptions{
		Inputs: inputs, OutDir: *outDir, StatePath: *statePath,
		Unit: *unit, Period: *period, TiersMode: *tiers, TierCuts: *tierCuts,
		Rating: *ratingVal, RD: *rdVal, Vol: *volVal, Tau: *tauVal, MaxRD: *maxRDVal,
		StrictComplete: *strictComplete,
	})
	if err != nil {
		fatal(err)
	}
	for _, w := range ev.Report.Warnings {
		fmt.Printf("警告：%s\n", w)
	}
	unitCN := "小系列 series"
	if ev.Report.Unit == "match" {
		unitCN = "单局 match"
	}
	fmt.Printf("Glicko-2 天梯已生成：%d 名参赛者 · %d 个计分条目（%s）· %d 场原始单局\n",
		len(ev.Report.Players), ev.Report.Items, unitCN, ev.Report.Legs)
	limit := len(ev.Report.Players)
	if limit > 10 {
		limit = 10
	}
	for i := 0; i < limit; i++ {
		r := ev.Report.Players[i]
		tierText := ""
		if r.Tier != "" {
			tierText = " [" + r.Tier + "]"
		}
		fmt.Printf("  #%2d %-24s %8.2f ± %6.2f  CI[%8.2f, %8.2f]%s\n",
			r.Rank, r.Player, r.Rating, r.RD, r.CILow, r.CIHigh, tierText)
	}
	outPath := *outDir
	abs, _ := filepath.Abs(outPath)
	fmt.Printf("输出目录：%s\n  ratings.json（续算状态）\n  ladder.json（排序/RD/CI/分档/小系列）\n  ladder.svg（矢量天梯图）\n  index.html（交互天梯报告）\n", abs)
}
