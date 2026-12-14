package sim

import "math"

// 全部「可调数字」的唯一住处。
//
// 为什么要单独一个文件：RULES.md 里带【待标定】的数值有十几处，
// 散在算子代码里就没法调平衡了。这里每个数都标了**规则条款号**与**标定状态**：
//
//	Rules   —— 规则书直接给了数，照抄，不许改（改要先改规则）
//	TBD     —— 规则书标了【待标定】，这里是暂定值，调平衡只动这些
//	Derived —— 由规则书的两条数推出来的（如 MP = 速度 ÷ 12），也属待标定
//
// 换句话说：**算子代码里不许出现裸数字**。想改手感，只改这个文件。

// Tuned 是标定状态。
type Tuned string

const (
	Rules   Tuned = "RULES"
	TBD     Tuned = "TBD"
	Derived Tuned = "DERIVED"
)

// Schedule 是回合结构（R-7.1：一局 60 回合，3 个阶段 × 20 回合）。
// 阶段只是赛程分段——不重置状态、**不参与计分**，计分只在第 60 回合结束后结算一次。
var Schedule = struct {
	Stages        int
	TurnsPerStage int
}{
	Stages:        3,
	TurnsPerStage: 20,
}

// Deploy 是进场区（R-1.5）：南北缘各 6 行。
var Deploy = struct {
	EntryRows int
}{
	EntryRows: 6,
}

// Movement 是机动（R-1.2 / R-2.5 / R-2.8）。
var Movement = struct {
	// FootMP 步兵每回合移动力：3 格 = 300m。TBD
	FootMP float64
	// VehicleMP 车辆 MP = clamp(min, max, round(speed_kmh / divisor))。DERIVED
	VehicleMPDivisor float64
	VehicleMPMin     float64
	VehicleMPMax     float64
	// MarchBonus 行军态机动加成（R-2.5「机动加成」）。TBD
	MarchBonus float64
	// DamagedPenalty 受损车辆机动折半。TBD
	DamagedPenalty float64
	// SuppressionPenalty 压制对机动的削减：×(1 - k×suppression)。R-2.4。TBD
	SuppressionPenalty float64
	// WaterPassableOnlyAmphibious 涉水判定：只有 amphibious 能进 W。RULES
	WaterPassableOnlyAmphibious bool
}{
	FootMP:                        3,
	VehicleMPDivisor:              12,
	VehicleMPMin:                  4,
	VehicleMPMax:                  10,
	MarchBonus:                    1.5,
	DamagedPenalty:                0.5,
	SuppressionPenalty:            0.5,
	WaterPassableOnlyAmphibious:   true,
}

// DetectionRange 是一级传感器的四档发现距离（格）。
type DetectionRange struct {
	InfStill int
	InfMove  int
	VehStill int
	VehMove  int
}

// Detection 是侦察（R-1.4.1 发现距离表、R-1.4.2 距离修正、R-1.4.5 滞后与过期）。
// 表里的数字是规则给定的，照抄。
var Detection = struct {
	// Range 按传感器分档
	Range map[string]DetectionRange
	// TargetInForest / TargetInBuilding 是 R-1.4.2 的目标所在格距离乘数
	TargetInForest   map[string]float64
	TargetInBuilding map[string]float64
	// ObserverOnHighGround 观察者在高地 +2 格
	ObserverOnHighGround int
	// IdentifyFactor 是 identified 门槛：距离 ≤ 发现距离 × 2/3
	IdentifyFactor float64
	// Hysteresis 是 R-1.4.5 的滞后：上回合已发现的，超出 20% 以内仍保持
	Hysteresis float64
	// MemoryTurns 是 last_known 保留回合数
	MemoryTurns int
	// ConcealedOpticRange 是 R-2.7 隐蔽：只有同格或相邻能发现
	ConcealedOpticRange int
	// AirBlindTerrain 是 R-2.9 顶部遮蔽：air 传感器看不到这些格内部
	AirBlindTerrain []string
}{
	Range: map[string]DetectionRange{
		"optic":   {InfStill: 5, InfMove: 7, VehStill: 8, VehMove: 11},
		"thermal": {InfStill: 8, InfMove: 10, VehStill: 12, VehMove: 15},
		"radar":   {InfStill: 0, InfMove: 2, VehStill: 6, VehMove: 16},
		"air":     {InfStill: 12, InfMove: 12, VehStill: 16, VehMove: 16},
	},
	TargetInForest:       map[string]float64{"optic": 0.4, "thermal": 0.7, "radar": 1, "air": 1},
	TargetInBuilding:     map[string]float64{"optic": 0.3, "thermal": 0.6, "radar": 1, "air": 1},
	ObserverOnHighGround: 2,
	IdentifyFactor:       2.0 / 3.0,
	Hysteresis:           1.2,
	MemoryTurns:          3,
	ConcealedOpticRange:  2,
	AirBlindTerrain:      []string{"U", "F"},
}

