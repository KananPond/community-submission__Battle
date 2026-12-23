// Package orbat 解析并校验营级编制（orbat.json）并计算混编战备乘数。
//
// 口径与 Dev/Exp_js/src/sim/orbat.js 一致：ORBAT 只定义编成，不含初始部署（R-6.1）；
// 预算、单类/单型号上限、强制要素和连/排编组按 R-6.2 校验。
package orbat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"

	"firefight/internal/data"
	"firefight/internal/protocol"
)

const Version = 1

var unitClasses = []string{"recon", "infantry", "armor", "support", "hq"}

// Doc 是一份可序列化的 ORBAT 文档。Validate/Compile 也接受 []byte、map[string]any 等任意 JSON 值，
// 以便精确保留字段类型错误与字段路径。
type Doc struct {
	Version   int            `json:"version"`
	Side      string         `json:"side,omitempty"`
	Country   string         `json:"country,omitempty"`
	Units     []DocUnit      `json:"units"`
	Companies []DocCompany   `json:"companies"`
	UavStock  map[string]int `json:"uav_stock,omitempty"`
}

type DocUnit struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
}

type DocCompany struct {
	ID       string       `json:"id"`
	HQ       string       `json:"hq"`
	Units    []string     `json:"units"`
	Platoons []DocPlatoon `json:"platoons,omitempty"`
}

type DocPlatoon struct {
	ID    string   `json:"id"`
	Units []string `json:"units"`
}

// Platoon 和 Company 是编译后的编组（不共享调用方切片）。
type Platoon struct {
	ID    string
	Units []string
}

type Company struct {
	ID       string
	HQ       string
	Units    []string
	Platoons []Platoon
}

// CompiledUnit 是一个通过校验的编制条目。Co 为空表示营直属。
type CompiledUnit struct {
	ID       string
	Kind     string
	Co       string
	Class    string
	Role     string
	Country  string
	CostUSD  int
	Squad    *data.Squad
	Platform *data.Platform
}

// MixedInfo 是 R-6.3 混编乘数。
type MixedInfo struct {
	F float64 `json:"F"`
	R float64 `json:"R"`
	M float64 `json:"M"`
	K float64 `json:"K"`
}

type ClassStat struct {
	Count   int     `json:"count"`
	CostUSD float64 `json:"costUsd"`
}

type Summary struct {
	UnitCount     int                  `json:"unitCount"`
	CostUSD       float64              `json:"costUsd"`
	UavCostUSD    float64              `json:"uavCostUsd"`
	ByClass       map[string]ClassStat `json:"byClass"`
	ByCountry     map[string]int       `json:"byCountry"`
	ByModel       map[string]int       `json:"byModel"`
	Countries     []string             `json:"countries"`
	Companies     int                  `json:"companies"`
	InfantryCount int                  `json:"infantryCount"`
	InfantryRatio float64              `json:"infantryRatio"`
	UavStock      map[string]int       `json:"uavStock"`
	Mixed         MixedInfo            `json:"mixed"`
}

// ClassCap 是某一兵种类别的数量/造价上限。
type ClassCap struct {
	Count   int     `json:"count"`
	CostUSD float64 `json:"costUsd"`
}

// Limits 是 ORBAT 限额。预算、单类上限和最低步兵比例仍是 TBD 暂定值。
type Limits struct {
	MaxUnits         int                 `json:"maxUnits"`
	BudgetUSD        float64             `json:"budgetUsd"`
	MinInfantryRatio float64             `json:"minInfantryRatio"`
	ClassCaps        map[string]ClassCap `json:"classCaps"`
}

