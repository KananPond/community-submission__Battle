/**
 * 全部「可调数字」的唯一住处。
 *
 * 为什么要单独一个文件：RULES.md 里带【待标定】的数值有十几处，散在算子代码里就没法调平衡了。
 * 这里每个数都标了**规则条款号**和**标定状态**：
 *
 *   - `RULES`   —— 规则书直接给了数，照抄，不许改（改要先改规则）
 *   - `TBD`     —— 规则书标了【待标定】，这里是暂定值，调平衡只动这些
 *   - `DERIVED` —— 由规则书的两条数推出来的（如 MP = 速度 ÷ 12），也属待标定
 *
 * 换句话说：**算子代码里不许出现裸数字**。想改手感，只改这个文件。
 */

export const TUNED = Object.freeze({
  RULES: 'RULES',
  TBD: 'TBD',
  DERIVED: 'DERIVED',
});

/**
 * 回合结构（R-7.1：一局 60 回合，3 个阶段 × 20 回合）。
 * 阶段只是赛程分段——不重置状态、**不参与计分**（R-7.1），计分只在第 60 回合结束后结算一次。
 */
export const SCHEDULE = {
  stages: 3,
  turnsPerStage: 20,
};

/** 进场区（R-1.5）：南北缘各 6 行。 */
export const DEPLOY = {
  entryRows: 6,
};

/**
 * 机动（R-1.2 / R-2.5 / R-2.8）。
 */
export const MOVEMENT = {
  /** 步兵每回合移动力：3 格 = 300m。TBD */
  footMp: 3,
  /** 车辆 MP = clamp(min, max, round(speed_kmh / divisor))。DERIVED */
  vehicleMp: { divisor: 12, min: 4, max: 10 },
  /** 行军态机动加成（R-2.5「机动加成」）。TBD */
  marchBonus: 1.5,
  /** 受损车辆机动折半。TBD */
  damagedPenalty: 0.5,
  /** 压制对机动的削减：×(1 - k×suppression)。R-2.4「累积降低…机动」。TBD */
  suppressionPenalty: 0.5,
  /** 涉水（非两栖）判定：只有 amphibious 能进 W。RULES */
  waterPassableOnlyAmphibious: true,
};

/**
 * 侦察（R-1.4.1 发现距离表、R-1.4.2 距离修正、R-1.4.5 滞后与过期）。
 * 表里的数字是规则给定的，照抄。
 */
export const DETECTION = {
  /** [sensor][目标状态] 发现距离，单位格 */
  range: {
    optic: { infStill: 5, infMove: 7, vehStill: 8, vehMove: 11 },
    thermal: { infStill: 8, infMove: 10, vehStill: 12, vehMove: 15 },
    radar: { infStill: 0, infMove: 2, vehStill: 6, vehMove: 16 },
    air: { infStill: 12, infMove: 12, vehStill: 16, vehMove: 16 },
  },
  /** R-1.4.2 目标在树林 / 建筑群的距离乘数 */
  targetInForest: { optic: 0.4, thermal: 0.7, radar: 1, air: 1 },
  targetInBuilding: { optic: 0.3, thermal: 0.6, radar: 1, air: 1 },
  /** R-1.4.2 观察者在高地 +2 格 */
  observerOnHighGround: 2,
  /** R-1.4.3 identified 门槛：距离 ≤ 发现距离 × 2/3 */
  identifyFactor: 2 / 3,
  /** R-1.4.5 滞后：上回合已发现的，超出 20% 以内仍保持 */
  hysteresis: 1.2,
  /** R-1.4.5 last_known 保留 3 回合 */
  memoryTurns: 3,
  /** R-2.7 隐蔽：只有同格或相邻能发现 */
  concealedOpticRange: 2,
  /** R-2.9 顶部遮蔽：`air` 传感器看不到这些格内部 */
  airBlindTerrain: ['U', 'F'],
};

