/**
 * 目标指示与 intel（R-1.4.7）与落点偏差（R-3.4）的纯算子。
 *
 * 这一层**不判相位、不改战场**，只做三件事：
 *   1. 掷偏差（表 1 概略定位 / 表 2 弹药投送）并按方向位移；
 *   2. 维护 intel 列表（生成 / 过期清理 / 命令侧引用校验）；
 *   3. 给出「这次远程打击能不能发」的结论。
 *
 * 状态落地（`engine.intel`、`engine.events`）由调用方传进来的 engine 承载，
 * 这里只读 `engine.map` / `engine.rng` / `engine.intel` / `engine.byId`。
 */

import { DEVIATION, HEX_DIRS, INDICATION } from './tuning.js';
import { inMap } from './map.js';

/** 掷 1d6。 */
export function roll1d6(rng) {
  return rng.int(6) + 1;
}

/** 掷 2d6（2..12）。 */
export function roll2d6(rng) {
  return roll1d6(rng) + roll1d6(rng);
}

/**
 * 方向骰点（1..6）对应的格向量。
 *
 * 平顶六角 + 奇数列北偏半格（`protocol/hex.js` 的 neighbors），所以同一个方向在奇偶列上
 * 向量不同——必须按**当前所在列**取，不能按起点取，否则走不出直线。
 */
export function dirVector(pos, dir) {
  const table = pos[0] % 2 === 1 ? HEX_DIRS.odd : HEX_DIRS.even;
  return table[dir - 1];
}

/**
 * 从 `pos` 沿 `dir` 走 `n` 格。
 *
 * R-3.4「边界处理」：偏出地图 → **贴边**（停在最外一圈对应位置），**不重掷**、不回绕。
 * 贴边会让实际偏差小于掷出的格数，这是规则允许的。
 */
export function displace(map, pos, dir, n) {
  let p = [pos[0], pos[1]];
  if (!(n > 0) || dir < 1 || dir > 6) return p;
  for (let i = 0; i < n; i += 1) {
    const v = dirVector(p, dir);
    const next = [p[0] + v[0], p[1] + v[1]];
    if (!inMap(map, next)) break;
    p = next;
  }
  return p;
}

/**
 * 查偏差表并累加修正。修正作用于**格数**，累加后不得小于 0（R-3.4）。
 * @param {object} rng
 * @param {number[]} table 下标 = 2d6 − 2
 * @param {Record<string, number>} mods
 */
export function rollDeviation(rng, table, mods = {}) {
  const roll = roll2d6(rng);
  const base = table[roll - 2] ?? 0;
  const mod = Object.values(mods).reduce((a, b) => a + (b ?? 0), 0);
  return { roll, base, mod, deviation: Math.max(0, base + mod) };
}

/**
 * 生成一条 intel。
 *
 * L1 的第一层偏差（表 1）在这里掷出并**固化进 approx_pos**；L2 的 approx_pos 就是目标真实格。
 * 掷出 0 偏差时不消耗方向骰——0 格位移没有方向可言，省下的随机数也不会扰动序列。
 *
 * @param {object} engine
 * @param {'blue'|'red'} side 情报持有方
 * @param {{level:'L1'|'L2', source:string, targetId:string, truePos:[number,number], mods?:Record<string,number>}} p
 */
export function createIntel(engine, side, { level, source, targetId, truePos, mods = {} }) {
  let deviation = 0;
  let dir = 0;
  let roll = null;
  let approx = [truePos[0], truePos[1]];

  if (level === 'L1') {
    const r = rollDeviation(engine.rng, DEVIATION.locate.table, mods);
    deviation = r.deviation;
    roll = r.roll;
    if (deviation > 0) {
      dir = roll1d6(engine.rng);
      approx = displace(engine.map, truePos, dir, deviation);
    }
  }

  const ttl = level === 'L2'
    ? (source === 'uav_loss' ? INDICATION.uavLossTtl : INDICATION.l2Ttl)
    : INDICATION.l1Ttl;

  engine.intelSeq += 1;
  const entry = {
    id: `i-${engine.intelSeq}`,
    side,
    level,
    source,
    target_id: targetId,
    approx_pos: approx,
    /** 真实格：L2 失效判定与复盘要用，但**不下发到 State**（R-1.4.7 口径修订 N1） */
    true_pos: [truePos[0], truePos[1]],
    deviation,
    dir,
    roll,
    created_turn: engine.turn,
    expires_turn: engine.turn + ttl,
  };
  engine.intel[side].push(entry);

  // 实际偏差与方向只写进 replay 事件，供复盘与训练用
  engine.events.push({
    turn: engine.turn,
    type: 'intel_created',
    side,
    intel_id: entry.id,
    level,
    source,
    target: targetId,
    approx_pos: [approx[0], approx[1]],
    true_pos: [truePos[0], truePos[1]],
    deviation,
    dir,
    roll,
  });
  return entry;
}

