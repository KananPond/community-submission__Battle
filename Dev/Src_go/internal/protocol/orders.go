package protocol

import "fmt"

// Orders（bot → 引擎）的结构校验。对应 RULES.md R-9.2 / R-9.3。
//
// 传入 state 时会做引用检查（单位是否存在、目标是否可见、路径是否从当前位置起步、
// 补给是否相邻）。不传 state 则只做结构检查。

// hqSupplyTargets 是营部一次能补的单位数（R-4.7.1）。
const hqSupplyTargets = 1

// Orders 是一回合的命令集。
type Orders struct {
	Version *int    `json:"version,omitempty"`
	Orders  []Order `json:"orders"`
}

// Order 是单条命令。字段按 type 取用，未用到的留零值/指针。
type Order struct {
	ID   string `json:"id,omitempty"`
	Unit string `json:"unit"`
	Type string `json:"type"`

	// move
	Path []Pos `json:"path,omitempty"`

	// fire
	Target string `json:"target,omitempty"`
	Ammo   string `json:"ammo,omitempty"`

	// overwatch：[起始方位, 结束方位]
	Sector []float64 `json:"sector,omitempty"`

	// supply
	Targets []string `json:"targets,omitempty"`

	// indirect_fire / air_strike
	TargetPos        *Pos  `json:"target_pos,omitempty"`
	Rounds           *int  `json:"rounds,omitempty"`
	AcceptFratricide *bool `json:"accept_fratricide,omitempty"`
	AbortIfWarning   *bool `json:"abort_if_warning,omitempty"`

	// posture
	Value string `json:"value,omitempty"`

	// abort：要撤销的 order_id
	OrderID string `json:"order_id,omitempty"`
}

// ValidateOrders 做结构与引用校验。state 为 nil 时只做结构检查。
func ValidateOrders(payload *Orders, state *State, grid GridSize) Result {
	errs := &Errors{}

	if payload == nil {
		errs.Add(ErrType, "$", "Orders 必须是对象")
		return errs.Result()
	}
	if payload.Version != nil && *payload.Version != ProtocolVersion {
		errs.Add(ErrVersion, "$.version", fmt.Sprintf("协议版本必须是 %d", ProtocolVersion))
	}

	var units map[string]*UnitView
	var enemies map[string]*EnemyView
	if state != nil {
		units = indexUnits(state.Units)
		enemies = indexEnemies(state.VisibleEnemies)
		grid = GridSize{Cols: state.Terrain.Grid[0], Rows: state.Terrain.Grid[1]}
		if grid.Cols == 0 || grid.Rows == 0 {
			grid = DefaultGrid
		}
	}

	seenIDs := make(map[string]bool, len(payload.Orders))
	mainActions := make(map[string]string, len(payload.Orders))

	for i := range payload.Orders {
		o := &payload.Orders[i]
		p := fmt.Sprintf("$.orders[%d]", i)

		if o.ID != "" {
			if seenIDs[o.ID] {
				errs.Add(ErrDuplicate, p+".id", "命令 id 重复："+o.ID)
			} else {
				seenIDs[o.ID] = true
			}
		}
		if o.Unit == "" {
			errs.Add(ErrMissing, p+".unit", "缺少 unit")
			continue
		}
		if !check(IsEnum(o.Type, OrderTypes), errs, ErrEnum, p+".type", "type 必须是 "+EnumHint(OrderTypes)) {
			continue
		}

		var unit *UnitView
		if units != nil {
			unit = units[o.Unit]
			if unit == nil {
				errs.Add(ErrUnknownRef, p+".unit", "单位不存在或已不在场上："+o.Unit)
				continue
			}
		}

		// 单位级禁令：命中后不再做该条命令的其余校验，避免刷出一片重复错误。
		if unit != nil && rejectByUnitState(unit, p, errs) {
			continue
		}

		// 主行动互斥（R-2.6）
		if MainActionTypes[o.Type] {
			if prev, ok := mainActions[o.Unit]; ok {
				errs.Add(ErrInconsistent, p+".type",
					fmt.Sprintf("单位 %s 本回合已选择主行动 %s，不能再下 %s（R-2.6 一个单位每回合只能选一项主行动）",
						o.Unit, prev, o.Type))
			} else {
				mainActions[o.Unit] = o.Type
			}
		}

		switch o.Type {
		case OrderMove:
			validateMove(o, p, grid, unit, errs)
		case OrderFire:
			validateFire(o, p, unit, enemies, errs)
		case OrderOverwatch:
			validateOverwatch(o, p, errs)
		case OrderConceal:
			validateConceal(o, p, unit, errs)
		case OrderSupply:
			validateSupply(o, p, unit, units, errs)
		case OrderIndirectFire:
			validateIndirect(o, p, grid, errs)
		case OrderAirStrike:
			validateTargetPos(o, p, grid, errs)
		case OrderPosture:
			check(IsEnum(o.Value, Postures), errs, ErrEnum, p+".value", "value 必须是 "+EnumHint(Postures))
		case OrderGuide:
			// 无附加字段
		case OrderAbort:
			if o.OrderID == "" {
				errs.Add(ErrMissing, p+".order_id", "abort 必须给出要撤销的 order_id")
			}
		}
	}

	return errs.Result()
}

