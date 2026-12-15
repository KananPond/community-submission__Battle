package sim

import (
	"fmt"
	"math"
	"sort"

	"firefight/internal/data"
	"firefight/internal/protocol"
)

// 场景装配：地图 + 编制 → 一支能上场的部队。
//
// 编制（ORBAT）按 R-6.1「营级战斗队」的骨架：营部 1 + 3 个机动连（各 1 连部 +
// 2 步枪班 + 1 步战车）+ 坦克排 + 火力支援 + 侦察 + 补给 + 电战 / 无人机 / 防空。
// 远低于 R-6.2 的 100 上限——ORBAT 购买流程在 M3 之外，这里给一份固定编成。
//
// 初始部署按 R-1.5 落在各自的进场区（南 6 行 / 北 6 行）。规则说部署命令由 bot
// 在第一帧下达，这里先给一个**确定性摆位**当"进场区集结"，第 1 回合 delay=0，
// bot 有整整一回合把它挪到想去的格子上。
//
// 无人机**开局不在图上**：ORBAT 里的无人机平台条目进 uav_stock（R-2.9），
// 放飞后才变成单位。战机池与反炮兵雷达是场外资产，从想定 config 读，缺省 2 架 / ACM 55 / 每方 1 座。

// OperatorSpec 是一个操作组 + 它能放的型号 + 库存架数。
type OperatorSpec struct {
	Op  string
	Uav string
	N   int
}

// Roster 是一国的同档编成（R-6.4：一律外贸型号）。
type Roster struct {
	HQ           string
	CoHQ         string
	Squad        string
	SupportSquad string
	Recon        string
	IFV          string
	Tank         string
	Arty         string
	Supply       string
	Jammer       string
	Detector     string
	SAM          string
	Fighters     string
	CBRadar      string
	Operators    []OperatorSpec
}

// Rosters 是三国各一套编成。
var Rosters = map[string]Roster{
	"CN": {
		HQ: "cn_battalion_hq", CoHQ: "cn_company_hq", Squad: "cn_rifle_squad",
		SupportSquad: "cn_support_squad", Recon: "cn_recon_squad", IFV: "cn_vn1",
		Tank: "cn_vt4", Arty: "cn_plz52", Supply: "cn_supply_truck",
		Jammer: "cn_ew_jammer", Detector: "cn_ew_detector", SAM: "cn_fm90",
		Fighters: "cn_fighter", CBRadar: "cn_cb_radar",
		Operators: []OperatorSpec{{Op: "cn_uav_operator_ch4", Uav: "cn_ch4", N: 1}},
	},
	"US": {
		HQ: "us_battalion_hq", CoHQ: "us_company_hq", Squad: "us_rifle_squad",
		SupportSquad: "us_support_squad", Recon: "us_recon_squad", IFV: "us_m2a3",
		Tank: "us_m1a2t", Arty: "us_m109a7", Supply: "us_supply_truck",
		Jammer: "us_ew_jammer", Detector: "us_ew_detector", SAM: "us_mshorad",
		Fighters: "us_fighter", CBRadar: "us_cb_radar",
		Operators: []OperatorSpec{
			{Op: "us_uav_operator_mq9b", Uav: "us_mq9b", N: 1},
			{Op: "us_uav_operator_rq20", Uav: "us_rq20", N: 2},
		},
	},
	"RU": {
		HQ: "ru_battalion_hq", CoHQ: "ru_company_hq", Squad: "ru_rifle_squad",
		SupportSquad: "ru_support_squad", Recon: "ru_recon_squad", IFV: "ru_bmp3m",
		Tank: "ru_t90ms", Arty: "ru_2s19m2", Supply: "ru_supply_truck",
		Jammer: "ru_ew_jammer", Detector: "ru_ew_detector", SAM: "ru_pantsir_s1",
		Fighters: "ru_fighter", CBRadar: "ru_cb_radar",
		Operators: []OperatorSpec{{Op: "ru_uav_operator_orion", Uav: "ru_orion_e", N: 1}},
	},
}

// rosterEntry 是一份编成的「条目」：型号 + 编入哪个连 + 进场深度（0 最靠后，2 最靠前）。
type rosterEntry struct {
	kind  string
	co    string
	depth int
	tag   string
}

