/**
 * 把引擎的「上帝视角」裁成某一方在 planning 阶段能看到的 State（R-9.1）。
 *
 * 裁剪规则全在 R-1.4：
 * - 只给 `detected` 及以上的敌人；`identified` 才有型号与朝向（R-1.4.3）
 * - 地形、目标点全知（R-1.4.6），但只在第一帧全量下发，之后只发变化格
 * - 自己的 `pending` 要给出来，bot 才知道命令还在路上（R-3.5.5）
 */

import { PROTOCOL_VERSION } from '../protocol/version.js';
import { distance } from '../protocol/hex.js';
import { enemyClassOf } from './combat.js';

/**
 * @param {object} engine
 * @param {'blue'|'red'} side
 * @param {{fullTerrain?:boolean}} [opts]
 */
export function buildView(engine, side, opts = {}) {
  const { fullTerrain = false } = opts;
  const units = engine.units
    .filter((u) => u.side === side && !u.destroyed)
    .sort((a, b) => cmpId(a.id, b.id))
    .map(viewUnit);

  const visible = [];
  for (const [id, rec] of engine.sight[side]) {
    const t = engine.byId.get(id);
    if (!t || t.destroyed) continue;
    const e = {
      id,
      cls: enemyClassOf(t),
      pos: [...rec.pos],
      confidence: rec.confidence,
      stale: rec.confidence === 'last_known',
      last_seen_turn: rec.last_seen_turn,
    };
    // R-1.4.3：只有 identified 才给型号与朝向，detected 只够判断「步兵/车辆/空中」
    if (rec.confidence === 'identified') {
      e.kind = t.kind;
      e.facing = t.facing;
    }
    visible.push(e);
  }
  visible.sort((a, b) => cmpId(a.id, b.id));

  return {
    version: PROTOCOL_VERSION,
    turn: engine.turn,
    phase: 'planning',
    side,
    units,
    visible_enemies: visible,
    terrain: {
      grid: [engine.map.grid.cols, engine.map.grid.rows],
      cells: fullTerrain ? fullTerrainCells(engine) : [],
    },
    objectives: engine.objectives.map((o) => ({ id: o.id, pos: [...o.pos], owner: o.owner })),
    friendly_fire_warning: ffWarnings(engine, side),
    rejections: [],
  };
}

function viewUnit(u) {
  const v = {
    id: u.id,
    kind: u.kind,
    pos: [...u.pos],
    facing: u.facing,
    posture: u.posture,
    concealed: Boolean(u.concealed),
    suppression: round2(u.suppression ?? 0),
    cohesion: u.cohesion,
    in_net: Boolean(u.in_net),
  };

  if (u.form !== undefined) {
    v.form = u.form;
    v.strength = u.strength;
    v.parent = u.parent ?? null;
  }

  if (u.ammo && Object.keys(u.ammo).length > 0) v.ammo = { ...u.ammo };
  if (u.supply) {
    v.supply = { ...u.supply };
    v.supply_max_targets = u.supply_max_targets ?? 3;
  }

  v.pending = u.pending
    ? { order_id: u.pending.order_id, ready_turn: u.pending.ready_turn, delay: u.pending.delay }
    : null;

  return v;
}

/** 第一帧全量地形。地形是静态的，之后没必要重复发（R-9.1「首帧全量，其后仅变化格」）。 */
function fullTerrainCells(engine) {
  const cells = [];
  for (let r = 0; r < engine.map.grid.rows; r += 1) {
    for (let c = 0; c < engine.map.grid.cols; c += 1) {
      const pos = [c, r];
      cells.push({ pos, t: engine.map.code(pos) });
    }
  }
  return cells;
}

/** 友伤预警（R-5.2）：把自己队伍里排队的间瞄任务算一遍「半径内有几个友军」。 */
function ffWarnings(engine, side) {
  const out = [];
  for (const m of engine.missions) {
    if (m.side !== side) continue;
    let n = 0;
    for (const u of engine.units) {
      if (u.destroyed || u.side !== side) continue;
      const d = distance(u.pos, m.target);
      if (d <= 1) n += 1;
    }
    if (n > 0) {
      out.push({
        order_id: m.order_id,
        cause: m.kind === 'air' ? 'FF-AIR' : 'FF-IND',
        friendlies_in_radius: n,
        estimated_p_ff: round2(Math.min(0.95, 0.18 * n)),
      });
    }
  }
  return out;
}

function round2(v) {
  return Math.round(v * 100) / 100;
}

function cmpId(a, b) {
  if (a === b) return 0;
  return a < b ? -1 : 1;
}
