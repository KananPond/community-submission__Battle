package sim

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	"firefight/internal/data"
	"firefight/internal/orbat"
	"firefight/internal/protocol"
)

// 场景装配：地图 + 编制 → 一支能上场的部队。
//
// 内置三国编成以 ORBAT 文档形式经 internal/orbat 同一套校验后装配；也可传自定义 BlueOrbat/RedOrbat。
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

// ScenarioConfig 是一局的配置。
type ScenarioConfig struct {
	MapID       string
	BlueCountry string
	RedCountry  string
	Seed        uint32
	MapDir      string
	// Map 非空时直接使用该地图（测试/回放用），优先于 MapID/MapDir。
	Map *Map
	// BlueOrbat / RedOrbat 可为 *orbat.Doc、map[string]any、[]byte 或 *orbat.Compiled；缺省用来源国内置编成。
	BlueOrbat any
	RedOrbat  any
	// AirControl 是制空归属（R-4.5）：contested / blue / red。
	AirControl string
	// BlueDeployment / RedDeployment 是赛前自选部署文件（deployment.json）解析后的映射（可选）。
	// key 可以是场景单位 ID（b-.../r-...）或去前缀的 ORBAT 单位 ID；值必须落在本方初始区域内。
	BlueDeployment Deployment
	RedDeployment  Deployment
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
	// OrbatSummary 是双方实际编译后的编制摘要（供摘要展示与回放记录）。
	OrbatSummary map[string]orbat.Summary
	Config       ScenarioConfig
	// EngineConfig 是实际传给引擎的想定参数（地图 config 覆盖后的结果）。
	EngineConfig EngineConfig
}

// RosterOrbat 把内置国家编成转成一份与 JS 同构的 ORBAT 文档。
func RosterOrbat(country string) (*orbat.Doc, error) {
	r, ok := Rosters[country]
	if !ok {
		return nil, fmt.Errorf("未知来源国 %s", country)
	}
	units := []orbat.DocUnit{
		{ID: "hq", Kind: r.HQ}, {ID: "arty", Kind: r.Arty},
		{ID: "supply", Kind: r.Supply}, {ID: "jam", Kind: r.Jammer},
		{ID: "det", Kind: r.Detector}, {ID: "sam", Kind: r.SAM}, {ID: "recon", Kind: r.Recon},
	}
	for i, op := range r.Operators {
		units = append(units, orbat.DocUnit{ID: fmt.Sprintf("op%d", i+1), Kind: op.Op})
	}
	companies := make([]orbat.DocCompany, 0, 3)
	for _, coID := range []string{"c1", "c2", "c3"} {
		a, b, ifv := coID+"-a", coID+"-b", coID+"-ifv"
		hq := coID + "hq"
		units = append(units,
			orbat.DocUnit{ID: hq, Kind: r.CoHQ}, orbat.DocUnit{ID: a, Kind: r.Squad},
			orbat.DocUnit{ID: b, Kind: r.Squad}, orbat.DocUnit{ID: ifv, Kind: r.IFV},
		)
		companies = append(companies, orbat.DocCompany{
			ID: coID, HQ: hq, Units: []string{a, b, ifv},
			Platoons: []orbat.DocPlatoon{{ID: "p1", Units: []string{a, b}}, {ID: "p2", Units: []string{ifv}}},
		})
	}
	units = append(units, orbat.DocUnit{ID: "tk1", Kind: r.Tank}, orbat.DocUnit{ID: "tk2", Kind: r.Tank})
	companies[0].Units = append(companies[0].Units, "tk1", "tk2")
	companies[0].Platoons = append(companies[0].Platoons, orbat.DocPlatoon{ID: "p3", Units: []string{"tk1", "tk2"}})

	stock := map[string]int{}
	for _, op := range r.Operators {
		stock[op.Uav] += op.N
	}
	if len(stock) == 0 {
		stock = nil
	}
	return &orbat.Doc{Version: orbat.Version, Country: country, Units: units, Companies: companies, UavStock: stock}, nil
}

func resolveSideOrbat(doc any, country string, cat *data.Catalog) (*orbat.Compiled, any, error) {
	if compiled, ok := doc.(*orbat.Compiled); ok && compiled != nil {
		return compiled, canonicalOrbatDoc(compiled), nil
	}
	if doc == nil {
		roster, err := RosterOrbat(country)
		if err != nil {
			return nil, nil, err
		}
		doc = roster
	}
	compiled, err := orbat.Compile(doc, orbat.Options{Catalog: cat})
	if err != nil {
		return nil, nil, err
	}
	return compiled, canonicalOrbatDoc(compiled), nil
}

