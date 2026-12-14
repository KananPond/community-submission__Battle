package protocol

import (
	"encoding/json"
	"fmt"
	"strconv"
)

// State（引擎 → bot）的结构校验。对应 RULES.md R-9.1（v2）。
//
// 只做结构与一致性校验，不做规则裁决——"这个单位能不能看见那个敌人"属于引擎的事。

// SuppressionMax 是压制值上限。R-2.4 标【待标定】，暂按归一的 0~1 处理。
const SuppressionMax = 1.0

// Pos 在 JSON 里是 [col,row]。

// State 是一帧完整状态。字段与 R-9.1 一一对应。
type State struct {
	Version        int             `json:"version"`
	Turn           int             `json:"turn"`
	Phase          string          `json:"phase"`
	Side           string          `json:"side"`
	Units          []UnitView      `json:"units"`
	VisibleEnemies []EnemyView     `json:"visible_enemies"`
	Terrain        TerrainView     `json:"terrain"`
	Intel          []IntelView     `json:"intel"`
	UavStock       map[string]int  `json:"uav_stock"`
	Air            *AirView        `json:"air"`
	EnemyAir       *EnemyAirView   `json:"enemy_air"`
	Radars         []RadarView     `json:"radars"`
	Objectives     []ObjectiveView `json:"objectives"`
	FFWarnings     []FFWarning     `json:"friendly_fire_warning"`
	Rejections     []Rejection     `json:"rejections"`
}

// UnitView 是己方单位的可见字段（R-9.1）。全部信息对己方透明。
type UnitView struct {
	ID          string  `json:"id"`
	Kind        string  `json:"kind"`
	Pos         Pos     `json:"pos"`
	Facing      *int    `json:"facing,omitempty"`
	Posture     string  `json:"posture,omitempty"`
	Concealed   *bool   `json:"concealed,omitempty"`
	Suppression float64 `json:"suppression"`
	Cohesion    string  `json:"cohesion,omitempty"`
	InNet       *bool   `json:"in_net"`

	// 步兵形态（R-2.3）。三者必须自洽。
	Form     *string `json:"form,omitempty"`
	Strength *int    `json:"strength,omitempty"`
	Parent   *string `json:"parent,omitempty"`

	// 弹药与补给池。键是弹种，值是发数。
	Ammo   map[string]int `json:"ammo,omitempty"`
	Supply map[string]int `json:"supply,omitempty"`

	// SupplyMaxTargets 由引擎显式给出，协议层不去猜 kind 命名（R-4.7.1）。
	SupplyMaxTargets *int `json:"supply_max_targets,omitempty"`

	// M3 新增字段（R-9.1）：只有对应单位才有，出现就校验形状。
	EW               *EWView `json:"ew,omitempty"`
	EnduranceLeft    *int    `json:"endurance_left,omitempty"`
	Operator         *string `json:"operator,omitempty"`
	LaunchedThisTurn *bool   `json:"launched_this_turn,omitempty"`
	Refit            *int    `json:"refit,omitempty"`

	Pending *Pending `json:"pending"`

	// Active 是上一条已生效的命令（R-3.5.3 惯性）；单位还没执行过任何命令时缺省。
	Active *ActiveView `json:"active,omitempty"`
}

// ActiveView 是 R-3.5.3 的惯性可观测性字段：上一条已生效、可能还没走完的命令。
//
// OrderID 可能是空串——引擎在移动相位里合成的「走一格」片段不对应任何一条命令。
type ActiveView struct {
	OrderID string `json:"order_id"`
	Type    string `json:"type"`
	// StepsLeft 只对 move 有意义：路径里还没走的格数。
	StepsLeft int `json:"steps_left"`
}

// EWView 是电战单位的角色与开机状态（R-2.9）。
type EWView struct {
	Role string `json:"role"`
	On   *bool  `json:"on"`
}