// Hit 是命中（R-4.1）。
//
// 规则要求**表格化 CRT（目标类型 × 距离 × 地形）**，不做连续公式，
// 所以这里就是一张表 + 一组乘算修正。数值全部 TBD。
// 标定意图：一个满编班在持续直射下 3~5 回合失去战斗力，
// 一辆坦克挨 2~3 发同代 APFSDS 该出结果。
var Hit = struct {
	// Bands 射程段上限（占武器射程的比例）
	Bands [4]float64
	// CRT 基础命中率，键是 inf / vehicle / air，值是四个射程段。
	// **一次「直射」是若干个射手的齐射**，见 shotsOf。
	CRT map[string][4]float64
	// Mod 乘算修正
	Mod struct {
		MarchTarget       float64 // 目标行军态（R-2.5：被拦截火力命中率显著上升）
		DetectedOnly      float64 // 只到 detected：面积目标，不可瞄弱点（R-4.1）
		LastKnown         float64 // last_known：只能压制射击（R-1.4.5）
		ShooterSuppressed float64 // 射手压制满值时命中折减（R-2.4）
		Cover             [4]float64
		Concealed         float64
		Hasty             float64 // 机会射击：仓促开火（R-3.2）
		Guided            float64 // 制导武器（ATGM/SAM）
		CQB               float64 // 同格混战里直射不适用（R-4.4）
	}
	// Clamp 命中率上下限，避免出现必中/必失
	Clamp [2]float64
}{
	Bands: [4]float64{0.25, 0.5, 0.75, 1.0},
	CRT: map[string][4]float64{
		"inf":     {0.72, 0.58, 0.42, 0.26},
		"vehicle": {0.8, 0.66, 0.5, 0.3},
		"air":     {0.45, 0.38, 0.3, 0.2},
	},
	Mod: struct {
		MarchTarget       float64
		DetectedOnly      float64
		LastKnown         float64
		ShooterSuppressed float64
		Cover             [4]float64
		Concealed         float64
		Hasty             float64
		Guided            float64
		CQB               float64
	}{
		MarchTarget:       1.3,
		DetectedOnly:      0.85,
		LastKnown:         0.3,
		ShooterSuppressed: 0.55,
		Cover:             [4]float64{1.0, 0.9, 0.75, 0.55},
		Concealed:         0.55,
		Hasty:             0.85,
		Guided:            1.15,
		CQB:               0,
	},
	Clamp: [2]float64{0.03, 0.95},
}

// Pen 是穿甲（R-4.2）。
//
//	p_pen = clamp(lo, hi, 0.5 + slope × log2(穿深 / 装甲))
//
// 侧后命中额外加成——「侧后命中穿透概率显著提高」。
var Pen = struct {
	Slope float64
	Clamp [2]float64
	// FaceBonus 命中面加成
	FaceBonus map[string]float64
	// Unarmored 是明确无装甲（special: unarmored，如卡车）时的穿透概率
	Unarmored float64
	// UnknownArmor 是**装甲数据缺失**（armor_mm: null）时的兜底毫米数。
	// 注意这和「无装甲」是两件事：缺数据不等于纸糊，兜底给 10mm 轻装甲。
	UnknownArmor float64
	// 朝向装甲的扇区：±FrontArc 为正面，其余到 ±SideArc 为侧面，再外为后面
	FrontArc float64
	SideArc  float64
}{
	Slope:        0.35,
	Clamp:        [2]float64{0.05, 0.95},
	FaceBonus:    map[string]float64{"front": 0, "side": 0.12, "rear": 0.22},
	Unarmored:    1.0,
	UnknownArmor: 10,
	FrontArc:     45,
	SideArc:      135,
}