// canonicalOrbatDoc 生成可稳定 JSON 序列化、重新编译结果一致的精简文档。
func canonicalOrbatDoc(c *orbat.Compiled) *orbat.Doc {
	d := &orbat.Doc{
		Version: orbat.Version, Units: make([]orbat.DocUnit, 0, len(c.Units)),
		Companies: make([]orbat.DocCompany, 0, len(c.Companies)),
		UavStock:  map[string]int{},
	}
	for _, u := range c.Units {
		d.Units = append(d.Units, orbat.DocUnit{ID: u.ID, Kind: u.Kind})
	}
	for _, co := range c.Companies {
		dc := orbat.DocCompany{ID: co.ID, HQ: co.HQ, Units: append([]string(nil), co.Units...)}
		for _, p := range co.Platoons {
			dc.Platoons = append(dc.Platoons, orbat.DocPlatoon{ID: p.ID, Units: append([]string(nil), p.Units...)})
		}
		d.Companies = append(d.Companies, dc)
	}
	for k, v := range c.UavStock {
		d.UavStock[k] = v
	}
	if len(d.UavStock) == 0 {
		d.UavStock = nil
	}
	return d
}

// CreateScenario 装配一局。非法 ORBAT 在创建引擎前被拒。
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
	m := cfg.Map
	if m == nil {
		m, err = LoadMap(cfg.MapDir, cfg.MapID)
		if err != nil {
			return nil, err
		}
		cfg.MapID = m.ID
	}

	blueComp, blueCanon, err := resolveSideOrbat(cfg.BlueOrbat, cfg.BlueCountry, cat)
	if err != nil {
		return nil, fmt.Errorf("蓝方 %w", err)
	}
	redComp, redCanon, err := resolveSideOrbat(cfg.RedOrbat, cfg.RedCountry, cat)
	if err != nil {
		return nil, fmt.Errorf("红方 %w", err)
	}
	// 回放/复核保存编译后的规范化 ORBAT，重放不依赖外部文件路径。
	cfg.BlueOrbat = blueCanon
	cfg.RedOrbat = redCanon

	blue, err := buildSide(cat, m, protocol.SideBlue, blueComp, "b", cfg.BlueDeployment)
	if err != nil {
		return nil, err
	}
	red, err := buildSide(cat, m, protocol.SideRed, redComp, "r", cfg.RedDeployment)
	if err != nil {
		return nil, err
	}

	stockBlue := copyStock(blueComp.UavStock)
	stockRed := copyStock(redComp.UavStock)
	uavStock := map[string]map[string]int{
		protocol.SideBlue: stockBlue,
		protocol.SideRed:  stockRed,
	}

	uavCatalog := map[string]*data.Platform{}
	seenModel := map[string]bool{}
	for _, model := range append(append([]string(nil), keysOf(stockBlue)...), keysOf(stockRed)...) {
		if seenModel[model] {
			continue
		}
		seenModel[model] = true
		if p, ok := cat.Platform(model); ok {
			uavCatalog[model] = p
		}
	}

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
		Radars:     buildRadars(mapCfg, cfg.Radars, cfg.BlueCountry, cfg.RedCountry),
		UavStock:   uavStock,
		UavCatalog: uavCatalog,
		Catalog:    cat,
		Mixed: map[string]MixedInfo{
			protocol.SideBlue: {F: blueComp.Mixed.F, R: blueComp.Mixed.R, M: blueComp.Mixed.M, K: blueComp.Mixed.K},
			protocol.SideRed:  {F: redComp.Mixed.F, R: redComp.Mixed.R, M: redComp.Mixed.M, K: redComp.Mixed.K},
		},
	}

	eng := NewEngine(m, blue, red, cfg.Seed, engineCfg)
	if m.Scenario != nil {
		eng.ScenarioMode = m.Scenario.Mode
		wc := m.Scenario.WinCondition
		eng.ScenarioWin = &wc
	}
	// NewEngine 会深拷单位；对外返回引擎内实际对象，避免拿到未写入 K 等运行参数的副本。
	blueInEngine := make([]*Unit, 0, len(blue))
	redInEngine := make([]*Unit, 0, len(red))
	for _, u := range eng.Units {
		if u.Side == protocol.SideBlue {
			blueInEngine = append(blueInEngine, u)
		} else if u.Side == protocol.SideRed {
			redInEngine = append(redInEngine, u)
		}
	}
	return &Scenario{
		Engine:       eng,
		Map:          m,
		Catalog:      cat,
		Blue:         blueInEngine,
		Red:          redInEngine,
		UavStock:     uavStock,
		OrbatSummary: map[string]orbat.Summary{protocol.SideBlue: blueComp.Summary, protocol.SideRed: redComp.Summary},
		Config:       cfg,
		EngineConfig: engineCfg,
	}, nil
}