// Pending 是 R-3.5.5 的可观测性字段：命令还在路上时告诉 bot 何时生效。
type Pending struct {
	OrderID   string `json:"order_id"`
	ReadyTurn int    `json:"ready_turn"`
	Delay     int    `json:"delay"`
}

// EnemyView 是敌方单位的迷雾视图（R-1.4.3）。
//
// 只有 identified 才带 kind / facing；detected 只够判断粗类。
type EnemyView struct {
	ID           string `json:"id"`
	Class        string `json:"cls"`
	Pos          Pos    `json:"pos"`
	Confidence   string `json:"confidence"`
	Stale        *bool  `json:"stale"`
	LastSeenTurn *int   `json:"last_seen_turn"`
	Kind         string `json:"kind,omitempty"`
	Facing       *int   `json:"facing,omitempty"`
}

// TerrainView 是地形下发（R-9.1 v2）。
//
// 首帧全量给 rows / road_rows（各 grid.rows 行、每行 grid.cols 个字符），其后每帧只给 changed_rows。
// v1 的 cells 数组作废——150×150 的 {pos,t} 数组约 500KB，逼近单行 1MB 上限（R-8.4）。
// Cells 只用来发现「仍然发了作废字段」，解析出来没有意义。
type TerrainView struct {
	Grid        [2]int            `json:"grid"`
	Rows        []string          `json:"rows,omitempty"`
	RoadRows    []string          `json:"road_rows,omitempty"`
	ChangedRows map[string]string `json:"changed_rows"`
	Cells       json.RawMessage   `json:"cells,omitempty"`
}

// IntelView 是本方持有的目标指示（R-1.4.7）。
//
// Deviation 明确不下发：把已掷出的偏差格数告诉 bot 等于报出真值在哪一圈，L1 就没意义了。
// 实际偏差与方向只写进 replay 的 intel_created 事件。
type IntelView struct {
	ID          string          `json:"id"`
	Level       string          `json:"level"`
	ApproxPos   Pos             `json:"approx_pos"`
	ExpiresTurn *int            `json:"expires_turn"`
	Source      string          `json:"source"`
	TargetID    string          `json:"target_id"`
	Deviation   json.RawMessage `json:"deviation,omitempty"`
}

// AirView 是本方战机池（R-9.1 / R-4.5）。
type AirView struct {
	Fighters     []FighterView `json:"fighters"`
	ACM          *float64      `json:"acm"`
	UsedThisTurn *bool         `json:"used_this_turn"`
}

// FighterView 是单机状态。
type FighterView struct {
	ID           string `json:"id"`
	Status       string `json:"status"`
	CooldownLeft *int   `json:"cooldown_left"`
}

// EnemyAirView 是敌方空中力量：只给数量与 ACM，不给单机冷却（R-9.1）。
type EnemyAirView struct {
	Count    *int            `json:"count"`
	ACM      *float64        `json:"acm"`
	Fighters json.RawMessage `json:"fighters,omitempty"`
}

// RadarView 是反炮兵雷达的状态与累计架次（R-4.8 / R-9.1）。
//
// 摧毁雷达是计分项、4 架次进度双方都要看得见，但雷达是场外资产——点位不下发。
type RadarView struct {
	ID      string          `json:"id"`
	Side    string          `json:"side"`
	Status  string          `json:"status"`
	Sorties *int            `json:"sorties"`
	Pos     json.RawMessage `json:"pos,omitempty"`
}

// ObjectiveView 是目标点（R-1.3）。owner 属运行时状态，不写进地图文件。
type ObjectiveView struct {
	ID    string `json:"id"`
	Pos   Pos    `json:"pos"`
	Kind  string `json:"kind"`
	Owner string `json:"owner"`
}

// FFWarning 是间瞄/空袭的友伤预警（R-5.2）。
type FFWarning struct {
	OrderID            string  `json:"order_id"`
	Cause              string  `json:"cause"`
	FriendliesInRadius int     `json:"friendlies_in_radius"`
	EstimatedPFF       float64 `json:"estimated_p_ff"`
}

