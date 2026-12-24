package rating

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// LadderOptions 控制计分对象、更新批次、分档与完整性要求。
type LadderOptions struct {
	Unit           string    // series（默认）/ match
	Period         string    // batch（默认）/ sequential
	TiersEnabled   bool      // 默认 true
	TierCuts       []float64 // S / A / B 档结束累计分位，默认 {0.1,0.3,0.6}
	StrictComplete bool      // true 时小系列不足/超过 2 局直接报错；false 记入警告
}

// DefaultLadderOptions 返回本次用户确认的四项默认口径。
func DefaultLadderOptions() LadderOptions {
	return LadderOptions{
		Unit: "series", Period: "batch", TiersEnabled: true,
		TierCuts: []float64{0.1, 0.3, 0.6},
	}
}

// LadderRow 是天梯榜一行。置信区间口径为 rating ± 1.96*RD。
type LadderRow struct {
	Rank         int     `json:"rank"`
	Player       string  `json:"player"`
	Tier         string  `json:"tier"` // S/A/B/C；关闭分档时为空串
	Rating       float64 `json:"rating"`
	RatingBefore float64 `json:"rating_before"`
	RatingDelta  float64 `json:"rating_delta"`
	RD           float64 `json:"rd"`
	CI95Half     float64 `json:"ci95_half"`
	CILow        float64 `json:"ci_low"`
	CIHigh       float64 `json:"ci_high"`
	Volatility   float64 `json:"volatility"`
	Games        int     `json:"games"` // Glicko 计分条目数
	Legs         int     `json:"legs"`  // 原始单局场数
	Wins         int     `json:"wins"`
	Draws        int     `json:"draws"`
	Losses       int     `json:"losses"`
}

// LadderReport 是 ladder.json 的根结构。
type LadderReport struct {
	FormatVersion int            `json:"format_version"`
	System        string         `json:"system"`
	Rules         string         `json:"rules"`
	Unit          string         `json:"unit"`
	Period        string         `json:"period"`
	TiersEnabled  bool           `json:"tiers_enabled"`
	TierCuts      []float64      `json:"tier_cuts,omitempty"`
	Items         int            `json:"items"` // 计分条目总数（小系列数或单局数）
	Legs          int            `json:"legs"`  // 原始单局场数
	Config        Config         `json:"config"`
	Players       []LadderRow    `json:"players"`
	Series        []SeriesResult `json:"series"`
	Warnings      []string       `json:"warnings,omitempty"`
}

// Evaluation 是一批评定后的完整产物：可持久化 State、报告和玩家映射。
type Evaluation struct {
	Config  Config
	Options LadderOptions
	State   StateFile
	Report  LadderReport
}

// Evaluate 从一组单局结果和可选的上一轮玩家状态计算新一轮 Glicko-2 天梯。
func Evaluate(records []MatchRecord, prior map[string]Player, opts LadderOptions, cfg Config) (*Evaluation, error) {
	cfg, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}
	if opts.Unit == "" {
		opts.Unit = "series"
	}
	if opts.Period == "" {
		opts.Period = "batch"
	}
	if opts.Unit != "series" && opts.Unit != "match" {
		return nil, fmt.Errorf("未知 --unit %q（应为 series / match）", opts.Unit)
	}
	if opts.Period != "batch" && opts.Period != "sequential" {
		return nil, fmt.Errorf("未知 --period %q（应为 batch / sequential）", opts.Period)
	}
	if len(opts.TierCuts) == 0 {
		opts.TierCuts = []float64{0.1, 0.3, 0.6}
	}
	if err := validateTierCuts(opts.TierCuts); err != nil {
		return nil, err
	}

	series, err := BuildSeries(records) // 即使 match 模式也计算小系列供报告对照
	if err != nil {
		return nil, err
	}
	warnings := []string{}
	for _, s := range series {
		if !s.Complete {
			msg := fmt.Sprintf("地图 %s 的 %s vs %s 组内为 %d 局（非标准 R-1.5 两局；Complete=false）", s.MapID, s.A, s.B, s.Legs)
			if opts.StrictComplete {
				return nil, fmt.Errorf("%s", msg)
			}
			warnings = append(warnings, msg)
		}
	}

	games := make([]Game, 0, len(records))
	if opts.Unit == "series" {
		for _, s := range series {
			games = append(games, Game{PlayerA: s.A, PlayerB: s.B, ScoreA: s.ScoreA, Legs: s.Legs})
		}
	} else {
		// match 顺序保留输入顺序，供 --period sequential 按用户给定的先后迭代
		for _, rec := range records {
			games = append(games, Game{PlayerA: rec.Blue, PlayerB: rec.Red, ScoreA: matchScoreA(rec), Legs: 1})
		}
	}
	if len(games) == 0 {
		return nil, fmt.Errorf("输入中没有可评分的对局结果")
	}

	// before 快照补齐新参赛者的初始分，便于计算本轮 Δrating；不修改调用方 prior map
	before := make(map[string]Player, len(prior)+len(games)*2)
	for id, p := range prior {
		if p.ID == "" {
			p.ID = id
		}
		before[id] = p
	}
	for _, gme := range games {
		for _, id := range []string{gme.PlayerA, gme.PlayerB} {
			if _, ok := before[id]; !ok {
				np, _ := NewPlayer(id, cfg)
				before[id] = np
			}
		}
	}

	var after map[string]Player
	if opts.Period == "batch" {
		after, err = UpdatePeriod(before, games, cfg)
	} else {
		after, err = UpdateSequential(before, games, cfg)
	}
	if err != nil {
		return nil, err
	}

	report, err := buildReport(after, before, series, games, opts, cfg, warnings)
	if err != nil {
		return nil, err
	}
	return &Evaluation{
		Config: cfg, Options: opts,
		State:  StateFile{FormatVersion: 1, Config: cfg, Unit: opts.Unit, Players: ClonePlayers(after)},
		Report: report,
	}, nil
}