/**
 * 命中（R-4.1）。规则要求**表格化 CRT（目标类型 × 距离 × 地形）**，不做连续公式，
 * 所以这里就是一张表 + 一组乘算修正。
 *
 * 数值全部 TBD。标定意图：一个满编班在持续直射下 3~5 回合失去战斗力（减员或溃散），
 * 一辆坦克挨 2~3 发同代 APFSDS 该出结果。
 */
export const HIT = {
  /** 射程段上限（占武器射程的比例） */
  bands: [0.25, 0.5, 0.75, 1.0],
  /** 基础命中率 [段0..段3]。**一次「直射」是若干个射手的齐射**，见 shotsOf() */
  crt: {
    inf: [0.72, 0.58, 0.42, 0.26],
    vehicle: [0.8, 0.66, 0.5, 0.3],
    air: [0.45, 0.38, 0.3, 0.2],
  },
  /** 乘算修正 */
  mod: {
    /** 目标行军态（R-2.5：被拦截火力命中率显著上升） */
    marchTarget: 1.3,
    /** 只到 detected：面积目标，不可瞄弱点（R-4.1） */
    detectedOnly: 0.85,
    /** last_known：只能压制射击（R-1.4.5 / R-4.1） */
    lastKnown: 0.3,
    /** 射手压制满值时命中折减（R-2.4） */
    shooterSuppressed: 0.55,
    /** 掩体乘数，按 R-1.2 的 无/弱/中/强 四级 */
    cover: [1.0, 0.9, 0.75, 0.55],
    /** 目标隐蔽（R-2.7） */
    concealed: 0.55,
    /** 机会射击：仓促开火（R-3.2） */
    hasty: 0.85,
    /** 制导武器（ATGM/SAM） */
    guided: 1.15,
    /** 同格混战里直射不适用，另算（R-4.4） */
    cqb: 0,
  },
  /** 命中率上下限，避免出现必中/必失 */
  clamp: [0.03, 0.95],
};

/**
 * 穿甲（R-4.2）。
 *
 * p_pen = clamp(lo, hi, 0.5 + slope × log2(穿深 / 装甲))
 * 侧后命中额外加成——「侧后命中穿透概率显著提高」。
 */
export const PEN = {
  slope: 0.35,
  clamp: [0.05, 0.95],
  /** 命中面加成 */
  faceBonus: { front: 0, side: 0.12, rear: 0.22 },
  /** 明确无装甲（`special: unarmored`，如卡车）直接算穿透 */
  unarmored: 1.0,
  /**
   * **装甲数据缺失**（`armor_mm: null`，如 Tor-M2E 防护列是「—」）时的兜底值。
   * 注意这和「无装甲」是两件事：缺数据不等于纸糊，兜底给 10mm 轻装甲。
   * TBD——真实值要靠字段调研补齐，补一个就把这里往下调一格。
   */
  unknownArmor: 10,
  /** 朝向装甲的扇区：±frontArc 为正面，其余到 ±sideArc 为侧面，再外为后面 */
  frontArc: 45,
  sideArc: 135,
};

/**
 * 毁伤（R-4.3 / R-2.3.2）。
 *
 * 车辆走「穿透即可能被毁」，步兵走「减员」，两者都不设 HP 条——
 * 规则里没有 HP 概念，只有人数和「被击毁」。
 */
export const DAMAGE = {
  /** 穿透后的直接击毁概率，按弹种 */
  killOnPen: { ap: 0.85, atgm: 0.92, he: 0.35, small_arms: 0.02, smoke: 0 },
  /** 未击毁但已穿透 → 记为 damaged（机动减半） */
  damagedOnPen: true,
  /** 破甲弹对建筑内步兵的乘数（R-2.7：HE/面杀伤 ×1.2） */
  heVsConcealed: 1.2,
  /** R-2.7 隐蔽目标被直射 AP 无效 */
  apVsConcealed: 0,
  /**
   * 步兵减员：每「命中」造成的伤亡期望 = kindLethality × 掩体系数 × 队形系数
   * kindLethality 见下，掩体系数见 coverFactor。
   */
  infLethality: {
    small_arms: 0.55, // 一「发」是一个射手的齐射，一个班一次直射打 4~5 发
    he: 1.0, // 再乘 caliber/50
    ap: 0.5,
    atgm: 0.8,
    smoke: 0,
  },
  /** HE 口径缩放：lethality × clamp(min, max, caliber_mm / divisor) */
  heCaliber: { divisor: 50, min: 0.4, max: 2.6 },
  /** 掩体对减员的折减，按 coverRank 0..3 */
  coverFactor: [1.0, 0.9, 0.7, 0.5],
  /** 隐蔽单位挨间瞄/空袭的毁伤与压制乘数（R-2.7） */
  concealedVsIndirect: { damage: 1.5, suppression: 1.5 },
  /** 阵型系数：散兵几乎没有战斗力，小组按人数比例 */
  formFactor: { squad: 1.0, team: 0.7, straggler: 0.3 },
};

