/**
 * State（引擎 → bot）的结构校验。对应 RULES.md R-9.1。
 *
 * 只做结构与一致性校验，不做规则裁决——"这个单位能不能看见那个敌人"属于引擎的事。
 */

import {
  PHASE,
  SIDE,
  POSTURE,
  COHESION,
  FORM,
  CONFIDENCE,
  ENEMY_CLASS,
  AMMO_TYPE,
  FF_CAUSE,
  REJECT_REASON,
  OBJECTIVE_OWNER,
  OBJECTIVE_KIND,
  INTEL_LEVEL,
  INTEL_SOURCE,
  EW_ROLE,
  FIGHTER_STATUS,
  RADAR_STATUS,
  ORDER_TYPE,
  isEnum,
  enumHint,
} from './enums.js';
import { ERR, Errors, check, isPlainObject, isInt } from './errors.js';
import { PROTOCOL_VERSION, GRID, SQUAD_FULL_STRENGTH, MAX_SUPPLY_TARGETS } from './version.js';
import { inBounds, fmt } from './hex.js';

/** 压制值上限。R-2.4 标【待标定】，暂按归一的 0~1 处理。 */
export const SUPPRESSION_MAX = 1;

/** 步兵形态对应的人数区间（R-2.3.1）。 */
const STRENGTH_BY_FORM = Object.freeze({
  squad: [5, SQUAD_FULL_STRENGTH],
  team: [2, 3],
  straggler: [1, 1],
});

/**
 * @param {unknown} state
 * @param {{grid?:{cols:number,rows:number}}} [opts]
 * @returns {{ok:boolean, errors:{code:string,path:string,message:string}[]}}
 */
export function validateState(state, opts = {}) {
  const grid = opts.grid ?? GRID;
  const errs = new Errors();

  if (!isPlainObject(state)) {
    errs.add(ERR.TYPE, '$', 'State 必须是对象');
    return errs.result();
  }

  if (state.version !== PROTOCOL_VERSION) {
    errs.add(ERR.VERSION, '$.version', `协议版本必须是 ${PROTOCOL_VERSION}，收到 ${JSON.stringify(state.version)}`);
  }
  if (!isInt(state.turn) || state.turn < 0) {
    errs.add(ERR.RANGE, '$.turn', 'turn 必须是非负整数');
  }
  check(isEnum(state.phase, PHASE), errs, ERR.ENUM, '$.phase', `phase 必须是 ${enumHint(PHASE)}`);
  check(isEnum(state.side, SIDE), errs, ERR.ENUM, '$.side', `side 必须是 ${enumHint(SIDE)}`);

  validateUnits(state.units, errs, grid);
  validateEnemies(state.visible_enemies, errs, grid);
  validateTerrain(state.terrain, errs, grid);
  validateIntel(state.intel, errs, grid);
  validateUavStock(state.uav_stock, errs);
  validateAir(state.air, errs);
  validateEnemyAir(state.enemy_air, errs);
  validateRadars(state.radars, errs);
  validateObjectives(state.objectives, errs, grid);
  validateWarnings(state.friendly_fire_warning, errs);
  validateRejections(state.rejections, errs);

  return errs.result();
}

