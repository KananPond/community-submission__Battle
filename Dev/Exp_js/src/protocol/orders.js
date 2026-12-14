/**
 * Orders（bot → 引擎）的结构校验。对应 RULES.md R-9.2 / R-9.3。
 *
 * 传入 state 时会做引用检查（单位是否存在、目标是否可见、路径是否从当前位置起步、
 * 补给是否相邻）。不传 state 则只做结构检查。
 */

import { ORDER_TYPE, AMMO_TYPE, POSTURE, INTEL_LEVEL, isEnum, enumHint } from './enums.js';
import { ERR, Errors, check, isPlainObject, isInt } from './errors.js';
import { PROTOCOL_VERSION, GRID, MAX_SUPPLY_TARGETS } from './version.js';
import { inBounds, isAdjacent, isContiguousPath, fmt } from './hex.js';

/** 补给车一次最多补 3 个；营部只有 1 个，见 R-4.7.1。 */
const HQ_SUPPLY_TARGETS = 1;

/**
 * R-2.6 的主行动集合：一个基层单位每回合只能选其中一项。
 *
 * v2 调整：`air_strike` 移出（改由营部下达、不占主行动）；新增 `launch_uav`（操作组主行动）
 * 与 `air_defense`（占主行动，需 sam 类武器）。`ew_toggle` / `strike_radar` / `abort` 同样不占主行动。
 *
 * 表里没列 `posture`（切换战斗态，R-2.5）与 `abort`（撤销未结算任务），
 * 这两个不占主行动名额，否则会出现「开火后不能切战斗态」这种反直觉结果。
 * `indirect_fire` 不在 R-2.6 的表内，但它是炮兵的开火，move-or-fire 同样适用，故一并计入。
 */
const MAIN_ACTION_TYPES = new Set([
  'move',
  'fire',
  'overwatch',
  'guide',
  'conceal',
  'supply',
  'indirect_fire',
  'launch_uav',
  'air_defense',
]);

/**
 * @param {unknown} payload
 * @param {{state?:object, grid?:{cols:number,rows:number}}} [opts]
 * @returns {{ok:boolean, errors:{code:string,path:string,message:string}[]}}
 */
export function validateOrders(payload, opts = {}) {
  const grid = opts.grid ?? GRID;
  const state = opts.state ?? null;
  const errs = new Errors();

  if (!isPlainObject(payload)) {
    errs.add(ERR.TYPE, '$', 'Orders 必须是对象');
    return errs.result();
  }
  if (payload.version !== undefined && payload.version !== PROTOCOL_VERSION) {
    errs.add(ERR.VERSION, '$.version', `协议版本必须是 ${PROTOCOL_VERSION}`);
  }
  if (!Array.isArray(payload.orders)) {
    errs.add(ERR.TYPE, '$.orders', 'orders 必须是数组');
    return errs.result();
  }

  const units = state ? indexUnits(state.units) : null;
  const enemies = state ? indexEnemies(state.visible_enemies) : null;
  const seenIds = new Set();
  /** 单位 → 本回合已占用的主行动（R-2.6），用于互斥判定 */
  const mainActions = new Map();

  payload.orders.forEach((o, i) => {
    const p = `$.orders[${i}]`;
    if (!isPlainObject(o)) {
      errs.add(ERR.TYPE, p, '命令必须是对象');
      return;
    }
    if (o.id !== undefined) {
      if (typeof o.id !== 'string' || o.id.length === 0) {
        errs.add(ERR.TYPE, `${p}.id`, 'id 必须是非空字符串或省略');
      } else if (seenIds.has(o.id)) {
        errs.add(ERR.DUPLICATE, `${p}.id`, `命令 id 重复：${o.id}`);
      } else {
        seenIds.add(o.id);
      }
    }
    if (typeof o.unit !== 'string' || o.unit.length === 0) {
      errs.add(ERR.MISSING, `${p}.unit`, '缺少 unit');
      return;
    }
    if (!check(isEnum(o.type, ORDER_TYPE), errs, ERR.ENUM, `${p}.type`, `type 必须是 ${enumHint(ORDER_TYPE)}`)) {
      return;
    }

    const unit = units ? units.get(o.unit) : undefined;
    if (units && !unit) {
      errs.add(ERR.UNKNOWN_REF, `${p}.unit`, `单位不存在或已不在场上：${o.unit}`);
      return;
    }

    // 单位级禁令：命中后不再做该条命令的其余校验，避免刷出一片重复错误。
    if (unit && rejectByUnitState(unit, o, p, errs)) return;

    // 主行动互斥（R-2.6）
    if (MAIN_ACTION_TYPES.has(o.type)) {
      const prev = mainActions.get(o.unit);
      if (prev !== undefined) {
        errs.add(
          ERR.INCONSISTENT,
          `${p}.type`,
          `单位 ${o.unit} 本回合已选择主行动 ${prev}，不能再下 ${o.type}（R-2.6 一个单位每回合只能选一项主行动）`,
        );
      } else {
        mainActions.set(o.unit, o.type);
      }
    }

    switch (o.type) {
      case 'move':
        validateMove(o, p, grid, unit, errs);
        break;
      case 'fire':
        validateFire(o, p, unit, enemies, errs);
        break;
      case 'overwatch':
        validateOverwatch(o, p, errs);
        break;
      case 'conceal':
        validateConceal(o, p, unit, errs);
        break;
      case 'supply':
        validateSupply(o, p, grid, unit, units, errs);
        break;
      case 'guide':
        validateGuide(o, p, errs);
        break;
      case 'indirect_fire':
        validateIndirect(o, p, errs);
        break;
      case 'air_strike':
        validateAirStrike(o, p, errs);
        break;
      case 'strike_radar':
        validateStrikeRadar(o, p, errs);
        break;
      case 'launch_uav':
        validateLaunchUav(o, p, errs);
        break;
      case 'ew_toggle':
        validateEwToggle(o, p, errs);
        break;
      case 'air_defense':
        break;
      case 'posture':
        check(isEnum(o.value, POSTURE), errs, ERR.ENUM, `${p}.value`, `value 必须是 ${enumHint(POSTURE)}`);
        break;
      case 'abort':
        if (typeof o.order_id !== 'string' || o.order_id.length === 0) {
          errs.add(ERR.MISSING, `${p}.order_id`, 'abort 必须给出要撤销的 order_id');
        }
        break;
      default:
        break;
    }
  });

  return errs.result();
}

