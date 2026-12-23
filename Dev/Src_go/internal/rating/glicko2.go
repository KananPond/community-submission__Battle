// Package rating 实现 Glicko-2 天梯评分、R-1.5 小系列汇总与天梯图输出。
//
// Glicko-2 公式按 Mark E. Glickman《Example of the Glicko-2 system》（glicko2.pdf），
// 纯 Go 自实现、不引第三方依赖。测试对拍论文四个玩家的完整数值向量。
package rating

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
)

const (
	// Scale 是 Glicko-2 与原 Glicko 评分尺度换算常数。
	Scale = 173.7178
)

// Player 是一个参赛 bot 的持久化天梯状态。Games/Wins/Draws/Losses 按计分条目
// （小系列模式计系列、match 模式计单局）累计，Legs 累计原始单局场数。
type Player struct {
	ID         string  `json:"id"`
	Rating     float64 `json:"rating"`
	RD         float64 `json:"rd"`
	Volatility float64 `json:"volatility"`
	Games      int     `json:"games"`
	Legs       int     `json:"legs"`
	Wins       int     `json:"wins"`
	Draws      int     `json:"draws"`
	Losses     int     `json:"losses"`
}

// Config 是 Glicko-2 参数与新人默认分。
type Config struct {
	DefaultRating     float64 `json:"default_rating"`
	DefaultRD         float64 `json:"default_rd"`
	DefaultVolatility float64 `json:"default_volatility"`
	Tau               float64 `json:"tau"`
	MaxRD             float64 `json:"max_rd"`
	Tolerance         float64 `json:"tolerance"`
}

// DefaultConfig 返回 R-7.7 采用的常用 Glicko-2 缺省参数。
func DefaultConfig() Config {
	return Config{
		DefaultRating:     1500,
		DefaultRD:         350,
		DefaultVolatility: 0.06,
		Tau:               0.5,
		MaxRD:             350,
		Tolerance:         1e-12,
	}
}

func normalizeConfig(cfg Config) (Config, error) {
	def := DefaultConfig()
	if cfg.DefaultRating == 0 {
		cfg.DefaultRating = def.DefaultRating
	}
	if cfg.DefaultRD == 0 {
		cfg.DefaultRD = def.DefaultRD
	}
	if cfg.DefaultVolatility == 0 {
		cfg.DefaultVolatility = def.DefaultVolatility
	}
	if cfg.Tau == 0 {
		cfg.Tau = def.Tau
	}
	if cfg.MaxRD == 0 {
		cfg.MaxRD = def.MaxRD
	}
	if cfg.Tolerance == 0 {
		cfg.Tolerance = def.Tolerance
	}
	if !isFinite(cfg.DefaultRating) || !isFinite(cfg.DefaultRD) || cfg.DefaultRD <= 0 ||
		!isFinite(cfg.DefaultVolatility) || cfg.DefaultVolatility <= 0 ||
		!isFinite(cfg.Tau) || cfg.Tau <= 0 || !isFinite(cfg.MaxRD) || cfg.MaxRD <= 0 ||
		!isFinite(cfg.Tolerance) || cfg.Tolerance <= 0 || cfg.Tolerance > 0.1 {
		return Config{}, fmt.Errorf("非法 Glicko-2 参数：%+v", cfg)
	}
	return cfg, nil
}

// NewPlayer 按默认参数构造一个新玩家状态。
func NewPlayer(id string, cfg Config) (Player, error) {
	cfg, err := normalizeConfig(cfg)
	if err != nil {
		return Player{}, err
	}
	return Player{ID: id, Rating: cfg.DefaultRating, RD: cfg.DefaultRD, Volatility: cfg.DefaultVolatility}, nil
}

// Game 是一个计分条目（单局或小系列）的相对胜负：ScoreA 为 A 的 Glicko 得分，范围 [0,1]，
// B 的得分为 1-ScoreA。Legs 是该条目包含的原始单局场数（0 视为 1）。
type Game struct {
	PlayerA string  `json:"player_a"`
	PlayerB string  `json:"player_b"`
	ScoreA  float64 `json:"score_a"`
	Legs    int     `json:"legs,omitempty"`
}