// Damage 是毁伤（R-4.3 / R-2.3.2）。
//
// 车辆走「穿透即可能被毁」，步兵走「减员」，两者都不设 HP 条——
// 规则里没有 HP 概念，只有人数和「被击毁」。
var Damage = struct {
	// KillOnPen 穿透后的直接击毁概率，按弹种
	KillOnPen map[string]float64
	// DamagedOnPen 未击毁但已穿透 → 记为 damaged（机动减半）
	DamagedOnPen bool
	// HeVsConcealed 破甲弹对建筑内步兵的乘数（R-2.7：HE/面杀伤 ×1.2）
	HeVsConcealed float64
	// ApVsConcealed 隐蔽目标被直射 AP 无效（R-2.7）
	ApVsConcealed float64
	// InfLethality 是每「命中」造成的伤亡期望系数，按弹种
	InfLethality map[string]float64
	// HeCaliber 是 HE 口径缩放：lethality × clamp(min, max, caliber_mm / divisor)
	HeCaliberDivisor float64
	HeCaliberMin     float64
	HeCaliberMax     float64
	// CoverFactor 掩体对减员的折减，按 coverRank 0..3
	CoverFactor [4]float64
	// ConcealedVsIndirect 隐蔽单位挨间瞄/空袭的毁伤与压制乘数（R-2.7）
	ConcealedVsIndirectDamage      float64
	ConcealedVsIndirectSuppression float64
	// FormFactor 阵型系数：散兵几乎没有战斗力，小组按人数比例
	FormFactor map[string]float64
}{
	KillOnPen: map[string]float64{
		"ap": 0.85, "atgm": 0.92, "he": 0.35, "small_arms": 0.02, "smoke": 0,
	},
	DamagedOnPen:                   true,
	HeVsConcealed:                  1.2,
	ApVsConcealed:                  0,
	InfLethality:                   map[string]float64{"small_arms": 0.55, "he": 1.0, "ap": 0.5, "atgm": 0.8, "smoke": 0},
	HeCaliberDivisor:               50,
	HeCaliberMin:                   0.4,
	HeCaliberMax:                   2.6,
	CoverFactor:                    [4]float64{1.0, 0.9, 0.7, 0.5},
	ConcealedVsIndirectDamage:      1.5,
	ConcealedVsIndirectSuppression: 1.5,
	FormFactor:                     map[string]float64{"squad": 1.0, "team": 0.7, "straggler": 0.3},
}

// Suppression 是压制（R-2.4 / R-3.3）。
// 压制是**累积量**，本回合累积的效果主要作用在下一回合（R-3.3 末注）。
var Suppression = struct {
	PerShot      float64 // 被射击（无论中不中）
	PerHit       float64 // 命中额外
	PerCasualty  float64 // 每 1 名减员额外
	Splash       float64 // 间瞄落点邻格的溅射
	CQB          float64 // 同格混战
	Decay        float64 // 每回合衰减乘数。TBD
	ShakenAt     float64 // 凝聚力降级阈值
	RoutAt       float64
	RecoverBelow float64 // 恢复到 formed 的门槛
}{
	PerShot:      0.15,
	PerHit:       0.12,
	PerCasualty:  0.2,
	Splash:       0.15,
	CQB:          0.2,
	Decay:        0.6,
	ShakenAt:     0.5,
	RoutAt:       0.85,
	RecoverBelow: 0.3,
}