func indexUnits(list []UnitView) map[string]*UnitView {
	m := make(map[string]*UnitView, len(list))
	for i := range list {
		if list[i].ID != "" {
			m[list[i].ID] = &list[i]
		}
	}
	return m
}

func indexEnemies(list []EnemyView) map[string]*EnemyView {
	m := make(map[string]*EnemyView, len(list))
	for i := range list {
		if list[i].ID != "" {
			m[list[i].ID] = &list[i]
		}
	}
	return m
}

// rejectByUnitState 由 State 里的单位状态直接否决命令。
//
// 两条都是「命令入口就该拒」的硬约束，不该推到引擎结算时才回执：
//   - 散兵不能接受命令、不能开火（R-2.3.7）
//   - rout 单位不接受任何新命令（R-3.5.2）
func rejectByUnitState(unit *UnitView, p string, errs *Errors) bool {
	if unit.Form != nil && *unit.Form == FormStraggler {
		errs.Add(ErrInconsistent, p+".unit", "散兵不能接受任何命令（R-2.3.7）")
		return true
	}
	if unit.Cohesion == CohesionRout {
		errs.Add(ErrInconsistent, p+".unit", "rout 单位不接受任何新命令（R-3.5.2）")
		return true
	}
	return false
}

func validateMove(o *Order, p string, grid GridSize, unit *UnitView, errs *Errors) {
	if len(o.Path) < 2 {
		errs.Add(ErrMissing, p+".path", "move 需要长度 ≥2 的连续格序列")
		return
	}
	for k, pos := range o.Path {
		if !pos.InBounds(grid) {
			errs.Add(ErrRange, fmt.Sprintf("%s.path[%d]", p, k),
				fmt.Sprintf("路径点 %s 越界", pos))
			return
		}
	}
	if ok, idx := IsContiguousPath(o.Path); !ok {
		errs.Add(ErrNotAdjacent, fmt.Sprintf("%s.path[%d]", p, idx),
			"路径必须逐格相邻，不可跳跃（R-9.3）")
	}
	if unit != nil {
		start := o.Path[0]
		if !start.Equal(unit.Pos) {
			errs.Add(ErrInconsistent, p+".path[0]",
				fmt.Sprintf("路径必须从单位当前位置 %s 起步", unit.Pos))
		}
	}
}

func validateFire(o *Order, p string, unit *UnitView, enemies map[string]*EnemyView, errs *Errors) {
	if o.Target == "" {
		errs.Add(ErrMissing, p+".target", "fire 需要 target")
	} else if enemies != nil {
		if _, ok := enemies[o.Target]; !ok {
			errs.Add(ErrUnknownRef, p+".target",
				"目标不可见："+o.Target+"（R-4.1 只能打 detected 及以上）")
		}
	}
	if o.Ammo != "" && !IsEnum(o.Ammo, AmmoTypes) {
		errs.Add(ErrEnum, p+".ammo", "ammo 必须是 "+EnumHint(AmmoTypes))
	}
}