// Rejection 是被拒命令的回执（R-9.4）。
type Rejection struct {
	OrderID string `json:"order_id"`
	Reason  string `json:"reason"`
}

// strengthByForm 是步兵形态对应的人数区间（R-2.3.1）。
var strengthByForm = map[string][2]int{
	FormSquad:     {5, SquadFullStrength},
	FormTeam:      {2, 3},
	FormStraggler: {1, 1},
}

// ValidateState 做结构与一致性校验。
func ValidateState(s *State, grid GridSize) Result {
	errs := &Errors{}

	if s == nil {
		errs.Add(ErrType, "$", "State 必须是对象")
		return errs.Result()
	}

	if s.Version != ProtocolVersion {
		errs.Add(ErrVersion, "$.version",
			fmt.Sprintf("协议版本必须是 %d，收到 %d", ProtocolVersion, s.Version))
	}
	if s.Turn < 0 {
		errs.Add(ErrRange, "$.turn", "turn 必须是非负整数")
	}
	check(IsEnum(s.Phase, Phases), errs, ErrEnum, "$.phase", "phase 必须是 "+EnumHint(Phases))
	check(IsEnum(s.Side, Sides), errs, ErrEnum, "$.side", "side 必须是 "+EnumHint(Sides))

	validateUnits(s.Units, errs, grid)
	validateEnemies(s.VisibleEnemies, errs, grid)
	validateTerrain(s.Terrain, errs, grid)
	validateIntel(s.Intel, errs, grid)
	validateUavStock(s.UavStock, errs)
	validateAir(s.Air, errs)
	validateEnemyAir(s.EnemyAir, errs)
	validateRadars(s.Radars, errs)
	validateObjectives(s.Objectives, errs, grid)
	validateWarnings(s.FFWarnings, errs)
	validateRejections(s.Rejections, errs)

	return errs.Result()
}

func validateUnits(units []UnitView, errs *Errors, grid GridSize) {
	if units == nil {
		errs.Add(ErrType, "$.units", "units 必须是数组")
		return
	}
	seen := make(map[string]bool, len(units))
	for i := range units {
		u := &units[i]
		p := fmt.Sprintf("$.units[%d]", i)

		if u.ID == "" {
			errs.Add(ErrMissing, p+".id", "单位缺少 id")
		} else if seen[u.ID] {
			errs.Add(ErrDuplicate, p+".id", "单位 id 重复："+u.ID)
		} else {
			seen[u.ID] = true
		}

		if u.Kind == "" {
			errs.Add(ErrMissing, p+".kind", "单位缺少 kind")
		}

		if !u.Pos.InBounds(grid) {
			errs.Add(ErrRange, p+".pos",
				fmt.Sprintf("pos %s 越界（%d×%d）", u.Pos, grid.Cols, grid.Rows))
		}

		if u.Facing != nil && (*u.Facing < 0 || *u.Facing > 359) {
			errs.Add(ErrRange, p+".facing", "facing 必须是 0~359 的整数")
		}
		if u.Posture != "" && !IsEnum(u.Posture, Postures) {
			errs.Add(ErrEnum, p+".posture", "posture 必须是 "+EnumHint(Postures))
		}
		if u.Cohesion != "" && !IsEnum(u.Cohesion, Cohesions) {
			errs.Add(ErrEnum, p+".cohesion", "cohesion 必须是 "+EnumHint(Cohesions))
		}
		if u.InNet == nil {
			errs.Add(ErrType, p+".in_net", "in_net 必须是布尔值")
		}
		if u.Suppression < 0 || u.Suppression > SuppressionMax {
			errs.Add(ErrRange, p+".suppression",
				fmt.Sprintf("suppression 必须是 0~%g 的数", SuppressionMax))
		}

		validateForm(u, p, errs)
		validateAmmo(u.Ammo, p+".ammo", errs, false)
		validateAmmo(u.Supply, p+".supply", errs, true)
		validateSupplyCap(u, p, errs)
		validatePending(u.Pending, p+".pending", errs)
		validateActive(u.Active, p+".active", errs)
		validateM3UnitFields(u, p, errs)
	}
}

