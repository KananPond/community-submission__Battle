/**
 * 回合引擎：把 RULES.md §3 的四相位真正跑起来。
 *
 * 设计边界：
 * - **不校验协议**：进来之前 orders 已经过 `validateOrders`，这里只管规则裁决。
 * - **不做 I/O**：不读文件、不开子进程。地图与单位由调用方准备好（见 scenario.js）。
 * - **确定性**：所有并列按 `unit_id` 升序；随机只走注入的 rng（R-3.6）。
 *
 * 一回合的推进顺序（R-3.0，硬边界）：
 *
 *   收命令 → C2 延迟入队 → 提升到本回合生效
 *   → ① 直射（回合初位置）
 *   → ② 移动（逐格；触发机会射击）
 *   → ③ 压制（同格混战 → 累积 → 凝聚力 → 解体 → 溃退 → 目标点）
 *   → ④ 间瞄（结算 T−1 下达的任务）
 *   → 回合末：压制衰减、迷雾刷新、回合数 +1
 */

import { distance, key, isAdjacent, neighbors } from '../protocol/hex.js';
import { validateOrders } from '../protocol/orders.js';
import { makeRng, seedFrom } from './rng.js';
import { bearing, hasLos, findPath, inMap, inSector } from './map.js';
import {
  C2,
  COHESION,
  DAMAGE,
  DETECTION,
  INDIRECT,
  MOVEMENT,
  SUPPRESSION,
} from './tuning.js';
import {
  armorFace,
  domainOf,
  enemyClassOf,
  hasAntiArmor,
  hasIndirectCapability,
  resolveCqb,
  resolveDirectShot,
  resolveIndirectHit,
  selectWeapon,
  weaponAmmo,
} from './combat.js';
import { buildView } from './view.js';

const STACK_LIMIT = 3; // R-2.8

/**
 * @param {object} p
 * @param {object} p.map loadMap() 的产物
 * @param {object[]} p.blue 蓝方单位（见 scenario.js 的 makeUnit）
 * @param {object[]} p.red 红方单位
 * @param {number|string} [p.seed]
 */
export function createEngine({ map, blue, red, seed = 1 }) {
  const rng = makeRng(typeof seed === 'string' ? seedFrom(seed) : seed);

  const units = [...blue, ...red].map(hydrate).sort((a, b) => cmpId(a.id, b.id));
  const byId = new Map(units.map((u) => [u.id, u]));

  const engine = {
    map,
    rng,
    turn: 1,
    /** 已结算的回合数 */
    resolved: 0,
    units,
    byId,
    objectives: map.objectives.map((o) => ({ ...o, owner: 'neutral' })),
    /** 排队中的间瞄/空袭任务 */
    missions: [],
    /** 烟幕：hexKey → 剩余回合 */
    smoke: new Map(),
    /** 每方对敌方的观察结果：side → Map<enemyId, 观察记录> */
    sight: { blue: new Map(), red: new Map() },
    /** 本回合被直射暴露的单位：side → Set<unitId>（暴露给该 side） */
    revealed: { blue: new Set(), red: new Set() },
    events: [],
    /** 已用完的空袭架次 */
    sorties: { blue: INDIRECT.air.sorties, red: INDIRECT.air.sorties },
    finished: false,
    winner: null,
    /** 每阶段结束时的比分快照 */
    stageScores: [],
    defeatedEq: { blue: 0, red: 0 },
    _suppBuffer: new Map(),
    _firstView: true,
  };

  // 初始观察：开局先刷一次，避免第一帧全瞎
  refreshSight(engine);
  applyMixedMultiplier(engine);
  return engine;
}

/** 补齐运行时字段，别让算子到处判 undefined。 */
function hydrate(src) {
  const u = {
    id: src.id,
    side: src.side,
    kind: src.kind,
    cat: src.cat,
    weapons: src.weapons ?? [],
    co: src.co ?? null,
    pos: src.pos,
    facing: src.facing ?? (src.side === 'blue' ? 0 : 180),
    posture: src.posture ?? 'combat',
    form: src.form,
    parent: src.parent ?? null,
    strength: src.strength,
    suppression: src.suppression ?? 0,
    cohesion: src.cohesion ?? 'formed',
    concealed: false,
    ammo: { ...(src.ammo ?? {}) },
    supply: src.supply ? { ...src.supply } : undefined,
    supply_max_targets: src.supply ? (src.supply_max_targets ?? (src.kind.includes('battalion_hq') ? 1 : 3)) : undefined,
    in_net: true,
    pending: null,
    active: null,
    moveQueue: [],
    overwatch: null,
    owUsed: false,
    movedThisTurn: false,
    firedThisTurn: false,
    damaged: false,
    destroyed: false,
    routTurns: 0,
    k: 1,
  };
  return u;
}

// ---------------------------------------------------------------------------
// 视图
// ---------------------------------------------------------------------------

/** 生成某一方在 planning 阶段看到的 State（迷雾按 R-1.4 裁）。 */
export function viewFor(engine, side) {
  const seen = engine._terrainSent ?? (engine._terrainSent = { blue: false, red: false });
  const v = buildView(engine, side, { fullTerrain: !seen[side] });
  seen[side] = true;
  return v;
}

// ---------------------------------------------------------------------------
// 下命令
// ---------------------------------------------------------------------------

/**
 * 收下一方的命令。**含 C2 延迟**——命令不是当回合就执行的（R-3.5）。
 *
 * @param {object} engine
 * @param {'blue'|'red'} side
 * @param {{orders:object[]}} payload
 * @returns {{accepted:number, rejected:{order_id:string,reason:string}[], errors:object[]}}
 */
export function submitOrders(engine, side, payload) {
  const view = buildView(engine, side, { fullTerrain: false });
  const res = validateOrders(payload, { state: view, grid: engine.map.grid });
  if (!res.ok) {
    // 结构错误整帧退回：宁可这一回合不下命令，也不猜 bot 想干什么
    return { accepted: 0, rejected: [], errors: res.errors };
  }

  let accepted = 0;
  const rejected = [];
  for (const o of payload.orders) {
    const u = engine.byId.get(o.unit);
    if (!u || u.side !== side || u.destroyed) {
      rejected.push({ order_id: o.id ?? '-', reason: 'UNIT_DESTROYED' });
      continue;
    }
    if (u.cohesion === 'rout' || u.form === 'straggler') {
      rejected.push({ order_id: o.id ?? '-', reason: 'C2_DELAYED' });
      continue;
    }

    const delay = orderDelay(engine, u, o);
    const order = { ...o, _delay: delay };

    // R-3.5.3 去重：与待生效命令完全相同 → 丢弃，不刷新 ready_turn
    if (u.pending && sameOrder(u.pending.order, order)) continue;

    u.pending = { order, order_id: o.id ?? `${side}-${o.unit}-${engine.turn}`, ready_turn: engine.turn + delay, delay };
    accepted += 1;
  }

  return { accepted, rejected, errors: [] };
}