// Cohesion 是凝聚力（R-2.4 / R-3.3 第 3、5 步）。
var Cohesion = struct {
	// RoutRetreat rout 单位每回合自动后撤 1 格（R-2.3.7 散兵同理）
	RoutRetreat float64
	// RoutRecoverTurns rout 恢复所需的连续低压制回合数。TBD
	RoutRecoverTurns int
}{
	RoutRetreat:      1,
	RoutRecoverTurns: 3,
}

// Indication 是目标指示（R-1.4.7）。L1 = 两层偏差，L2 = 一层偏差。
var Indication = struct {
	// L1TTL 有效期：生成回合 + 1（只本回合有效）
	L1TTL int
	// L2TTL 有效期：生成回合 + 2（标定当回合 + 下一回合）
	L2TTL int
	// UavLossTTL R-2.9 无人机被击落暴露的操作组 L2：expires_turn = 当回合 + 1
	UavLossTTL int
	// L2BlindTerrain R-1.4.7 ④：目标在这些格内且距离 > 1 时无法精确定位
	L2BlindTerrain []string
	// L2BlindExemptRange 上述限制的豁免距离
	L2BlindExemptRange int
}{
	L1TTL:              1,
	L2TTL:              2,
	UavLossTTL:         1,
	L2BlindTerrain:     []string{"U", "F"},
	L2BlindExemptRange: 1,
}

// LocateMods 是 R-3.4 表 1（概略定位偏差）的修正项。
type LocateMods struct {
	CBRadar        int // 情报来源是反炮兵雷达
	EWDetect       int // 情报来源是电磁探测组
	JustEmitted    int // 目标本回合刚开火 / 刚开机（强信号）
	WeakSignal     int // 目标已连续 2 回合以上未发射 / 未开机
	TerrainMasked  int // 探测方与目标之间有地形遮蔽
	CrossFix       int // 两个以上探测组交叉定位
	SilentManeuver int // 目标实施了无线电静默 + 机动
	RadarDamaged   int // 雷达处于受损状态（R-4.8）
}

// DeliveryMods 是 R-3.4 表 2（弹药投送偏差）的修正项。
type DeliveryMods struct {
	AirStrike          int // 空袭（以精确制导弹药为主）
	Artillery          int // 无制导火箭弹 / 普通高爆弹
	ObserverCorrection int // 观测员在落点 3 格内且有通视
	Interference       int // 落点区有浓烟 / 扬尘 / 强电磁干扰
	RepeatFire         int // 炮组连续射击同一目标（已校射）
	FirstFire          int // 首次对该区域射击（未校射）
}

// Deviation 是落点偏差（R-3.4 表 1 / 表 2）。**照抄规则表，不许改数**。
// 表下标 = 2d6 − 2（2d6 取值 2..12）。
var Deviation = struct {
	// LocateTable 表 1：概略定位偏差——情报生成时掷
	LocateTable [11]int
	Locate      LocateMods
	// WeakSignalTurns 「连续 2 回合以上未发射」= 距上次发射 ≥ 2 回合
	WeakSignalTurns int
	// DeliveryTable 表 2：弹药投送偏差——落点结算时掷
	DeliveryTable [11]int
	Delivery      DeliveryMods
	// ObserverRadius 弹着校正：观测员距瞄准点 ≤ 3 格且有通视
	ObserverRadius int
	// JamRadius 强电磁干扰：瞄准点 2 格内有敌方开机干扰组
	JamRadius int
}{
	LocateTable: [11]int{0, 0, 1, 1, 2, 2, 2, 3, 3, 4, 5},
	Locate: LocateMods{
		CBRadar: -1, EWDetect: 1, JustEmitted: -1, WeakSignal: 1,
		TerrainMasked: 1, CrossFix: -1, SilentManeuver: 1, RadarDamaged: 1,
	},
	WeakSignalTurns: 2,
	DeliveryTable:   [11]int{0, 0, 0, 1, 1, 1, 2, 2, 2, 3, 3},
	Delivery: DeliveryMods{
		AirStrike: -1, Artillery: 1, ObserverCorrection: -1,
		Interference: 1, RepeatFire: -1, FirstFire: 0,
	},
	ObserverRadius: 3,
	JamRadius:      2,
}

