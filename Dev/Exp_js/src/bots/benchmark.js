/**
 * M4 基准 bot：中等 / 强两档，同一 State-only 接口。
 *
 * 中等档直接复用参考 bot（`simple.js`）的朴素打法；
 * 强档在同一套合法命令的基础上补几类低成本改进：
 *   1. 机动单位集中夺控 `core`：按距离 + 负载均衡分配目标点，在判定区（本格 + 6 邻格）
 *      内分散落点；远距行军切 `march`、近敌（18 格内）或交战切 `combat`（R-2.5）
 *   2. 连部在目标区外 6 格止步，不参与直射；进入核心区后步兵在建筑群且无敌情时隐蔽
 *      （R-2.7），否则按最近可见敌人方向设待机射界
 *   3. 炮兵 / 空袭的目标指示过滤过期、失效 L2、友伤点与超射程，并按目标价值加权
 *   4. 补给目标按缺弹严重度排序；无人机前出到敌方半场高价值点侦察并绕开已识别防空
 *
 * 两档都只读 State，不碰引擎内部；同种子下命令序列确定。
 */

import { distance, neighbors, key } from '../protocol/hex.js';
import { bearing } from '../sim/map.js';
import { createSimpleBot, cacheTerrain, roughLos, pathTo, stagingPos, passable } from './simple.js';

const ARTY_RE = /plz|m109|2s19|msta|pll05|sr5|bm30|m142|himars|smerch|pzh/i;
const SAM_RE = /fm90|mshorad|tor_m2|pantsir|_sam\b/i;
const OPERATOR_RE = /uav_operator/;
const HIGH_VALUE_RE = /ew_jammer|ew_detector|uav_operator|supply/i;

