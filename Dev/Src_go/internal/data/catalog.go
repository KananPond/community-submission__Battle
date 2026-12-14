// Package data 存放真实装备数据（中美俄均使用各自外贸/对外军售型号）。
//
// 每件装备/武器用分级数值 + 置信度 + 出处描述，避免伪精确。
//
// 权威来源是 Docs/EQUIPMENT.md；catalog.json 是它的结构化落地，
// 两者的对账由 Dev/Exp_js/scripts/audit_catalog.mjs 完成（可复跑）。
package data

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
)

//go:embed catalog.json
var catalogJSON []byte

// Confidence 表示数据置信度。
type Confidence string

const (
	ConfidenceHigh Confidence = "high"
	ConfidenceMid  Confidence = "mid"
	ConfidenceLow  Confidence = "low"
)

// Weapon 是一件武器（枪、炮、导弹）。
type Weapon struct {
	ID         string  `json:"id"`
	Country    string  `json:"country"`
	Model      string  `json:"model"`
	Kind       string  `json:"kind"`
	Caliber    string  `json:"caliber"`
	RangeM     int     `json:"range_m"`
	PenMM      *int    `json:"pen_mm"`
	Guidance   *string `json:"guidance"`
	Confidence string  `json:"confidence"`
	Source     string  `json:"source"`
}

// WeaponMount 是班组里的一件武器与件数。
type WeaponMount struct {
	Weapon string `json:"weapon"`
	Count  int    `json:"count"`
}

// Armor 是车体三面防护，取值是 [下限, 上限] 的 RHA 等效毫米数。
// 整块为 nil 表示「轻装甲、无公开 RHA」，防护结论写在 Platform.Special 里。
type Armor struct {
	Front *[2]int `json:"front"`
	Side  *[2]int `json:"side"`
	Rear  *[2]int `json:"rear"`
}

// Mobility 是机动参数。
type Mobility struct {
	PowerHP    *int `json:"power_hp"`
	SpeedKmh   int  `json:"speed_kmh"`
	Amphibious bool `json:"amphibious"`
}

// Platform 是车辆 / 航空器 / 指挥车。
type Platform struct {
	ID         string         `json:"id"`
	Country    string         `json:"country"`
	Model      string         `json:"model"`
	Role       string         `json:"role"`
	Class      string         `json:"class"`
	CostUSD    int            `json:"cost_usd"`
	Available  int            `json:"available"`
	Sensor     string         `json:"sensor"`
	ArmorMM    *Armor         `json:"armor_mm"`
	AmmoBase   map[string]int `json:"ammo_base"`
	Weapons    []string       `json:"weapons"`
	Mobility   Mobility       `json:"mobility"`
	Special    []string       `json:"special"`
	Supply     map[string]int `json:"supply"`
	// Controls 是操作组能放飞的无人机型号 id（role: uav_operator 才有）。
	Controls   string         `json:"controls"`
	Confidence string         `json:"confidence"`
	Source     string         `json:"source"`
}

// Squad 是步兵班 / 战斗小组的编成。
type Squad struct {
	ID         string         `json:"id"`
	Country    string         `json:"country"`
	Model      string         `json:"model"`
	Role       string         `json:"role"`
	Class      string         `json:"class"`
	Strength   int            `json:"strength"`
	Sensor     string         `json:"sensor"`
	CostUSD    int            `json:"cost_usd"`
	Available  int            `json:"available"`
	AmmoBase   map[string]int `json:"ammo_base"`
	Weapons    []WeaponMount  `json:"weapons"`
	Confidence string         `json:"confidence"`
	Source     string         `json:"source"`
}

// Catalog 是三层装备目录：武器 → 班组 / 平台。
type Catalog struct {
	Version   int        `json:"version"`
	Source    string     `json:"source"`
	Note      string     `json:"note"`
	Weapons   []Weapon   `json:"weapons"`
	Squads    []Squad    `json:"squads"`
	Platforms []Platform `json:"platforms"`

	weaponByID map[string]*Weapon
	squadByID  map[string]*Squad
	platByID   map[string]*Platform
}

