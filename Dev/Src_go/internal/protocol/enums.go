package protocol

// 协议枚举。全部取自 RULES.md，改动前先改规则再改这里。

// 阵营。
const (
	SideBlue = "blue"
	SideRed  = "red"
)

// 相位。当前协议只下发 planning（四相位是引擎内部时序，R-3.0）。
const PhasePlanning = "planning"

// 姿态（R-2.5）。
const (
	PostureMarch  = "march"
	PostureCombat = "combat"
)

// 凝聚力（R-2.4）。
const (
	CohesionFormed = "formed"
	CohesionShaken = "shaken"
	CohesionRout   = "rout"
)

// 步兵形态（R-2.3.1）。
const (
	FormSquad     = "squad"
	FormTeam      = "team"
	FormStraggler = "straggler"
)

// 三级可见性（R-1.4.3）。
const (
	ConfidenceDetected   = "detected"
	ConfidenceIdentified = "identified"
	ConfidenceLastKnown  = "last_known"
)

// 敌方目标粗类（R-1.4.3）。
const (
	EnemyClassInf     = "inf"
	EnemyClassVehicle = "vehicle"
	EnemyClassAir     = "air"
)

// 弹种（R-4.6）。
const (
	AmmoAP        = "ap"
	AmmoHE        = "he"
	AmmoATGM      = "atgm"
	AmmoSmoke     = "smoke"
	AmmoSmallArms = "small_arms"
)

// 传感器等级（R-1.4.1）。
const (
	SensorOptic   = "optic"
	SensorThermal = "thermal"
	SensorRadar   = "radar"
	SensorAir     = "air"
)

// 兵种五类（R-2.2）。
const (
	ClassRecon    = "recon"
	ClassInfantry = "infantry"
	ClassArmor    = "armor"
	ClassSupport  = "support"
	ClassHQ       = "hq"
)

// 目标点归属（R-1.3）。
const (
	OwnerBlue    = "blue"
	OwnerRed     = "red"
	OwnerNeutral = "neutral"
)

// 目标点类别（R-1.3）：控点分按类别取。
const (
	ObjectiveCore   = "core"
	ObjectiveEdge   = "edge"
	ObjectiveHub    = "hub"
	ObjectiveHeight = "height"
)

// 目标指示级别（R-1.4.7）：L1 概略坐标 / L2 精确坐标。
const (
	IntelL1 = "L1"
	IntelL2 = "L2"
)

// intel 来源（R-1.4.7）。
const (
	IntelSourceEWDetect    = "ew_detect"
	IntelSourceCBRadar     = "cb_radar"
	IntelSourceInfDesignate = "inf_designate"
	IntelSourceUAVLoss     = "uav_loss"
)

// 电战单位角色（R-2.9）。
const (
	EWRoleJammer     = "ew_jammer"
	EWRoleDetector   = "ew_detector"
	EWRoleUAVOperator = "uav_operator"
)

// 战机状态（R-9.1）。
const (
	FighterReady   = "ready"
	FighterCooling = "cooling"
	FighterLost    = "lost"
)

// 反炮兵雷达状态（R-4.8 / R-9.1）。
const (
	RadarIntact    = "intact"
	RadarDamaged   = "damaged"
	RadarDestroyed = "destroyed"
)

// 命令类型（R-9.3）。
//
// guide 在 v0.11 改了语义：从「间瞄 / 空袭引导」变成**步兵目视标定，产出 L2 intel**（R-1.4.7），
// 不再提供命中加成——所以命令上只剩一个 target（敌方单位 id）。
// air_strike 保留，但改由营部下达、**不占主行动**（R-2.6）。
const (
	OrderMove         = "move"
	OrderFire         = "fire"
	OrderOverwatch    = "overwatch"
	OrderConceal      = "conceal"
	OrderSupply       = "supply"
	OrderGuide        = "guide"
	OrderIndirectFire = "indirect_fire"
	OrderAirStrike    = "air_strike"
	OrderStrikeRadar  = "strike_radar"
	OrderLaunchUAV    = "launch_uav"
	OrderEWToggle     = "ew_toggle"
	OrderAirDefense   = "air_defense"
	OrderPosture      = "posture"
	OrderAbort        = "abort"
)

