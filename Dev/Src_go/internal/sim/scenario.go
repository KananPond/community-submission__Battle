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
// 2 步枪班 + 1 步战车）+ 坦克排 + 火力支援 + 侦察 + 补给。约 19 个基层单位一侧，
// 远低于 R-6.2 的 100 上限——先把机制跑通，编制平衡是下一步。
//
// 初始部署按 R-1.5 落在各自的进场区（南 3 行 / 北 3 行）。规则说部署命令由 bot
// 在第一帧下达，这里先给一个**确定性摆位**当"进场区集结"，第 1 回合 delay=0，
// bot 有整整一回合把它挪到想去的格子上。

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
	UAV          string
}

// Rosters 是三国各一套编成。
var Rosters = map[string]Roster{
	"CN": {
		HQ: "cn_battalion_hq", CoHQ: "cn_company_hq", Squad: "cn_rifle_squad",
		SupportSquad: "cn_support_squad", Recon: "cn_recon_squad", IFV: "cn_vn1",
		Tank: "cn_vt4", Arty: "cn_plz52", Supply: "cn_supply_truck", UAV: "cn_ch4",
	},
	"US": {
		HQ: "us_battalion_hq", CoHQ: "us_company_hq", Squad: "us_rifle_squad",
		SupportSquad: "us_support_squad", Recon: "us_recon_squad", IFV: "us_m2a3",
		Tank: "us_m1a2t", Arty: "us_m109a7", Supply: "us_supply_truck", UAV: "us_mq9b",
	},
	"RU": {
		HQ: "ru_battalion_hq", CoHQ: "ru_company_hq", Squad: "ru_rifle_squad",
		SupportSquad: "ru_support_squad", Recon: "ru_recon_squad", IFV: "ru_bmp3m",
		Tank: "ru_t90ms", Arty: "ru_2s19m2", Supply: "ru_supply_truck", UAV: "ru_orion_e",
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
		{kind: r.Recon, co: "", depth: 2, tag: "recon"},
		{kind: r.UAV, co: "", depth: 0, tag: "uav"},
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

// ScenarioConfig 是一局的配置。
type ScenarioConfig struct {
	MapID       string
	BlueCountry string
	RedCountry  string
	Seed        uint32
	MapDir      string
}

// Scenario 是装配好的场景。
type Scenario struct {
	Engine  *Engine
	Map     *Map
	Catalog *data.Catalog
	Blue    []*Unit
	Red     []*Unit
	Config  ScenarioConfig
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

	eng := NewEngine(m, blue, red, cfg.Seed)
	return &Scenario{Engine: eng, Map: m, Catalog: cat, Blue: blue, Red: red, Config: cfg}, nil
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

// placeUnit 做进场区摆位（R-1.5：南 3 行 / 北 3 行）。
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
		for d := 0; d < 3; d++ {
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