func rosterEntries(country string) ([]rosterEntry, error) {
	r, ok := Rosters[country]
	if !ok {
		return nil, fmt.Errorf("未知来源国 %s", country)
	}
	out := []rosterEntry{
		{kind: r.HQ, co: "", depth: 0, tag: "hq"},
		{kind: r.Arty, co: "", depth: 0, tag: "arty"},
		{kind: r.Supply, co: "", depth: 0, tag: "supply"},
		{kind: r.Jammer, co: "", depth: 0, tag: "jam"},
		{kind: r.Detector, co: "", depth: 0, tag: "det"},
		{kind: r.SAM, co: "", depth: 1, tag: "sam"},
		{kind: r.Recon, co: "", depth: 2, tag: "recon"},
	}
	for i, o := range r.Operators {
		out = append(out, rosterEntry{kind: o.Op, co: "", depth: 0, tag: fmt.Sprintf("op%d", i+1)})
	}
	for _, co := range []string{"c1", "c2", "c3"} {
		out = append(out,
			rosterEntry{kind: r.CoHQ, co: co, depth: 0, tag: co + "hq"},
			rosterEntry{kind: r.Squad, co: co, depth: 2, tag: co + "-a"},
			rosterEntry{kind: r.Squad, co: co, depth: 2, tag: co + "-b"},
			rosterEntry{kind: r.IFV, co: co, depth: 1, tag: co + "-ifv"},
		)
	}
	out = append(out,
		rosterEntry{kind: r.Tank, co: "c1", depth: 1, tag: "tk1"},
		rosterEntry{kind: r.Tank, co: "c1", depth: 1, tag: "tk2"},
	)
	return out, nil
}

// rosterUavStock 是该国编成里的无人机库存（型号 id → 架数）。
func rosterUavStock(country string) (map[string]int, error) {
	r, ok := Rosters[country]
	if !ok {
		return nil, fmt.Errorf("未知来源国 %s", country)
	}
	stock := map[string]int{}
	for _, o := range r.Operators {
		stock[o.Uav] += o.N
	}
	return stock, nil
}

// ScenarioConfig 是一局的配置。
type ScenarioConfig struct {
	MapID       string
	BlueCountry string
	RedCountry  string
	Seed        uint32
	MapDir      string
	// AirControl 是制空归属（R-4.5）：contested / blue / red。
	AirControl string
	// Fighters / Acm / Radars 是缺省值；地图文件里的 `config` 可以覆盖。
	Fighters int
	Acm      int
	Radars   int
}

// Scenario 是装配好的场景。
type Scenario struct {
	Engine   *Engine
	Map      *Map
	Catalog  *data.Catalog
	Blue     []*Unit
	Red      []*Unit
	UavStock map[string]map[string]int
	Config   ScenarioConfig
	// EngineConfig 是实际传给引擎的想定参数（地图 config 覆盖后的结果）。
	EngineConfig EngineConfig
}