function indexUnits(list) {
  const m = new Map();
  if (Array.isArray(list)) for (const u of list) if (u && typeof u.id === 'string') m.set(u.id, u);
  return m;
}

/**
 * 由 State 里的单位状态直接否决命令。
 *
 * 这两条都是「命令入口就该拒」的硬约束，不该推到引擎结算时才回执：
 * - 散兵不能接受命令、不能开火（R-2.3.7）
 * - rout 单位不接受任何新命令（R-3.5.2）
 *
 * @returns {boolean} 命中禁令时返回 true，调用方应停止该条命令的后续校验
 */
function rejectByUnitState(unit, order, p, errs) {
  if (unit.form === 'straggler') {
    errs.add(ERR.INCONSISTENT, `${p}.unit`, '散兵不能接受任何命令（R-2.3.7）');
    return true;
  }
  if (unit.cohesion === 'rout') {
    errs.add(ERR.INCONSISTENT, `${p}.unit`, 'rout 单位不接受任何新命令（R-3.5.2）');
    return true;
  }
  return false;
}

function indexEnemies(list) {
  const m = new Map();
  if (Array.isArray(list)) for (const e of list) if (e && typeof e.id === 'string') m.set(e.id, e);
  return m;
}

function validateMove(o, p, grid, unit, errs) {
  if (!Array.isArray(o.path) || o.path.length < 2) {
    errs.add(ERR.MISSING, `${p}.path`, 'move 需要长度 ≥2 的连续格序列');
    return;
  }
  let boundsOk = true;
  o.path.forEach((pos, k) => {
    if (!Array.isArray(pos) || pos.length !== 2 || !pos.every(isInt)) {
      errs.add(ERR.TYPE, `${p}.path[${k}]`, '路径点必须是 [col, row]');
      boundsOk = false;
      return;
    }
    if (!inBounds(pos, grid)) {
      errs.add(ERR.RANGE, `${p}.path[${k}]`, `路径点 ${fmt(pos)} 越界`);
      boundsOk = false;
    }
  });
  if (!boundsOk) return;

  const contig = isContiguousPath(o.path);
  if (!contig.ok) {
    errs.add(ERR.NOT_ADJACENT, `${p}.path[${contig.index}]`, '路径必须逐格相邻，不可跳跃（R-9.3）');
  }
  if (unit && Array.isArray(unit.pos)) {
    const [c0, r0] = o.path[0];
    if (c0 !== unit.pos[0] || r0 !== unit.pos[1]) {
      errs.add(ERR.INCONSISTENT, `${p}.path[0]`, `路径必须从单位当前位置 ${fmt(unit.pos)} 起步`);
    }
  }
}