func copyStock(src map[string]int) map[string]int {
	out := make(map[string]int, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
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

// buildSide 按编译后的 ORBAT 造一侧单位，并完成初始区域/进场区摆位（支持赛前 deployment.json）。
func buildSide(cat *data.Catalog, m *Map, side string, comp *orbat.Compiled, prefix string, deploy Deployment) ([]*Unit, error) {
	units := make([]*Unit, 0, len(comp.Units))
	used := map[string]int{}
	seenIDs := map[string]bool{}
	ctx := newZonePlacementContext(m, side)

	for _, e := range comp.Units {
		id := e.ID
		if !strings.HasPrefix(id, prefix+"-") {
			id = prefix + "-" + id
		}
		if seenIDs[id] {
			return nil, fmt.Errorf("ORBAT 单位 id 映射到场景后重复：%s", id)
		}
		seenIDs[id] = true

		var u *Unit
		if e.Squad != nil {
			ws, err := resolveSquadWeapons(cat, e.Squad)
			if err != nil {
				return nil, err
			}
			u = NewUnitFromSquad(id, side, e.Kind, e.Squad, e.Co, ws)
		} else if e.Platform != nil {
			ws, err := resolvePlatformWeapons(cat, e.Platform)
			if err != nil {
				return nil, err
			}
			u = NewUnitFromPlatform(id, side, e.Kind, e.Platform, e.Co, ws)
		} else {
			return nil, fmt.Errorf("编成型号 %s 不是可上图班组或平台", e.Kind)
		}
		if u.Supply != nil {
			if u.Role == "battalion_hq" {
				u.SupplyMaxTargets = 1
			} else {
				u.SupplyMaxTargets = protocol.MaxSupplyTargets
			}
		}
		u.Facing = 0
		if side == protocol.SideRed {
			u.Facing = 180
		}
		if ctx == nil && len(deploy) == 0 {
			u.Pos = placeUnit(m, u, side, depthFor(e), len(units), len(comp.Units), used)
			used[u.Pos.Key()]++
		}
		units = append(units, u)
	}

	if ctx != nil || len(deploy) > 0 {
		if ctx == nil {
			return nil, fmt.Errorf("第 %s 方地图没有想定初始区域多边形，无法使用赛前部署文件", side)
		}
		specified, err := resolveDeploymentTargets(units, side, prefix, deploy)
		if err != nil {
			return nil, err
		}
		ids := make([]string, 0, len(specified))
		for id := range specified {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		byID := map[string]*Unit{}
		for _, u := range units {
			byID[u.ID] = u
		}
		// 指定部署的单位先落位，逐格校验堆叠
		for _, id := range ids {
			u := byID[id]
			pos := specified[id]
			if err := validateZoneTarget(m, side, u, pos, ctx); err != nil {
				return nil, err
			}
			if used[pos.Key()] >= protocol.StackLimit {
				return nil, fmt.Errorf("%s 方部署格 [%d,%d] 堆叠超过每方上限 %d", side, pos[0], pos[1], protocol.StackLimit)
			}
			u.Pos = pos
			used[u.Pos.Key()]++
		}
		// 未指定的单位按兵种深度在初始区域内兜底摆位
		for i, e := range comp.Units {
			u := units[i]
			if _, ok := specified[u.ID]; !ok {
				u.Pos = placeInZone(m, u, ctx, depthFor(e), i, len(comp.Units), used)
				used[u.Pos.Key()]++
			}
		}
		// 初始朝向面向敌方初始区域质心（贴合想定进攻方向）
		for _, u := range units {
			u.Facing = int(math.Round(Bearing(u.Pos, ctx.enemyCent))) % 360
		}
	}
	return units, nil
}

func depthFor(e orbat.CompiledUnit) int {
	if e.Class == "infantry" || e.Class == "recon" {
		return 2
	}
	if e.Class == "armor" || (e.Class == "support" && e.Role == "sam") {
		return 1
	}
	return 0
}

// ScenarioConfigJSON 供回放元数据落盘（Map 字段是引擎对象，不直接序列化）。
func ScenarioConfigJSON(cfg ScenarioConfig) map[string]any {
	b, _ := json.Marshal(cfg.BlueOrbat)
	r, _ := json.Marshal(cfg.RedOrbat)
	var bm, rm any
	_ = json.Unmarshal(b, &bm)
	_ = json.Unmarshal(r, &rm)
	return map[string]any{
		"map_id": cfg.MapID,
		// 不把相对 map_dir 写进自包含回放；重放优先使用内嵌地图数据。
		"blue_country": cfg.BlueCountry, "red_country": cfg.RedCountry, "seed": cfg.Seed,
		"air_control": cfg.AirControl, "fighters": cfg.Fighters, "acm": cfg.Acm, "radars": cfg.Radars,
		"blue_orbat": bm, "red_orbat": rm,
	}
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