/** C2 延迟（R-3.5.2）。 */
export function orderDelay(engine, unit, order) {
  // R-3.5.4：间瞄与空袭不吃 C2 延迟
  if (order.type === 'indirect_fire' || order.type === 'air_strike') return 0;
  // R-3.5.3 部署帧例外
  if (engine.turn === C2.deploymentTurn) return 0;

  let d = 0;
  if (!unit.in_net) d += C2.outOfNet;
  if ((unit.suppression ?? 0) >= C2.suppressedAt) d += C2.suppressedPenalty;
  if (unit.cohesion === 'shaken') d += C2.shakenPenalty;
  if ((unit.k ?? 1) < C2.lowKAt) d += C2.lowKPenalty;
  if (battalionLost(engine, unit.side)) d += C2.battalionLostPenalty; // R-3.5.2：营部被毁全营 +1
  return clampInt(d, 0, C2.maxDelay);
}

/** 本方是否已经没有存活的营部（R-3.5.2）。 */
function battalionLost(engine, side) {
  return !engine.units.some(
    (u) => !u.destroyed && u.side === side && (u.kind ?? '').includes('battalion_hq'),
  );
}

function sameOrder(a, b) {
  const norm = (o) =>
    JSON.stringify([o.type, o.target ?? null, o.path ?? null, o.sector ?? null, o.targets ?? null, o.target_pos ?? null, o.value ?? null]);
  return norm(a) === norm(b);
}

// ---------------------------------------------------------------------------
// 推进一回合
// ---------------------------------------------------------------------------

/**
 * 结算一回合。
 * @param {object} engine
 * @returns {{turn:number, events:object[]}}
 */
export function resolveTurn(engine) {
  if (engine.finished) return { turn: engine.turn, events: [] };
  const startTurn = engine.turn;
  const ev = engine.events;
  engine._suppBuffer = new Map();
  engine.revealed = { blue: new Set(), red: new Set() };

  promotePending(engine);
  updateNet(engine);

  // 压制衰减放在回合**开始**：R-3.3 末注说本回合累积的效果主要作用在下一回合。
  // 若放在回合末，刚加上的压制会立刻被乘掉一次，永远到不了溃散阈值。
  for (const u of sortedUnits(engine)) u.suppression = clamp01((u.suppression ?? 0) * SUPPRESSION.decay);

  phaseDirectFire(engine);
  phaseMovement(engine);
  phaseSuppression(engine);
  phaseIndirect(engine);

  endOfTurn(engine);

  engine.resolved += 1;
  engine.turn += 1;

  const out = ev.filter((e) => e.turn === startTurn);
  engine.events = ev.filter((e) => e.turn !== startTurn);
  return { turn: startTurn, events: out };
}

/** 待生效 → 本回合生效（R-3.5.3）。 */
function promotePending(engine) {
  for (const u of sortedUnits(engine)) {
    if (!u.pending || u.pending.ready_turn > engine.turn) continue;
    const order = u.pending.order;
    u.pending = null;

    switch (order.type) {
      case 'move': {
        // 路径首格必须还在脚下，否则中途被打退/推挤过，这条路径作废
        const path = order.path ?? [];
        const first = path[0];
        if (!first || first[0] !== u.pos[0] || first[1] !== u.pos[1]) {
          pushEvent(engine, { type: 'reject', unit: u.id, reason: 'INVALID_PATH' });
          break;
        }
        u.active = order;
        u.moveQueue = path.slice(1);
        break;
      }
      case 'indirect_fire':
        if (!hasIndirectCapability(u)) {
          pushEvent(engine, { type: 'reject', unit: u.id, reason: 'OUT_OF_RANGE' });
          break;
        }
        queueMission(engine, u, order);
        break;
      case 'air_strike':
        if (engine.sorties[u.side] <= 0) {
          pushEvent(engine, { type: 'reject', unit: u.id, reason: 'INSUFFICIENT_AMMO' });
          break;
        }
        engine.sorties[u.side] -= 1;
        queueMission(engine, u, order, 'air');
        break;
      case 'abort': {
        // R-4.6：撤销未结算的间瞄任务要返还已出库的 HE；空袭耗的是架次，不返弹药
        const kept = [];
        let cancelled = 0;
        for (const m of engine.missions) {
          if (m.order_id !== order.order_id) {
            kept.push(m);
            continue;
          }
          cancelled += 1;
          if (m.kind !== 'air') {
            const shooter = engine.byId.get(m.shooter);
            if (shooter) shooter.ammo.he = (shooter.ammo.he ?? 0) + m.rounds;
          }
        }
        engine.missions = kept;
        pushEvent(engine, { type: 'abort', unit: u.id, cancelled });
        break;
      }
      case 'posture':
        u.posture = order.value;
        u.active = null;
        break;
      case 'conceal':
        u.concealed = canConceal(engine, u);
        // 隐蔽失败的原因不是「路径」——早先复用了 INVALID_PATH，回执会误导 bot
        if (!u.concealed) pushEvent(engine, { type: 'reject', unit: u.id, reason: 'CONCEAL_FAILED' });
        u.active = order;
        break;
      case 'overwatch':
        u.overwatch = { sector: order.sector };
        u.active = order;
        break;
      case 'supply':
        u.active = order;
        break;
      case 'guide':
        u.active = order;
        break;
      case 'fire':
        u.active = order;
        u.moveQueue = []; // R-3.0#2：开火即放弃本回合移动，清掉可能残留的路径
        break;
      default:
        u.active = order;
    }
  }
}