function validateUnits(units, errs, grid) {
  if (!Array.isArray(units)) {
    errs.add(ERR.TYPE, '$.units', 'units 必须是数组');
    return;
  }
  const seen = new Set();
  units.forEach((u, i) => {
    const p = `$.units[${i}]`;
    if (!isPlainObject(u)) {
      errs.add(ERR.TYPE, p, '单位必须是对象');
      return;
    }
    if (typeof u.id !== 'string' || u.id.length === 0) {
      errs.add(ERR.MISSING, `${p}.id`, '单位缺少 id');
    } else if (seen.has(u.id)) {
      errs.add(ERR.DUPLICATE, `${p}.id`, `单位 id 重复：${u.id}`);
    } else {
      seen.add(u.id);
    }

    if (typeof u.kind !== 'string' || u.kind.length === 0) {
      errs.add(ERR.MISSING, `${p}.kind`, '单位缺少 kind');
    }

    if (!Array.isArray(u.pos) || u.pos.length !== 2 || !u.pos.every(isInt)) {
      errs.add(ERR.TYPE, `${p}.pos`, 'pos 必须是 [col, row] 两个整数');
    } else if (!inBounds(u.pos, grid)) {
      errs.add(ERR.RANGE, `${p}.pos`, `pos ${fmt(u.pos)} 越界（${grid.cols}×${grid.rows}）`);
    }

    if (u.facing !== undefined && (!isInt(u.facing) || u.facing < 0 || u.facing > 359)) {
      errs.add(ERR.RANGE, `${p}.facing`, 'facing 必须是 0~359 的整数');
    }
    if (u.posture !== undefined && !isEnum(u.posture, POSTURE)) {
      errs.add(ERR.ENUM, `${p}.posture`, `posture 必须是 ${enumHint(POSTURE)}`);
    }
    if (u.cohesion !== undefined && !isEnum(u.cohesion, COHESION)) {
      errs.add(ERR.ENUM, `${p}.cohesion`, `cohesion 必须是 ${enumHint(COHESION)}`);
    }
    if (u.concealed !== undefined && typeof u.concealed !== 'boolean') {
      errs.add(ERR.TYPE, `${p}.concealed`, 'concealed 必须是布尔值');
    }
    if (typeof u.in_net !== 'boolean') {
      errs.add(ERR.TYPE, `${p}.in_net`, 'in_net 必须是布尔值');
    }
    if (typeof u.suppression !== 'number' || u.suppression < 0 || u.suppression > SUPPRESSION_MAX) {
      errs.add(ERR.RANGE, `${p}.suppression`, `suppression 必须是 0~${SUPPRESSION_MAX} 的数`);
    }

    validateForm(u, p, errs);
    validateAmmo(u.ammo, `${p}.ammo`, errs, false);
    validateAmmo(u.supply, `${p}.supply`, errs, true);
    validateSupplyCap(u, p, errs);
    validatePending(u.pending, `${p}.pending`, errs);
    validateActive(u.active, `${p}.active`, errs);
    validateM3UnitFields(u, p, errs);
  });
}

/**
 * M3 新增的单位字段（R-9.1）：电战 / 无人机 / 操作组。
 *
 * 都是「只有对应单位才有」的可选字段：出现就校验形状，不出现不管——协议层不猜 `kind` 命名。
 */
function validateM3UnitFields(u, p, errs) {
  if (u.ew !== undefined) {
    if (!isPlainObject(u.ew)) {
      errs.add(ERR.TYPE, `${p}.ew`, 'ew 必须是对象 {role, on}');
    } else {
      check(isEnum(u.ew.role, EW_ROLE), errs, ERR.ENUM, `${p}.ew.role`, `role 必须是 ${enumHint(EW_ROLE)}`);
      if (typeof u.ew.on !== 'boolean') {
        errs.add(ERR.MISSING, `${p}.ew.on`, 'ew 缺少 on（开机状态）');
      }
    }
  }
  if (u.endurance_left !== undefined && (!isInt(u.endurance_left) || u.endurance_left < 0)) {
    errs.add(ERR.RANGE, `${p}.endurance_left`, 'endurance_left 必须是非负整数（无人机滞空剩余回合）');
  }
  if (u.operator !== undefined && (typeof u.operator !== 'string' || u.operator.length === 0)) {
    errs.add(ERR.TYPE, `${p}.operator`, 'operator 必须是非空字符串（无人机所属操作组 id）');
  }
  if (u.launched_this_turn !== undefined && typeof u.launched_this_turn !== 'boolean') {
    errs.add(ERR.TYPE, `${p}.launched_this_turn`, 'launched_this_turn 必须是布尔值');
  }
  if (u.refit !== undefined && (!isInt(u.refit) || u.refit < 0)) {
    errs.add(ERR.RANGE, `${p}.refit`, 'refit 必须是非负整数（操作组整备剩余回合）');
  }
}