/** 过期清理：`expires_turn < turn` 的情报不再可用（R-1.4.7）。 */
export function pruneIntel(engine, turn) {
  for (const side of ['blue', 'red']) {
    engine.intel[side] = engine.intel[side].filter((i) => i.expires_turn >= turn);
  }
}

/**
 * 命令侧引用校验（R-1.4.7 的四行回执表，顺序照表）。
 *
 * @returns {{ok:true, intel:object}|{ok:false, reason:string}}
 */
export function checkIndication(engine, side, order, turn) {
  const ind = order?.indication;
  if (!ind || typeof ind.intel_id !== 'string' || ind.intel_id.length === 0) {
    return { ok: false, reason: 'NO_INDICATION' };
  }
  const it = engine.intel[side].find((x) => x.id === ind.intel_id);
  if (!it) return { ok: false, reason: 'NO_INDICATION' };
  if (it.expires_turn < turn) return { ok: false, reason: 'INTEL_EXPIRED' };

  // L2 一旦移动或被毁，标定立即失效；L1 本来就是「那一片」，不因移动失效
  if (it.level === 'L2') {
    const t = engine.byId.get(it.target_id);
    if (!t || t.destroyed) return { ok: false, reason: 'INTEL_STALE' };
    if (t.pos[0] !== it.true_pos[0] || t.pos[1] !== it.true_pos[1]) return { ok: false, reason: 'INTEL_STALE' };
  }

  if (ind.level !== it.level) return { ok: false, reason: 'INTEL_MISMATCH' };
  return { ok: true, intel: it };
}

/**
 * 表 1 修正：电磁探测组（`source: ew_detect`）。
 *
 * @param {object} p
 * @param {boolean} p.terrainMasked 探测方与目标之间有地形遮蔽
 * @param {boolean} p.justEmitted 目标本回合刚开火 / 刚开机
 * @param {boolean} p.weakSignal 目标已连续 2 回合以上未发射 / 未开机
 * @param {boolean} p.crossFix 两个以上探测组覆盖同一目标
 * @param {boolean} p.silentManeuver 目标无线电静默 + 机动
 */
export function ewDetectMods({ terrainMasked, justEmitted, weakSignal, crossFix, silentManeuver }) {
  const m = DEVIATION.locate.mods;
  const out = { ewDetect: m.ewDetect };
  if (justEmitted) out.justEmitted = m.justEmitted;
  if (weakSignal) out.weakSignal = m.weakSignal;
  if (terrainMasked) out.terrainMasked = m.terrainMasked;
  if (crossFix) out.crossFix = m.crossFix;
  if (silentManeuver) out.silentManeuver = m.silentManeuver;
  return out;
}

/** 表 1 修正：反炮兵雷达（`source: cb_radar`）——R-3.4 只给了来源修正与受损修正两项。 */
export function cbRadarMods({ damaged }) {
  const m = DEVIATION.locate.mods;
  const out = { cbRadar: m.cbRadar };
  if (damaged) out.radarDamaged = m.radarDamaged;
  return out;
}

/**
 * 表 2 修正（落点结算时掷）。
 *
 * @param {object} p
 * @param {'air'|'indirect'} p.kind
 * @param {boolean} p.observerCorrection 观测员在落点 3 格内且有通视
 * @param {boolean} p.interference 烟幕格，或 2 格内有敌方开机干扰组
 * @param {boolean} p.repeat 同一炮组连续射击同一目标
 */
export function deliveryMods({ kind, observerCorrection, interference, repeat }) {
  const m = DEVIATION.delivery.mods;
  const out = {};
  if (kind === 'air') out.airStrike = m.airStrike;
  else out.artillery = m.artillery;
  if (observerCorrection) out.observerCorrection = m.observerCorrection;
  if (interference) out.interference = m.interference;
  if (repeat) out.repeatFire = m.repeatFire;
  else out.firstFire = m.firstFire;
  return out;
}

/** 落点结算：按表 2 掷格数 → 独立掷方向 → 位移。返回 `{impact, deviation, dir, roll, mods}`。 */
export function rollImpact(engine, aim, { kind, observerCorrection, interference, repeat }) {
  const mods = deliveryMods({ kind, observerCorrection, interference, repeat });
  const r = rollDeviation(engine.rng, DEVIATION.delivery.table, mods);
  let dir = 0;
  let impact = [aim[0], aim[1]];
  if (r.deviation > 0) {
    dir = roll1d6(engine.rng);
    impact = displace(engine.map, aim, dir, r.deviation);
  }
  return { impact, deviation: r.deviation, dir, roll: r.roll, mod: r.mod, mods };
}
