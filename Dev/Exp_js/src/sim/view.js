/**
 * 把引擎的「上帝视角」裁成某一方在 planning 阶段能看到的 State（R-9.1，v2）。
 *
 * 裁剪规则全在 R-1.4：
 * - 只给 `detected` 及以上的敌人；`identified` 才有型号与朝向（R-1.4.3）
 * - 地形、目标点全知（R-1.4.6），但只在第一帧全量下发，之后只发变化行
 * - 自己的 `pending` 要给出来，bot 才知道命令还在路上（R-3.5.5）
 * - `intel` 里的偏差与方向**不下发**（R-1.4.7）：给出去等于直接报真值在哪一圈
 */

import { PROTOCOL_VERSION } from '../protocol/version.js';
import { distance } from '../protocol/hex.js';
import { enemyClassOf } from './combat.js';
import { airCount, publishedAcm } from './airwar.js';
import { INDIRECT } from './tuning.js';

/**
 * @param {object} engine
 * @param {'blue'|'red'} side
 * @param {{fullTerrain?:boolean, skipTerrain?:boolean}} [opts]
 *   `skipTerrain` 供引擎内部（submitOrders）用：只要命令校验需要的单位表，不动地形基线。
 */
export function buildView(engine, side, opts = {}) {
  const { fullTerrain = false, skipTerrain = false } = opts;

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

  const foe = side === 'blue' ? 'red' : 'blue';

  return {
    version: PROTOCOL_VERSION,
    turn: engine.turn,
    phase: 'planning',
    side,
    units,
    visible_enemies: visible,
    terrain: buildTerrain(engine, side, { fullTerrain, skipTerrain }),
    intel: engine.intel[side].map(viewIntel),
    uav_stock: { ...engine.uavStock[side] },
    air: viewAir(engine, side),
    enemy_air: { count: airCount(engine.air[foe]), acm: publishedAcm(engine, foe) },
    radars: engine.radars.map((r) => ({
      id: r.id,
      side: r.side,
      status: r.status,
      sorties: r.sorties,
    })),
    objectives: engine.objectives.map((o) => ({
      id: o.id,
      pos: [...o.pos],
      kind: o.kind,
      owner: o.owner,
    })),
    friendly_fire_warning: ffWarnings(engine, side),
    rejections: (engine.frameRejections?.[side] ?? []).map((r) => ({ ...r })),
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

  // M3 字段：只有对应单位才有（R-9.1）
  if (u.ew) v.ew = { role: u.ew.role, on: Boolean(u.ew.on) };
  if (u.isUav) {
    v.endurance_left = u.endurance_left;
    v.operator = u.operator;
  }
  if (u.controls != null || u.launchCount > 0 || (u.refit ?? 0) > 0) {
    // 入口占位也算：同一帧里第二条放飞命令要靠这个标志看到冲突
    v.launched_this_turn = Boolean(u.launchedThisTurn || u.launchQueuedThisTurn);
    v.refit = u.refit ?? 0;
  }

  v.pending = u.pending
    ? { order_id: u.pending.order_id, ready_turn: u.pending.ready_turn, delay: u.pending.delay }
    : null;

  // R-3.5.3 惯性：上一条已生效的命令也下发，bot 不必靠记账猜单位还在不在走
  if (u.active) {
    v.active = {
      order_id: u.active.id ?? '',
      type: u.active.type,
      steps_left: (u.moveQueue ?? []).length,
    };
  }

  return v;
}

/** 情报条目：只给 bot 该知道的，偏差与方向留在 replay 里（R-1.4.7）。 */
function viewIntel(it) {
  return {
    id: it.id,
    level: it.level,
    approx_pos: [...it.approx_pos],
    expires_turn: it.expires_turn,
    source: it.source,
    target_id: it.target_id,
  };
}

function viewAir(engine, side) {
  const air = engine.air[side];
  return {
    fighters: air.fighters.map((f) => ({
      id: f.id,
      status: f.status,
      cooldown_left: f.status === 'lost' ? 0 : f.cooldown_left,
    })),
    acm: publishedAcm(engine, side),
    used_this_turn: Boolean(air.usedThisTurn),
  };
}

// ---------------------------------------------------------------------------
// 地形（R-9.1 v2：行字符串）
// ---------------------------------------------------------------------------

function buildTerrain(engine, side, { fullTerrain, skipTerrain }) {
  const { cols, rows } = engine.map.grid;
  const terrain = { grid: [cols, rows] };
  if (skipTerrain) {
    terrain.changed_rows = {};
    return terrain;
  }

  const sent = (engine._terrainSent ??= { blue: null, red: null });
  const lines = terrainLines(engine);

  if (fullTerrain || !sent[side]) {
    terrain.rows = lines;
    terrain.road_rows = roadLines(engine);
    terrain.changed_rows = {};
    sent[side] = lines;
    return terrain;
  }

  const prev = sent[side];
  const changed = {};
  for (let r = 0; r < rows; r += 1) {
    if (prev[r] !== lines[r]) changed[String(r)] = lines[r];
  }
  terrain.changed_rows = changed;
  sent[side] = lines;
  return terrain;
}

/**
 * 每行一个字符串，长度 = grid.cols。
 * 烟幕叠在静态地形上，RULES 没给它的字符编码，这里用 `S`（见回复里的疑问清单）。
 */
function terrainLines(engine) {
  const { rows } = engine.map.grid;
  const src = engine.map.terrain;
  const smoke = engine.smoke;
  const lines = new Array(rows);

  if (smoke.size === 0) {
    for (let r = 0; r < rows; r += 1) lines[r] = src[r].join('');
    return lines;
  }

  const byRow = new Map();
  for (const k of smoke.keys()) {
    const sep = k.indexOf(',');
    const c = Number(k.slice(0, sep));
    const r = Number(k.slice(sep + 1));
    if (!byRow.has(r)) byRow.set(r, []);
    byRow.get(r).push(c);
  }
  for (let r = 0; r < rows; r += 1) {
    let s = src[r].join('');
    const cols = byRow.get(r);
    if (cols) {
      for (const c of cols) s = `${s.slice(0, c)}S${s.slice(c + 1)}`;
    }
    lines[r] = s;
  }
  return lines;
}

/** 道路叠加层。地图 json 里没有道路数据时整层为 `0`。 */
function roadLines(engine) {
  const { cols, rows } = engine.map.grid;
  const roads = engine.map.raw?.roads ?? engine.map.road_rows ?? null;
  const zero = '0'.repeat(cols);
  if (!Array.isArray(roads)) return new Array(rows).fill(zero);
  return roads.map((row) => {
    if (typeof row === 'string') return row.length === cols ? row : zero;
    if (Array.isArray(row)) return row.map((v) => (v ? '1' : '0')).join('');
    return zero;
  });
}

// ---------------------------------------------------------------------------
// 友伤预警（R-5.2）
// ---------------------------------------------------------------------------

/** 把自己队伍里排队的间瞄 / 空袭任务算一遍「半径内有几个友军」。 */
function ffWarnings(engine, side) {
  const out = [];
  for (const m of engine.missions) {
    if (m.side !== side || m.kind === 'radar') continue;
    let n = 0;
    for (const u of engine.units) {
      if (u.destroyed || u.side !== side) continue;
      if (distance(u.pos, m.aim) <= INDIRECT.ffWarningRadius) n += 1;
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