/**
 * 压制（R-2.4 / R-3.3）。
 * 压制是**累积量**，本回合累积的效果主要作用在下一回合（R-3.3 末注）。
 */
export const SUPPRESSION = {
  /** 被射击（无论中不中） */
  perShot: 0.15,
  /** 命中额外 */
  perHit: 0.12,
  /** 每 1 名减员额外 */
  perCasualty: 0.2,
  /** 间瞄落点邻格的溅射 */
  splash: 0.15,
  /** 同格混战 */
  cqb: 0.2,
  /** 每回合衰减乘数。TBD */
  decay: 0.6,
  /** 凝聚力降级阈值 */
  shakenAt: 0.5,
  routAt: 0.85,
  /** 恢复到 formed 的门槛 */
  recoverBelow: 0.3,
};

/**
 * 凝聚力（R-2.4 / R-3.3 第 3、5 步）。
 */
export const COHESION = {
  /** rout 单位每回合自动后撤 1 格（R-2.3.7 散兵同理） */
  routRetreat: 1,
  /** rout 恢复所需的连续低压制回合数。TBD */
  routRecoverTurns: 3,
};

/**
 * 目标指示（R-1.4.7）。
 * L1 = 两层偏差（探测 + 投送），L2 = 一层偏差（仅投送）。
 */
export const INDICATION = {
  /** L1 有效期：生成回合 + 1（只本回合有效） */
  l1Ttl: 1,
  /** L2 有效期：生成回合 + 2（标定当回合 + 下一回合） */
  l2Ttl: 2,
  /** R-2.9 无人机被击落暴露的操作组 L2：expires_turn = 当回合 + 1 */
  uavLossTtl: 1,
  /** R-1.4.7 ④：目标在 U / F 格内且距离 > 1 时无法精确定位 */
  l2BlindTerrain: ['U', 'F'],
  l2BlindExemptRange: 1,
};

/**
 * 落点偏差（R-3.4 表 1 / 表 2）。**照抄规则表，不许改数**。
 * 下标 = 2d6 − 2（2d6 取值 2..12）。
 */
export const DEVIATION = {
  /** 表 1：概略定位偏差——情报生成时掷 */
  locate: {
    table: [0, 0, 1, 1, 2, 2, 2, 3, 3, 4, 5],
    mods: {
      /** 情报来源是反炮兵雷达（固定阵位、基线长、功率大） */
      cbRadar: -1,
      /** 情报来源是电磁探测组（便携、低功率） */
      ewDetect: 1,
      /** 目标本回合刚开火 / 刚开机（强信号） */
      justEmitted: -1,
      /** 目标已连续 2 回合以上未发射 / 未开机（弱信号） */
      weakSignal: 1,
      /** 探测方与目标之间有地形遮蔽（山脊、建筑群） */
      terrainMasked: 1,
      /** 两个以上探测组交叉定位 */
      crossFix: -1,
      /** 目标实施了无线电静默 + 机动 */
      silentManeuver: 1,
      /** 雷达处于受损状态（R-4.8） */
      radarDamaged: 1,
    },
    /** 「连续 2 回合以上未发射」= 距上次发射 ≥ 2 回合 */
    weakSignalTurns: 2,
  },
  /** 表 2：弹药投送偏差——落点结算时掷 */
  delivery: {
    table: [0, 0, 0, 1, 1, 1, 2, 2, 2, 3, 3],
    mods: {
      /** 空袭（以精确制导弹药为主） */
      airStrike: -1,
      /** 无制导火箭弹 / 普通高爆弹（炮兵间瞄） */
      artillery: 1,
      /** 观测员在落点 3 格内且有通视（弹着校正） */
      observerCorrection: -1,
      /** 落点区有浓烟 / 扬尘 / 强电磁干扰 */
      interference: 1,
      /** 炮组连续射击同一目标（已校射，第 2 次及以后） */
      repeatFire: -1,
      /** 首次对该区域射击（未校射） */
      firstFire: 0,
    },
    /** 弹着校正：观测员距瞄准点 ≤ 3 格且有通视 */
    observerRadius: 3,
    /** 强电磁干扰：瞄准点 2 格内有敌方开机干扰组 */
    jamRadius: 2,
  },
};