// DefaultLimits 返回与 JS tuning.js 相同的独立副本。
func DefaultLimits() Limits {
	return Limits{
		MaxUnits:         100,
		BudgetUSD:        120_000_000,
		MinInfantryRatio: 0.25,
		ClassCaps: map[string]ClassCap{
			"recon":    {Count: 20, CostUSD: 50_000_000},
			"infantry": {Count: 40, CostUSD: 20_000_000},
			"armor":    {Count: 30, CostUSD: 60_000_000},
			"support":  {Count: 25, CostUSD: 50_000_000},
			"hq":       {Count: 15, CostUSD: 15_000_000},
		},
	}
}

// Options 指定装备目录与限额覆盖。默认 Limits 的非零字段覆盖默认值（适合只改预算/上限）；
// 若需显式设置 0（例如 MinInfantryRatio=0 关闭比例下限），传 LimitsExact=true。
type Options struct {
	Catalog     *data.Catalog
	Limits      *Limits
	LimitsExact bool
}

// Result 是校验结果：校验失败也是普通返回值，不抛异常。
type Result struct {
	OK      bool                       `json:"ok"`
	Errors  []protocol.ValidationError `json:"errors"`
	Summary *Summary                   `json:"summary"`
}

// Compiled 是校验通过后的可直接装配结构。
type Compiled struct {
	Units     []CompiledUnit
	Companies []Company
	UavStock  map[string]int
	Summary   Summary
	Mixed     MixedInfo
}

// CompileError 携带结构化校验明细，供场景装配和 CLI 返回。
type CompileError struct {
	Errors []protocol.ValidationError
}

func (e *CompileError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "ORBAT 校验失败（%d 处）：", len(e.Errors))
	for _, er := range e.Errors {
		fmt.Fprintf(&b, "\n  %s %s: %s", er.Code, er.Path, er.Message)
	}
	return b.String()
}

// LoadDoc 从磁盘读取 JSON 文档为通用 map（保留整数/小数区别）。
func LoadDoc(path string) (any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Decode(raw)
}

// Decode 把 JSON 字节解码成通用值；数字保留为 json.Number。
func Decode(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

func normalize(doc any) (any, error) {
	if doc == nil {
		return nil, nil
	}
	switch v := doc.(type) {
	case []byte:
		return Decode(v)
	case json.RawMessage:
		return Decode(v)
	case map[string]any, []any:
		return v, nil
	default:
		raw, err := json.Marshal(doc)
		if err != nil {
			return nil, err
		}
		return Decode(raw)
	}
}

// ComputeMixed 计算 M=(F−1)(1+βR)、K=max(K_floor,1−mM)。
func ComputeMixed(f float64, r float64) MixedInfo {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		f = 1
	}
	if math.IsNaN(r) || math.IsInf(r, 0) {
		r = 0
	}
	if f < 0 {
		f = 0
	}
	if r < 0 {
		r = 0
	}
	m := 0.0
	if f > 1 {
		m = (f - 1) * (1 + protocolMixedBeta*r)
	}
	k := 1 - protocolMixedM*m
	if k < protocolMixedFloor {
		k = protocolMixedFloor
	}
	return MixedInfo{F: f, R: r, M: m, K: k}
}

// 与 sim/tuning.go 的 Mixed 保持同一组 R-6.3 规则值；orbat 包不能反向 import sim。
const (
	protocolMixedM     = 0.08
	protocolMixedBeta  = 2.0
	protocolMixedFloor = 0.6
)