/** 连部覆盖 → in_net（R-3.5.1）。未编入机动连的单位挂营部。 */
function updateNet(engine) {
  for (const u of sortedUnits(engine)) {
    if (u.destroyed) continue;
    if (u.kind.includes('battalion_hq')) {
      u.in_net = true;
      continue;
    }
    const anchor = u.co
      ? engine.units.find((h) => !h.destroyed && h.side === u.side && h.co === u.co && h.kind.includes('company_hq'))
      : engine.units.find((h) => !h.destroyed && h.side === u.side && h.kind.includes('battalion_hq'));
    u.in_net = Boolean(anchor) && distance(u.pos, anchor.pos) <= C2.companyRadius;
  }
}

// ---------------------------------------------------------------------------
// 相位 1：直射（回合初位置）
// ---------------------------------------------------------------------------

function phaseDirectFire(engine) {
  const shots = [];

  for (const u of sortedUnits(engine)) {
    if (u.destroyed || u.active?.type !== 'fire') continue;
    const order = u.active;
    u.active = null;

    const target = engine.byId.get(order.target);
    if (!target || target.destroyed || target.side === u.side) {
      pushEvent(engine, { type: 'reject', unit: u.id, reason: 'UNIT_DESTROYED' });
      continue;
    }
    // R-4.4：同格不适用直射，交给压制相位的混战
    if (target.pos[0] === u.pos[0] && target.pos[1] === u.pos[1]) continue;

    const vis = visibilityOf(engine, u.side, target.id);
    if (!vis) {
      pushEvent(engine, { type: 'reject', unit: u.id, reason: 'NO_LOS' });
      continue;
    }

    // last_known 只能对着**过期位置**做压制射击（R-1.4.5），不能读真实坐标
    const rec = engine.sight[u.side].get(target.id);
    const aimPos = vis === 'last_known' ? rec.pos : target.pos;
    if (!hasLos(engine.map, u.pos, aimPos)) {
      pushEvent(engine, { type: 'reject', unit: u.id, reason: 'NO_LOS' });
      continue;
    }

    const ammo = order.ammo ?? 'he'; // R-4.6：未指定默认 HE
    const weapon = selectWeapon(u, ammo);
    if (!weapon) {
      pushEvent(engine, { type: 'reject', unit: u.id, reason: 'INSUFFICIENT_AMMO' });
      continue;
    }
    if ((u.ammo[ammo] ?? 0) <= 0) {
      pushEvent(engine, { type: 'reject', unit: u.id, reason: 'INSUFFICIENT_AMMO' });
      continue;
    }
    const rangeHex = distance(u.pos, aimPos);
    if (rangeHex > weapon.range_m / 100) {
      pushEvent(engine, { type: 'reject', unit: u.id, reason: 'OUT_OF_RANGE' });
      continue;
    }

    u.ammo[ammo] -= 1;
    u.firedThisTurn = true;
    shots.push({ shooter: u, target, weapon, ammo, rangeHex, vis, hasty: false });
  }

  // 同时结算：先全部算完，再统一应用（R-3.1「先死的人不少打一枪」）
  const results = shots.map((s) =>
    resolveDirectShot({
      shooter: s.shooter,
      target: s.target,
      weapon: s.weapon,
      ammo: s.ammo,
      rangeHex: s.rangeHex,
      coverRank: engine.map.cover(s.target.pos),
      visibility: s.vis,
      hasty: s.hasty,
      rng: engine.rng,
    }),
  );

  shots.forEach((s, i) => applyShot(engine, s, results[i], 'direct'));
}

/** 把一次射击结果落到状态上。不在这里判相位——调用方决定时点。 */
function applyShot(engine, shot, r, cause) {
  const { shooter, target } = shot;
  pushEvent(engine, {
    type: 'shot',
    cause,
    shooter: shooter.id,
    target: target.id,
    ammo: shot.ammo,
    range: shot.rangeHex,
    shots: r.shots ?? 1,
    hits: r.hits ?? (r.hit ? 1 : 0),
    hit: r.hit,
    pen: r.pen,
    face: r.face,
    p: round(r.p),
  });

  if (r.suppression > 0) addSuppression(engine, target, r.suppression);

  if (r.casualties > 0) {
    target.strength = Math.max(0, (target.strength ?? 1) - r.casualties);
    pushEvent(engine, { type: 'casualty', unit: target.id, n: r.casualties, left: target.strength });
  }
  if (r.damaged && !target.destroyed) target.damaged = true;
  if (r.killed) killUnit(engine, target, shooter.side);

  // R-1.4.4：直射开火即暴露，≤3 格直接升到 identified
  if (cause === 'direct' || cause === 'overwatch') {
    markRevealed(engine, target.side, shooter, distance(shooter.pos, target.pos));
  }
}

function markRevealed(engine, toSide, unit, range) {
  engine.revealed[toSide].add(unit.id);
  const rec = engine.sight[toSide].get(unit.id);
  const confidence = range <= 3 ? 'identified' : 'detected';
  if (!rec || rank(confidence) > rank(rec.confidence)) {
    engine.sight[toSide].set(unit.id, {
      confidence,
      pos: [...unit.pos],
      last_seen_turn: engine.turn,
      stale: false,
    });
  } else {
    rec.pos = [...unit.pos];
    rec.last_seen_turn = engine.turn;
    rec.stale = false;
  }
}

// ---------------------------------------------------------------------------
// 相位 2：移动 + 机会射击
// ---------------------------------------------------------------------------