/**
 * 六个方向（R-3.4「方向」）：掷 1d6 → `1` 正上 · `2` 右上 · `3` 右下 · `4` 正下 · `5` 左下 · `6` 左上。
 *
 * 向量按**列奇偶**分两套：平顶六角、奇数列向北偏半格（见 `protocol/hex.js` 的 neighbors()），
 * 所以「右上」在偶数列是 `[+1, 0]`、在奇数列是 `[+1, +1]`。下标 = 骰点 − 1。
 */
export const HEX_DIRS = Object.freeze({
  even: Object.freeze([
    [0, 1],
    [1, 0],
    [1, -1],
    [0, -1],
    [-1, -1],
    [-1, 0],
  ]),
  odd: Object.freeze([
    [0, 1],
    [1, 1],
    [1, 0],
    [0, -1],
    [-1, 0],
    [-1, 1],
  ]),
});

/**
 * 电子战（R-2.9）。
 */
export const EW = {
  /** 开机干扰组的禁飞区半径：2 格 = 中心 + 6 + 12 = 19 格 */
  jamRadius: 2,
  jamHexes: 19,
  /** 开机探测组的探测范围 */
  detectRange: 8,
  /** 两个以上开机探测组覆盖同一目标 → 概略偏差 −1 格 */
  crossFixMod: -1,
};

/**
 * 无人机（R-2.9）。
 */
export const UAV = {
  /** 机动：小型 6 格 / 中大型 10 格 */
  mp: { small: 6, medium: 10 },
  /** 滞空：小型 3 回合 / 中大型 6 回合 */
  endurance: { small: 3, medium: 6 },
  /** 返航后操作组整备回合数 */
  refitTurns: 1,
  /** 顶部遮蔽：看不到这些格内部（R-2.9，与 DETECTION.airBlindTerrain 同源） */
  topCover: ['U', 'F'],
  /**
   * 小型机的判定口径（RULES 未逐型号给定，按 catalog 的角色 / 特性区分）。
   * `role = recon_uav`（手抛 / 班用）或 `special` 含 `hand_launched` → 小型；其余按中大型。
   */
  smallRoles: ['recon_uav'],
  smallSpecials: ['hand_launched'],
};

/**
 * 空袭与制空（R-4.5 / R-4.9）。
 */