// HexDirs 是六个方向（R-3.4「方向」）：掷 1d6 → 1 正上 · 2 右上 · 3 右下 · 4 正下 · 5 左下 · 6 左上。
//
// 向量按**列奇偶**分两套：平顶六角、奇数列向北偏半格（见 protocol.Neighbors），
// 所以「右上」在偶数列是 [+1, 0]、在奇数列是 [+1, +1]。下标 = 骰点 − 1。
var HexDirs = struct {
	Even [6][2]int
	Odd  [6][2]int
}{
	Even: [6][2]int{{0, 1}, {1, 0}, {1, -1}, {0, -1}, {-1, -1}, {-1, 0}},
	Odd:  [6][2]int{{0, 1}, {1, 1}, {1, 0}, {0, -1}, {-1, 0}, {-1, 1}},
}

// EW 是电子战（R-2.9）。
var EW = struct {
	// JamRadius 开机干扰组的禁飞区半径：2 格 = 中心 + 6 + 12 = 19 格
	JamRadius int
	JamHexes  int
	// DetectRange 开机探测组的探测范围
	DetectRange int
	// CrossFixMod 两个以上开机探测组覆盖同一目标 → 概略偏差 −1 格
	CrossFixMod int
}{
	JamRadius:   2,
	JamHexes:    19,
	DetectRange: 8,
	CrossFixMod: -1,
}

// UAV 是无人机（R-2.9）。
var UAV = struct {
	// MPSmall / MPMedium 机动：小型 6 格 / 中大型 10 格
	MPSmall  int
	MPMedium int
	// EnduranceSmall / EnduranceMedium 滞空：小型 3 回合 / 中大型 6 回合
	EnduranceSmall  int
	EnduranceMedium int
	// RefitTurns 返航后操作组整备回合数
	RefitTurns int
	// TopCover 顶部遮蔽：看不到这些格内部（与 Detection.AirBlindTerrain 同源）
	TopCover []string
	// SmallRoles / SmallSpecials 小型机判定口径（RULES 未逐型号给定）
	SmallRoles    []string
	SmallSpecials []string
}{
	MPSmall:         6,
	MPMedium:        10,
	EnduranceSmall:  3,
	EnduranceMedium: 6,
	RefitTurns:      1,
	TopCover:        []string{"U", "F"},
	SmallRoles:      []string{"recon_uav"},
	SmallSpecials:   []string{"hand_launched"},
}

// ControlBand 是制空检定的一档（R-4.9 5.4 表）。D = 敌方总分 − 我方总分。
type ControlBand struct {
	Min        float64
	Max        float64
	Result     string
	DestroyMod int
}