function phaseMovement(engine) {
  for (const u of sortedUnits(engine)) {
    if (u.destroyed) continue;
    u.mp = allowance(u);
  }

  const MAX_STEPS = 12;
  for (let step = 0; step < MAX_STEPS; step += 1) {
    const movers = sortedUnits(engine).filter(
      // R-3.0#2 / R-3.2：开过火的单位本回合不能再移动（move-or-fire，不可绕过）
      (u) => !u.destroyed && !u.firedThisTurn && u.moveQueue.length > 0 && u.mp > 0 && u.cohesion !== 'rout',
    );
    if (movers.length === 0) break;

    const movedNow = [];
    for (const u of movers) {
      const next = u.moveQueue[0];
      const cost = stepCost(engine, u, next);

      if (!Number.isFinite(cost)) {
        pushEvent(engine, { type: 'reject', unit: u.id, reason: 'INVALID_PATH' });
        u.moveQueue = [];
        continue;
      }
      // 行军态的机动加成已经在 allowance() 里乘到 mp 上了，这里不能再除一次
      const eff = cost;
      if (eff > u.mp + 1e-9) {
        u.moveQueue = []; // 本回合走不到了，下回合重新下命令
        continue;
      }
      if (stackCount(engine, next, u.side) >= STACK_LIMIT) {
        pushEvent(engine, { type: 'reject', unit: u.id, reason: 'STACK_FULL' });
        u.moveQueue = [];
        continue;
      }
      if (!inMap(engine.map, next)) {
        u.moveQueue = [];
        continue;
      }

      const prev = u.pos;
      u.pos = next;
      u.mp -= eff;
      u.moveQueue.shift();
      u.movedThisTurn = true;
      u.concealed = false; // R-2.7 移动即刻解除隐蔽
      u.facing = Math.round(bearing(prev, next));
      if (u.active?.type !== 'move') u.active = { type: 'move', path: [prev, next] };
      movedNow.push({ unit: u, from: prev, to: next });
    }

    if (movedNow.length === 0) break;
    opportunityFire(engine, movedNow);
  }

  // 散兵自动后撤（R-2.3.7）
  for (const u of sortedUnits(engine)) {
    if (u.destroyed || u.form !== 'straggler') continue;
    const back = retreatStep(engine, u);
    if (back) {
      u.pos = back;
      u.movedThisTurn = true;
    }
  }
}

function allowance(u) {
  let mp = domainOf(u) === 'inf'
    ? MOVEMENT.footMp
    : clamp(Math.round((u.cat?.mobility?.speed_kmh ?? 60) / MOVEMENT.vehicleMp.divisor), MOVEMENT.vehicleMp.min, MOVEMENT.vehicleMp.max);
  if (u.posture === 'march') mp *= MOVEMENT.marchBonus;
  if (u.damaged) mp *= MOVEMENT.damagedPenalty;
  mp *= 1 - MOVEMENT.suppressionPenalty * clamp01(u.suppression ?? 0);
  return mp;
}

function stepCost(engine, u, pos) {
  return engine.map.moveCost(pos, {
    amphibious: Boolean(u.cat?.mobility?.amphibious),
    foot: domainOf(u) === 'inf',
  });
}

/** 机会射击（R-3.2）：待机射击姿态、预置射界、敌方进入即触发，每回合最多 1 次。 */
function opportunityFire(engine, movedNow) {
  for (const watcher of sortedUnits(engine)) {
    if (watcher.destroyed || !watcher.overwatch || watcher.owUsed) continue;
    if (watcher.firedThisTurn) continue;

    for (const { unit: mover, from, to } of movedNow) {
      if (mover.side === watcher.side || mover.destroyed) continue;
      if (!inSector(watcher.overwatch.sector, bearing(watcher.pos, to))) continue;

      const vis = visibilityOf(engine, watcher.side, mover.id);
      if (!vis) continue;
      if (!hasLos(engine.map, watcher.pos, to)) continue;

      const rangeHex = distance(watcher.pos, to);
      const ammo = pickAmmoFor(watcher, mover);
      if (!ammo) continue;
      const weapon = selectWeapon(watcher, ammo);
      if (!weapon || (watcher.ammo[ammo] ?? 0) <= 0) continue;
      if (rangeHex > weapon.range_m / 100) continue;

      watcher.ammo[ammo] -= 1;
      watcher.owUsed = true;
      watcher.firedThisTurn = true;

      const r = resolveDirectShot({
        shooter: watcher,
        target: mover,
        weapon,
        ammo,
        rangeHex,
        coverRank: engine.map.cover(to),
        visibility: vis,
        hasty: true,
        rng: engine.rng,
      });
      applyShot(engine, { shooter: watcher, target: mover, weapon, ammo, rangeHex }, r, 'overwatch');
      if (mover.destroyed) break;
      if (watcher.owUsed) break; // R-3.2：每单位每回合最多 1 次机会射击
    }
  }
}

/** 机会射击打什么弹：按目标类型排优先级，**只挑这个单位真的有的弹种**。 */
function pickAmmoFor(shooter, target) {
  const avail = (a) => (shooter.ammo[a] ?? 0) > 0 && selectWeapon(shooter, a);
  const order = domainOf(target) === 'inf'
    ? ['he', 'small_arms', 'ap', 'atgm']
    : ['atgm', 'ap', 'he', 'small_arms'];
  for (const a of order) if (avail(a)) return a;
  return null;
}

/** 后撤方向：蓝方往南（row−1），红方往北（row+1）。 */
function retreatStep(engine, u) {
  const dir = u.side === 'blue' ? -1 : 1;
  const cands = neighbors(u.pos)
    .filter((p) => inMap(engine.map, p) && Number.isFinite(stepCost(engine, u, p)))
    .sort((a, b) => {
      const da = (a[1] - u.pos[1]) * dir;
      const db = (b[1] - u.pos[1]) * dir;
      return db - da || a[0] - b[0] || a[1] - b[1];
    });
  for (const p of cands) {
    if (stackCount(engine, p, u.side) < STACK_LIMIT) return p;
  }
  return null;
}

// ---------------------------------------------------------------------------
// 相位 3：压制
// ---------------------------------------------------------------------------