// 拒绝原因码（R-9.4）。
const (
	// v1 既有
	RejectFFBlocked        = "FF-BLOCKED"
	RejectNoLOS            = "NO_LOS"
	RejectOutOfRange       = "OUT_OF_RANGE"
	RejectInsufficientAmmo = "INSUFFICIENT_AMMO"
	RejectInvalidPath      = "INVALID_PATH"
	RejectStackFull        = "STACK_FULL"
	RejectC2Delayed        = "C2_DELAYED"
	RejectUnitDestroyed    = "UNIT_DESTROYED"
	RejectConcealFailed    = "CONCEAL_FAILED" // 隐蔽条件不满足（开阔地 / 移动过 / 建制不符），与路径无关

	// v2 新增
	RejectNoIndication   = "NO_INDICATION"    // 远程打击缺 indication 或 intel_id 不存在（禁盲打，R-1.4.7）
	RejectIntelExpired   = "INTEL_EXPIRED"    // 情报已过期（expires_turn < 本回合）
	RejectIntelStale     = "INTEL_STALE"      // L2 目标已移动或已被摧毁
	RejectIntelMismatch  = "INTEL_MISMATCH"   // indication.level 与情报实际级别不符
	RejectL2Blocked      = "L2_BLOCKED"       // 目视标定条件不满足
	RejectNotHQ          = "NOT_HQ"           // 空袭 / 拔雷达不是由本方营部下达
	RejectNoSortie       = "NO_SORTIE"        // 本回合 1 架次已用（空袭与拔雷达合计）
	RejectAirCooldown    = "AIR_COOLDOWN"     // 战机池中没有冷却完毕的战机
	RejectRadarGone      = "RADAR_GONE"       // 目标雷达已被摧毁
	RejectNoADWeapon     = "NO_AD_WEAPON"     // 单位没有 sam 类武器，不能下达 air_defense
	RejectUAVStockEmpty  = "UAV_STOCK_EMPTY"  // 该型号无人机库存为 0
	RejectUAVBusy        = "UAV_BUSY"         // 操作组已有在空无人机、正在整备，或本回合已放飞
	RejectUAVModelMismatch = "UAV_MODEL_MISMATCH" // 型号不归该操作组 controls
	RejectUAVJammed      = "UAV_JAMMED"       // 无人机路径在敌方禁飞区边缘被截断（不告知边界全貌）
	RejectEWBusy         = "EW_BUSY"          // 该电战单位本回合已切换过一次开关
)

// 友伤触发源（R-5.1）。
const (
	FFIndirect = "FF-IND"
	FFAir      = "FF-AIR"
	FFPass     = "FF-PASS"
	FFCQB      = "FF-CQB"
	FFSplash   = "FF-SPLASH"
	FFGuide    = "FF-GUIDE"
	FFMine     = "FF-MINE"
)