export const AIR = {
  /** 每方每回合最多 1 架次（空袭与拔雷达合计） */
  sortiesPerTurn: 1,
  /** 单机冷却 3 回合：使用当回合 + 之后 3 回合 = 4 回合一轮 */
  cooldown: 3,
  /** 默认战机池规模 */
  defaultPool: 2,
  /** 默认 ACM */
  defaultAcm: 55,
  /** 重载对地挂载恒定 −5（空袭与拔雷达都是对地挂载） */
  groundLoadMod: -5,
  /** 敌方每损失 1 架拦截机 → 敌方 ACM −5 */
  acmPerLostInterceptor: -5,
  /** 「摧毁 + 附带战果」：敌方下次制空检定 ACM −5 */
  bonusAcmPenalty: 5,
  /** 阶段一制空检定分档（D = 敌方总分 − 我方总分），照抄 R-4.9（5.4 表） */
  controlBands: Object.freeze([
    Object.freeze({ min: 100, max: Infinity, result: 'own_fumble', destroyMod: 0 }),
    Object.freeze({ min: 1, max: 99, result: 'intercepted', destroyMod: 0 }),
    Object.freeze({ min: 0, max: 0, result: 'scrape', destroyMod: -1 }),
    Object.freeze({ min: -29, max: -1, result: 'barely', destroyMod: 0 }),
    Object.freeze({ min: -69, max: -30, result: 'normal', destroyMod: 0 }),
    Object.freeze({ min: -99, max: -70, result: 'advantage', destroyMod: 1 }),
    Object.freeze({ min: -Infinity, max: -100, result: 'enemy_fumble', destroyMod: 2 }),
  ]),
  /** 阶段二摧毁雷达检定：基础目标值 8+ */
  destroyTarget: 8,
  destroyBands: Object.freeze({ miss: 5, damaged: 7, destroyed: 9 }),
  destroyMods: Object.freeze({
    /** 制空：优势突防（D ≤ −70） */
    advantage: 1,
    /** 制空：敌方大失败（D ≤ −100） */
    enemyFumble: 2,
    /** 制空：擦身而过（D = 0） */
    scrape: -1,
    /** 反辐射弹药（strike_radar 恒定携带） */
    antiRadiation: 2,
    /** 同一雷达已被攻击 1 次 */
    repeat1: 1,
    /** 同一雷达已被攻击 2 次及以上 */
    repeat2: 2,
    /** 雷达为机动式（config `mobile`） */
    mobile: -1,
    /** 雷达有伪装网 / 假目标（config `camouflaged`） */
    camouflaged: -1,
  }),
  /** 对空（R-4.5）：覆盖半径与命中率 */
  defenseRadius: 6,
  defensePk: 0.35,
  /** 列偏移（R-3.4）：空袭的 Pk 乘数，每列 ±25% */
  columnShift: Object.freeze({ hard: 1.25, soft: 0.75, facility: 1.5 }),
  /** 固定设施 / 指挥所（+2 列）：营部、连部、干扰组、探测组、操作组 */
  facilityRoles: ['battalion_hq', 'company_hq', 'ew_jammer', 'ew_detector', 'uav_operator'],
};

/**
 * 反炮兵雷达（R-4.8）。
 */
export const RADAR = {
  /** 4 架次保底：累计满 4 个架次必摧毁 */
  guaranteeSorties: 4,
  /** 受损 → 捕获偏差 +1 格 */
  damagedDeviationMod: 1,
  /** 捕获来源修正 −1（R-3.4 表 1） */
  sourceMod: -1,
};

/**
 * 间瞄 / 空袭（R-3.4 / R-4.5）。
 *
 * v0.11 起**不再有散布模型**——落点由 `DEVIATION` 的双层偏差决定。
 */
export const INDIRECT = {
  /** 常规炮击覆盖模板：中心 + 6 邻共 7 格 */
  splashRadius: 1,
  /** 邻格 Pk ×0.5 */
  splashFactor: 0.5,
  /** 单发命中概率（齐射按 1-(1-p)^n 合成）。TBD */
  roundPk: 0.22,
  /**
   * 空袭：**毁伤仅中心格**，压制仍覆盖 7 格（R-3.4 覆盖模板表）。
   * v0.10 的 `splashRadius: 2` 是占位值，已按规则改掉。
   */
  air: { damageRadius: 0, suppressionRadius: 1, roundPk: 0.35 },
  /** 烟幕持续回合（R-4.6【待标定】） */
  smokeTurns: 3,
  /** 友伤预测半径 = 覆盖半径 */
  ffWarningRadius: 1,
  /** 友伤实际发生概率系数 */
  ffDamage: 0.6,
};

/**
 * C2 延迟（R-3.5.2）。公式与各项取值都是规则给定的，照抄。
 */