// validateM3UnitFields 校验 M3 新增的单位字段（R-9.1）：电战 / 无人机 / 操作组。
//
// 都是「只有对应单位才有」的可选字段：出现就校验形状，不出现不管——协议层不猜 kind 命名。
func validateM3UnitFields(u *UnitView, p string, errs *Errors) {
	if u.EW != nil {
		check(IsEnum(u.EW.Role, EWRoles), errs, ErrEnum, p+".ew.role", "role 必须是 "+EnumHint(EWRoles))
		if u.EW.On == nil {
			errs.Add(ErrMissing, p+".ew.on", "ew 缺少 on（开机状态）")
		}
	}
	if u.EnduranceLeft != nil && *u.EnduranceLeft < 0 {
		errs.Add(ErrRange, p+".endurance_left", "endurance_left 必须是非负整数（无人机滞空剩余回合）")
	}
	if u.Operator != nil && *u.Operator == "" {
		errs.Add(ErrType, p+".operator", "operator 必须是非空字符串（无人机所属操作组 id）")
	}
	if u.Refit != nil && *u.Refit < 0 {
		errs.Add(ErrRange, p+".refit", "refit 必须是非负整数（操作组整备剩余回合）")
	}
}

// validateSupplyCap 检查补给源每回合可补几个单位（R-4.7.1：营部 1 个、补给车 3 个）。
func validateSupplyCap(u *UnitView, p string, errs *Errors) {
	hasPool := u.Supply != nil
	if u.SupplyMaxTargets == nil {
		if hasPool {
			errs.Add(ErrMissing, p+".supply_max_targets",
				"有 supply 池就必须给 supply_max_targets（营部 1、补给车 3，R-4.7.1）")
		}
		return
	}
	if *u.SupplyMaxTargets < 1 || *u.SupplyMaxTargets > MaxSupplyTargets {
		errs.Add(ErrRange, p+".supply_max_targets",
			fmt.Sprintf("supply_max_targets 必须是 1~%d 的整数（R-4.7.1）", MaxSupplyTargets))
		return
	}
	if !hasPool {
		errs.Add(ErrInconsistent, p+".supply_max_targets", "没有 supply 池的单位不应带 supply_max_targets")
	}
}

// validateForm 检查步兵的 form / strength / parent 三者自洽（R-2.3）。
func validateForm(u *UnitView, p string, errs *Errors) {
	if u.Form == nil && u.Strength == nil {
		return // 非步兵单位（车辆、火炮、补给车）
	}
	if u.Form == nil {
		errs.Add(ErrMissing, p+".form", "给了 strength 就必须给 form")
		return
	}
	if !IsEnum(*u.Form, Forms) {
		errs.Add(ErrEnum, p+".form", "form 必须是 "+EnumHint(Forms))
		return
	}
	if u.Strength == nil {
		errs.Add(ErrMissing, p+".strength", "步兵单位必须给 strength（当前人数）")
		return
	}
	if *u.Strength < 1 {
		errs.Add(ErrRange, p+".strength", "strength 必须是 ≥1 的整数")
		return
	}

	rng := strengthByForm[*u.Form]
	if *u.Strength < rng[0] || *u.Strength > rng[1] {
		errs.Add(ErrInconsistent, p+".strength",
			fmt.Sprintf("form=%s 的人数应为 %d~%d，收到 %d（R-2.3.1）", *u.Form, rng[0], rng[1], *u.Strength))
	}

	if *u.Form == FormSquad {
		if u.Parent != nil {
			errs.Add(ErrInconsistent, p+".parent", "form=squad 不应带 parent")
		}
		return
	}
	if u.Parent == nil || *u.Parent == "" {
		errs.Add(ErrMissing, p+".parent", fmt.Sprintf("form=%s 必须指回原班 parent", *u.Form))
	}
}