// Air 是空袭与制空（R-4.5 / R-4.9）。
var Air = struct {
	// SortiesPerTurn 每方每回合最多 1 架次（空袭与拔雷达合计）
	SortiesPerTurn int
	// Cooldown 单机冷却 3 回合：使用当回合 + 之后 3 回合 = 4 回合一轮
	Cooldown int
	// DefaultPool / DefaultAcm 战机池规模与 ACM 缺省值
	DefaultPool int
	DefaultAcm  int
	// GroundLoadMod 重载对地挂载恒定 −5
	GroundLoadMod int
	// AcmPerLostInterceptor 敌方每损失 1 架拦截机 → 敌方 ACM −5
	AcmPerLostInterceptor int
	// BonusAcmPenalty 「摧毁 + 附带战果」：敌方下次制空检定 ACM −5
	BonusAcmPenalty int
	// ControlBands 阶段一制空检定分档，照抄 R-4.9
	ControlBands []ControlBand
	// DestroyTarget 阶段二摧毁雷达检定：基础目标值 8+
	DestroyTarget int
	DestroyBands  struct {
		Miss      int
		Damaged   int
		Destroyed int
	}
	DestroyMods struct {
		Advantage     int
		EnemyFumble   int
		Scrape        int
		AntiRadiation int
		Repeat1       int
		Repeat2       int
		Mobile        int
		Camouflaged   int
	}
	// DefenseRadius / DefensePk 对空（R-4.5）
	DefenseRadius int
	DefensePk     float64
	// ColumnShift 列偏移（R-3.4）：空袭的 Pk 乘数
	ColumnShift struct {
		Hard      float64
		Soft      float64
		Facility  float64
	}
	// FacilityRoles 固定设施 / 指挥所（+2 列）
	FacilityRoles []string
}{
	SortiesPerTurn:        1,
	Cooldown:              3,
	DefaultPool:           2,
	DefaultAcm:            55,
	GroundLoadMod:         -5,
	AcmPerLostInterceptor: -5,
	BonusAcmPenalty:       5,
	ControlBands: []ControlBand{
		{Min: 100, Max: math.Inf(1), Result: "own_fumble", DestroyMod: 0},
		{Min: 1, Max: 99, Result: "intercepted", DestroyMod: 0},
		{Min: 0, Max: 0, Result: "scrape", DestroyMod: -1},
		{Min: -29, Max: -1, Result: "barely", DestroyMod: 0},
		{Min: -69, Max: -30, Result: "normal", DestroyMod: 0},
		{Min: -99, Max: -70, Result: "advantage", DestroyMod: 1},
		{Min: math.Inf(-1), Max: -100, Result: "enemy_fumble", DestroyMod: 2},
	},
	DestroyTarget: 8,
	DestroyBands: struct {
		Miss      int
		Damaged   int
		Destroyed int
	}{Miss: 5, Damaged: 7, Destroyed: 9},
	DestroyMods: struct {
		Advantage     int
		EnemyFumble   int
		Scrape        int
		AntiRadiation int
		Repeat1       int
		Repeat2       int
		Mobile        int
		Camouflaged   int
	}{
		Advantage: 1, EnemyFumble: 2, Scrape: -1, AntiRadiation: 2,
		Repeat1: 1, Repeat2: 2, Mobile: -1, Camouflaged: -1,
	},
	DefenseRadius: 6,
	DefensePk:     0.35,
	ColumnShift: struct {
		Hard     float64
		Soft     float64
		Facility float64
	}{Hard: 1.25, Soft: 0.75, Facility: 1.5},
	FacilityRoles: []string{"battalion_hq", "company_hq", "ew_jammer", "ew_detector", "uav_operator"},
}

// Radar 是反炮兵雷达（R-4.8）。
var Radar = struct {
	// GuaranteeSorties 4 架次保底：累计满 4 个架次必摧毁
	GuaranteeSorties int
	// DamagedDeviationMod 受损 → 捕获偏差 +1 格
	DamagedDeviationMod int
	// SourceMod 捕获来源修正 −1（R-3.4 表 1）
	SourceMod int
}{
	GuaranteeSorties:    4,
	DamagedDeviationMod: 1,
	SourceMod:           -1,
}

// Indirect 是间瞄 / 空袭（R-3.4 / R-4.5）。
//
// v0.11 起**不再有散布模型**——落点由 Deviation 的双层偏差决定。
var Indirect = struct {
	// SplashRadius 常规炮击覆盖模板：中心 + 6 邻共 7 格
	SplashRadius int
	// SplashFactor 邻格 Pk ×0.5
	SplashFactor float64
	// RoundPk 单发命中概率（齐射按 1-(1-p)^n 合成）。TBD
	RoundPk float64
	// AirDamageRadius / AirSuppressionRadius 空袭：毁伤仅中心格，压制仍覆盖 7 格
	AirDamageRadius      int
	AirSuppressionRadius int
	AirRoundPk           float64
	// SmokeTurns 烟幕持续回合（R-4.6【待标定】）
	SmokeTurns int
	// FFWarningRadius 友伤预测半径 = 覆盖半径
	FFWarningRadius int
	// FFDamage 友伤实际发生概率系数
	FFDamage float64
}{
	SplashRadius:         1,
	SplashFactor:         0.5,
	RoundPk:              0.22,
	AirDamageRadius:      0,
	AirSuppressionRadius: 1,
	AirRoundPk:           0.35,
	SmokeTurns:           3,
	FFWarningRadius:      1,
	FFDamage:             0.6,
}