export const C2 = {
  maxDelay: 3,
  outOfNet: 1,
  suppressedAt: 0.5,
  suppressedPenalty: 1,
  shakenPenalty: 1,
  lowKAt: 0.8,
  lowKPenalty: 1,
  /** 营部被毁：全营 out_of_net 再 +1 */
  battalionLostPenalty: 1,
  /** 连部覆盖半径 8 格（R-3.5.1） */
  companyRadius: 8,
  /** 部署帧 delay=0（R-3.5.3） */
  deploymentTurn: 1,
};

/**
 * 胜负与计分（R-7.3 / R-7.4 / R-7.5 / R-7.6）。**分值照抄 R-7.4，不许改数**。
 */
export const SCORING = {
  /** 控点分（R-1.3 / R-7.4），按 `kind` 取 */
  objective: { core: 30, edge: 15, hub: 12, height: 8 },
  /** 体系分 */
  system: { radar: 25, jammer: 10, detector: 8, operator: 8, enemyFighter: 20 },
  /** 资源保存分 */
  preserve: { fighter: 10, battery: 5, uavPair: 3 },
  /** 情报分 */
  intel: { surveillance: 6, surveillanceTurns: 3, designatedStrike: 5 },
  /** 减分（负值） */
  penalty: { infantry: -3, armor: -5, fighter: -15, battery: -8 },
  /** 胜负等级阈值（R-7.6，分差 = 己方 − 敌方） */
  grade: { decisive: 60, tactical: 30, marginal: 10, drawAbs: 9 },
  /** 妥协胜利（R-7.5） */
  compromise: {
    /** C1：敌方炮兵算子损失 ≥ 2/3 */
    c1ArtyLossRatio: 2 / 3,
    /** C2：战机池 / 无人机库存 / 炮组全部低于初始值的 1/3 */
    c2Ratio: 1 / 3,
    /** C3：双方控点分差 < 10 */
    c3ObjectiveDiff: 10,
  },
  /** 即时胜利（R-7.3） */
  victory: {
    /** V4：连续 3 回合控制全部 `core` 类目标点 */
    coreHoldTurns: 3,
    /** V3：己方仍保有 ≥2 架可用战机 */
    minOwnFighters: 2,
  },
  /** 剩余战力 = 单位点数 × 凝聚力系数（仅用于展示，不参与 R-7.4 计分） */
  cohesionFactor: { formed: 1, shaken: 0.6, rout: 0.2 },
};

/**
 * 混编乘数 K（R-6.3）。规则给了公式与 m/β/K_floor，照抄。
 */
export const MIXED = { m: 0.08, beta: 2, floor: 0.6 };

/**
 * 编制约束（R-6.2）。单位总数 100 是规则硬上限；预算 / 单类上限 / 最低步兵比例
 * 规则书都标了【待标定】，下面是暂定值（TBD），调平衡只动这里。
 *
 * `classCaps[class].costUsd` 按该类全部条目计（含 `uav_stock` 里的无人机平台造价，
 * 其条目计入 class=recon 的造价，但不计入数量——无人机平台不占 100 单位上限）。
 * 单型号上限直接取目录条目的 `available`（R-6.2「同一型号可用量有限」）。
 */
export const ORBAT = Object.freeze({
  /** 基层单位总数上限（营部、连部、补给车、电战组、操作组都算；无人机平台库存不算）。RULES */
  maxUnits: 100,
  /** 总预算上限（USD）。TBD——取 1.2 亿美元，保证内置三国同档编成（最高 US 约 1.04 亿）合法。 */
  budgetUsd: 120_000_000,
  /** 最低步兵比例：步兵类单位数 / 基层单位总数。TBD */
  minInfantryRatio: 0.25,
  /** 五类兵种各自的数量 / 造价上限。TBD */
  classCaps: Object.freeze({
    recon: Object.freeze({ count: 20, costUsd: 50_000_000 }),
    infantry: Object.freeze({ count: 40, costUsd: 20_000_000 }),
    armor: Object.freeze({ count: 30, costUsd: 60_000_000 }),
    support: Object.freeze({ count: 25, costUsd: 50_000_000 }),
    hq: Object.freeze({ count: 15, costUsd: 15_000_000 }),
  }),
});