/**
 * 补给源每回合可补几个单位（R-4.7.1：营部 1 个、补给车 3 个）。
 *
 * 引擎必须显式给出，别让协议层去猜 `kind` 命名——猜错就是把规则判错。
 */
function validateSupplyCap(u, p, errs) {
  const hasPool = u.supply !== undefined;
  if (u.supply_max_targets === undefined) {
    if (hasPool) {
      errs.add(ERR.MISSING, `${p}.supply_max_targets`, '有 supply 池就必须给 supply_max_targets（营部 1、补给车 3，R-4.7.1）');
    }
    return;
  }
  if (!isInt(u.supply_max_targets) || u.supply_max_targets < 1 || u.supply_max_targets > MAX_SUPPLY_TARGETS) {
    errs.add(
      ERR.RANGE,
      `${p}.supply_max_targets`,
      `supply_max_targets 必须是 1~${MAX_SUPPLY_TARGETS} 的整数（R-4.7.1）`,
    );
    return;
  }
  if (!hasPool) {
    errs.add(ERR.INCONSISTENT, `${p}.supply_max_targets`, '没有 supply 池的单位不应带 supply_max_targets');
  }
}

/** 步兵的 form / strength / parent 三者必须自洽（R-2.3）。 */
function validateForm(u, p, errs) {
  const hasForm = u.form !== undefined;
  const hasStrength = u.strength !== undefined;

  if (!hasForm && !hasStrength) return; // 非步兵单位（车辆、火炮、补给车）

  if (!hasForm) {
    errs.add(ERR.MISSING, `${p}.form`, '给了 strength 就必须给 form');
    return;
  }
  if (!isEnum(u.form, FORM)) {
    errs.add(ERR.ENUM, `${p}.form`, `form 必须是 ${enumHint(FORM)}`);
    return;
  }
  if (!hasStrength) {
    errs.add(ERR.MISSING, `${p}.strength`, '步兵单位必须给 strength（当前人数）');
    return;
  }
  if (!isInt(u.strength) || u.strength < 1) {
    errs.add(ERR.RANGE, `${p}.strength`, 'strength 必须是 ≥1 的整数');
    return;
  }

  const [lo, hi] = STRENGTH_BY_FORM[u.form];
  if (u.strength < lo || u.strength > hi) {
    errs.add(
      ERR.INCONSISTENT,
      `${p}.strength`,
      `form=${u.form} 的人数应为 ${lo}~${hi}，收到 ${u.strength}（R-2.3.1）`,
    );
  }

  if (u.form === 'squad') {
    if (u.parent !== undefined && u.parent !== null) {
      errs.add(ERR.INCONSISTENT, `${p}.parent`, 'form=squad 不应带 parent');
    }
  } else if (typeof u.parent !== 'string' || u.parent.length === 0) {
    errs.add(ERR.MISSING, `${p}.parent`, `form=${u.form} 必须指回原班 parent`);
  }
}

/** ammo / supply 都是「弹种 → 非负整数」。supply 允许为空对象。 */
function validateAmmo(obj, p, errs, allowEmpty) {
  if (obj === undefined) return;
  if (!isPlainObject(obj)) {
    errs.add(ERR.TYPE, p, '必须是对象');
    return;
  }
  const keys = Object.keys(obj);
  if (keys.length === 0 && !allowEmpty) {
    errs.add(ERR.INCONSISTENT, p, '弹药对象不能为空');
  }
  for (const k of keys) {
    if (!isEnum(k, AMMO_TYPE)) {
      errs.add(ERR.ENUM, `${p}.${k}`, `未知弹种，应为 ${enumHint(AMMO_TYPE)}`);
      continue;
    }
    if (!isInt(obj[k]) || obj[k] < 0) {
      errs.add(ERR.RANGE, `${p}.${k}`, '弹药数是 ≥0 的整数');
    }
  }
}