const ROUGH_RANGE = { inf: 8, vehicle: 18, support: 30 };
const MAIN_ACTIONS = new Set([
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
const OBJECTIVE_VALUE = { core: 30, edge: 15, hub: 12, height: 8 };

/** 远距行军安全半径：圈内出现可见敌人就切回战斗态（覆盖车载直射上限 18 格）。 */
const MARCH_THREAT_RADIUS = 18;
/** 占住建筑群后敢隐蔽的安全半径；圈内有敌情就切回待机射击。 */
const CONCEAL_SAFE_RADIUS = 20;

/**
 * 建一个基准 bot。
 * @param {{side:'blue'|'red', level?:'medium'|'strong', name?:string}} opts
 */
export function createBenchmarkBot({ side, level = 'medium', name } = {}) {
  if (level === 'medium') {
    return createSimpleBot({ side, name: name ?? `benchmark-medium-${side}` });
  }
  if (level !== 'strong') throw new Error(`未知基准档位：${level}（应为 medium / strong）`);
  return createStrongBot({ side, name: name ?? `benchmark-strong-${side}` });
}

export function createMediumBot({ side, name } = {}) {
  return createBenchmarkBot({ side, level: 'medium', name: name ?? `benchmark-medium-${side}` });
}

export function createStrongBot({ side, name } = {}) {
  const base = createSimpleBot({ side, name: `${name ?? 'benchmark-strong'}-base` });
  const nav = { cells: new Map(), fields: new Map() };
  let seq = 0;
  let planned = 0;
  let currentTurn = 0;

  return {
    name: name ?? `benchmark-strong-${side}`,
    side,
    plan(view) {
      currentTurn = view.turn;
      const baseOut = base.plan(view);
      cacheTerrain(nav, view);
      const units = view.units ?? [];
      const byId = new Map(units.map((u) => [u.id, u]));
      const enemies = view.visible_enemies ?? [];
      const objectives = view.objectives ?? [];
      const intel = view.intel ?? [];
      const inBounds = ([c, r]) => c >= 0 && c < nav.cols && r >= 0 && r < nav.rows;

      if (view.terrain?.grid) {
        nav.cols = view.terrain.grid[0];
        nav.rows = view.terrain.grid[1];
      }

      const orders = [];
      const mainByUnit = new Map();
      for (const raw of baseOut.orders ?? []) {
        const u = byId.get(raw.unit);
        if (!u) continue;
        if (raw.type === 'posture') continue;
        if (isUav(u) && MAIN_ACTIONS.has(raw.type)) continue;
        if (isManeuver(u) && (raw.type === 'move' || raw.type === 'overwatch')) continue;

        const o = { ...raw };
        if (o.type === 'fire') {
          if (isCompanyHq(u)) continue;
          const target = pickStrongTarget(u, enemies, nav);
          if (!target) continue;
          const ammo = pickAmmo(u, target);
          if (!ammo) continue;
          o.target = target.id;
          o.ammo = ammo;
        } else if (o.type === 'overwatch') {
          if (canHide(u, nav, enemies)) {
            if (!u.concealed) {
              o.type = 'conceal';
              delete o.sector;
            } else {
              continue;
            }
          } else {
            o.sector = overwatchSector(u, enemies, side);
          }
        } else if (o.type === 'indirect_fire') {
          const ind = bestIndication(intel, enemies, units, view.turn, {
            origin: u.pos,
            maxRange: ROUGH_RANGE.support,
          });
          if (!ind) continue;
          o.indication = { level: ind.level, intel_id: ind.id };
        } else if (o.type === 'air_strike') {
          const ind = bestIndication(intel, enemies, units, view.turn);
          if (!ind) continue;
          o.indication = { level: ind.level, intel_id: ind.id };
        } else if (o.type === 'supply') {
          o.targets = [...o.targets].sort((a, b) => {
            const ua = byId.get(a);
            const ub = byId.get(b);
            return urgency(ub) - urgency(ua) || cmp(a, b);
          });
        }

        orders.push(o);
        if (MAIN_ACTIONS.has(o.type)) mainByUnit.set(o.unit, o.type);
      }

      const cores = objectives.filter((o) => o.kind === 'core');
      const goals = cores.length > 0 ? cores : objectives.slice(0, 1);
      const load = new Map(goals.map((o) => [o.id, 0]));
      const spotLoad = new Map();
      const maneuver = units.filter(isManeuver).sort((a, b) => cmp(a.id, b.id));

      for (const u of maneuver) {
        if (u.pending || u.cohesion === 'rout' || u.form === 'straggler') continue;
        if (mainByUnit.has(u.id)) continue;
        const obj = pickCore(u, goals, load);
        if (!obj) continue;
        const foot = isFoot(u);

        if (isCompanyHq(u)) {
          if (distance(u.pos, obj.pos) <= 6) continue;
          const goal = stagingPos(nav, obj.pos, foot);
          if (!goal) continue;
          const path = pathTo(nav, u.pos, goal, 40, foot);
          if (!path || path.length <= 7) continue;
          const trimmed = path.slice(0, path.length - 6);
          if (trimmed.length > 1) {
            orders.push(nextOrder('move', u.id, { path: trimmed }));
            mainByUnit.set(u.id, 'move');
          }
          continue;
        }

        if (distance(u.pos, obj.pos) <= 1) {
          if (canHide(u, nav, enemies)) {
            if (!u.concealed) {
              orders.push(nextOrder('conceal', u.id, {}));
              mainByUnit.set(u.id, 'conceal');
            }
          } else {
            orders.push(nextOrder('overwatch', u.id, { sector: overwatchSector(u, enemies, side) }));
            mainByUnit.set(u.id, 'overwatch');
          }
          continue;
        }

        if (u.active?.type === 'move' && (u.active.steps_left ?? 0) > 0) continue;
        const goal = pickZoneSpot(nav, u, obj, spotLoad);
        if (!goal) continue;
        const path = pathTo(nav, u.pos, goal, 40, foot);
        if (path && path.length > 1) {
          orders.push(nextOrder('move', u.id, { path }));
          mainByUnit.set(u.id, 'move');
        }
      }

      // 无人机：前出到敌方半场的高价值点做侦察，不抢地面目标点。
      for (const u of units) {
        if (!isUav(u) || u.pending || u.cohesion === 'rout') continue;
        if (mainByUnit.has(u.id)) continue;
        const goal = uavGoal(u, objectives, side, nav);
        if (!goal) continue;
        const path = airPath(nav, u.pos, goal, 10, enemies, inBounds);
        if (path) {
          orders.push(nextOrder('move', u.id, { path }));
          mainByUnit.set(u.id, 'move');
        }
      }

      for (const u of units) {
        if (isUav(u) || u.pending || u.cohesion === 'rout' || u.form === 'straggler') continue;
        const activeMove = u.active?.type === 'move' && (u.active.steps_left ?? 0) > 0;
        const moving = mainByUnit.get(u.id) === 'move' || (mainByUnit.get(u.id) === undefined && activeMove);
        const threat = enemyNear(u.pos, enemies, MARCH_THREAT_RADIUS);
        const desired = moving && !threat ? 'march' : 'combat';
        if (u.posture !== desired) orders.push(nextOrder('posture', u.id, { value: desired }));
      }

      planned += 1;
      return { orders };
    },
    get turnsPlanned() {
      return planned;
    },
  };

  function nextOrder(type, unit, extra) {
    seq += 1;
    return { id: `strong-${side}-${currentTurn}-${seq}`, unit, type, ...extra };
  }
}

// ---------------------------------------------------------------------------
// 决策片段
// ---------------------------------------------------------------------------

function isUav(u) {
  return u.endurance_left !== undefined || u.operator !== undefined;
}

function isArtillery(u) {
  return ARTY_RE.test(u.kind ?? '') || ((u.ammo?.he ?? 0) >= 10 && (u.ammo?.ap ?? 0) === 0 && !u.supply && u.form === undefined);
}

function isCompanyHq(u) {
  return /company_hq/.test(u.kind ?? '');
}

function isFoot(u) {
  return u.form !== undefined;
}

function isManeuver(u) {
  if (isUav(u) || u.supply || u.ew) return false;
  if (/battalion_hq/i.test(u.kind ?? '')) return false;
  if (OPERATOR_RE.test(u.kind ?? '') || SAM_RE.test(u.kind ?? '')) return false;
  return !isArtillery(u);
}

function pickCore(u, goals, load) {
  let best = null;
  let bestScore = Infinity;
  for (const o of goals) {
    const score = distance(u.pos, o.pos) + (load.get(o.id) ?? 0) * 12;
    if (score < bestScore || (score === bestScore && best && cmp(o.id, best.id) < 0)) {
      bestScore = score;
      best = o;
    }
  }
  if (best) load.set(best.id, (load.get(best.id) ?? 0) + 1);
  return best;
}

function pickZoneSpot(nav, u, obj, spotLoad) {
  const foot = isFoot(u);
  const spots = [obj.pos, ...neighbors(obj.pos)].filter((p) => passable(nav, p, foot));
  if (spots.length === 0) return stagingPos(nav, obj.pos, foot);
  let best = null;
  let bestScore = Infinity;
  for (const p of spots) {
    const k = `${obj.id}:${p[0]},${p[1]}`;
    const score = distance(u.pos, p) + (spotLoad.get(k) ?? 0) * 6;
    if (score < bestScore || (score === bestScore && best && (p[0] - best[0] || p[1] - best[1]) < 0)) {
      bestScore = score;
      best = p;
    }
  }
  if (best) {
    const k = `${obj.id}:${best[0]},${best[1]}`;
    spotLoad.set(k, (spotLoad.get(k) ?? 0) + 1);
  }
  return best;
}

function enemyNear(pos, enemies, radius) {
  return enemies.some((e) => e.confidence !== 'last_known' && distance(pos, e.pos) <= radius);
}

function targetValue(e) {
  let v = 0;
  if (e.confidence === 'identified' && e.kind) {
    if (/battalion_hq|company_hq/i.test(e.kind)) v = 12;
    else if (ARTY_RE.test(e.kind) || SAM_RE.test(e.kind)) v = 9;
    else if (HIGH_VALUE_RE.test(e.kind)) v = 7;
    else if (e.cls === 'vehicle') v = 4;
    else if (e.cls === 'air') v = 3;
  } else if (e.cls === 'vehicle') v = 3;
  else if (e.cls === 'air') v = 2;
  return v;
}

function pickStrongTarget(u, enemies, nav) {
  const limit = ROUGH_RANGE[isFoot(u) ? 'inf' : 'vehicle'];
  let best = null;
  let bestScore = Infinity;
  for (const e of enemies) {
    if (e.confidence === 'last_known') continue;
    if (distance(u.pos, e.pos) > limit) continue;
    if (!roughLos(nav, u.pos, e.pos)) continue;
    if (!pickAmmo(u, e)) continue;
    const score = distance(u.pos, e.pos);
    if (score < bestScore || (score === bestScore && best && cmp(e.id, best.id) < 0)) {
      bestScore = score;
      best = e;
    }
  }
  return best;
}

function pickAmmo(u, target) {
  const a = u.ammo ?? {};
  if (target.cls === 'vehicle' || target.cls === 'air') {
    if ((a.atgm ?? 0) > 0) return 'atgm';
    if ((a.ap ?? 0) > 0) return 'ap';
    if ((a.he ?? 0) > 0) return 'he';
    if ((a.small_arms ?? 0) > 0) return 'small_arms';
    return null;
  }
  if ((a.he ?? 0) > 0) return 'he';
  if ((a.small_arms ?? 0) > 0) return 'small_arms';
  if ((a.atgm ?? 0) > 0) return 'atgm';
  return null;
}

function canHide(u, nav, enemies) {
  if (!isFoot(u) || (u.form !== 'squad' && u.form !== 'team')) return false;
  if (nav.cells.get(key(u.pos)) !== 'U') return false;
  return !enemyNear(u.pos, enemies, CONCEAL_SAFE_RADIUS);
}

function overwatchSector(u, enemies, side) {
  const vis = enemies.filter((e) => e.confidence !== 'last_known');
  let center = side === 'blue' ? 0 : 180;
  if (vis.length > 0) {
    const e = vis.reduce((a, b) => (distance(u.pos, a.pos) <= distance(u.pos, b.pos) ? a : b));
    center = norm(bearing(u.pos, e.pos));
  }
  return [norm(center - 75), norm(center + 75)];
}

function bestIndication(intel, enemies, units, turn, { origin = null, maxRange = Infinity } = {}) {
  let best = null;
  let bestScore = -Infinity;
  for (const it of intel) {
    if (it.expires_turn < turn) continue;
    if (origin && distance(origin, it.approx_pos) > maxRange) continue;
    if (units.some((u) => distance(u.pos, it.approx_pos) <= 1)) continue; // 避免 FF-BLOCKED
    const target = enemies.find((e) => e.id === it.target_id);
    // L2 标定跟踪静止目标；目标已动到别处，这份 L2 在引擎侧会被判 INTEL_STALE
    if (it.level === 'L2' && target && distance(target.pos, it.approx_pos) > 0) continue;
    let score = it.level === 'L2' ? 80 : 20;
    if (target) score += 12 + targetValue(target) * 2;
    for (const e of enemies) {
      if (e.confidence !== 'last_known' && distance(e.pos, it.approx_pos) <= 2) score += 8;
    }
    if (score > bestScore || (score === bestScore && best && cmp(it.id, best.id) < 0)) {
      bestScore = score;
      best = it;
    }
  }
  return best;
}

function urgency(u) {
  if (!u) return 0;
  let n = 0;
  for (const v of Object.values(u.ammo ?? {})) {
    if (v <= 2) n += 2;
    else if (v <= 4) n += 1;
  }
  if ((u.ammo?.he ?? 0) === 0 && isArtillery(u)) n += 3;
  return n;
}

function uavGoal(u, objectives, side, nav) {
  const cols = nav.cols;
  const rows = nav.rows;
  if (!cols || !rows) return null;
  const enemyHalf = objectives.filter((o) => (side === 'blue' ? o.pos[1] >= rows / 2 : o.pos[1] <= rows / 2));
  const pool = enemyHalf.length ? enemyHalf : objectives;
  if (pool.length === 0) return null;
  const ranked = pool.slice().sort((a, b) => {
    const va = OBJECTIVE_VALUE[a.kind] ?? 0;
    const vb = OBJECTIVE_VALUE[b.kind] ?? 0;
    if (va !== vb) return vb - va;
    return distance(u.pos, a.pos) - distance(u.pos, b.pos) || cmp(a.id, b.id);
  });
  return ranked[0].pos;
}

function airPath(nav, from, to, maxSteps, enemies, inBounds) {
  const sams = enemies
    .filter((e) => e.confidence !== 'last_known' && e.kind && SAM_RE.test(e.kind))
    .map((e) => e.pos);
  const path = [from];
  const seen = new Set([key(from)]);
  let cur = from;
  for (let i = 0; i < maxSteps; i += 1) {
    if (distance(cur, to) === 0) break;
    const cands = neighbors(cur)
      .filter(inBounds)
      .map((p) => {
        let danger = 0;
        for (const s of sams) if (distance(p, s) <= 6) danger += 1;
        return { p, danger, d: distance(p, to) };
      })
      .filter((c) => !seen.has(key(c.p)))
      .sort((a, b) => a.danger - b.danger || a.d - b.d || a.p[0] - b.p[0] || a.p[1] - b.p[1]);
    if (cands.length === 0) break;
    const step = cands[0];
    path.push(step.p);
    seen.add(key(step.p));
    cur = step.p;
  }
  return path.length > 1 ? path : null;
}

function norm(deg) {
  return ((Math.round(deg) % 360) + 360) % 360;
}

function cmp(a, b) {
  return a < b ? -1 : a > b ? 1 : 0;
}
