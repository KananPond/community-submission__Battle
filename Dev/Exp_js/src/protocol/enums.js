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

/** 命令类型（R-9.3） */
export const ORDER_TYPE = Object.freeze([
  'move',
  'fire',
  'overwatch',
  'conceal',
  'supply',
  'indirect_fire',
  'air_strike',
  'posture',
  'guide',
  'abort',
]);

/** 拒绝原因码（R-9.4） */
export const REJECT_REASON = Object.freeze([
  'FF-BLOCKED',
  'NO_LOS',
  'OUT_OF_RANGE',
  'INSUFFICIENT_AMMO',
  'INVALID_PATH',
  'STACK_FULL',
  'C2_DELAYED',
  'UNIT_DESTROYED',
  'CONCEAL_FAILED', // 隐蔽条件不满足（开阔地 / 移动过 / 建制不符），与路径无关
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