// StateFile 是 ratings.json 的持久化结构，供下一 rating period 续算。
type StateFile struct {
	FormatVersion int               `json:"format_version"`
	Config        Config            `json:"config"`
	Unit          string            `json:"unit"`
	Players       map[string]Player `json:"players"`
}

type contribution struct {
	opponent string
	opp      Player
	score    float64
	legs     int
}

func g(phi float64) float64 {
	return 1 / math.Sqrt(1+3*phi*phi/(math.Pi*math.Pi))
}

func expectedScore(mu, muJ, phiJ float64) float64 {
	return 1 / (1 + math.Exp(-g(phiJ)*(mu-muJ)))
}

func validatePlayer(p Player) error {
	if p.ID == "" {
		return fmt.Errorf("玩家 ID 不能为空")
	}
	if !isFinite(p.Rating) || !isFinite(p.RD) || p.RD <= 0 || !isFinite(p.Volatility) || p.Volatility <= 0 {
		return fmt.Errorf("玩家 %s 的 rating/RD/volatility 非法：%+v", p.ID, p)
	}
	return nil
}

func isFinite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// UpdatePeriod 按标准 Glicko-2 把一个批次作为同一个 rating period 同时更新。
// 返回新的 map，不修改传入的 players；批次内未参赛的玩家 rating 不变、RD 按 σ 增长（不超过 MaxRD）。
// 结果不依赖 games 切片的输入排列顺序。
func UpdatePeriod(players map[string]Player, games []Game, cfg Config) (map[string]Player, error) {
	cfg, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}
	// 汇总每方的对手列表（pre-period 快照）
	byPlayer := map[string][]contribution{}
	ensure := func(id string) error {
		if id == "" {
			return fmt.Errorf("对局包含空玩家 ID")
		}
		if _, ok := players[id]; !ok {
			if _, exists := byPlayer[id]; !exists {
				byPlayer[id] = nil
			}
		}
		return nil
	}
	for _, gme := range games {
		if gme.PlayerA == gme.PlayerB {
			return nil, fmt.Errorf("同一玩家 %s 不能与自己对局计分", gme.PlayerA)
		}
		if !isFinite(gme.ScoreA) || gme.ScoreA < 0 || gme.ScoreA > 1 {
			return nil, fmt.Errorf("ScoreA 必须在 [0,1] 内：%s vs %s = %v", gme.PlayerA, gme.PlayerB, gme.ScoreA)
		}
		if gme.Legs < 0 {
			return nil, fmt.Errorf("Legs 不能为负数")
		}
		legs := gme.Legs
		if legs == 0 {
			legs = 1
		}
		if err := ensure(gme.PlayerA); err != nil {
			return nil, err
		}
		if err := ensure(gme.PlayerB); err != nil {
			return nil, err
		}
		// opp 暂时只存 ID，后面统一换成 pre-period 状态，避免顺序影响
		byPlayer[gme.PlayerA] = append(byPlayer[gme.PlayerA], contribution{opponent: gme.PlayerB, score: gme.ScoreA, legs: legs})
		byPlayer[gme.PlayerB] = append(byPlayer[gme.PlayerB], contribution{opponent: gme.PlayerA, score: 1 - gme.ScoreA, legs: legs})
	}

	idsSet := map[string]bool{}
	for id := range players {
		idsSet[id] = true
	}
	for id := range byPlayer {
		idsSet[id] = true
	}
	ids := make([]string, 0, len(idsSet))
	for id := range idsSet {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	pre := make(map[string]Player, len(ids))
	out := make(map[string]Player, len(ids))
	for _, id := range ids {
		p, ok := players[id]
		if !ok {
			p = Player{ID: id, Rating: cfg.DefaultRating, RD: cfg.DefaultRD, Volatility: cfg.DefaultVolatility}
		}
		if p.ID == "" {
			p.ID = id
		}
		if err := validatePlayer(p); err != nil {
			return nil, err
		}
		pre[id] = p
		out[id] = p
	}

	for _, id := range ids {
		contribs := byPlayer[id]
		for i := range contribs {
			contribs[i].opp = pre[contribs[i].opponent]
		}
		// 排序后累加，确保输入 games 顺序不影响浮点求和顺序
		sort.Slice(contribs, func(i, j int) bool {
			if contribs[i].opponent != contribs[j].opponent {
				return contribs[i].opponent < contribs[j].opponent
			}
			if contribs[i].score != contribs[j].score {
				return contribs[i].score < contribs[j].score
			}
			return contribs[i].legs < contribs[j].legs
		})
		np := pre[id]
		if len(contribs) == 0 {
			phi := np.RD / Scale
			phiStar := math.Sqrt(phi*phi + np.Volatility*np.Volatility)
			rd := phiStar * Scale
			if rd > cfg.MaxRD {
				rd = cfg.MaxRD
			}
			np.RD = rd
		} else {
			np, err = updateActive(np, contribs, cfg)
			if err != nil {
				return nil, err
			}
			np.ID = id
		}
		// 更新生涯统计（纯计分结果）
		if len(contribs) > 0 {
			np.Games += len(contribs)
			for _, c := range contribs {
				np.Legs += c.legs
				switch {
				case c.score == 1:
					np.Wins++
				case c.score == 0:
					np.Losses++
				default:
					np.Draws++
				}
			}
		}
		out[id] = np
	}
	return out, nil
}