/** pending 是 R-3.5.5 的可观测性字段。 */
function validatePending(pending, p, errs) {
  if (pending === null || pending === undefined) return;
  if (!isPlainObject(pending)) {
    errs.add(ERR.TYPE, p, 'pending 必须是对象或 null');
    return;
  }
  if (typeof pending.order_id !== 'string' || pending.order_id.length === 0) {
    errs.add(ERR.MISSING, `${p}.order_id`, 'pending 缺少 order_id');
  }
  if (!isInt(pending.ready_turn) || pending.ready_turn < 0) {
    errs.add(ERR.RANGE, `${p}.ready_turn`, 'ready_turn 必须是非负整数');
  }
  if (!isInt(pending.delay) || pending.delay < 0) {
    errs.add(ERR.RANGE, `${p}.delay`, 'delay 必须是非负整数');
  }
}

/** active 是 R-3.5.3 的惯性可观测性字段：上一条已生效、可能还没走完的命令。 */
function validateActive(active, p, errs) {
  if (active === null || active === undefined) return;
  if (!isPlainObject(active)) {
    errs.add(ERR.TYPE, p, 'active 必须是对象');
    return;
  }
  // order_id 允许空串：引擎在移动相位里合成的「走一格」片段不对应任何一条命令
  if (typeof active.order_id !== 'string') {
    errs.add(ERR.TYPE, `${p}.order_id`, 'order_id 必须是字符串');
  }
  if (!isEnum(active.type, ORDER_TYPE)) {
    errs.add(ERR.ENUM, `${p}.type`, `type 必须是 ${enumHint(ORDER_TYPE)}`);
  }
  if (!isInt(active.steps_left) || active.steps_left < 0) {
    errs.add(ERR.RANGE, `${p}.steps_left`, 'steps_left 必须是非负整数');
  }
}

function validateEnemies(list, errs, grid) {
  if (!Array.isArray(list)) {
    errs.add(ERR.TYPE, '$.visible_enemies', 'visible_enemies 必须是数组');
    return;
  }
  const seen = new Set();
  list.forEach((e, i) => {
    const p = `$.visible_enemies[${i}]`;
    if (!isPlainObject(e)) {
      errs.add(ERR.TYPE, p, '必须是对象');
      return;
    }
    if (typeof e.id !== 'string' || e.id.length === 0) {
      errs.add(ERR.MISSING, `${p}.id`, '缺少 id');
    } else if (seen.has(e.id)) {
      errs.add(ERR.DUPLICATE, `${p}.id`, `敌方 id 重复：${e.id}`);
    } else {
      seen.add(e.id);
    }

    if (!Array.isArray(e.pos) || e.pos.length !== 2 || !e.pos.every(isInt)) {
      errs.add(ERR.TYPE, `${p}.pos`, 'pos 必须是 [col, row] 两个整数');
    } else if (!inBounds(e.pos, grid)) {
      errs.add(ERR.RANGE, `${p}.pos`, `pos ${fmt(e.pos)} 越界`);
    }

    check(isEnum(e.cls, ENEMY_CLASS), errs, ERR.ENUM, `${p}.cls`, `cls 必须是 ${enumHint(ENEMY_CLASS)}`);
    const confOk = check(
      isEnum(e.confidence, CONFIDENCE),
      errs,
      ERR.ENUM,
      `${p}.confidence`,
      `confidence 必须是 ${enumHint(CONFIDENCE)}`,
    );
    if (typeof e.stale !== 'boolean') {
      errs.add(ERR.TYPE, `${p}.stale`, 'stale 必须是布尔值');
    }
    if (confOk && typeof e.stale === 'boolean') {
      if (e.confidence === 'last_known' && e.stale !== true) {
        errs.add(ERR.INCONSISTENT, `${p}.stale`, 'confidence=last_known 时 stale 必须为 true');
      }
      if (e.confidence !== 'last_known' && e.stale === true) {
        errs.add(ERR.INCONSISTENT, `${p}.confidence`, 'stale=true 时 confidence 必须是 last_known');
      }
    }
    if (!isInt(e.last_seen_turn) || e.last_seen_turn < 0) {
      errs.add(ERR.RANGE, `${p}.last_seen_turn`, 'last_seen_turn 必须是非负整数');
    }
  });
}