function phaseSuppression(engine) {
  // 第 1 步：同格混战（R-4.4）
  const hexes = new Map();
  for (const u of sortedUnits(engine)) {
    if (u.destroyed) continue;
    const k = key(u.pos);
    if (!hexes.has(k)) hexes.set(k, { pos: u.pos, blue: [], red: [] });
    hexes.get(k)[u.side].push(u);
  }
  for (const [, h] of [...hexes.entries()].sort((a, b) => (a[0] < b[0] ? -1 : 1))) {
    if (h.blue.length === 0 || h.red.length === 0) continue;
    const res = resolveCqb({ blue: h.blue, red: h.red, coverRank: engine.map.cover(h.pos), rng: engine.rng });
    applyCqb(engine, h, res);
  }

  // 第 2 步：累积压制
  for (const u of sortedUnits(engine)) {
    if (u.destroyed) continue;
    const add = engine._suppBuffer.get(u.id) ?? 0;
    if (add > 0) u.suppression = clamp01((u.suppression ?? 0) + add);
    engine._suppBuffer.set(u.id, 0);
  }

  // 第 3 步：凝聚力
  for (const u of sortedUnits(engine)) {
    if (u.destroyed) continue;
    const s = u.suppression ?? 0;
    if (s >= SUPPRESSION.routAt && u.cohesion !== 'rout') {
      u.cohesion = 'rout';
      u.cohesionTurn = engine.turn;
      u.concealed = false;
      u.routTurns = 0;
      pushEvent(engine, { type: 'rout', unit: u.id });
    } else if (s >= SUPPRESSION.shakenAt && u.cohesion === 'formed') {
      u.cohesion = 'shaken';
      u.cohesionTurn = engine.turn;
      pushEvent(engine, { type: 'shaken', unit: u.id });
    }
  }

  // 第 4 步：解体 / 降级
  for (const u of sortedUnits(engine)) {
    if (u.destroyed || domainOf(u) !== 'inf') continue;
    maybeBreakUp(engine, u);
  }

  // 第 5 步：溃散后撤（R-3.3 / R-3.5.2：这里只后撤，不清零 routTurns，恢复在回合末判定）
  for (const u of sortedUnits(engine)) {
    if (u.destroyed || u.cohesion !== 'rout') continue;
    const back = retreatStep(engine, u);
    if (back) u.pos = back;
  }

  // 目标点控制（R-1.3：压制相位之后结算）
  updateObjectives(engine);

  // 提前判胜（R-7.3）
  checkEarlyVictory(engine);
}

function applyCqb(engine, hex, res) {
  for (const side of ['blue', 'red']) {
    for (const r of res[side]) {
      const u = r.unit;
      if (u.destroyed) continue;
      addSuppression(engine, u, r.suppression);
      if (r.casualties > 0) {
        u.strength = Math.max(0, (u.strength ?? 1) - r.casualties);
        pushEvent(engine, { type: 'casualty', unit: u.id, n: r.casualties, left: u.strength, cause: 'cqb' });
      }
      if (r.killed) killUnit(engine, u, side === 'blue' ? 'red' : 'blue');
    }
  }
  pushEvent(engine, { type: 'cqb', pos: [...hex.pos], power: { blue: round(res.power.blue), red: round(res.power.red) } });
}

/**
 * 解体（R-2.3.2）。只看当前人数，不追溯累计伤亡。
 *
 * 注意 **5 人不解体**——规则表里没有 5 这一行，协议里 `squad` 允许 5~6 人，
 * 所以 5 人仍是班。这一点以前在文档里是缺口，引擎里明确处理。
 */
function maybeBreakUp(engine, u) {
  const n = u.strength ?? 0;
  if (n <= 0) {
    // R-2.3.2：0 人步兵已经不是单位，直接判歼灭
    killUnit(engine, u, other(u.side));
    return;
  }
  if (n >= 5) return;

  if (n === 4 && u.form === 'squad') {
    splitSquad(engine, u);
    return;
  }
  if (n === 3 && u.form !== 'team') {
    u.form = 'team';
    u.parent = u.id;
    u.strength = 3;
    demoteCohesion(engine, u);
    pushEvent(engine, { type: 'reform', unit: u.id, form: 'team', strength: 3 });
    return;
  }
  if (n === 2 && u.form === 'squad') {
    u.form = 'team';
    u.parent = u.id;
    u.strength = 2;
    demoteCohesion(engine, u);
    pushEvent(engine, { type: 'reform', unit: u.id, form: 'team', strength: 2 });
    return;
  }
  if (n === 1 && u.form !== 'straggler') {
    u.form = 'straggler';
    u.parent = u.id;
    u.strength = 1;
    demoteCohesion(engine, u);
    pushEvent(engine, { type: 'reform', unit: u.id, form: 'straggler', strength: 1 });
  }
}

/**
 * 降级后的凝聚力与隐蔽（R-2.3.4）。
 *
 * 只有 formed 才会降为 shaken；已经是 rout/shaken 的不再往下掉。
 * 无论原状态如何，降级都解除隐蔽——散开的小组不可能还藏着。
 */
function demoteCohesion(engine, u) {
  if (u.cohesion === 'formed') {
    u.cohesion = 'shaken';
    u.cohesionTurn = engine.turn;
  }
  u.concealed = false;
}

/** 4 人班拆成两个 2 人小组（R-2.3.2 / R-2.3.3 / R-2.3.5）。 */
function splitSquad(engine, u) {
  const light = u.ammo.small_arms ?? 0;
  const a = Math.floor(light / 2) + (light % 2); // 余数归 a 组
  const b = light - a;

  u.form = 'team';
  u.parent = u.id;
  u.strength = 2;
  u.ammo = { ...u.ammo, small_arms: a };
  demoteCohesion(engine, u); // R-2.3.4：只有 formed 转 shaken，rout 保持 rout；同时解除隐蔽

  const twin = {
    ...u,
    id: `${u.id}b`,
    strength: 2,
    // R-2.3.5：轻武器按比例、余数归 a 组；一次性重武器（ATGM/火箭筒）整件归 a 组
    ammo: { ...u.ammo, small_arms: b, atgm: 0 },
    weapons: (u.weapons ?? []).map((w) => (['atgm', 'rpg'].includes(w.kind) ? { ...w, count: 0 } : w)),
    pending: null,
    active: null,
    moveQueue: [],
    overwatch: null,
    owUsed: false,
    movedThisTurn: false,
    firedThisTurn: false,
  };

  engine.units.push(twin);
  engine.units.sort((x, y) => cmpId(x.id, y.id));
  engine.byId.set(twin.id, twin);

  pushEvent(engine, { type: 'split', unit: u.id, into: [u.id, twin.id], strength: 2 });

  // R-2.8：解体导致超限 → 把多出来的推到相邻空格
  resolveStackOverflow(engine, u.pos, u.side);
}

function resolveStackOverflow(engine, pos, side) {
  const here = engine.units.filter((x) => !x.destroyed && x.side === side && x.pos[0] === pos[0] && x.pos[1] === pos[1]);
  if (here.length <= STACK_LIMIT) return;
  const extra = here.slice(STACK_LIMIT).sort((a, b) => cmpId(a.id, b.id));
  for (const u of extra) {
    const spot = neighbors(pos)
      .filter((p) => inMap(engine.map, p) && stackCount(engine, p, side) < STACK_LIMIT && Number.isFinite(stepCost(engine, u, p)))
      .sort((a, b) => a[0] - b[0] || a[1] - b[1])[0];
    if (spot) u.pos = spot;
  }
}