// UpdateSequential 把每个计分条目作为一个独立对局依次更新：每条只更新当局两方，
// 未参战的其他玩家 RD 不变。结果按定义依赖输入顺序；非参与者不随批次衰减 RD。
func UpdateSequential(players map[string]Player, games []Game, cfg Config) (map[string]Player, error) {
	cfg, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}
	cur := make(map[string]Player, len(players))
	for id, p := range players {
		cur[id] = p
	}
	for _, gme := range games {
		if gme.PlayerA == gme.PlayerB {
			return nil, fmt.Errorf("同一玩家 %s 不能与自己对局计分", gme.PlayerA)
		}
		if !isFinite(gme.ScoreA) || gme.ScoreA < 0 || gme.ScoreA > 1 || gme.Legs < 0 {
			return nil, fmt.Errorf("对局参数非法：%+v", gme)
		}
		legs := gme.Legs
		if legs == 0 {
			legs = 1
		}
		for _, pair := range [][2]any{{gme.PlayerA, contribution{opponent: gme.PlayerB, score: gme.ScoreA, legs: legs}}, {gme.PlayerB, contribution{opponent: gme.PlayerA, score: 1 - gme.ScoreA, legs: legs}}} {
			id := pair[0].(string)
			c := pair[1].(contribution)
			p, ok := cur[id]
			if !ok {
				p = Player{ID: id, Rating: cfg.DefaultRating, RD: cfg.DefaultRD, Volatility: cfg.DefaultVolatility}
			}
			opp, ok := cur[c.opponent]
			if !ok {
				opp = Player{ID: c.opponent, Rating: cfg.DefaultRating, RD: cfg.DefaultRD, Volatility: cfg.DefaultVolatility}
			}
			c.opp = opp
			np, err := updateActive(p, []contribution{c}, cfg)
			if err != nil {
				return nil, err
			}
			np.ID = id
			np.Games++
			np.Legs += legs
			switch c.score {
			case 1:
				np.Wins++
			case 0:
				np.Losses++
			default:
				np.Draws++
			}
			cur[id] = np
		}
	}
	return cur, nil
}