// validateAmmo 检查 ammo / supply 都是「弹种 → 非负整数」。supply 允许为空。
func validateAmmo(obj map[string]int, p string, errs *Errors, allowEmpty bool) {
	if obj == nil {
		return
	}
	if len(obj) == 0 && !allowEmpty {
		errs.Add(ErrInconsistent, p, "弹药对象不能为空")
	}
	for k, v := range obj {
		if !IsEnum(k, AmmoTypes) {
			errs.Add(ErrEnum, p+"."+k, "未知弹种，应为 "+EnumHint(AmmoTypes))
			continue
		}
		if v < 0 {
			errs.Add(ErrRange, p+"."+k, "弹药数是 ≥0 的整数")
		}
	}
}

func validatePending(pending *Pending, p string, errs *Errors) {
	if pending == nil {
		return
	}
	if pending.OrderID == "" {
		errs.Add(ErrMissing, p+".order_id", "pending 缺少 order_id")
	}
	if pending.ReadyTurn < 0 {
		errs.Add(ErrRange, p+".ready_turn", "ready_turn 必须是非负整数")
	}
	if pending.Delay < 0 {
		errs.Add(ErrRange, p+".delay", "delay 必须是非负整数")
	}
}

func validateActive(active *ActiveView, p string, errs *Errors) {
	if active == nil {
		return
	}
	check(IsEnum(active.Type, OrderTypes), errs, ErrEnum, p+".type", "type 必须是 "+EnumHint(OrderTypes))
	if active.StepsLeft < 0 {
		errs.Add(ErrRange, p+".steps_left", "steps_left 必须是非负整数")
	}
}

func validateEnemies(list []EnemyView, errs *Errors, grid GridSize) {
	if list == nil {
		errs.Add(ErrType, "$.visible_enemies", "visible_enemies 必须是数组")
		return
	}
	seen := make(map[string]bool, len(list))
	for i := range list {
		e := &list[i]
		p := fmt.Sprintf("$.visible_enemies[%d]", i)

		if e.ID == "" {
			errs.Add(ErrMissing, p+".id", "缺少 id")
		} else if seen[e.ID] {
			errs.Add(ErrDuplicate, p+".id", "敌方 id 重复："+e.ID)
		} else {
			seen[e.ID] = true
		}

		if !e.Pos.InBounds(grid) {
			errs.Add(ErrRange, p+".pos", "pos "+e.Pos.String()+" 越界")
		}

		check(IsEnum(e.Class, EnemyClasses), errs, ErrEnum, p+".cls", "cls 必须是 "+EnumHint(EnemyClasses))
		confOK := check(IsEnum(e.Confidence, Confidences), errs, ErrEnum, p+".confidence",
			"confidence 必须是 "+EnumHint(Confidences))
		if e.Stale == nil {
			errs.Add(ErrType, p+".stale", "stale 必须是布尔值")
		}
		if confOK && e.Stale != nil {
			if e.Confidence == ConfidenceLastKnown && !*e.Stale {
				errs.Add(ErrInconsistent, p+".stale", "confidence=last_known 时 stale 必须为 true")
			}
			if e.Confidence != ConfidenceLastKnown && *e.Stale {
				errs.Add(ErrInconsistent, p+".confidence", "stale=true 时 confidence 必须是 last_known")
			}
		}
		if e.LastSeenTurn == nil || *e.LastSeenTurn < 0 {
			errs.Add(ErrRange, p+".last_seen_turn", "last_seen_turn 必须是非负整数")
		}
	}
}