func resolveLimits(opts Options) (Limits, *data.Catalog, error) {
	cat := opts.Catalog
	if cat == nil {
		var err error
		cat, err = data.Load()
		if err != nil {
			return Limits{}, nil, err
		}
	}
	lim := DefaultLimits()
	if opts.Limits != nil && opts.LimitsExact {
		lim = *opts.Limits
	}
	if opts.Limits != nil && !opts.LimitsExact {
		src := *opts.Limits
		if src.MaxUnits != 0 {
			lim.MaxUnits = src.MaxUnits
		}
		if src.BudgetUSD != 0 {
			lim.BudgetUSD = src.BudgetUSD
		}
		if src.MinInfantryRatio != 0 {
			lim.MinInfantryRatio = src.MinInfantryRatio
		}
		if src.ClassCaps != nil {
			if lim.ClassCaps == nil {
				lim.ClassCaps = map[string]ClassCap{}
			}
			for k, v := range src.ClassCaps {
				cur, ok := lim.ClassCaps[k]
				if !ok {
					cur = ClassCap{CostUSD: math.MaxFloat64}
				}
				if v.Count != 0 {
					cur.Count = v.Count
				}
				if v.CostUSD != 0 {
					cur.CostUSD = v.CostUSD
				}
				lim.ClassCaps[k] = cur
			}
		}
	}
	return lim, cat, nil
}

// IsUavPlatform 判断平台是不是只进 uav_stock 的无人机平台。
func IsUavPlatform(p *data.Platform) bool {
	if p == nil {
		return false
	}
	if p.Role == "uav" || p.Role == "recon_uav" {
		return true
	}
	return p.Class == "recon" && p.Sensor == "air"
}

type catItem struct {
	layer     string // weapons / squads / platforms
	role      string
	class     string
	sensor    string
	country   string
	costUSD   float64
	available int
	squad     *data.Squad
	platform  *data.Platform
}

func findItem(cat *data.Catalog, id string) (catItem, bool) {
	if s, ok := cat.Squad(id); ok {
		return catItem{layer: "squads", role: s.Role, class: s.Class, sensor: s.Sensor, country: s.Country, costUSD: float64(s.CostUSD), available: s.Available, squad: s}, true
	}
	if p, ok := cat.Platform(id); ok {
		return catItem{layer: "platforms", role: p.Role, class: p.Class, sensor: p.Sensor, country: p.Country, costUSD: float64(p.CostUSD), available: p.Available, platform: p}, true
	}
	if w, ok := cat.Weapon(id); ok {
		return catItem{layer: "weapons", country: w.Country}, true
	}
	return catItem{}, false
}

func (c catItem) isUav() bool {
	return c.layer == "platforms" && (c.role == "uav" || c.role == "recon_uav" || (c.class == "recon" && c.sensor == "air"))
}

type unitRec struct {
	id   string
	kind string
	item catItem
}