// ---------------------------------------------------------------------------
// 相位 4：间瞄 / 空袭（结算 T−1 下达的任务）
// ---------------------------------------------------------------------------

function queueMission(engine, unit, order, kind = 'indirect') {
  const target = order.target_pos ?? [0, 0];

  if (kind === 'air') {
    // 空袭是离场支援（R-4.5）：不占本单位弹药，只耗架次；威力按航空炸弹算
    engine.missions.push({
      id: `${unit.id}-air${engine.turn}`,
      order_id: order.id ?? `${unit.id}-air${engine.turn}`,
      side: unit.side,
      shooter: unit.id,
      weapon: { id: 'air_bomb', kind: 'rocket', model: '航空炸弹', caliber: '250mm', range_m: 999999, pen_mm: 90 },
      rounds: 1,
      target: [...target],
      arriveTurn: engine.turn + 1,
      kind,
      acceptFratricide: Boolean(order.accept_fratricide),
      abortIfWarning: order.abort_if_warning !== false,
    });
    unit.firedThisTurn = true;
    pushEvent(engine, { type: 'mission-queued', unit: unit.id, target: [...target], rounds: 1, arrive: engine.turn + 1, kind });
    return;
  }

  const weapon = (unit.weapons ?? [])
    .filter((w) => ['howitzer', 'mortar', 'rocket'].includes(w.kind))
    .sort((a, b) => b.range_m - a.range_m)[0];
  if (!weapon) return;

  const rounds = Math.min(order.rounds ?? 1, unit.ammo.he ?? 0);
  if (rounds <= 0) {
    pushEvent(engine, { type: 'reject', unit: unit.id, reason: 'INSUFFICIENT_AMMO' });
    return;
  }
  // R-4.6：下达时即出库扣除，abort 成功则返还
  unit.ammo.he -= rounds;
  unit.firedThisTurn = true;

  const rangeHex = distance(unit.pos, target);

  // 友伤预警（R-5.2）：默认 accept_fratricide=false → 半径内有友军就拒绝
  {
    const radius = INDIRECT.ffWarningRadius;
    const friendlies = engine.units.filter(
      (x) => !x.destroyed && x.side === unit.side && distance(x.pos, target) <= radius,
    );
    if (friendlies.length > 0 && !order.accept_fratricide) {
      unit.ammo.he += rounds; // 返还
      pushEvent(engine, { type: 'reject', unit: unit.id, reason: 'FF-BLOCKED' });
      return;
    }
  }

  if (rangeHex > weapon.range_m / 100) {
    unit.ammo.he += rounds;
    pushEvent(engine, { type: 'reject', unit: unit.id, reason: 'OUT_OF_RANGE' });
    return;
  }

  engine.missions.push({
    id: `${unit.id}-m${engine.turn}`,
    order_id: order.id ?? `${unit.id}-m${engine.turn}`,
    side: unit.side,
    shooter: unit.id,
    weapon,
    rounds,
    target: [...target],
    arriveTurn: engine.turn + 1, // R-3.4：T 下达、T+1 落点
    kind,
    acceptFratricide: Boolean(order.accept_fratricide),
    abortIfWarning: order.abort_if_warning !== false,
  });
  pushEvent(engine, { type: 'mission-queued', unit: unit.id, target: [...target], rounds, arrive: engine.turn + 1, kind });
}

function phaseIndirect(engine) {
  const due = engine.missions.filter((m) => m.arriveTurn === engine.turn);
  engine.missions = engine.missions.filter((m) => m.arriveTurn > engine.turn);

  for (const m of due.sort((a, b) => cmpId(a.id, b.id))) {
    const radius = m.kind === 'air' ? INDIRECT.air.splashRadius : INDIRECT.splashRadius;

    // abort_if_warning：结算前一刻有友军进入半径则自动撤销（R-5.2）
    if (m.abortIfWarning) {
      const friendlies = engine.units.filter(
        (x) => !x.destroyed && x.side === m.side && distance(x.pos, m.target) <= radius,
      );
      if (friendlies.length > 0 && !m.acceptFratricide) {
        pushEvent(engine, { type: 'mission-aborted', unit: m.shooter, reason: 'FF-BLOCKED' });
        continue;
      }
    }

    const impact = scatter(engine, m);
    const pk = (m.kind === 'air' ? INDIRECT.air.roundPk : INDIRECT.roundPk) * guideBonus(engine, m);
    pushEvent(engine, { type: 'impact', unit: m.shooter, target: [...m.target], impact: [...impact], rounds: m.rounds, kind: m.kind });

    for (const u of sortedUnits(engine)) {
      if (u.destroyed) continue;
      const d = distance(u.pos, impact);
      if (d > radius) continue;
      const splashFactor = d === 0 ? 1 : INDIRECT.splashFactor;
      const r = resolveIndirectHit({
        target: u,
        weapon: m.weapon,
        rounds: m.rounds,
        pk,
        splashFactor,
        coverRank: engine.map.cover(u.pos),
        rng: engine.rng,
      });
      const friendly = u.side === m.side;
      if (friendly) {
        // R-5.3：友伤照打，但不算敌方得分；这里只处理伤害与压制
        pushEvent(engine, { type: 'friendly-fire', unit: u.id, cause: m.kind === 'air' ? 'FF-AIR' : 'FF-IND' });
      }
      // 间瞄在压制相位之后结算，所以不能走 _suppBuffer（那批已经在第 3 相位应用完了）
      if (r.suppression > 0) u.suppression = clamp01((u.suppression ?? 0) + r.suppression);
      if (r.casualties > 0) {
        u.strength = Math.max(0, (u.strength ?? 1) - r.casualties);
        pushEvent(engine, { type: 'casualty', unit: u.id, n: r.casualties, left: u.strength, cause: 'indirect' });
      }
      if (r.damaged) u.damaged = true;
      if (r.killed) killUnit(engine, u, friendly ? m.side : other(m.side));
    }
  }

  // 间瞄在压制相位之后结算，补做一次 R-2.3.2 判定，避免下一帧 State 出现 squad 3 人这类非法组合。
  if (due.length > 0) {
    for (const u of sortedUnits(engine)) {
      if (domainOf(u) !== 'inf') continue;
      maybeBreakUp(engine, u);
    }
  }
}