/**
 * 地形（R-9.1，v2）：`{grid, rows, road_rows, changed_rows}`。
 *
 * 首帧全量给 `rows` / `road_rows`（各 grid.rows 行、每行 grid.cols 个字符），其后每帧只给 `changed_rows`。
 * v1 的 `cells` 数组作废——150×150 的 `{pos,t}` 数组约 500KB，逼近单行 1MB 上限（R-8.4）。
 * 只校验形状：地形代码里含烟幕这类动态层，RULES 没给它的字符编码，协议层不去猜。
 */
function validateTerrain(terrain, errs, grid) {
  if (!isPlainObject(terrain)) {
    errs.add(ERR.TYPE, '$.terrain', 'terrain 必须是对象');
    return;
  }
  const g = terrain.grid;
  if (!Array.isArray(g) || g.length !== 2 || !g.every(isInt)) {
    errs.add(ERR.TYPE, '$.terrain.grid', 'grid 必须是 [cols, rows]');
  } else if (g[0] !== grid.cols || g[1] !== grid.rows) {
    errs.add(ERR.INCONSISTENT, '$.terrain.grid', `grid 应为 [${grid.cols}, ${grid.rows}]，收到 [${g[0]}, ${g[1]}]`);
  }

  if (terrain.cells !== undefined) {
    errs.add(ERR.SCHEMA, '$.terrain.cells', 'v2 起地形按行字符串下发，cells 已作废（R-9.1）');
  }

  const hasRows = terrain.rows !== undefined;
  const hasRoadRows = terrain.road_rows !== undefined;
  // 首帧全量是 rows + road_rows 一起给；只给一半等于让 bot 拿不到道路叠加层。
  if (hasRows && !hasRoadRows) {
    errs.add(ERR.MISSING, '$.terrain.road_rows', '首帧全量地形必须同时给 rows 与 road_rows（R-9.1）');
  }
  if (hasRoadRows && !hasRows) {
    errs.add(ERR.MISSING, '$.terrain.rows', '给了 road_rows 就必须同时给 rows（R-9.1）');
  }
  if (hasRows) validateRowStrings(terrain.rows, '$.terrain.rows', errs, grid, 'rows');
  if (hasRoadRows) validateRowStrings(terrain.road_rows, '$.terrain.road_rows', errs, grid, 'road_rows');

  const hasChanged = terrain.changed_rows !== undefined;
  if (!hasRows && !hasChanged) {
    errs.add(ERR.MISSING, '$.terrain.changed_rows', '地形不能为空：首帧给 rows / road_rows，其后给 changed_rows（R-9.1）');
  }
  if (hasChanged) validateChangedRows(terrain.changed_rows, errs, grid);
}

/** 一组「每行一个字符串」的整行数据。 */
function validateRowStrings(list, p, errs, grid, label) {
  if (!Array.isArray(list)) {
    errs.add(ERR.TYPE, p, `${label} 必须是字符串数组`);
    return;
  }
  if (list.length !== grid.rows) {
    errs.add(ERR.INCONSISTENT, p, `${label} 应为 ${grid.rows} 行，收到 ${list.length} 行`);
  }
  list.forEach((row, r) => {
    if (typeof row !== 'string') {
      errs.add(ERR.TYPE, `${p}[${r}]`, '每行必须是字符串');
    } else if (row.length !== grid.cols) {
      errs.add(ERR.INCONSISTENT, `${p}[${r}]`, `每行应为 ${grid.cols} 个字符，收到 ${row.length} 个`);
    }
  });
}