// CreateScenario 装配一局。
func CreateScenario(cfg ScenarioConfig) (*Scenario, error) {
	if cfg.MapID == "" {
		cfg.MapID = "c01-burghaun"
	}
	if cfg.BlueCountry == "" {
		cfg.BlueCountry = "CN"
	}
	if cfg.RedCountry == "" {
		cfg.RedCountry = "RU"
	}
	if cfg.Seed == 0 {
		cfg.Seed = 1
	}
	if cfg.MapDir == "" {
		cfg.MapDir = DefaultMapsDir()
	}
	if cfg.AirControl == "" {
		cfg.AirControl = "contested"
	}
	if cfg.Fighters == 0 {
		cfg.Fighters = Air.DefaultPool
	}
	if cfg.Acm == 0 {
		cfg.Acm = Air.DefaultAcm
	}
	if cfg.Radars == 0 {
		cfg.Radars = 1
	}

	cat, err := data.Load()
	if err != nil {
		return nil, err
	}
	m, err := LoadMap(cfg.MapDir, cfg.MapID)
	if err != nil {
		return nil, err
	}

	blue, err := buildSide(cat, m, protocol.SideBlue, cfg.BlueCountry, "b")
	if err != nil {
		return nil, err
	}
	red, err := buildSide(cat, m, protocol.SideRed, cfg.RedCountry, "r")
	if err != nil {
		return nil, err
	}

	stockBlue, err := rosterUavStock(cfg.BlueCountry)
	if err != nil {
		return nil, err
	}
	stockRed, err := rosterUavStock(cfg.RedCountry)
	if err != nil {
		return nil, err
	}
	uavStock := map[string]map[string]int{
		protocol.SideBlue: stockBlue,
		protocol.SideRed:  stockRed,
	}

	uavCatalog := map[string]*data.Platform{}
	for _, model := range append(append([]string(nil), keysOf(stockBlue)...), keysOf(stockRed)...) {
		if _, seen := uavCatalog[model]; seen {
			continue
		}
		if p, ok := cat.Platform(model); ok {
			uavCatalog[model] = p
		}
	}

	// 地图文件可以带一份 `config` 覆盖想定缺省值；现有地图都没有这个键
	mapCfg, _ := m.Raw["config"].(map[string]any)

	engineCfg := EngineConfig{
		AirControl: mapString(mapCfg, "air_control", cfg.AirControl),
		AirBlue: AirConfig{
			Fighters: mapInt(mapCfg, "blue_fighters", cfg.Fighters),
			Acm:      mapInt(mapCfg, "blue_acm", cfg.Acm),
		},
		AirRed: AirConfig{
			Fighters: mapInt(mapCfg, "red_fighters", cfg.Fighters),
			Acm:      mapInt(mapCfg, "red_acm", cfg.Acm),
		},
		Radars: buildRadars(mapCfg, cfg.Radars, cfg.BlueCountry, cfg.RedCountry),
		UavStock:   uavStock,
		UavCatalog: uavCatalog,
		Catalog:    cat,
	}

	eng := NewEngine(m, blue, red, cfg.Seed, engineCfg)
	return &Scenario{
		Engine:       eng,
		Map:          m,
		Catalog:      cat,
		Blue:         blue,
		Red:          red,
		UavStock:     uavStock,
		Config:       cfg,
		EngineConfig: engineCfg,
	}, nil
}

// buildRadars 是反炮兵雷达点位（R-4.8：场外资产，点位不下发）。每方 `radars` 座，缺省 1。
func buildRadars(mapCfg map[string]any, radars int, blueCountry, redCountry string) []RadarConfig {
	out := []RadarConfig{}
	for _, pair := range []struct {
		side    string
		country string
	}{{protocol.SideBlue, blueCountry}, {protocol.SideRed, redCountry}} {
		n := mapInt(mapCfg, pair.side+"_radars", radars)
		model := ""
		if r, ok := Rosters[pair.country]; ok {
			model = r.CBRadar
		}
		prefix := "CBR-R"
		if pair.side == protocol.SideBlue {
			prefix = "CBR-B"
		}
		for i := 1; i <= n; i++ {
			out = append(out, RadarConfig{
				ID:   fmt.Sprintf("%s%d", prefix, i),
				Side: pair.side,
				Name: model,
			})
		}
	}
	return out
}

func mapInt(cfg map[string]any, key string, def int) int {
	if cfg == nil {
		return def
	}
	v, ok := cfg[key]
	if !ok {
		return def
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	}
	return def
}

func mapString(cfg map[string]any, key, def string) string {
	if cfg == nil {
		return def
	}
	if s, ok := cfg[key].(string); ok && s != "" {
		return s
	}
	return def
}