/** 散布（R-3.4「落点散布」）。 */
function scatter(engine, m) {
  const r = INDIRECT.scatter;
  if (r <= 0) return [...m.target];
  if (engine.rng.chance(INDIRECT.scatterBias)) return [...m.target];
  const around = neighbors(m.target).filter((p) => inMap(engine.map, p));
  if (around.length === 0) return [...m.target];
  return engine.rng.pick(around);
}

/** 前观修正：落点 3 格内有己方 guide 单位，则精度提升（R-2.6「间瞄引导」）。TBD。 */
function guideBonus(engine, m) {
  const ok = engine.units.some(
    (u) => !u.destroyed && u.side === m.side && u.active?.type === 'guide' && distance(u.pos, m.target) <= 3,
  );
  return ok ? 1.25 : 1;
}

// ---------------------------------------------------------------------------
// 回合末
// ---------------------------------------------------------------------------

function endOfTurn(engine) {
  for (const u of sortedUnits(engine)) {
    if (u.destroyed) continue;

    if (u.cohesion === 'rout') {
      if ((u.suppression ?? 0) >= SUPPRESSION.recoverBelow) {
        u.routTurns = 0; // 压制没降下来，恢复计数清零
      } else {
        u.routTurns = (u.routTurns ?? 0) + 1;
        if (u.routTurns >= COHESION.routRecoverTurns && u.cohesionTurn !== engine.turn) {
          u.cohesion = 'shaken';
          u.cohesionTurn = engine.turn;
          pushEvent(engine, { type: 'recover', unit: u.id, to: 'shaken' });
        }
      }
    } else if (u.cohesion === 'shaken' && u.suppression < SUPPRESSION.recoverBelow && u.cohesionTurn !== engine.turn) {
      // 当回合刚被打散的班组不能立刻恢复——刚散就重组，等于没散
      u.cohesion = 'formed';
      u.cohesionTurn = engine.turn;
      pushEvent(engine, { type: 'recover', unit: u.id, to: 'formed' });
    }

  }

  // 烟幕消散
  for (const [k, t] of [...engine.smoke.entries()]) {
    if (t <= 1) engine.smoke.delete(k);
    else engine.smoke.set(k, t - 1);
  }

  // R-1.4.5：视野刷新依赖本回合的 movedThisTurn（移动暴露修正），
  // 必须先刷视野再清回合标志，否则"移动"侦测档永远按静止算。
  refreshSight(engine);
  for (const u of engine.units) {
    u.movedThisTurn = false;
    u.firedThisTurn = false;
    u.owUsed = false;
  }
  checkEarlyVictory(engine);
}

// ---------------------------------------------------------------------------
// 观察（R-1.4）
// ---------------------------------------------------------------------------

/** 某一方对某目标的可见级别；null = 看不见。 */
export function visibilityOf(engine, side, targetId) {
  const rec = engine.sight[side].get(targetId);
  return rec ? rec.confidence : null;
}

/**
 * 统一刷新双方视野（R-1.4.5：四相位全部结算完毕后刷一次）。
 */
export function refreshSight(engine) {
  for (const side of ['blue', 'red']) {
    const prev = engine.sight[side];
    const next = new Map();

    const observers = engine.units.filter((u) => !u.destroyed && u.side === side);
    const targets = engine.units.filter((u) => !u.destroyed && u.side !== side);

    for (const t of targets) {
      let best = null;
      let bestRange = 0;
      for (const o of observers) {
        const r = detectRange(engine, o, t);
        if (r <= 0) continue;
        const dist = distance(o.pos, t.pos);
        if (dist > r) continue;
        if (!hasLos(engine.map, o.pos, t.pos)) continue;
        const conf = dist <= r * DETECTION.identifyFactor ? 'identified' : 'detected';
        if (!best || rank(conf) > rank(best)) best = conf;
        bestRange = Math.max(bestRange, r);
      }

      const forced = engine.revealed[side].has(t.id);
      const old = prev.get(t.id);

      // 滞后（R-1.4.5）：上回合已发现，本回合即使略微超出 20% 以内仍保持
      let held = null;
      if (!best && old && !old.stale && old.confidence !== 'last_known' && observers.length > 0) {
        for (const o of observers) {
          const r = detectRange(engine, o, t);
          if (r <= 0) continue;
          if (distance(o.pos, t.pos) <= r * DETECTION.hysteresis && hasLos(engine.map, o.pos, t.pos)) {
            held = 'detected';
            break;
          }
        }
      }

      if (best) {
        next.set(t.id, { confidence: best, pos: [...t.pos], last_seen_turn: engine.turn, stale: false });
      } else if (held) {
        next.set(t.id, { confidence: held, pos: [...t.pos], last_seen_turn: engine.turn, stale: false });
      } else if (forced) {
        next.set(t.id, { confidence: 'detected', pos: [...t.pos], last_seen_turn: engine.turn, stale: false });
      } else if (old && engine.turn - old.last_seen_turn <= DETECTION.memoryTurns) {
        next.set(t.id, { ...old, confidence: 'last_known', stale: true });
      }
    }

    // 已存在但本回合没被重新发现的：转为 last_known，超期丢弃
    for (const [id, rec] of prev) {
      if (next.has(id)) continue;
      const t = engine.byId.get(id);
      if (!t || t.destroyed) continue;
      if (engine.turn - rec.last_seen_turn <= DETECTION.memoryTurns) {
        next.set(id, { ...rec, confidence: 'last_known', stale: true });
      }
    }

    engine.sight[side] = next;
  }
}

/**
 * 观察者对该目标的有效发现距离（格）。综合考虑传感器、目标状态、地形、隐蔽。
 * 返回 0 表示结构上不可见（如雷达对静止步兵）。
 */