var (
	// Sides 对应 SIDE。
	Sides = []string{SideBlue, SideRed}
	// Phases 对应 PHASE。
	Phases = []string{PhasePlanning}
	// Postures 对应 POSTURE。
	Postures = []string{PostureMarch, PostureCombat}
	// Cohesions 对应 COHESION。
	Cohesions = []string{CohesionFormed, CohesionShaken, CohesionRout}
	// Forms 对应 FORM。
	Forms = []string{FormSquad, FormTeam, FormStraggler}
	// Confidences 对应 CONFIDENCE。
	Confidences = []string{ConfidenceDetected, ConfidenceIdentified, ConfidenceLastKnown}
	// EnemyClasses 对应 ENEMY_CLASS。
	EnemyClasses = []string{EnemyClassInf, EnemyClassVehicle, EnemyClassAir}
	// AmmoTypes 对应 AMMO_TYPE。
	AmmoTypes = []string{AmmoAP, AmmoHE, AmmoATGM, AmmoSmoke, AmmoSmallArms}
	// Sensors 对应 SENSOR。
	Sensors = []string{SensorOptic, SensorThermal, SensorRadar, SensorAir}
	// UnitClasses 对应 UNIT_CLASS。
	UnitClasses = []string{ClassRecon, ClassInfantry, ClassArmor, ClassSupport, ClassHQ}
	// ObjectiveOwners 对应 OBJECTIVE_OWNER。
	ObjectiveOwners = []string{OwnerBlue, OwnerRed, OwnerNeutral}
	// ObjectiveKinds 对应 OBJECTIVE_KIND。
	ObjectiveKinds = []string{ObjectiveCore, ObjectiveEdge, ObjectiveHub, ObjectiveHeight}
	// IntelLevels 对应 INTEL_LEVEL。
	IntelLevels = []string{IntelL1, IntelL2}
	// IntelSources 对应 INTEL_SOURCE。
	IntelSources = []string{IntelSourceEWDetect, IntelSourceCBRadar, IntelSourceInfDesignate, IntelSourceUAVLoss}
	// EWRoles 对应 EW_ROLE。
	EWRoles = []string{EWRoleJammer, EWRoleDetector, EWRoleUAVOperator}
	// FighterStatuses 对应 FIGHTER_STATUS。
	FighterStatuses = []string{FighterReady, FighterCooling, FighterLost}
	// RadarStatuses 对应 RADAR_STATUS。
	RadarStatuses = []string{RadarIntact, RadarDamaged, RadarDestroyed}
	// OrderTypes 对应 ORDER_TYPE。
	OrderTypes = []string{
		OrderMove, OrderFire, OrderOverwatch, OrderConceal, OrderSupply,
		OrderGuide, OrderIndirectFire, OrderAirStrike, OrderStrikeRadar,
		OrderLaunchUAV, OrderEWToggle, OrderAirDefense, OrderPosture, OrderAbort,
	}
	// RejectReasons 对应 REJECT_REASON。
	RejectReasons = []string{
		RejectFFBlocked, RejectNoLOS, RejectOutOfRange, RejectInsufficientAmmo,
		RejectInvalidPath, RejectStackFull, RejectC2Delayed, RejectUnitDestroyed,
		RejectConcealFailed,
		RejectNoIndication, RejectIntelExpired, RejectIntelStale, RejectIntelMismatch,
		RejectL2Blocked, RejectNotHQ, RejectNoSortie, RejectAirCooldown, RejectRadarGone,
		RejectNoADWeapon, RejectUAVStockEmpty, RejectUAVBusy, RejectUAVModelMismatch,
		RejectUAVJammed, RejectEWBusy,
	}
	// FFCauses 对应 FF_CAUSE。
	FFCauses = []string{FFIndirect, FFAir, FFPass, FFCQB, FFSplash, FFGuide, FFMine}
)

// IsEnum 判断取值是否在允许集合内。
func IsEnum(value string, set []string) bool {
	for _, s := range set {
		if s == value {
			return true
		}
	}
	return false
}

// EnumHint 把集合渲染成提示用的 "a | b"。
func EnumHint(set []string) string {
	out := ""
	for i, s := range set {
		if i > 0 {
			out += " | "
		}
		out += s
	}
	return out
}

// MainActionTypes 是 R-2.6 的主行动集合：一个基层单位每回合只能选其中一项。
//
// v2 调整：air_strike 移出（改由营部下达、不占主行动）；新增 launch_uav（操作组主行动）
// 与 air_defense（占主行动，需 sam 类武器）。ew_toggle / strike_radar / abort 同样不占主行动。
//
// 表里没列 posture（切换战斗态，R-2.5）与 abort（撤销未结算任务），
// 这两个不占主行动名额。indirect_fire 不在规则表内，但它是炮兵的开火，
// move-or-fire 同样适用，故一并计入。
var MainActionTypes = map[string]bool{
	OrderMove:         true,
	OrderFire:         true,
	OrderOverwatch:    true,
	OrderGuide:        true,
	OrderConceal:      true,
	OrderSupply:       true,
	OrderIndirectFire: true,
	OrderLaunchUAV:    true,
	OrderAirDefense:   true,
}
