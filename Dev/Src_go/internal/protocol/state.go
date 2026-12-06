package protocol

import "fmt"

// State（引擎 → bot）的结构校验。对应 RULES.md R-9.1。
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

	Pending *Pending `json:"pending"`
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

// TerrainView 是地形下发。首帧全量，其后仅变化格（R-1.4.6）。
type TerrainView struct {
	Grid  [2]int        `json:"grid"`
	Cells []TerrainCell `json:"cells"`
}

// TerrainCell 是一格的静态地形。
type TerrainCell struct {
	Pos Pos    `json:"pos"`
	T   string `json:"t"`
}

// ObjectiveView 是目标点（R-1.3）。owner 属运行时状态，不写进地图文件。
type ObjectiveView struct {
	ID    string `json:"id"`
	Pos   Pos    `json:"pos"`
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
	validateObjectives(s.Objectives, errs, grid)
	validateWarnings(s.FFWarnings, errs)
	validateRejections(s.Rejections, errs)

	return errs.Result()
}

func validateUnits(units []UnitView, errs *Errors, grid GridSize) {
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

func validateEnemies(list []EnemyView, errs *Errors, grid GridSize) {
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

func validateTerrain(t TerrainView, errs *Errors, grid GridSize) {
	if t.Grid[0] != grid.Cols || t.Grid[1] != grid.Rows {
		errs.Add(ErrInconsistent, "$.terrain.grid",
			fmt.Sprintf("grid 应为 [%d, %d]，收到 [%d, %d]", grid.Cols, grid.Rows, t.Grid[0], t.Grid[1]))
	}
	// cells 允许为空数组（首帧之后只发变化格，R-9.1）。nil 与空数组等价。
}

func validateObjectives(list []ObjectiveView, errs *Errors, grid GridSize) {
	for i := range list {
		o := &list[i]
		p := fmt.Sprintf("$.objectives[%d]", i)
		if o.ID == "" {
			errs.Add(ErrMissing, p+".id", "缺少 id")
		}
		if !o.Pos.InBounds(grid) {
			errs.Add(ErrRange, p+".pos", "pos "+o.Pos.String()+" 越界")
		}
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