func isPlainMap(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

func isIntValue(v any) (int, bool) {
	var f float64
	switch n := v.(type) {
	case json.Number:
		p, err := n.Float64()
		if err != nil {
			return 0, false
		}
		f = p
	case float64:
		f = n
	case int:
		return n, true
	default:
		return 0, false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || math.Trunc(f) != f || f > float64(math.MaxInt) || f < float64(math.MinInt) {
		return 0, false
	}
	return int(f), true
}

func strField(m map[string]any, key string) (string, bool) {
	s, ok := m[key].(string)
	return s, ok
}

// Validate 校验 ORBAT，结果始终是数据。doc 可为 *Doc、map[string]any、[]byte 或 json.RawMessage。
func Validate(doc any, opts ...Options) Result {
	var opt Options
	if len(opts) > 0 {
		opt = opts[0]
	}
	v, err := normalize(doc)
	if err != nil {
		return Result{OK: false, Errors: []protocol.ValidationError{{Code: protocol.ErrType, Path: "$", Message: "ORBAT 必须是可序列化的 JSON 对象"}}}
	}
	_, _, res := analyze(v, opt)
	return res
}

// Compile 校验并编译 ORBAT；非法时返回 *CompileError。
func Compile(doc any, opts ...Options) (*Compiled, error) {
	var opt Options
	if len(opts) > 0 {
		opt = opts[0]
	}
	v, err := normalize(doc)
	if err != nil {
		return nil, &CompileError{Errors: []protocol.ValidationError{{Code: protocol.ErrType, Path: "$", Message: "ORBAT 必须是可序列化的 JSON 对象"}}}
	}
	compiled, _, res := analyze(v, opt)
	if !res.OK {
		return nil, &CompileError{Errors: res.Errors}
	}
	return compiled, nil
}

func analyze(doc any, opts Options) (*Compiled, *Summary, Result) {
	lim, cat, cfgErr := resolveLimits(opts)
	errs := &protocol.Errors{}
	if cfgErr != nil {
		errs.Add(protocol.ErrUnknownRef, "$catalog", cfgErr.Error())
		return nil, nil, resultOf(errs, nil)
	}

	m, ok := isPlainMap(doc)
	if !ok {
		errs.Add(protocol.ErrType, "$", "ORBAT 必须是对象")
		return nil, nil, resultOf(errs, nil)
	}
	if _, exists := m["deployment"]; exists {
		errs.Add(protocol.ErrSchema, "$.deployment", "ORBAT 只定义编成，不含初始部署（R-6.1）")
	}
	version, isVerInt := isIntValue(m["version"])
	if !isVerInt || version < 1 {
		errs.Add(protocol.ErrRange, "$.version", "version 必须是 ≥1 的整数")
	} else if version != Version {
		errs.Add(protocol.ErrVersion, "$.version", fmt.Sprintf("ORBAT version 必须是 %d，收到 %d", Version, version))
	}
	if sideVal, exists := m["side"]; exists {
		side, ok := sideVal.(string)
		if !ok || (side != protocol.SideBlue && side != protocol.SideRed) {
			errs.Add(protocol.ErrEnum, "$.side", "side 必须是 blue|red")
		}
	}
	if countryVal, exists := m["country"]; exists {
		country, ok := countryVal.(string)
		if !ok || len(country) == 0 {
			errs.Add(protocol.ErrType, "$.country", "country 必须是非空字符串（混编可省略）")
		}
	}

	rawUnits, unitsIsArr := m["units"].([]any)
	if m["units"] == nil {
		if _, exists := m["units"]; !exists {
			// JS 中 !Array.isArray(undefined) 也报 TYPE；保持一致
			_ = unitsIsArr
		}
	}
	if !unitsIsArr {
		errs.Add(protocol.ErrType, "$.units", "units 必须是数组")
		return nil, nil, resultOf(errs, nil)
	}
	companiesVal, hasCompanies := m["companies"]
	if !hasCompanies {
		errs.Add(protocol.ErrMissing, "$.companies", "缺少 companies（至少 1 个机动连）")
	} else if _, ok := companiesVal.([]any); !ok {
		errs.Add(protocol.ErrType, "$.companies", "companies 必须是数组")
	}
	companiesRaw, _ := companiesVal.([]any)

	classStats := map[string]ClassStat{}
	for _, cls := range unitClasses {
		classStats[cls] = ClassStat{}
	}
	unitByID := map[string]unitRec{}
	modelCounts := map[string]int{}
	countrySet := map[string]bool{}
	uavStock := map[string]int{}
	byCountry := map[string]int{}
	totalCost := 0.0
	uavCost := 0.0

	for i, raw := range rawUnits {
		p := fmt.Sprintf("$.units[%d]", i)
		obj, ok := isPlainMap(raw)
		if !ok {
			errs.Add(protocol.ErrType, p, "单位必须是对象")
			continue
		}
		_, hasPos := obj["pos"]
		_, hasHex := obj["hex"]
		_, hasDeploy := obj["deploy"]
		if hasPos || hasHex || hasDeploy {
			errs.Add(protocol.ErrSchema, p, "ORBAT 不含初始部署（R-6.1）")
		}
		id, idStr := obj["id"].(string)
		idOK := idStr && len(id) > 0
		dupID := idOK && func() bool { _, exists := unitByID[id]; return exists }()
		if !idOK {
			errs.Add(protocol.ErrMissing, p+".id", "缺少 id")
		} else if dupID {
			errs.Add(protocol.ErrDuplicate, p+".id", "单位 id 重复："+id)
		}
		kind, kindOK := obj["kind"].(string)
		if !kindOK || kind == "" {
			errs.Add(protocol.ErrMissing, p+".kind", "缺少 kind")
			continue
		}
		item, found := findItem(cat, kind)
		if !found {
			errs.Add(protocol.ErrUnknownRef, p+".kind", "目录里没有型号："+kind)
			continue
		}
		if item.layer == "weapons" {
			errs.Add(protocol.ErrInconsistent, p+".kind", "武器条目不能作为编制单位："+kind)
			continue
		}
		if item.available == 0 {
			errs.Add(protocol.ErrInconsistent, p+".kind", "场外资产不进 ORBAT："+kind)
			continue
		}
		if item.isUav() {
			errs.Add(protocol.ErrInconsistent, p+".kind", "无人机平台条目请放进 uav_stock："+kind)
			continue
		}
		if !idOK || dupID {
			continue
		}
		unitByID[id] = unitRec{id: id, kind: kind, item: item}
		modelCounts[kind]++
		st := classStats[item.class]
		st.Count++
		st.CostUSD += item.costUSD
		classStats[item.class] = st
		countrySet[item.country] = true
		byCountry[item.country]++
		totalCost += item.costUSD
	}

	if stockVal, exists := m["uav_stock"]; exists {
		stockMap, isObj := isPlainMap(stockVal)
		if !isObj {
			errs.Add(protocol.ErrType, "$.uav_stock", "uav_stock 必须是 {型号id: 架数}")
		} else {
			models := make([]string, 0, len(stockMap))
			for model := range stockMap {
				models = append(models, model)
			}
			sort.Strings(models)
			for _, model := range models {
				p := "$.uav_stock." + model
				n, intOK := isIntValue(stockMap[model])
				if !intOK || n < 0 {
					errs.Add(protocol.ErrRange, p, "架数必须是 ≥0 的整数")
					continue
				}
				item, found := findItem(cat, model)
				if !found {
					errs.Add(protocol.ErrUnknownRef, p, "目录里没有型号："+model)
					continue
				}
				if !item.isUav() {
					errs.Add(protocol.ErrInconsistent, p, "不是无人机平台条目："+model)
					continue
				}
				if item.available == 0 {
					errs.Add(protocol.ErrInconsistent, p, "场外资产不进 ORBAT："+model)
					continue
				}
				if n == 0 {
					continue
				}
				uavStock[model] += n
				modelCounts[model] += n
				st := classStats[item.class]
				st.CostUSD += float64(n) * item.costUSD
				classStats[item.class] = st
				countrySet[item.country] = true
				totalCost += float64(n) * item.costUSD
				uavCost += float64(n) * item.costUSD
			}
		}
	}

	modelKeys := make([]string, 0, len(modelCounts))
	for kind := range modelCounts {
		modelKeys = append(modelKeys, kind)
	}
	sort.Strings(modelKeys)
	for _, kind := range modelKeys {
		n := modelCounts[kind]
		item, _ := findItem(cat, kind)
		if n > item.available {
			errs.Add(protocol.ErrOversize, "$.units", fmt.Sprintf("型号 %s 数量 %d 超过可用量 %d", kind, n, item.available))
		}
	}

	for _, cls := range unitClasses {
		st := classStats[cls]
		cap, ok := lim.ClassCaps[cls]
		if !ok {
			continue
		}
		if st.Count > cap.Count {
			errs.Add(protocol.ErrOversize, "$.units", fmt.Sprintf("兵种类 %s 数量 %d 超过上限 %d", cls, st.Count, cap.Count))
		}
		if st.CostUSD > cap.CostUSD {
			errs.Add(protocol.ErrOversize, "$.units", fmt.Sprintf("兵种类 %s 造价 %.0f 超过上限 %.0f", cls, st.CostUSD, cap.CostUSD))
		}
	}

	if len(rawUnits) > lim.MaxUnits {
		errs.Add(protocol.ErrOversize, "$.units", fmt.Sprintf("单位总数 %d 超过上限 %d", len(rawUnits), lim.MaxUnits))
	}
	if totalCost > lim.BudgetUSD {
		errs.Add(protocol.ErrOversize, "$", fmt.Sprintf("总造价 %.0f USD 超过预算上限 %.0f USD", totalCost, lim.BudgetUSD))
	}

	assignedCo := map[string]string{}
	companyIDs := map[string]bool{}
	usedHQs := map[string]bool{}

	for i, raw := range companiesRaw {
		p := fmt.Sprintf("$.companies[%d]", i)
		obj, ok := isPlainMap(raw)
		if !ok {
			errs.Add(protocol.ErrType, p, "连队必须是对象")
			continue
		}
		cid, cidOK := obj["id"].(string)
		if !cidOK || cid == "" {
			errs.Add(protocol.ErrMissing, p+".id", "缺少连队 id")
		} else if companyIDs[cid] {
			errs.Add(protocol.ErrDuplicate, p+".id", "连队 id 重复："+cid)
		} else {
			companyIDs[cid] = true
		}

		hqID, hqOK := obj["hq"].(string)
		if !hqOK || hqID == "" {
			errs.Add(protocol.ErrMissing, p+".hq", "缺少连部 id")
		} else {
			u, found := unitByID[hqID]
			if !found {
				errs.Add(protocol.ErrUnknownRef, p+".hq", "连部引用了不存在的单位："+hqID)
			} else {
				if u.item.role != "company_hq" {
					errs.Add(protocol.ErrInconsistent, p+".hq", fmt.Sprintf("连部必须是 company_hq 单位：%s（实际 role=%s）", hqID, u.item.role))
				}
				if usedHQs[hqID] {
					errs.Add(protocol.ErrDuplicate, p+".hq", "连部被多个连队引用："+hqID)
				} else {
					usedHQs[hqID] = true
				}
				if cidOK && cid != "" {
					assignedCo[hqID] = cid
				}
			}
		}

		members := map[string]bool{}
		rawMembers, membersArr := obj["units"].([]any)
		if !membersArr {
			errs.Add(protocol.ErrType, p+".units", "连队 units 必须是数组")
		} else {
			for k, memberVal := range rawMembers {
				pu := fmt.Sprintf("%s.units[%d]", p, k)
				uid, ok := memberVal.(string)
				if !ok || uid == "" {
					errs.Add(protocol.ErrType, pu, "成员必须是单位 id 字符串")
					continue
				}
				u, found := unitByID[uid]
				if !found {
					errs.Add(protocol.ErrUnknownRef, pu, "连队成员不存在："+uid)
					continue
				}
				if hqOK && hqID != "" && uid == hqID {
					errs.Add(protocol.ErrInconsistent, pu, "连部放在 hq 字段，不要重复放进 units")
					continue
				}
				if members[uid] {
					errs.Add(protocol.ErrDuplicate, pu, "连队内成员重复："+uid)
					continue
				}
				if _, exists := assignedCo[uid]; exists {
					errs.Add(protocol.ErrInconsistent, pu, "单位不能同时属于多个连队："+uid)
					continue
				}
				if u.item.role == "company_hq" {
					errs.Add(protocol.ErrInconsistent, pu, "连部不能编入其它连队 units："+uid)
					continue
				}
				members[uid] = true
				if cidOK && cid != "" {
					assignedCo[uid] = cid
				}
			}

			if plVal, hasPl := obj["platoons"]; hasPl {
				pls, plArr := plVal.([]any)
				if !plArr {
					errs.Add(protocol.ErrType, p+".platoons", "platoons 必须是数组")
				} else {
					platoonIDs := map[string]bool{}
					platoonUnits := map[string]bool{}
					for j, plRaw := range pls {
						pp := fmt.Sprintf("%s.platoons[%d]", p, j)
						plObj, ok := isPlainMap(plRaw)
						if !ok {
							errs.Add(protocol.ErrType, pp, "排必须是对象")
							continue
						}
						pid, pidOK := plObj["id"].(string)
						if !pidOK || pid == "" {
							errs.Add(protocol.ErrMissing, pp+".id", "缺少排 id")
						} else if platoonIDs[pid] {
							errs.Add(protocol.ErrDuplicate, pp+".id", "排 id 在连内重复："+pid)
						} else {
							platoonIDs[pid] = true
						}
						plMembers, plMemArr := plObj["units"].([]any)
						if !plMemArr || len(plMembers) == 0 {
							errs.Add(protocol.ErrRange, pp+".units", "排必须有 ≥1 个单位")
							continue
						}
						for k, pv := range plMembers {
							pu := fmt.Sprintf("%s.units[%d]", pp, k)
							uid, ok := pv.(string)
							if !ok || uid == "" {
								errs.Add(protocol.ErrType, pu, "成员必须是单位 id 字符串")
								continue
							}
							if _, exists := unitByID[uid]; !exists {
								errs.Add(protocol.ErrUnknownRef, pu, "排成员不存在："+uid)
								continue
							}
							if !members[uid] {
								errs.Add(protocol.ErrInconsistent, pu, "排成员必须属于本连 units："+uid)
								continue
							}
							if platoonUnits[uid] {
								errs.Add(protocol.ErrDuplicate, pu, "单位重复编入多个排："+uid)
								continue
							}
							platoonUnits[uid] = true
						}
					}
				}
			}
		}
	}
	// 提取干净的 Compiled 编组（只在整体合法时使用）
	compiledCompanies := make([]Company, 0, len(companiesRaw))
	for _, raw := range companiesRaw {
		obj, ok := isPlainMap(raw)
		if !ok {
			continue
		}
		c := Company{}
		c.ID, _ = obj["id"].(string)
		c.HQ, _ = obj["hq"].(string)
		for _, v := range toAnySlice(obj["units"]) {
			if s, ok := v.(string); ok {
				c.Units = append(c.Units, s)
			}
		}
		for _, plRaw := range toAnySlice(obj["platoons"]) {
			if plObj, ok := isPlainMap(plRaw); ok {
				pl := Platoon{}
				pl.ID, _ = plObj["id"].(string)
				for _, v := range toAnySlice(plObj["units"]) {
					if s, ok := v.(string); ok {
						pl.Units = append(pl.Units, s)
					}
				}
				c.Platoons = append(c.Platoons, pl)
			}
		}
		compiledCompanies = append(compiledCompanies, c)
	}

	ids := make([]string, 0, len(unitByID))
	for id := range unitByID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	units := make([]unitRec, 0, len(ids))
	roleCounts := map[string]int{}
	for _, id := range ids {
		u := unitByID[id]
		units = append(units, u)
		roleCounts[u.item.role]++
	}
	totalUnits := len(units)
	infantryCount := classStats["infantry"].Count
	infantryRatio := 0.0
	if totalUnits > 0 {
		infantryRatio = float64(infantryCount) / float64(totalUnits)
	}

	battalionHQ := roleCounts["battalion_hq"]
	if battalionHQ == 0 {
		errs.Add(protocol.ErrMissing, "$.units", "缺少营部（battalion_hq）")
	} else if battalionHQ > 1 {
		errs.Add(protocol.ErrInconsistent, "$.units", fmt.Sprintf("营部只能有 1 个，实际 %d 个", battalionHQ))
	}
	if len(companiesRaw) == 0 {
		errs.Add(protocol.ErrMissing, "$.companies", "至少需要 1 个机动连")
	}
	if roleCounts["supply"] == 0 {
		errs.Add(protocol.ErrMissing, "$.units", "至少需要 1 辆补给车（role=supply）")
	}
	if classStats["recon"].Count == 0 {
		errs.Add(protocol.ErrMissing, "$.units", "至少需要 1 个侦察单位（class=recon）")
	}
	if totalUnits > 0 && infantryRatio+1e-9 < lim.MinInfantryRatio {
		errs.Add(protocol.ErrInconsistent, "$.units", fmt.Sprintf("步兵比例 %.3f 低于下限 %.2f", infantryRatio, lim.MinInfantryRatio))
	}
	if roleCounts["ew_detector"] > roleCounts["ew_jammer"] {
		errs.Add(protocol.ErrInconsistent, "$.units", fmt.Sprintf("探测组数量 %d 不得超过干扰组数量 %d", roleCounts["ew_detector"], roleCounts["ew_jammer"]))
	}

	supportish := classStats["support"].Count + classStats["hq"].Count
	rRatio := 0.0
	if totalUnits > 0 {
		rRatio = float64(supportish) / float64(totalUnits)
	}
	mixed := ComputeMixed(float64(len(countrySet)), rRatio)
	countries := make([]string, 0, len(countrySet))
	for c := range countrySet {
		countries = append(countries, c)
	}
	sort.Strings(countries)
	byModel := map[string]int{}
	for _, k := range modelKeys {
		byModel[k] = modelCounts[k]
	}
	uavCopy := map[string]int{}
	for k, v := range uavStock {
		uavCopy[k] = v
	}
	summary := Summary{
		UnitCount: totalUnits, CostUSD: totalCost, UavCostUSD: uavCost,
		ByClass: classStats, ByCountry: byCountry, ByModel: byModel,
		Countries: countries, Companies: len(companiesRaw),
		InfantryCount: infantryCount, InfantryRatio: infantryRatio,
		UavStock: uavCopy, Mixed: mixed,
	}

	if !errs.OK() {
		return nil, &summary, resultOf(errs, &summary)
	}

	// 编译单位顺序与 JS 一致：保留输入 doc.units 的顺序（按 id 去重后取首次有效项）
	orderedCompiled := make([]CompiledUnit, 0, len(units))
	seen := map[string]bool{}
	for _, raw := range rawUnits {
		obj, ok := isPlainMap(raw)
		if !ok {
			continue
		}
		id, _ := obj["id"].(string)
		kind, _ := obj["kind"].(string)
		if seen[id] {
			continue
		}
		u, ok := unitByID[id]
		if !ok || u.kind != kind {
			continue
		}
		seen[id] = true
		cu := CompiledUnit{
			ID: u.id, Kind: u.kind, Co: assignedCo[u.id],
			Class: u.item.class, Role: u.item.role, Country: u.item.country,
			CostUSD: int(u.item.costUSD), Squad: u.item.squad, Platform: u.item.platform,
		}
		orderedCompiled = append(orderedCompiled, cu)
	}
	compiled := &Compiled{
		Units: orderedCompiled, Companies: compiledCompanies,
		UavStock: uavCopy, Summary: summary, Mixed: mixed,
	}
	return compiled, &summary, resultOf(errs, &summary)
}

func resultOf(errs *protocol.Errors, s *Summary) Result {
	r := errs.Result()
	return Result{OK: r.OK, Errors: r.Errors, Summary: s}
}

func toAnySlice(v any) []any {
	if a, ok := v.([]any); ok {
		return a
	}
	return nil
}

// FormatSummary 返回一行简短摘要供 CLI 打印。
func (s Summary) FormatSummary() string {
	return fmt.Sprintf("%d 单位 / %d 连 / 造价 %.0f USD / 步兵 %.1f%% / 来源国 %s / K=%.3f",
		s.UnitCount, s.Companies, s.CostUSD, s.InfantryRatio*100, strings.Join(s.Countries, "+"), s.Mixed.K)
}
