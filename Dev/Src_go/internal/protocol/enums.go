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

// 命令类型（R-9.3）。
const (
	OrderMove         = "move"
	OrderFire         = "fire"
	OrderOverwatch    = "overwatch"
	OrderConceal      = "conceal"
	OrderSupply       = "supply"
	OrderIndirectFire = "indirect_fire"
	OrderAirStrike    = "air_strike"
	OrderPosture      = "posture"
	OrderGuide        = "guide"
	OrderAbort        = "abort"
)

// 拒绝原因码（R-9.4）。
const (
	RejectFFBlocked        = "FF-BLOCKED"
	RejectNoLOS            = "NO_LOS"
	RejectOutOfRange       = "OUT_OF_RANGE"
	RejectInsufficientAmmo = "INSUFFICIENT_AMMO"
	RejectInvalidPath      = "INVALID_PATH"
	RejectStackFull        = "STACK_FULL"
	RejectC2Delayed        = "C2_DELAYED"
	RejectUnitDestroyed    = "UNIT_DESTROYED"
	RejectConcealFailed    = "CONCEAL_FAILED"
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
	// OrderTypes 对应 ORDER_TYPE。
	OrderTypes = []string{
		OrderMove, OrderFire, OrderOverwatch, OrderConceal, OrderSupply,
		OrderIndirectFire, OrderAirStrike, OrderPosture, OrderGuide, OrderAbort,
	}
	// RejectReasons 对应 REJECT_REASON。
	RejectReasons = []string{
		RejectFFBlocked, RejectNoLOS, RejectOutOfRange, RejectInsufficientAmmo,
		RejectInvalidPath, RejectStackFull, RejectC2Delayed, RejectUnitDestroyed,
		RejectConcealFailed,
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
// 表里没列 posture（切换战斗态，R-2.5）与 abort（撤销未结算任务），
// 这两个不占主行动名额。indirect_fire 不在规则表内，但它是炮兵的开火，
// move-or-fire 同样适用，故一并计入。
var MainActionTypes = map[string]bool{
	OrderMove:         true,
	OrderFire:         true,
	OrderOverwatch:    true,
	OrderGuide:        true,
	OrderAirStrike:    true,
	OrderConceal:      true,
	OrderSupply:       true,
	OrderIndirectFire: true,
}