// validateTerrain 校验 v2 的行字符串地形（R-9.1）。
//
// 只校验形状：地形代码里含烟幕这类动态层，RULES 没给它的字符编码，协议层不去猜。
func validateTerrain(t TerrainView, errs *Errors, grid GridSize) {
	if t.Grid[0] != grid.Cols || t.Grid[1] != grid.Rows {
		errs.Add(ErrInconsistent, "$.terrain.grid",
			fmt.Sprintf("grid 应为 [%d, %d]，收到 [%d, %d]", grid.Cols, grid.Rows, t.Grid[0], t.Grid[1]))
	}

	if t.Cells != nil {
		errs.Add(ErrSchema, "$.terrain.cells", "v2 起地形按行字符串下发，cells 已作废（R-9.1）")
	}

	hasRows := t.Rows != nil
	hasRoadRows := t.RoadRows != nil
	// 首帧全量是 rows + road_rows 一起给；只给一半等于让 bot 拿不到道路叠加层。
	if hasRows && !hasRoadRows {
		errs.Add(ErrMissing, "$.terrain.road_rows", "首帧全量地形必须同时给 rows 与 road_rows（R-9.1）")
	}
	if hasRoadRows && !hasRows {
		errs.Add(ErrMissing, "$.terrain.rows", "给了 road_rows 就必须同时给 rows（R-9.1）")
	}
	if hasRows {
		validateRowStrings(t.Rows, "$.terrain.rows", "rows", errs, grid)
	}
	if hasRoadRows {
		validateRowStrings(t.RoadRows, "$.terrain.road_rows", "road_rows", errs, grid)
	}

	if !hasRows && t.ChangedRows == nil {
		errs.Add(ErrMissing, "$.terrain.changed_rows", "地形不能为空：首帧给 rows / road_rows，其后给 changed_rows（R-9.1）")
	}
	validateChangedRows(t.ChangedRows, errs, grid)
}

// validateRowStrings 校验一组「每行一个字符串」的整行数据。
func validateRowStrings(list []string, p, label string, errs *Errors, grid GridSize) {
	if len(list) != grid.Rows {
		errs.Add(ErrInconsistent, p, fmt.Sprintf("%s 应为 %d 行，收到 %d 行", label, grid.Rows, len(list)))
	}
	for r, row := range list {
		if len([]rune(row)) != grid.Cols {
			errs.Add(ErrInconsistent, fmt.Sprintf("%s[%d]", p, r),
				fmt.Sprintf("每行应为 %d 个字符，收到 %d 个", grid.Cols, len([]rune(row))))
		}
	}
}

// validateChangedRows 校验 {行号: "整行字符串"}，只含发生变化的行（烟幕生灭、建筑损毁）。
func validateChangedRows(obj map[string]string, errs *Errors, grid GridSize) {
	if obj == nil {
		return
	}
	p := "$.terrain.changed_rows"
	for k, row := range obj {
		r, ok := parseRowIndex(k)
		if !ok || r >= grid.Rows {
			errs.Add(ErrRange, p+"."+k, fmt.Sprintf("行号必须是 0~%d 的整数", grid.Rows-1))
			continue
		}
		if len([]rune(row)) != grid.Cols {
			errs.Add(ErrInconsistent, p+"."+k,
				fmt.Sprintf("变化行应为 %d 个字符，收到 %d 个", grid.Cols, len([]rune(row))))
		}
	}
}