func validateTierCuts(cuts []float64) error {
	if len(cuts) != 3 {
		return fmt.Errorf("--tier-cuts 需要 3 个累计分位（S/A/B 的结束分位，如 0.1,0.3,0.6），收到 %d 个", len(cuts))
	}
	prev := 0.0
	for i, c := range cuts {
		if !isFinite(c) || c <= 0 || c > 1 || (i > 0 && c < prev) {
			return fmt.Errorf("非法 tier-cuts：必须递增且落在 (0,1]，收到 %v", cuts)
		}
		prev = c
	}
	return nil
}

func buildReport(after, before map[string]Player, series []SeriesResult, games []Game, opts LadderOptions, cfg Config, warnings []string) (LadderReport, error) {
	ids := make([]string, 0, len(after))
	for id := range after {
		ids = append(ids, id)
	}
	// 先按评分降序、RD 升序、ID 升序稳定排序
	rows := make([]LadderRow, 0, len(ids))
	for _, id := range ids {
		p := after[id]
		b, ok := before[id]
		if !ok {
			b = p
		}
		half := 1.96 * p.RD
		rows = append(rows, LadderRow{
			Player: id, Rating: p.Rating, RatingBefore: b.Rating, RatingDelta: p.Rating - b.Rating,
			RD: p.RD, CI95Half: half, CILow: p.Rating - half, CIHigh: p.Rating + half,
			Volatility: p.Volatility, Games: p.Games, Legs: p.Legs,
			Wins: p.Wins, Draws: p.Draws, Losses: p.Losses,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Rating != rows[j].Rating {
			return rows[i].Rating > rows[j].Rating
		}
		if rows[i].RD != rows[j].RD {
			return rows[i].RD < rows[j].RD
		}
		return rows[i].Player < rows[j].Player
	})

	endS, endA, endB := 0, 0, 0
	if opts.TiersEnabled {
		n := float64(len(rows))
		endS = int(math.Ceil(opts.TierCuts[0] * n))
		endA = int(math.Ceil(opts.TierCuts[1] * n))
		endB = int(math.Ceil(opts.TierCuts[2] * n))
		if endS < 0 {
			endS = 0
		}
		if endA < endS {
			endA = endS
		}
		if endB < endA {
			endB = endA
		}
		if endS > len(rows) {
			endS = len(rows)
		}
		if endA > len(rows) {
			endA = len(rows)
		}
		if endB > len(rows) {
			endB = len(rows)
		}
	}
	for i := range rows {
		rows[i].Rank = i + 1
		if !opts.TiersEnabled {
			rows[i].Tier = ""
		} else {
			switch {
			case i < endS:
				rows[i].Tier = "S"
			case i < endA:
				rows[i].Tier = "A"
			case i < endB:
				rows[i].Tier = "B"
			default:
				rows[i].Tier = "C"
			}
		}
		rows[i].Rating = round4(rows[i].Rating)
		rows[i].RatingBefore = round4(rows[i].RatingBefore)
		rows[i].RatingDelta = round4(rows[i].RatingDelta)
		rows[i].RD = round4(rows[i].RD)
		rows[i].CI95Half = round4(rows[i].CI95Half)
		rows[i].CILow = round4(rows[i].CILow)
		rows[i].CIHigh = round4(rows[i].CIHigh)
		rows[i].Volatility = math.Round(rows[i].Volatility*1e8) / 1e8
	}

	legsTotal := 0
	if opts.Unit == "series" {
		for _, s := range series {
			legsTotal += s.Legs
		}
	} else {
		legsTotal = len(games)
	}
	if warnings == nil {
		warnings = []string{}
	}
	if series == nil {
		series = []SeriesResult{}
	}
	return LadderReport{
		FormatVersion: 1, System: "Glicko-2", Rules: "R-7.7 / R-1.5",
		Unit: opts.Unit, Period: opts.Period, TiersEnabled: opts.TiersEnabled,
		TierCuts: append([]float64(nil), opts.TierCuts...), Items: len(games), Legs: legsTotal,
		Config: cfg, Players: rows, Series: series, Warnings: warnings,
	}, nil
}

func round4(v float64) float64 { return math.Round(v*1e4) / 1e4 }

// ParseTierCuts 解析 "0.1,0.3,0.6" 形式的累计分位参数。
func ParseTierCuts(s string) ([]float64, error) {
	parts := strings.Split(strings.TrimSpace(s), ",")
	out := make([]float64, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		v, err := strconv.ParseFloat(p, 64)
		if err != nil {
			return nil, fmt.Errorf("非法分位数值 %q", p)
		}
		out = append(out, v)
	}
	if err := validateTierCuts(out); err != nil {
		return nil, err
	}
	return out, nil
}