function validateFire(o, p, unit, enemies, errs) {
  if (typeof o.target !== 'string' || o.target.length === 0) {
    errs.add(ERR.MISSING, `${p}.target`, 'fire 需要 target');
  } else if (enemies && !enemies.has(o.target)) {
    errs.add(ERR.UNKNOWN_REF, `${p}.target`, `目标不可见：${o.target}（R-4.1 只能打 detected 及以上）`);
  }
  if (o.ammo !== undefined && !isEnum(o.ammo, AMMO_TYPE)) {
    errs.add(ERR.ENUM, `${p}.ammo`, `ammo 必须是 ${enumHint(AMMO_TYPE)}`);
  }
}

function validateOverwatch(o, p, errs) {
  if (!Array.isArray(o.sector) || o.sector.length !== 2 || !o.sector.every(Number.isFinite)) {
    errs.add(ERR.TYPE, `${p}.sector`, 'sector 必须是 [起始方位, 结束方位]');
    return;
  }
  const [a, b] = o.sector;
  if (a < 0 || a > 360 || b < 0 || b > 360) {
    errs.add(ERR.RANGE, `${p}.sector`, '方位角必须在 0~360 之间');
  }
  if (a === b) {
    errs.add(ERR.INCONSISTENT, `${p}.sector`, '射界不能退化为一条线，至少要有 1° 扇面');
  }
}

function validateConceal(o, p, unit, errs) {
  if (unit && (unit.form === undefined || !['squad', 'team'].includes(unit.form))) {
    errs.add(ERR.INCONSISTENT, `${p}.unit`, 'conceal 只对步兵班 / 战斗小组有效（R-2.7）');
  }
}

function validateSupply(o, p, grid, unit, units, errs) {
  if (!Array.isArray(o.targets) || o.targets.length === 0) {
    errs.add(ERR.MISSING, `${p}.targets`, 'supply 需要 targets 数组');
    return;
  }
  if (unit && unit.supply === undefined) {
    errs.add(ERR.INCONSISTENT, `${p}.unit`, '该单位不是补给源（没有 supply 池），不能下达 supply');
  }
  const cap = supplyTargetCap(unit);
  if (o.targets.length > cap) {
    errs.add(
      ERR.RANGE,
      `${p}.targets`,
      `一次最多补给 ${cap} 个单位（R-4.7.1：营部 1 个，补给车 ${MAX_SUPPLY_TARGETS} 个）`,
    );
  }
  if (!units) return;
  o.targets.forEach((tid, k) => {
    if (typeof tid !== 'string' || tid.length === 0) {
      errs.add(ERR.TYPE, `${p}.targets[${k}]`, 'targets 里必须是单位 id 字符串');
      return;
    }
    const target = units.get(tid);
    if (!target) {
      errs.add(ERR.UNKNOWN_REF, `${p}.targets[${k}]`, `补给目标不存在：${tid}`);
      return;
    }
    if (unit && Array.isArray(unit.pos) && Array.isArray(target.pos)) {
      const same = unit.pos[0] === target.pos[0] && unit.pos[1] === target.pos[1];
      if (!same && !isAdjacent(unit.pos, target.pos)) {
        errs.add(ERR.NOT_ADJACENT, `${p}.targets[${k}]`, `补给目标 ${tid} 必须与补给源相邻（R-4.7.2）`);
      }
    }
  });
}

/**
 * 补给源每回合能补几个（R-4.7.1）。
 *
 * 协议里没有独立的「营部」标记，靠 `kind` 区分：营部型号形如 `cn_battalion_hq`，
 * 补给车形如 `cn_supply_truck`。两者都 `class=hq`，所以不能用 class。
 * 显式给 `supply_max_targets` 的优先——将来加新补给源类型不必改这里。
 */
function supplyTargetCap(unit) {
  if (!unit) return MAX_SUPPLY_TARGETS;
  if (isInt(unit.supply_max_targets)) return unit.supply_max_targets;
  if (typeof unit.kind === 'string' && /battalion_hq/.test(unit.kind)) return HQ_SUPPLY_TARGETS;
  return MAX_SUPPLY_TARGETS;
}

/**
 * 目视标定（R-9.3 / R-1.4.7）。v0.11 起语义是「步兵目视标定，产出 L2 intel」，
 * 命令上只有 `target`（敌方单位 id）；能不能标定成功（通视 / 距离 / 目标在 U·F 格内）由引擎回执 `L2_BLOCKED`。
 */
function validateGuide(o, p, errs) {
  if (typeof o.target !== 'string' || o.target.length === 0) {
    errs.add(ERR.MISSING, `${p}.target`, 'guide 需要 target（敌方单位 id）');
  }
}