// Load 解析内嵌的 catalog.json 并建索引。
func Load() (*Catalog, error) {
	var c Catalog
	if err := json.Unmarshal(catalogJSON, &c); err != nil {
		return nil, fmt.Errorf("catalog.json 解析失败：%w", err)
	}
	c.buildIndex()
	return &c, nil
}

// MustLoad 是 Load 的 panic 版，供初始化期使用。
func MustLoad() *Catalog {
	c, err := Load()
	if err != nil {
		panic(err)
	}
	return c
}

func (c *Catalog) buildIndex() {
	c.weaponByID = make(map[string]*Weapon, len(c.Weapons))
	for i := range c.Weapons {
		c.weaponByID[c.Weapons[i].ID] = &c.Weapons[i]
	}
	c.squadByID = make(map[string]*Squad, len(c.Squads))
	for i := range c.Squads {
		c.squadByID[c.Squads[i].ID] = &c.Squads[i]
	}
	c.platByID = make(map[string]*Platform, len(c.Platforms))
	for i := range c.Platforms {
		c.platByID[c.Platforms[i].ID] = &c.Platforms[i]
	}
}

// Weapon 按 id 取武器。
func (c *Catalog) Weapon(id string) (*Weapon, bool) {
	w, ok := c.weaponByID[id]
	return w, ok
}

// Squad 按 id 取班组。
func (c *Catalog) Squad(id string) (*Squad, bool) {
	s, ok := c.squadByID[id]
	return s, ok
}

// Platform 按 id 取平台。
func (c *Catalog) Platform(id string) (*Platform, bool) {
	p, ok := c.platByID[id]
	return p, ok
}

// Validate 检查三层引用完整性与班组件数约束。
//
// 班组必须满足「武器件数合计 = strength」——6 人班配 6 件主武器。
// 这条能挡住「3 人班配 6 支枪」这类抄错。
func (c *Catalog) Validate() error {
	var problems []string

	for _, s := range c.Squads {
		total := 0
		for _, m := range s.Weapons {
			if _, ok := c.weaponByID[m.Weapon]; !ok {
				problems = append(problems, fmt.Sprintf("班组 %s 引用了不存在的武器 %s", s.ID, m.Weapon))
			}
			total += m.Count
		}
		if total != s.Strength {
			problems = append(problems,
				fmt.Sprintf("班组 %s：武器件数 %d ≠ 人数 %d", s.ID, total, s.Strength))
		}
		for k := range s.AmmoBase {
			if !isAmmoType(k) {
				problems = append(problems, fmt.Sprintf("班组 %s 有未知弹种 %s", s.ID, k))
			}
		}
	}

	for _, p := range c.Platforms {
		for _, wid := range p.Weapons {
			if _, ok := c.weaponByID[wid]; !ok {
				problems = append(problems, fmt.Sprintf("平台 %s 引用了不存在的武器 %s", p.ID, wid))
			}
		}
		for k := range p.AmmoBase {
			if !isAmmoType(k) {
				problems = append(problems, fmt.Sprintf("平台 %s 有未知弹种 %s", p.ID, k))
			}
		}
	}

	if len(problems) > 0 {
		sort.Strings(problems)
		msg := ""
		for i, p := range problems {
			if i > 0 {
				msg += "; "
			}
			msg += p
		}
		return fmt.Errorf("装备目录有 %d 处问题：%s", len(problems), msg)
	}
	return nil
}

var ammoTypes = map[string]bool{
	"ap": true, "he": true, "atgm": true, "smoke": true, "small_arms": true,
}

func isAmmoType(k string) bool { return ammoTypes[k] }

// Summary 返回目录规模，供 CLI 打印。
func (c *Catalog) Summary() string {
	return fmt.Sprintf("%d 平台 / %d 班组 / %d 武器", len(c.Platforms), len(c.Squads), len(c.Weapons))
}