func keysOf(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// buildSide 造一侧的全部单位，并完成进场区摆位。
func buildSide(cat *data.Catalog, m *Map, side, country, prefix string) ([]*Unit, error) {
	entries, err := rosterEntries(country)
	if err != nil {
		return nil, err
	}

	units := make([]*Unit, 0, len(entries))
	used := map[string]int{}

	for _, e := range entries {
		id := prefix + "-" + e.tag
		var u *Unit
		if sq, ok := cat.Squad(e.kind); ok {
			ws, err := resolveSquadWeapons(cat, sq)
			if err != nil {
				return nil, err
			}
			u = NewUnitFromSquad(id, side, e.kind, sq, e.co, ws)
		} else if p, ok := cat.Platform(e.kind); ok {
			ws, err := resolvePlatformWeapons(cat, p)
			if err != nil {
				return nil, err
			}
			u = NewUnitFromPlatform(id, side, e.kind, p, e.co, ws)
		} else {
			return nil, fmt.Errorf("%s 的编成引用了不存在的型号 %s", country, e.kind)
		}

		u.Pos = placeUnit(m, u, side, e.depth, len(units), len(entries), used)
		used[u.Pos.Key()]++
		units = append(units, u)
	}
	return units, nil
}

// resolveSquadWeapons 把班组编成里的武器引用解析成完整武器（带件数）。
func resolveSquadWeapons(cat *data.Catalog, s *data.Squad) ([]Weapon, error) {
	out := make([]Weapon, 0, len(s.Weapons))
	for _, mnt := range s.Weapons {
		def, ok := cat.Weapon(mnt.Weapon)
		if !ok {
			return nil, fmt.Errorf("班组 %s 引用了不存在的武器 %s", s.ID, mnt.Weapon)
		}
		out = append(out, weaponFrom(def, mnt.Count))
	}
	return out, nil
}

// resolvePlatformWeapons 解析平台武器（每件默认 1 件）。
func resolvePlatformWeapons(cat *data.Catalog, p *data.Platform) ([]Weapon, error) {
	out := make([]Weapon, 0, len(p.Weapons))
	for _, wid := range p.Weapons {
		def, ok := cat.Weapon(wid)
		if !ok {
			return nil, fmt.Errorf("平台 %s 引用了不存在的武器 %s", p.ID, wid)
		}
		out = append(out, weaponFrom(def, 1))
	}
	return out, nil
}

func weaponFrom(def *data.Weapon, count int) Weapon {
	w := Weapon{
		ID: def.ID, Model: def.Model, Kind: def.Kind,
		Caliber: def.Caliber, RangeM: def.RangeM, Count: count,
	}
	if def.PenMM != nil {
		v := *def.PenMM
		w.PenMM = &v
	}
	if def.Guidance != nil {
		w.Guidance = *def.Guidance
	}
	return w
}

// placeUnit 做进场区摆位（R-1.5：南 6 行 / 北 6 行）。
//
// depth 0 = 最靠后（营部、炮兵），2 = 最靠前（步兵班）。同深度按列均摊，
// 保证同一张图同一编成摆出来的位置逐字节一致（R-3.6 确定性）。
func placeUnit(m *Map, u *Unit, side string, depth, index, total int, used map[string]int) protocol.Pos {
	rows := m.Grid.Rows
	cols := m.Grid.Cols
	row := depth
	if side == protocol.SideRed {
		row = rows - 1 - depth
	}

	colHint := int(math.Round(3 + (float64(cols-6)*(float64(index)+0.5))/float64(total)))

	foot := u.HasForm()
	amphibious := u.Amphibious

	var candidates []protocol.Pos
	for dc := 0; dc < cols; dc++ {
		for d := 0; d < Deploy.EntryRows; d++ {
			r := d
			if side == protocol.SideRed {
				r = rows - 1 - d
			}
			for _, c := range []int{colHint - dc, colHint + dc} {
				if c < 0 || c >= cols {
					continue
				}
				candidates = append(candidates, protocol.Pos{c, r})
			}
		}
	}

	// 深度优先：先找同深度的空位，再往前后各挪一行
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		da := absInt(a[1] - row)
		db := absInt(b[1] - row)
		if da != db {
			return da < db
		}
		ca := absInt(a[0] - colHint)
		cb := absInt(b[0] - colHint)
		if ca != cb {
			return ca < cb
		}
		if a[0] != b[0] {
			return a[0] < b[0]
		}
		return a[1] < b[1]
	})

	for _, p := range candidates {
		if !m.InBounds(p) {
			continue
		}
		if math.IsInf(m.MoveCost(p, MoveOpts{Amphibious: amphibious, Foot: foot}), 1) {
			continue
		}
		if used[p.Key()] >= protocol.StackLimit {
			continue
		}
		return p
	}
	// 兜底：整片进场区都不可用就放最靠后一行（不该发生，但要有个确定性结果）
	return protocol.Pos{minInt(cols-1, cols/2), row}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// DescribeDeployment 列出双方初始部署（调试用，确认没人落在水里）。
func DescribeDeployment(units []*Unit) []string {
	out := make([]string, 0, len(units))
	for _, u := range units {
		out = append(out, fmt.Sprintf("%-10s %-18s @ %s", u.ID, u.Kind, u.Pos))
	}
	return out
}