// C2 是命令延迟（R-3.5.2）。公式与各项取值都是规则给定的，照抄。
var C2 = struct {
	MaxDelay             int
	OutOfNet             int
	SuppressedAt         float64
	SuppressedPenalty    int
	ShakenPenalty        int
	LowKAt               float64
	LowKPenalty          int
	BattalionLostPenalty int
	CompanyRadius        int
	DeploymentTurn       int
}{
	MaxDelay:             3,
	OutOfNet:             1,
	SuppressedAt:         0.5,
	SuppressedPenalty:    1,
	ShakenPenalty:        1,
	LowKAt:               0.8,
	LowKPenalty:          1,
	BattalionLostPenalty: 1,
	CompanyRadius:        8,
	DeploymentTurn:       1,
}

// Scoring 是胜负与计分（R-7.3 / R-7.4 / R-7.5 / R-7.6）。**分值照抄 R-7.4，不许改数**。
var Scoring = struct {
	// Objective 控点分（R-1.3 / R-7.4），按 kind 取
	Objective map[string]float64
	// System 体系分
	System map[string]float64
	// Preserve 资源保存分
	Preserve map[string]float64
	// Intel 情报分
	Intel map[string]float64
	// Penalty 减分（负值）
	Penalty map[string]float64
	// Grade 胜负等级阈值（R-7.6，分差 = 己方 − 敌方）
	Grade struct {
		Decisive float64
		Tactical float64
		Marginal float64
		DrawAbs  float64
	}
	// Compromise 妥协胜利（R-7.5）
	Compromise struct {
		// C1ArtyLossRatio 敌方炮兵算子损失 ≥ 2/3
		C1ArtyLossRatio float64
		// C2Ratio 战机池 / 无人机库存 / 炮组全部低于初始值的 1/3
		C2Ratio float64
		// C3ObjectiveDiff 双方控点分差 < 10
		C3ObjectiveDiff float64
	}
	// Victory 即时胜利（R-7.3）
	Victory struct {
		// CoreHoldTurns V4：连续 3 回合控制全部 core 类目标点
		CoreHoldTurns int
		// MinOwnFighters V3：己方仍保有 ≥2 架可用战机
		MinOwnFighters int
	}
	// CohesionFactor 剩余战力 = 单位点数 × 凝聚力系数（仅展示，不参与 R-7.4 计分）
	CohesionFactor map[string]float64
}{
	Objective: map[string]float64{"core": 30, "edge": 15, "hub": 12, "height": 8},
	System:    map[string]float64{"radar": 25, "jammer": 10, "detector": 8, "operator": 8, "enemyFighter": 20},
	Preserve:  map[string]float64{"fighter": 10, "battery": 5, "uavPair": 3},
	Intel:     map[string]float64{"surveillance": 6, "surveillanceTurns": 3, "designatedStrike": 5},
	Penalty:   map[string]float64{"infantry": -3, "armor": -5, "fighter": -15, "battery": -8},
	Grade: struct {
		Decisive float64
		Tactical float64
		Marginal float64
		DrawAbs  float64
	}{Decisive: 60, Tactical: 30, Marginal: 10, DrawAbs: 9},
	Compromise: struct {
		C1ArtyLossRatio float64
		C2Ratio         float64
		C3ObjectiveDiff float64
	}{C1ArtyLossRatio: 2.0 / 3.0, C2Ratio: 1.0 / 3.0, C3ObjectiveDiff: 10},
	Victory: struct {
		CoreHoldTurns int
		MinOwnFighters int
	}{CoreHoldTurns: 3, MinOwnFighters: 2},
	CohesionFactor: map[string]float64{"formed": 1, "shaken": 0.6, "rout": 0.2},
}

// Mixed 是混编乘数 K（R-6.3）。规则给了公式与 m/β/K_floor，照抄。
var Mixed = struct {
	M     float64
	Beta  float64
	Floor float64
}{
	M:     0.08,
	Beta:  2,
	Floor: 0.6,
}