/** `changed_rows` 是 `{行号: "整行字符串"}`，只含发生变化的行（烟幕生灭、建筑损毁）。 */
function validateChangedRows(obj, errs, grid) {
  const p = '$.terrain.changed_rows';
  if (!isPlainObject(obj)) {
    errs.add(ERR.TYPE, p, 'changed_rows 必须是对象 {行号: 整行字符串}');
    return;
  }
  for (const [k, row] of Object.entries(obj)) {
    if (!/^\d+$/.test(k) || Number(k) >= grid.rows) {
      errs.add(ERR.RANGE, `${p}.${k}`, `行号必须是 0~${grid.rows - 1} 的整数`);
      continue;
    }
    if (typeof row !== 'string') {
      errs.add(ERR.TYPE, `${p}.${k}`, '变化行必须是字符串');
    } else if (row.length !== grid.cols) {
      errs.add(ERR.INCONSISTENT, `${p}.${k}`, `变化行应为 ${grid.cols} 个字符，收到 ${row.length} 个`);
    }
  }
}

/**
 * 本方持有的全部目标指示（R-1.4.7）。
 *
 * `deviation` 明确不下发：把已掷出的偏差格数告诉 bot 等于报出真值在哪一圈，L1 就没意义了。
 * 实际偏差与方向只写进 replay 的 `intel_created` 事件。
 */
function validateIntel(list, errs, grid) {
  if (!Array.isArray(list)) {
    errs.add(ERR.TYPE, '$.intel', 'intel 必须是数组');
    return;
  }
  const seen = new Set();
  list.forEach((it, i) => {
    const p = `$.intel[${i}]`;
    if (!isPlainObject(it)) {
      errs.add(ERR.TYPE, p, '情报条目必须是对象');
      return;
    }
    if (typeof it.id !== 'string' || it.id.length === 0) {
      errs.add(ERR.MISSING, `${p}.id`, '缺少 id');
    } else if (seen.has(it.id)) {
      errs.add(ERR.DUPLICATE, `${p}.id`, `intel id 重复：${it.id}`);
    } else {
      seen.add(it.id);
    }

    check(isEnum(it.level, INTEL_LEVEL), errs, ERR.ENUM, `${p}.level`, `level 必须是 ${enumHint(INTEL_LEVEL)}`);
    if (!Array.isArray(it.approx_pos) || it.approx_pos.length !== 2 || !it.approx_pos.every(isInt)) {
      errs.add(ERR.TYPE, `${p}.approx_pos`, 'approx_pos 必须是 [col, row] 两个整数');
    } else if (!inBounds(it.approx_pos, grid)) {
      errs.add(ERR.RANGE, `${p}.approx_pos`, `approx_pos ${fmt(it.approx_pos)} 越界`);
    }
    if (!isInt(it.expires_turn) || it.expires_turn < 0) {
      errs.add(ERR.RANGE, `${p}.expires_turn`, 'expires_turn 必须是非负整数');
    }
    check(isEnum(it.source, INTEL_SOURCE), errs, ERR.ENUM, `${p}.source`, `source 必须是 ${enumHint(INTEL_SOURCE)}`);
    if (typeof it.target_id !== 'string' || it.target_id.length === 0) {
      errs.add(ERR.MISSING, `${p}.target_id`, '缺少 target_id（情报指向的敌方单位 id）');
    }
    if (it.deviation !== undefined) {
      errs.add(ERR.SCHEMA, `${p}.deviation`, '已掷出的偏差不下发到 State（R-1.4.7 口径修订）');
    }
  });
}

/** 本方各无人机型号的剩余库存（R-2.9）：型号 id → 剩余架数。空对象合法（没买无人机）。 */
function validateUavStock(stock, errs) {
  if (!isPlainObject(stock)) {
    errs.add(ERR.TYPE, '$.uav_stock', 'uav_stock 必须是对象 {型号id: 剩余架数}');
    return;
  }
  for (const [model, n] of Object.entries(stock)) {
    if (!isInt(n) || n < 0) {
      errs.add(ERR.RANGE, `$.uav_stock.${model}`, '剩余架数必须是 ≥0 的整数');
    }
  }
}