func updateActive(p Player, contribs []contribution, cfg Config) (Player, error) {
	if err := validatePlayer(p); err != nil {
		return Player{}, err
	}
	mu := (p.Rating - 1500) / Scale
	phi := p.RD / Scale
	type term struct {
		phiJ, muJ, score float64
	}
	terms := make([]term, 0, len(contribs))
	sumV := 0.0
	sumDelta := 0.0
	for _, c := range contribs {
		if err := validatePlayer(c.opp); err != nil {
			return Player{}, err
		}
		phiJ := c.opp.RD / Scale
		muJ := (c.opp.Rating - 1500) / Scale
		gj := g(phiJ)
		e := expectedScore(mu, muJ, phiJ)
		terms = append(terms, term{phiJ: phiJ, muJ: muJ, score: c.score})
		sumV += gj * gj * e * (1 - e)
		sumDelta += gj * (c.score - e)
	}
	if len(terms) == 0 {
		// 无比赛时只让 RD 按波动率增长
		phiStar := math.Sqrt(phi*phi + p.Volatility*p.Volatility)
		p.RD = math.Min(cfg.MaxRD, phiStar*Scale)
		return p, nil
	}
	if sumV <= 0 || !isFinite(sumV) {
		return Player{}, fmt.Errorf("玩家 %s 的方差估计非正或非有限：%v", p.ID, sumV)
	}
	v := 1 / sumV
	delta := v * sumDelta

	sigmaNew, err := solveVolatility(phi, p.Volatility, delta, v, cfg.Tau, cfg.Tolerance)
	if err != nil {
		return Player{}, fmt.Errorf("玩家 %s 波动率求解失败：%w", p.ID, err)
	}
	phiStar := math.Sqrt(phi*phi + sigmaNew*sigmaNew)
	phiNew := 1 / math.Sqrt(1/(phiStar*phiStar)+1/v)
	sumMu := 0.0
	for _, t := range terms {
		sumMu += g(t.phiJ) * (t.score - expectedScore(mu, t.muJ, t.phiJ))
	}
	muNew := mu + phiNew*phiNew*sumMu
	rd := phiNew * Scale
	if rd > cfg.MaxRD {
		rd = cfg.MaxRD
	}
	p.Rating = muNew*Scale + 1500
	p.RD = rd
	p.Volatility = sigmaNew
	return p, nil
}

// solveVolatility 求官方 step 5 的非线性方程 f(x)=0（x=ln(σ'²)）。
// f 随 x 单调递减；用双向扩区间 bracket + bisection 到 tolerance，避免 regula falsi 的病态停滞。
func solveVolatility(phi, sigma, delta, v, tau, tol float64) (float64, error) {
	if sigma <= 0 || tau <= 0 {
		return 0, fmt.Errorf("σ 与 τ 必须为正")
	}
	a := math.Log(sigma * sigma)
	phiSqPlusV := phi*phi + v
	f := func(x float64) float64 {
		ex := math.Exp(x)
		den := phiSqPlusV + ex
		return ex*(delta*delta-phi*phi-v-ex)/(2*den*den) - (x-a)/(tau*tau)
	}

	// lo 为低 x 端（f(lo) >= 0），hi 为高 x 端（f(hi) <= 0）。
	lo, hi := a, a
	fa := f(a)
	if !isFinite(fa) {
		return 0, fmt.Errorf("初始 f(a) 非有限")
	}
	if fa >= 0 {
		// f(a)>=0，根在 a 右侧（x 更大），需要右端 f(hi)<=0
		lo = a
		found := false
		for k := 1; k <= 1000; k++ {
			cand := a + float64(k)*tau
			if fc := f(cand); !isFinite(fc) {
				return 0, fmt.Errorf("扩区间遇到非有限 f")
			} else if fc <= 0 {
				hi, found = cand, true
				break
			}
		}
		if !found {
			return 0, fmt.Errorf("无法为高 x 端建立区间")
		}
	} else {
		// f(a)<0，根在 a 左侧，需要左端 f(lo)>=0
		hi = a
		found := false
		for k := 1; k <= 1000; k++ {
			cand := a - float64(k)*tau
			if fc := f(cand); !isFinite(fc) {
				return 0, fmt.Errorf("扩区间遇到非有限 f")
			} else if fc >= 0 {
				lo, found = cand, true
				break
			}
		}
		if !found {
			return 0, fmt.Errorf("无法为低 x 端建立区间")
		}
	}

	for i := 0; i < 10000; i++ {
		if hi-lo <= tol {
			s := math.Exp((lo + hi) / 4)
			if !isFinite(s) || s <= 0 {
				return 0, fmt.Errorf("求解结果 σ 非正或非有限：%v", s)
			}
			return s, nil
		}
		mid := (lo + hi) / 2
		fm := f(mid)
		if !isFinite(fm) {
			return 0, fmt.Errorf("中点 f 非有限")
		}
		if fm >= 0 {
			lo = mid
		} else {
			hi = mid
		}
	}
	return 0, fmt.Errorf("波动率求解超过最大迭代次数")
}

// ClonePlayers 深拷贝一份玩家 map（值类型，直接复制值即可）。
func ClonePlayers(in map[string]Player) map[string]Player {
	out := make(map[string]Player, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// PlayersJSON 便于调试时查看稳定 JSON。
func PlayersJSON(m map[string]Player) string {
	b, _ := json.Marshal(m)
	return string(b)
}
