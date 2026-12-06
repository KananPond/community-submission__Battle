package sim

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

// Schedule 是回合结构（R-7.1：3 个阶段，每阶段回合数【待标定】，建议 12）。
var Schedule = struct {
	Stages        int
	TurnsPerStage int
	// StageWeight 阶段权重 1/2/3 递增（R-7.1，规则给定）
	StageWeight []int
}{
	Stages:        3,
	TurnsPerStage: 12,
	StageWeight:   []int{1, 2, 3},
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
	// SuppressionPenalty 压制对机动的削减：×(1 - k×suppression)。TBD
	SuppressionPenalty float64
}{
	FootMP:             3,
	VehicleMPDivisor:   12,
	VehicleMPMin:       4,
	VehicleMPMax:       10,
	MarchBonus:         1.5,
	DamagedPenalty:     0.5,
	SuppressionPenalty: 0.5,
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
	// HeVsConcealed 破甲弹对隐蔽步兵的乘数（R-2.7：HE/面杀伤 ×1.2）
	HeVsConcealed float64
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

// Indirect 是间瞄 / 空袭（R-3.4 / R-4.5）。
var Indirect = struct {
	Scatter         int     // 落点散布半径（格）。TBD
	ScatterBias     float64 // 命中目标格的概率权重
	SplashRadius    int
	SplashFactor    float64
	RoundPk         float64 // 单发命中概率（齐射按 1-(1-p)^n 合成）。TBD
	AirSplashRadius int
	AirRoundPk      float64
	AirSorties      int
	SmokeTurns      int     // 烟幕持续回合（R-4.6【待标定】）
	FFWarningRadius int     // 友伤预测半径 = 溅射半径
	FFDamage        float64 // 友伤实际发生概率系数
}{
	Scatter:         1,
	ScatterBias:     0.6,
	SplashRadius:    1,
	SplashFactor:    0.5,
	RoundPk:         0.22,
	AirSplashRadius: 2,
	AirRoundPk:      0.35,
	AirSorties:      2,
	SmokeTurns:      3,
	FFWarningRadius: 1,
	FFDamage:        0.6,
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

// Scoring 是胜负与计分（R-7.2）。
var Scoring = struct {
	// ObjectiveMajority 阶段结束的战争目标：5 个点里的半数
	ObjectiveMajority int
	// KillEqThreshold / KillLeadThreshold 歼敌阈值【待标定】
	KillEqThreshold   float64
	KillLeadThreshold float64
	// RoutThreshold 是「歼敌 3：致溃散达标」的阈值，按阶段计。
	//
	// 20 张图 × 3 组对阵（60 局）实测，同一批对局按不同阈值重算区分度：
	//   阈值 2 → 双方都达标 67% / 仅一方 22% / 都没 12%   ← 目标白送
	//   阈值 4 → 双方都达标 32% / 仅一方 31% / 都没 37%   ← 三分最匀
	//   阈值 5 → 双方都达标 14% / 仅一方 34% / 都没 52%
	// 取 4。注意这是用参考 bot 打出来的，选手的真实 bot 更保守，需复测。
	RoutThreshold int
	// CohesionFactor 剩余战力 = 单位点数 × 凝聚力系数（R-7.4）
	CohesionFactor map[string]float64
}{
	ObjectiveMajority: 3,
	KillEqThreshold:   2.0,
	KillLeadThreshold: 1.5,
	RoutThreshold:     4,
	CohesionFactor:    map[string]float64{"formed": 1, "shaken": 0.6, "rout": 0.2},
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
