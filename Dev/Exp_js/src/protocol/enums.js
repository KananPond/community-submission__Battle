/**
 * 协议枚举。全部取自 RULES.md，改动前先改规则再改这里。
 */

export const SIDE = Object.freeze(['blue', 'red']);
export const PHASE = Object.freeze(['planning']);
export const POSTURE = Object.freeze(['march', 'combat']);
export const COHESION = Object.freeze(['formed', 'shaken', 'rout']);

/** 步兵形态（R-2.3.1） */
export const FORM = Object.freeze(['squad', 'team', 'straggler']);

/** 三级可见性（R-1.4.3） */
export const CONFIDENCE = Object.freeze(['detected', 'identified', 'last_known']);

/** 敌方目标粗类（R-1.4.3） */
export const ENEMY_CLASS = Object.freeze(['inf', 'vehicle', 'air']);

/** 弹种（R-4.6） */
export const AMMO_TYPE = Object.freeze(['ap', 'he', 'atgm', 'smoke', 'small_arms']);

/** 传感器等级（R-1.4.1） */
export const SENSOR = Object.freeze(['optic', 'thermal', 'radar', 'air']);

/** 兵种五类（R-2.2） */
export const UNIT_CLASS = Object.freeze(['recon', 'infantry', 'armor', 'support', 'hq']);

/** 目标点归属（R-1.3） */
export const OBJECTIVE_OWNER = Object.freeze(['blue', 'red', 'neutral']);

/** 目标点类别（R-1.3）：控点分按类别取。 */
export const OBJECTIVE_KIND = Object.freeze(['core', 'edge', 'hub', 'height']);

/** 目标指示级别（R-1.4.7）：L1 概略坐标 / L2 精确坐标。 */
export const INTEL_LEVEL = Object.freeze(['L1', 'L2']);

/** intel 来源（R-1.4.7） */
export const INTEL_SOURCE = Object.freeze(['ew_detect', 'cb_radar', 'inf_designate', 'uav_loss']);

/** 电战单位角色（R-2.9） */
export const EW_ROLE = Object.freeze(['ew_jammer', 'ew_detector', 'uav_operator']);

/** 战机状态（R-9.1） */
export const FIGHTER_STATUS = Object.freeze(['ready', 'cooling', 'lost']);

/** 反炮兵雷达状态（R-4.8 / R-9.1） */
export const RADAR_STATUS = Object.freeze(['intact', 'damaged', 'destroyed']);

/**
 * 命令类型（R-9.3）。
 *
 * `guide` 在 v0.11 改了语义：从「间瞄 / 空袭引导」变成**步兵目视标定，产出 L2 intel**（R-1.4.7），
 * 不再提供命中加成——所以命令上只剩一个 `target`（敌方单位 id）。
 * `air_strike` 保留，但改由营部下达、**不占主行动**（R-2.6）。
 */
export const ORDER_TYPE = Object.freeze([
  'move',
  'fire',
  'overwatch',
  'conceal',
  'supply',
  'guide',
  'indirect_fire',
  'air_strike',
  'strike_radar',
  'launch_uav',
  'ew_toggle',
  'air_defense',
  'posture',
  'abort',
]);

/** 拒绝原因码（R-9.4） */
export const REJECT_REASON = Object.freeze([
  // v1 既有
  'FF-BLOCKED',
  'NO_LOS',
  'OUT_OF_RANGE',
  'INSUFFICIENT_AMMO',
  'INVALID_PATH',
  'STACK_FULL',
  'C2_DELAYED',
  'UNIT_DESTROYED',
  'CONCEAL_FAILED', // 隐蔽条件不满足（开阔地 / 移动过 / 建制不符），与路径无关
  // v2 新增
  'NO_INDICATION', // 远程打击缺 indication 或 intel_id 不存在（禁盲打，R-1.4.7）
  'INTEL_EXPIRED', // 情报已过期（expires_turn < 本回合）
  'INTEL_STALE', // L2 目标已移动或已被摧毁
  'INTEL_MISMATCH', // indication.level 与情报实际级别不符
  'L2_BLOCKED', // 目视标定条件不满足
  'NOT_HQ', // 空袭 / 拔雷达不是由本方营部下达
  'NO_SORTIE', // 本回合 1 架次已用（空袭与拔雷达合计）
  'AIR_COOLDOWN', // 战机池中没有冷却完毕的战机
  'RADAR_GONE', // 目标雷达已被摧毁
  'NO_AD_WEAPON', // 单位没有 sam 类武器，不能下达 air_defense
  'UAV_STOCK_EMPTY', // 该型号无人机库存为 0
  'UAV_BUSY', // 操作组已有在空无人机、正在整备，或本回合已放飞
  'UAV_MODEL_MISMATCH', // 型号不归该操作组 controls
  'UAV_JAMMED', // 无人机路径在敌方禁飞区边缘被截断（不告知边界全貌）
  'EW_BUSY', // 该电战单位本回合已切换过一次开关
]);

/** 友伤触发源（R-5.1） */
export const FF_CAUSE = Object.freeze([
  'FF-IND',
  'FF-AIR',
  'FF-PASS',
  'FF-CQB',
  'FF-SPLASH',
  'FF-GUIDE',
  'FF-MINE',
]);

/**
 * @param {string} value
 * @param {readonly string[]} set
 * @returns {boolean}
 */
export function isEnum(value, set) {
  return typeof value === 'string' && set.includes(value);
}

/** 把 ['a','b'] 渲染成提示用的 "a | b" */
export function enumHint(set) {
  return set.join(' | ');
}