/** 本方战机池（R-9.1 / R-4.5）。 */
function validateAir(air, errs) {
  if (!isPlainObject(air)) {
    errs.add(ERR.TYPE, '$.air', 'air 必须是对象');
    return;
  }
  if (!Array.isArray(air.fighters)) {
    errs.add(ERR.TYPE, '$.air.fighters', 'fighters 必须是数组');
  } else {
    const seen = new Set();
    air.fighters.forEach((f, i) => {
      const p = `$.air.fighters[${i}]`;
      if (!isPlainObject(f)) {
        errs.add(ERR.TYPE, p, '战机条目必须是对象');
        return;
      }
      if (typeof f.id !== 'string' || f.id.length === 0) {
        errs.add(ERR.MISSING, `${p}.id`, '缺少 id');
      } else if (seen.has(f.id)) {
        errs.add(ERR.DUPLICATE, `${p}.id`, `战机 id 重复：${f.id}`);
      } else {
        seen.add(f.id);
      }
      check(
        isEnum(f.status, FIGHTER_STATUS),
        errs,
        ERR.ENUM,
        `${p}.status`,
        `status 必须是 ${enumHint(FIGHTER_STATUS)}`,
      );
      if (!isInt(f.cooldown_left) || f.cooldown_left < 0) {
        errs.add(ERR.RANGE, `${p}.cooldown_left`, 'cooldown_left 必须是非负整数');
      }
    });
  }
  if (typeof air.acm !== 'number' || !Number.isFinite(air.acm)) {
    errs.add(ERR.TYPE, '$.air.acm', 'acm 必须是数');
  }
  if (typeof air.used_this_turn !== 'boolean') {
    errs.add(ERR.TYPE, '$.air.used_this_turn', 'used_this_turn 必须是布尔值');
  }
}

/** 敌方空中力量只给数量与 ACM，不给单机冷却（R-9.1）。 */
function validateEnemyAir(enemyAir, errs) {
  if (!isPlainObject(enemyAir)) {
    errs.add(ERR.TYPE, '$.enemy_air', 'enemy_air 必须是对象 {count, acm}');
    return;
  }
  if (!isInt(enemyAir.count) || enemyAir.count < 0) {
    errs.add(ERR.RANGE, '$.enemy_air.count', 'count 必须是非负整数');
  }
  if (typeof enemyAir.acm !== 'number' || !Number.isFinite(enemyAir.acm)) {
    errs.add(ERR.TYPE, '$.enemy_air.acm', 'acm 必须是数');
  }
  if (enemyAir.fighters !== undefined) {
    errs.add(ERR.SCHEMA, '$.enemy_air.fighters', '敌方只给数量与 ACM，不给单机冷却（R-9.1）');
  }
}

/**
 * 双方反炮兵雷达的状态与累计架次（R-4.8 / R-9.1）。
 *
 * 摧毁雷达是计分项、4 架次进度双方都要看得见，但雷达是场外资产——**点位不下发**。
 */
function validateRadars(list, errs) {
  if (!Array.isArray(list)) {
    errs.add(ERR.TYPE, '$.radars', 'radars 必须是数组');
    return;
  }
  const seen = new Set();
  list.forEach((r, i) => {
    const p = `$.radars[${i}]`;
    if (!isPlainObject(r)) {
      errs.add(ERR.TYPE, p, '雷达条目必须是对象');
      return;
    }
    if (typeof r.id !== 'string' || r.id.length === 0) {
      errs.add(ERR.MISSING, `${p}.id`, '缺少 id');
    } else if (seen.has(r.id)) {
      errs.add(ERR.DUPLICATE, `${p}.id`, `雷达 id 重复：${r.id}`);
    } else {
      seen.add(r.id);
    }
    check(isEnum(r.side, SIDE), errs, ERR.ENUM, `${p}.side`, `side 必须是 ${enumHint(SIDE)}`);
    check(isEnum(r.status, RADAR_STATUS), errs, ERR.ENUM, `${p}.status`, `status 必须是 ${enumHint(RADAR_STATUS)}`);
    if (!isInt(r.sorties) || r.sorties < 0 || r.sorties > 4) {
      errs.add(ERR.RANGE, `${p}.sorties`, 'sorties 必须是 0~4 的整数（累计架次，R-4.8）');
    }
    if (r.pos !== undefined) {
      errs.add(ERR.SCHEMA, `${p}.pos`, '雷达是场外资产，点位不下发（R-9.1）');
    }
  });
}