/**
 * 间瞄（R-9.3 / R-1.4.7）。
 *
 * v2 起瞄准点一律取 `indication.intel_id` 对应情报的 `approx_pos`，命令里**不再有 `target_pos`**；
 * 出现即按畸形命令拒绝——留着它等于默许盲打。烟幕任务（`ammo: "smoke"`）是禁盲打的唯一例外。
 */
function validateIndirect(o, p, errs) {
  rejectTargetPos(o, p, errs);
  if (o.ammo !== undefined && !isEnum(o.ammo, AMMO_TYPE)) {
    errs.add(ERR.ENUM, `${p}.ammo`, `ammo 必须是 ${enumHint(AMMO_TYPE)}`);
  }
  if (o.ammo !== 'smoke') validateIndication(o, p, errs);
  if (!isInt(o.rounds) || o.rounds < 1) {
    errs.add(ERR.RANGE, `${p}.rounds`, 'rounds 必须是 ≥1 的整数（R-4.6）');
  }
  if (o.accept_fratricide !== undefined && typeof o.accept_fratricide !== 'boolean') {
    errs.add(ERR.TYPE, `${p}.accept_fratricide`, 'accept_fratricide 必须是布尔值');
  }
  if (o.abort_if_warning !== undefined && typeof o.abort_if_warning !== 'boolean') {
    errs.add(ERR.TYPE, `${p}.abort_if_warning`, 'abort_if_warning 必须是布尔值');
  }
}

/**
 * 空袭（R-9.3 / R-4.5）。营部身份、架次与冷却由引擎判（`NOT_HQ` / `NO_SORTIE` / `AIR_COOLDOWN`），
 * 协议层只管形状：必带 `indication`，且同样不接受 `target_pos`。
 * 烟幕豁免只属于间瞄（R-1.4.7「唯一例外」），空袭没有这个口子。
 */
function validateAirStrike(o, p, errs) {
  rejectTargetPos(o, p, errs);
  validateIndication(o, p, errs);
}

/** 拔雷达（R-9.3 / R-4.8）：不需要 indication，只要指明哪座雷达。 */
function validateStrikeRadar(o, p, errs) {
  if (typeof o.radar_id !== 'string' || o.radar_id.length === 0) {
    errs.add(ERR.MISSING, `${p}.radar_id`, 'strike_radar 需要 radar_id');
  }
}

/** 放飞无人机（R-9.3 / R-2.9）。库存、整备与 controls 归引擎判（`UAV_*` 回执）。 */
function validateLaunchUav(o, p, errs) {
  if (typeof o.model !== 'string' || o.model.length === 0) {
    errs.add(ERR.MISSING, `${p}.model`, 'launch_uav 需要 model（无人机型号 id）');
  }
}

/** 电战开关（R-9.3 / R-2.9）。每组每回合 1 次由引擎回执 `EW_BUSY`。 */
function validateEwToggle(o, p, errs) {
  if (typeof o.on !== 'boolean') {
    errs.add(ERR.MISSING, `${p}.on`, 'ew_toggle 需要 on（布尔值）');
  }
}

/** 目标指示（R-1.4.7）：`{level, intel_id}`。情报是否存在、是否过期由引擎回执。 */
function validateIndication(o, p, errs) {
  const ind = o.indication;
  if (ind === undefined || ind === null) {
    errs.add(ERR.MISSING, `${p}.indication`, '远程打击必须带 indication: {level, intel_id}（禁盲打，R-1.4.7）');
    return;
  }
  if (!isPlainObject(ind)) {
    errs.add(ERR.TYPE, `${p}.indication`, 'indication 必须是对象 {level, intel_id}');
    return;
  }
  if (!isEnum(ind.level, INTEL_LEVEL)) {
    errs.add(ERR.ENUM, `${p}.indication.level`, `level 必须是 ${enumHint(INTEL_LEVEL)}`);
  }
  if (typeof ind.intel_id !== 'string' || ind.intel_id.length === 0) {
    errs.add(ERR.MISSING, `${p}.indication.intel_id`, 'indication 缺少 intel_id');
  }
}

/** v2 已移除 `target_pos`（R-1.4.7）：出现即畸形命令。 */
function rejectTargetPos(o, p, errs) {
  if (o.target_pos !== undefined) {
    errs.add(
      ERR.SCHEMA,
      `${p}.target_pos`,
      'v2 协议已移除 target_pos：瞄准点取 indication.intel_id 对应情报的 approx_pos（R-1.4.7）',
    );
  }
}