// parseRowIndex 只接受纯数字键（对应 JS 的 /^\d+$/）。
func parseRowIndex(k string) (int, bool) {
	if k == "" {
		return 0, false
	}
	for _, c := range k {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(k)
	if err != nil {
		return 0, false
	}
	return n, true
}

// validateIntel 校验本方持有的全部目标指示（R-1.4.7）。
func validateIntel(list []IntelView, errs *Errors, grid GridSize) {
	if list == nil {
		errs.Add(ErrType, "$.intel", "intel 必须是数组")
		return
	}
	seen := make(map[string]bool, len(list))
	for i := range list {
		it := &list[i]
		p := fmt.Sprintf("$.intel[%d]", i)

		if it.ID == "" {
			errs.Add(ErrMissing, p+".id", "缺少 id")
		} else if seen[it.ID] {
			errs.Add(ErrDuplicate, p+".id", "intel id 重复："+it.ID)
		} else {
			seen[it.ID] = true
		}

		check(IsEnum(it.Level, IntelLevels), errs, ErrEnum, p+".level", "level 必须是 "+EnumHint(IntelLevels))
		if !it.ApproxPos.InBounds(grid) {
			errs.Add(ErrRange, p+".approx_pos", "approx_pos "+it.ApproxPos.String()+" 越界")
		}
		if it.ExpiresTurn == nil || *it.ExpiresTurn < 0 {
			errs.Add(ErrRange, p+".expires_turn", "expires_turn 必须是非负整数")
		}
		check(IsEnum(it.Source, IntelSources), errs, ErrEnum, p+".source", "source 必须是 "+EnumHint(IntelSources))
		if it.TargetID == "" {
			errs.Add(ErrMissing, p+".target_id", "缺少 target_id（情报指向的敌方单位 id）")
		}
		if it.Deviation != nil {
			errs.Add(ErrSchema, p+".deviation", "已掷出的偏差不下发到 State（R-1.4.7 口径修订）")
		}
	}
}

// validateUavStock 校验本方各无人机型号的剩余库存（R-2.9）：型号 id → 剩余架数。空对象合法。
func validateUavStock(stock map[string]int, errs *Errors) {
	if stock == nil {
		errs.Add(ErrType, "$.uav_stock", "uav_stock 必须是对象 {型号id: 剩余架数}")
		return
	}
	for model, n := range stock {
		if n < 0 {
			errs.Add(ErrRange, "$.uav_stock."+model, "剩余架数必须是 ≥0 的整数")
		}
	}
}

// validateAir 校验本方战机池（R-9.1 / R-4.5）。
func validateAir(air *AirView, errs *Errors) {
	if air == nil {
		errs.Add(ErrType, "$.air", "air 必须是对象")
		return
	}
	if air.Fighters == nil {
		errs.Add(ErrType, "$.air.fighters", "fighters 必须是数组")
	} else {
		seen := make(map[string]bool, len(air.Fighters))
		for i := range air.Fighters {
			f := &air.Fighters[i]
			p := fmt.Sprintf("$.air.fighters[%d]", i)
			if f.ID == "" {
				errs.Add(ErrMissing, p+".id", "缺少 id")
			} else if seen[f.ID] {
				errs.Add(ErrDuplicate, p+".id", "战机 id 重复："+f.ID)
			} else {
				seen[f.ID] = true
			}
			check(IsEnum(f.Status, FighterStatuses), errs, ErrEnum, p+".status",
				"status 必须是 "+EnumHint(FighterStatuses))
			if f.CooldownLeft == nil || *f.CooldownLeft < 0 {
				errs.Add(ErrRange, p+".cooldown_left", "cooldown_left 必须是非负整数")
			}
		}
	}
	if air.ACM == nil {
		errs.Add(ErrType, "$.air.acm", "acm 必须是数")
	}
	if air.UsedThisTurn == nil {
		errs.Add(ErrType, "$.air.used_this_turn", "used_this_turn 必须是布尔值")
	}
}

// validateEnemyAir 校验敌方空中力量：只给数量与 ACM（R-9.1）。
func validateEnemyAir(enemyAir *EnemyAirView, errs *Errors) {
	if enemyAir == nil {
		errs.Add(ErrType, "$.enemy_air", "enemy_air 必须是对象 {count, acm}")
		return
	}
	if enemyAir.Count == nil || *enemyAir.Count < 0 {
		errs.Add(ErrRange, "$.enemy_air.count", "count 必须是非负整数")
	}
	if enemyAir.ACM == nil {
		errs.Add(ErrType, "$.enemy_air.acm", "acm 必须是数")
	}
	if enemyAir.Fighters != nil {
		errs.Add(ErrSchema, "$.enemy_air.fighters", "敌方只给数量与 ACM，不给单机冷却（R-9.1）")
	}
}

// validateRadars 校验双方反炮兵雷达的状态与累计架次（R-4.8 / R-9.1）。
func validateRadars(list []RadarView, errs *Errors) {
	if list == nil {
		errs.Add(ErrType, "$.radars", "radars 必须是数组")
		return
	}
	seen := make(map[string]bool, len(list))
	for i := range list {
		r := &list[i]
		p := fmt.Sprintf("$.radars[%d]", i)

		if r.ID == "" {
			errs.Add(ErrMissing, p+".id", "缺少 id")
		} else if seen[r.ID] {
			errs.Add(ErrDuplicate, p+".id", "雷达 id 重复："+r.ID)
		} else {
			seen[r.ID] = true
		}
		check(IsEnum(r.Side, Sides), errs, ErrEnum, p+".side", "side 必须是 "+EnumHint(Sides))
		check(IsEnum(r.Status, RadarStatuses), errs, ErrEnum, p+".status",
			"status 必须是 "+EnumHint(RadarStatuses))
		if r.Sorties == nil || *r.Sorties < 0 || *r.Sorties > 4 {
			errs.Add(ErrRange, p+".sorties", "sorties 必须是 0~4 的整数（累计架次，R-4.8）")
		}
		if r.Pos != nil {
			errs.Add(ErrSchema, p+".pos", "雷达是场外资产，点位不下发（R-9.1）")
		}
	}
}

func validateObjectives(list []ObjectiveView, errs *Errors, grid GridSize) {
	if list == nil {
		errs.Add(ErrType, "$.objectives", "objectives 必须是数组")
		return
	}
	for i := range list {
		o := &list[i]
		p := fmt.Sprintf("$.objectives[%d]", i)
		if o.ID == "" {
			errs.Add(ErrMissing, p+".id", "缺少 id")
		}
		if !o.Pos.InBounds(grid) {
			errs.Add(ErrRange, p+".pos", "pos "+o.Pos.String()+" 越界")
		}
		check(IsEnum(o.Kind, ObjectiveKinds), errs, ErrEnum, p+".kind", "kind 必须是 "+EnumHint(ObjectiveKinds))
		check(IsEnum(o.Owner, ObjectiveOwners), errs, ErrEnum, p+".owner",
			"owner 必须是 "+EnumHint(ObjectiveOwners))
	}
}

func validateWarnings(list []FFWarning, errs *Errors) {
	for i := range list {
		w := &list[i]
		p := fmt.Sprintf("$.friendly_fire_warning[%d]", i)
		if w.OrderID == "" {
			errs.Add(ErrMissing, p+".order_id", "缺少 order_id")
		}
		check(IsEnum(w.Cause, FFCauses), errs, ErrEnum, p+".cause", "cause 必须是 "+EnumHint(FFCauses))
		if w.FriendliesInRadius < 0 {
			errs.Add(ErrRange, p+".friendlies_in_radius", "必须是非负整数")
		}
		if w.EstimatedPFF < 0 || w.EstimatedPFF > 1 {
			errs.Add(ErrRange, p+".estimated_p_ff", "必须是 0~1 的数")
		}
	}
}

func validateRejections(list []Rejection, errs *Errors) {
	for i := range list {
		r := &list[i]
		p := fmt.Sprintf("$.rejections[%d]", i)
		if r.OrderID == "" {
			errs.Add(ErrMissing, p+".order_id", "缺少 order_id")
		}
		check(IsEnum(r.Reason, RejectReasons), errs, ErrEnum, p+".reason", "reason 必须是 "+EnumHint(RejectReasons))
	}
}