function validateObjectives(list, errs, grid) {
  if (!Array.isArray(list)) {
    errs.add(ERR.TYPE, '$.objectives', 'objectives 必须是数组');
    return;
  }
  list.forEach((o, i) => {
    const p = `$.objectives[${i}]`;
    if (!isPlainObject(o)) {
      errs.add(ERR.TYPE, p, '必须是对象');
      return;
    }
    if (typeof o.id !== 'string' || o.id.length === 0) errs.add(ERR.MISSING, `${p}.id`, '缺少 id');
    if (!Array.isArray(o.pos) || o.pos.length !== 2 || !o.pos.every(isInt)) {
      errs.add(ERR.TYPE, `${p}.pos`, 'pos 必须是 [col, row]');
    } else if (!inBounds(o.pos, grid)) {
      errs.add(ERR.RANGE, `${p}.pos`, `pos ${fmt(o.pos)} 越界`);
    }
    check(isEnum(o.kind, OBJECTIVE_KIND), errs, ERR.ENUM, `${p}.kind`, `kind 必须是 ${enumHint(OBJECTIVE_KIND)}`);
    check(isEnum(o.owner, OBJECTIVE_OWNER), errs, ERR.ENUM, `${p}.owner`, `owner 必须是 ${enumHint(OBJECTIVE_OWNER)}`);
  });
}

function validateWarnings(list, errs) {
  if (list === undefined) return;
  if (!Array.isArray(list)) {
    errs.add(ERR.TYPE, '$.friendly_fire_warning', '必须是数组');
    return;
  }
  list.forEach((w, i) => {
    const p = `$.friendly_fire_warning[${i}]`;
    if (!isPlainObject(w)) {
      errs.add(ERR.TYPE, p, '必须是对象');
      return;
    }
    if (typeof w.order_id !== 'string' || w.order_id.length === 0) {
      errs.add(ERR.MISSING, `${p}.order_id`, '缺少 order_id');
    }
    check(isEnum(w.cause, FF_CAUSE), errs, ERR.ENUM, `${p}.cause`, `cause 必须是 ${enumHint(FF_CAUSE)}`);
    if (!isInt(w.friendlies_in_radius) || w.friendlies_in_radius < 0) {
      errs.add(ERR.RANGE, `${p}.friendlies_in_radius`, '必须是非负整数');
    }
    if (typeof w.estimated_p_ff !== 'number' || w.estimated_p_ff < 0 || w.estimated_p_ff > 1) {
      errs.add(ERR.RANGE, `${p}.estimated_p_ff`, '必须是 0~1 的数');
    }
  });
}

function validateRejections(list, errs) {
  if (list === undefined) return;
  if (!Array.isArray(list)) {
    errs.add(ERR.TYPE, '$.rejections', '必须是数组');
    return;
  }
  list.forEach((r, i) => {
    const p = `$.rejections[${i}]`;
    if (!isPlainObject(r)) {
      errs.add(ERR.TYPE, p, '必须是对象');
      return;
    }
    if (typeof r.order_id !== 'string' || r.order_id.length === 0) {
      errs.add(ERR.MISSING, `${p}.order_id`, '缺少 order_id');
    }
    check(isEnum(r.reason, REJECT_REASON), errs, ERR.ENUM, `${p}.reason`, `reason 必须是 ${enumHint(REJECT_REASON)}`);
  });
}