export function detectRange(engine, observer, target) {
  const sensor = observer.cat?.sensor ?? 'optic';
  const tgtClass = domainOf(target);
  const moving = target.movedThisTurn;

  // 隐蔽：只有光学、且 ≤2 格才有机会（R-2.7）
  if (target.concealed) {
    if (sensor !== 'optic') return 0;
    return DETECTION.concealedOpticRange;
  }

  const table = DETECTION.range[sensor] ?? DETECTION.range.optic;
  let r;
  if (tgtClass === 'inf') r = moving ? table.infMove : table.infStill;
  else if (tgtClass === 'air') r = table.vehStill; // 空中目标不分静动，一律按车辆静止档（16 格）
  else r = moving ? table.vehMove : table.vehStill;
  if (r <= 0) return 0; // 雷达对静止步兵无效

  // R-1.4.2 距离修正：目标在树林 / 建筑群
  const code = engine.map.code(target.pos);
  if (code === 'F') r *= DETECTION.targetInForest[sensor] ?? 1;
  else if (code === 'U') r *= DETECTION.targetInBuilding[sensor] ?? 1;

  // 观察者在高地 +2 格
  if (engine.map.code(observer.pos) === 'H') r += DETECTION.observerOnHighGround;

  // 烟幕（R-1.4.2）
  if (engine.smoke.has(key(target.pos))) {
    if (sensor === 'optic') return 0;
    r *= 0.5;
  }

  return Math.max(0, Math.floor(r));
}

// ---------------------------------------------------------------------------
// 目标点与胜负
// ---------------------------------------------------------------------------

function updateObjectives(engine) {
  for (const o of engine.objectives) {
    const zone = [o.pos, ...neighbors(o.pos)];
    const count = { blue: 0, red: 0 };
    for (const u of engine.units) {
      if (u.destroyed) continue;
      if (u.cohesion === 'rout' || u.form === 'straggler') continue; // R-1.3 有效战斗单位
      if (!zone.some((p) => p[0] === u.pos[0] && p[1] === u.pos[1])) continue;
      count[u.side] += 1;
    }
    const owner = count.blue > 0 && count.red === 0 ? 'blue' : count.red > 0 && count.blue === 0 ? 'red' : 'neutral';
    if (owner !== o.owner) {
      pushEvent(engine, { type: 'objective', id: o.id, from: o.owner, to: owner });
      o.owner = owner;
    }
  }
}

function checkEarlyVictory(engine) {
  const alive = (side) => engine.units.filter((u) => !u.destroyed && u.side === side);
  for (const side of ['blue', 'red']) {
    if (alive(side).length === 0) {
      engine.finished = true;
      engine.winner = other(side);
      return;
    }
  }
  // R-7.3：一方同时控制全部目标点 → 立即获胜
  // 注意 objectives 为空时 every() 恒真——必须先判非空，否则没有目标点的地图开局就"赢了"
  if (engine.objectives.length > 0) {
    for (const side of ['blue', 'red']) {
      if (engine.objectives.every((o) => o.owner === side)) {
        engine.finished = true;
        engine.winner = side;
        return;
      }
    }
  }
  // R-7.3：全营凝聚力崩溃 → 判负
  for (const side of ['blue', 'red']) {
    const list = alive(side).filter((u) => u.form !== 'straggler');
    if (list.length > 0 && list.every((u) => u.cohesion === 'rout')) {
      engine.finished = true;
      engine.winner = other(side);
      return;
    }
  }
}

// ---------------------------------------------------------------------------
// 工具
// ---------------------------------------------------------------------------

function killUnit(engine, u, bySide) {
  if (u.destroyed) return;
  const eq = eqOf(u); // 先算当量再清零人数
  u.destroyed = true;
  u.strength = domainOf(u) === 'inf' ? 0 : undefined;
  engine.defeatedEq[other(u.side)] += eq;
  pushEvent(engine, { type: 'kill', unit: u.id, by: bySide, eq: round(eq) });
}

/** 歼灭当量（R-2.3.6）：步兵按人数/6，其余 1。 */
function eqOf(u) {
  if (domainOf(u) === 'inf') return Math.max(1 / 6, (u.strength ?? 1) / 6);
  return 1;
}

function addSuppression(engine, u, n) {
  if (n <= 0 || u.destroyed) return;
  engine._suppBuffer.set(u.id, (engine._suppBuffer.get(u.id) ?? 0) + n);
}

function stackCount(engine, pos, side) {
  let n = 0;
  for (const u of engine.units) {
    if (!u.destroyed && u.side === side && u.pos[0] === pos[0] && u.pos[1] === pos[1]) n += 1;
  }
  return n;
}

function canConceal(engine, u) {
  if (domainOf(u) !== 'inf') return false;
  if (u.movedThisTurn) return false;
  return engine.map.code(u.pos) === 'U'; // R-2.7：只有建筑群，零散建筑不行
}

function sortedUnits(engine) {
  return engine.units.filter((u) => !u.destroyed).slice().sort((a, b) => cmpId(a.id, b.id));
}

function cmpId(a, b) {
  if (a === b) return 0;
  return a < b ? -1 : 1;
}

function rank(conf) {
  return conf === 'identified' ? 3 : conf === 'detected' ? 2 : conf === 'last_known' ? 1 : 0;
}

function pushEvent(engine, e) {
  engine.events.push({ turn: engine.turn, ...e });
}

function other(side) {
  return side === 'blue' ? 'red' : 'blue';
}

function clamp(v, lo, hi) {
  return v < lo ? lo : v > hi ? hi : v;
}

function clamp01(v) {
  return clamp(v, 0, 1);
}

function clampInt(v, lo, hi) {
  return Math.round(clamp(v, lo, hi));
}

function round(v) {
  return Math.round((v ?? 0) * 100) / 100;
}

/**
 * 混编乘数 K（R-6.3）。只作用于软因素，这里落到「命中率 ×K」与「C2 延迟 +1」两处。
 * 注意是**每方各算一份**——混编是编制决策，不跨阵营传染。
 */
function applyMixedMultiplier(engine) {
  for (const side of ['blue', 'red']) {
    const list = engine.units.filter((u) => u.side === side);
    if (list.length === 0) continue;
    const F = new Set(list.map((u) => u.cat?.country).filter(Boolean)).size;
    if (F <= 1) {
      for (const u of list) u.k = 1;
      continue;
    }
    const supportish = list.filter((u) => ['support', 'hq'].includes(u.cat?.class)).length;
    const R = supportish / list.length;
    const M = (F - 1) * (1 + 2 * R);
    const K = Math.max(0.6, 1 - 0.08 * M);
    for (const u of list) u.k = K;
  }
}

export { findPath, hasAntiArmor };