func validateOverwatch(o *Order, p string, errs *Errors) {
	if len(o.Sector) != 2 {
		errs.Add(ErrType, p+".sector", "sector 必须是 [起始方位, 结束方位]")
		return
	}
	a, b := o.Sector[0], o.Sector[1]
	if a < 0 || a > 360 || b < 0 || b > 360 {
		errs.Add(ErrRange, p+".sector", "方位角必须在 0~360 之间")
	}
	if a == b {
		errs.Add(ErrInconsistent, p+".sector", "射界不能退化为一条线，至少要有 1° 扇面")
	}
}

func validateConceal(o *Order, p string, unit *UnitView, errs *Errors) {
	if unit == nil {
		return
	}
	if unit.Form == nil || (*unit.Form != FormSquad && *unit.Form != FormTeam) {
		errs.Add(ErrInconsistent, p+".unit", "conceal 只对步兵班 / 战斗小组有效（R-2.7）")
	}
}

func validateSupply(o *Order, p string, unit *UnitView, units map[string]*UnitView, errs *Errors) {
	if len(o.Targets) == 0 {
		errs.Add(ErrMissing, p+".targets", "supply 需要 targets 数组")
		return
	}
	if unit != nil && unit.Supply == nil {
		errs.Add(ErrInconsistent, p+".unit", "该单位不是补给源（没有 supply 池），不能下达 supply")
	}

	cap := supplyTargetCap(unit)
	if len(o.Targets) > cap {
		errs.Add(ErrRange, p+".targets",
			fmt.Sprintf("一次最多补给 %d 个单位（R-4.7.1：营部 1 个，补给车 %d 个）", cap, MaxSupplyTargets))
	}
	if units == nil || unit == nil {
		return
	}
	for k, tid := range o.Targets {
		target := units[tid]
		if target == nil {
			errs.Add(ErrUnknownRef, fmt.Sprintf("%s.targets[%d]", p, k), "补给目标不存在："+tid)
			continue
		}
		if target.Pos.Equal(unit.Pos) || IsAdjacent(unit.Pos, target.Pos) {
			continue
		}
		errs.Add(ErrNotAdjacent, fmt.Sprintf("%s.targets[%d]", p, k),
			fmt.Sprintf("补给目标 %s 必须与补给源相邻（R-4.7.2）", tid))
	}
}

// supplyTargetCap 返回补给源每回合能补几个（R-4.7.1）。
//
// 协议里没有独立的「营部」标记，靠 kind 区分：营部型号形如 cn_battalion_hq。
// 显式给了 supply_max_targets 的优先——将来加新补给源类型不必改这里。
func supplyTargetCap(unit *UnitView) int {
	if unit == nil {
		return MaxSupplyTargets
	}
	if unit.SupplyMaxTargets != nil {
		return *unit.SupplyMaxTargets
	}
	if hasBattalionHQ(unit.Kind) {
		return hqSupplyTargets
	}
	return MaxSupplyTargets
}

// hasBattalionHQ 判断 kind 是不是营部（形如 cn_battalion_hq）。
func hasBattalionHQ(kind string) bool {
	return contains(kind, "battalion_hq")
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func validateIndirect(o *Order, p string, grid GridSize, errs *Errors) {
	validateTargetPos(o, p, grid, errs)
	if o.Rounds == nil || *o.Rounds < 1 {
		errs.Add(ErrRange, p+".rounds", "rounds 必须是 ≥1 的整数（R-4.6）")
	}
}

func validateTargetPos(o *Order, p string, grid GridSize, errs *Errors) {
	if o.TargetPos == nil {
		errs.Add(ErrType, p+".target_pos", "target_pos 必须是 [col, row]")
		return
	}
	if !o.TargetPos.InBounds(grid) {
		errs.Add(ErrRange, p+".target_pos", "落点 "+o.TargetPos.String()+" 越界")
	}
}
