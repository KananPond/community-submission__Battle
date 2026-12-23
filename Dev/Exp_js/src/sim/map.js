/**
 * 地图层：把 Dev/Maps 下的真实地形 json 变成引擎能用的查询。
 *
 * 地图数据结构（见 tools/atlas_build.py）：
 *   terrain[row][col]，**row 0 = 最南一行**，col 0 = 最西一列（R-1.1）。
 *   objectives: [{id, hex:[col,row]}]，装载时 map 成 {id, pos, owner:'neutral'}（R-1.3）。
 *
 * 这一层只回答「这格是什么、走进去要多少移动力、能不能看穿」，
 * 不做裁决——裁决在 engine.js。
 */

import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';

import { neighbors, key, distance } from '../protocol/hex.js';
import { GRID } from '../protocol/version.js';

const HERE = dirname(fileURLToPath(import.meta.url));

/** Dev/Maps —— Exp_js 在 Dev/ 下，Maps 与它同级。 */
export const MAPS_DIR = join(HERE, '..', '..', '..', 'Maps');

/** R-1.2 的地形代码。道路是叠加属性，不单独占格。 */
export const TERRAIN = Object.freeze({
  O: { name: '开阔地/耕地', cover: 'none', blocksLos: false, height: 0 },
  h: { name: '缓丘', cover: 'weak', blocksLos: false, height: 0 },
  H: { name: '高地', cover: 'medium', blocksLos: false, height: 1 },
  F: { name: '树林', cover: 'strong', blocksLos: true, height: 0 },
  U: { name: '建筑群', cover: 'strong', blocksLos: true, height: 0, building: true },
  u: { name: '零散建筑', cover: 'medium', blocksLos: false, height: 0, building: true },
  W: { name: '河流/水域', cover: 'none', blocksLos: false, height: 0, water: true },
});

/** 未知代码一律按开阔地处理，但会在 `warnings` 里留痕，不静默吞掉。 */
const FALLBACK = TERRAIN.O;

/** 掩体等级 → 数值序号，战斗结算里当索引用。 */
export const COVER_RANK = Object.freeze({ none: 0, weak: 1, medium: 2, strong: 3 });

/**
 * 每格移动力消耗（R-1.2「机动」列）。数值【待标定】。
 * `Infinity` = 该兵种不能进入。
 */
const MOVE_COST = Object.freeze({
  O: { foot: 1, vehicle: 1 },
  h: { foot: 1.5, vehicle: 1.5 },
  H: { foot: 2, vehicle: 2 },
  F: { foot: 2, vehicle: 2.5 },
  U: { foot: 2.5, vehicle: Infinity }, // 建筑群仅步兵可入
  u: { foot: 1.5, vehicle: 2 },
  W: { foot: Infinity, vehicle: Infinity }, // 除非两栖，见 moveCost
});

/**
 * @typedef {Object} GameMap
 * @property {string} id
 * @property {string} name
 * @property {{cols:number, rows:number, hexM:number}} grid
 * @property {string[][]} terrain  [row][col]
 * @property {number[][]} density  [row][col] 建筑密度 0~3
 * @property {number[][]} elev     [row][col] 米
 * @property {{id:string,pos:[number,number]}[]} objectives
 * @property {string[]} warnings
 * @property {(pos:[number,number])=>string} code
 * @property {(pos:[number,number])=>object} cell
 * @property {(pos:[number,number])=>number} cover
 * @property {(pos:[number,number], opts?:object)=>number} moveCost
 * @property {(pos:[number,number])=>boolean} blocksLos
 */

/**
 * @param {string} id 地图 id，如 `c01-burghaun`；也接受 `c01`
 * @param {{dir?:string}} [opts]
 * @returns {GameMap}
 */
export function loadMap(id, opts = {}) {
  const dir = opts.dir ?? MAPS_DIR;
  const file = join(dir, `${id}.json`);
  const raw = JSON.parse(readFileSync(file, 'utf8'));
  return createMap(raw);
}

/** 直接由解析好的 json 造地图，测试里用得上（不必碰磁盘）。 */
export function createMap(raw) {
  const grid = {
    cols: raw.grid?.cols ?? GRID.cols,
    rows: raw.grid?.rows ?? GRID.rows,
    hexM: raw.grid?.hex_m ?? GRID.hexM,
  };
  const terrain = raw.terrain;
  if (!Array.isArray(terrain) || terrain.length !== grid.rows) {
    throw new Error(`${raw.id}: terrain 必须是 ${grid.rows} 行，收到 ${terrain?.length}`);
  }
  terrain.forEach((row, r) => {
    if (row.length !== grid.cols) throw new Error(`${raw.id}: terrain[${r}] 应为 ${grid.cols} 列`);
  });

  const warnings = [];
  const code = ([c, r]) => {
    const v = terrain[r]?.[c];
    if (typeof v !== 'string' || !TERRAIN[v]) {
      if (v !== undefined) warnings.push(`未知地形代码 ${JSON.stringify(v)} @ [${c},${r}]，按开阔地处理`);
      return 'O';
    }
    return v;
  };
  const cell = (pos) => TERRAIN[code(pos)] ?? FALLBACK;
  const density = raw.building_density ?? [];
  const elev = raw.elevation_m ?? [];

  const moveCost = (pos, { amphibious = false, foot = false } = {}) => {
    const t = code(pos);
    if (t === 'W') return amphibious ? 3 : Infinity;
    const row = MOVE_COST[t] ?? MOVE_COST.O;
    return foot ? row.foot : row.vehicle;
  };

  return {
    id: raw.id,
    name: raw.name ?? raw.id,
    tier: raw.tier ?? null,
    region: raw.region ?? null,
    theme: raw.theme ?? null,
    grid,
    terrain,
    density,
    elev,
    objectives: buildObjectives({ raw, grid, density, elev }),
    scenario: raw.scenario ?? null,
    raw,
    warnings,
    code,
    cell,
    cover: (pos) => COVER_RANK[cell(pos).cover] ?? 0,
    moveCost,
    blocksLos: (pos) => Boolean(cell(pos).blocksLos),
    /** 高程（米），拿不到就按 0 算。 */
    elevation: (pos) => elev[pos[1]]?.[pos[0]] ?? 0,
    /** 建筑密度分级 0~3，U/u 才有意义。 */
    buildingDensity: (pos) => density[pos[1]]?.[pos[0]] ?? 0,
  };
}

/**
 * 目标点（R-1.3）：`hex` → `pos`，`kind` 由地图数据决定。
 *
 * 地图 json 里带 `kind` 就直接用；缺了才按 R-1.3 的四类口径自动分类。
 * 分类逻辑与规则一致的部分照抄（core 恰好 1 个、优先级 core > hub > height > edge、每类至少 1 个），
 * 但「建筑密度 ≥26%」「该格有道路且 3 格内有桥梁」「2 格内道路格 ≥4」在现有地图数据里没有可直接读的字段——
 * 这里用 `building_density` 分档（0~3）与高程归一做代理，`hub` 因无道路层只能靠补齐规则兜底。
 */
function buildObjectives({ raw, grid, density, elev }) {
  const list = (raw.objectives ?? []).map((o) => ({
    id: o.id,
    pos: o.hex ?? o.pos,
    kind: o.kind ?? null,
    initialOwner: o.initial_owner ?? null,
  }));
  if (raw.scenario?.initial_owners) {
    for (const o of list) {
      if (raw.scenario.initial_owners[o.id]) o.initialOwner = raw.scenario.initial_owners[o.id];
    }
  }
  if (list.length === 0) return list;
  if (list.every((o) => typeof o.kind === 'string')) return list;

  // 高程归一：全图 min/max
  let lo = Infinity;
  let hi = -Infinity;
  for (const row of elev) {
    for (const v of row) {
      if (typeof v !== 'number') continue;
      if (v < lo) lo = v;
      if (v > hi) hi = v;
    }
  }
  const span = hi > lo ? hi - lo : 0;
  const elevNorm = (pos) => (span === 0 ? 0 : ((elev[pos[1]]?.[pos[0]] ?? lo) - lo) / span);
  const dens = (pos) => (density[pos[1]]?.[pos[0]] ?? 0) / 3;
  // R-1.3 的选点打分：建筑密度 × 6 + 高程归一 × 10
  const score = (o) => dens(o.pos) * 6 + elevNorm(o.pos) * 10;

  const ranked = list.slice().sort((a, b) => score(b) - score(a) || (a.id < b.id ? -1 : 1));
  const unassigned = new Set(ranked);

  // core：建筑密度最高者，恰好 1 个
  const core = ranked.slice().sort((a, b) => dens(b.pos) - dens(a.pos) || score(b) - score(a) || (a.id < b.id ? -1 : 1))[0];
  core.kind = 'core';
  unassigned.delete(core);

  // height：高程归一 ≥ 0.7
  for (const o of ranked) {
    if (!unassigned.has(o)) continue;
    if (elevNorm(o.pos) >= 0.7) {
      o.kind = 'height';
      unassigned.delete(o);
    }
  }

  // hub：现有地图数据没有道路 / 桥梁层，无法按口径判定，留给下面的补齐规则
  for (const o of ranked) {
    if (!unassigned.has(o)) continue;
    o.kind = 'edge';
    unassigned.delete(o);
  }

  // 补齐：四类每类至少 1 个，不足时由打分次高点按 core > hub > height > edge 归类
  for (const kind of ['hub', 'height', 'edge']) {
    if (list.some((o) => o.kind === kind)) continue;
    const pick = ranked.find((o) => o.kind === 'edge');
    if (pick) pick.kind = kind;
  }
  void grid;
  return list;
}

/** 列出全部地图（读 index.json，不逐张打开）。 */
export function listMaps(opts = {}) {
  const dir = opts.dir ?? MAPS_DIR;
  const idx = JSON.parse(readFileSync(join(dir, 'index.json'), 'utf8'));
  return idx.maps.map((m) => ({ id: m.id, name: m.name, tier: m.tier, region: m.region, theme: m.theme }));
}

// ---------------------------------------------------------------------------
// 几何：像素坐标、方位角、射界
// ---------------------------------------------------------------------------

const CELL = 100; // 每格 100m（R-1.1）

/** 六角格中心像素坐标，与 tools 管线一致：奇数列向北偏半格。 */
export function hexToPixel([c, r]) {
  return { x: (c + 0.5) * CELL, y: (r + 0.5) * CELL + (c % 2) * (CELL / 2) };
}

/** 方位角：0° = 正北，90° = 正东，顺时针。 */
export function bearing(from, to) {
  const a = hexToPixel(from);
  const b = hexToPixel(to);
  return normDeg((Math.atan2(b.x - a.x, b.y - a.y) * 180) / Math.PI);
}

export function normDeg(d) {
  return ((d % 360) + 360) % 360;
}

/** 两个方位角之间的最小夹角（0~180）。 */
export function angleBetween(a, b) {
  const d = Math.abs(normDeg(a) - normDeg(b)) % 360;
  return d > 180 ? 360 - d : d;
}

/**
 * 射界判定。sector = [起始方位, 结束方位]，跨越 0° 时（如 [315,45]）也能正确判断。
 * @param {[number,number]} sector
 * @param {number} deg
 */
export function inSector(sector, deg) {
  const [a, b] = sector;
  const x = normDeg(deg);
  const lo = normDeg(a);
  const hi = normDeg(b);
  if (lo <= hi) return x >= lo && x <= hi;
  return x >= lo || x <= hi; // 跨 0°
}

// ---------------------------------------------------------------------------
// 视线（R-1.2 / R-1.4.1）
// ---------------------------------------------------------------------------

function toCube([c, r]) {
  const q = c;
  const rr = r - Math.floor(c / 2);
  return [q, rr, -q - rr];
}

function fromCube([q, r]) {
  return [q, r + Math.floor(q / 2)];
}

function cubeRound([q, r, s]) {
  let rq = Math.round(q);
  let rr = Math.round(r);
  let rs = Math.round(s);
  const dq = Math.abs(rq - q);
  const dr = Math.abs(rr - r);
  const ds = Math.abs(rs - s);
  if (dq > dr && dq > ds) rq = -rr - rs;
  else if (dr > ds) rr = -rq - rs;
  else rs = -rq - rr;
  return [rq, rr, rs];
}

/**
 * 两格之间的格序列（含两端）。
 * @param {[number,number]} a
 * @param {[number,number]} b
 */
export function hexLine(a, b) {
  const n = distance(a, b);
  if (n === 0) return [a];
  const A = toCube(a);
  const B = toCube(b);
  const out = [];
  for (let i = 0; i <= n; i += 1) {
    const t = i / n;
    const p = cubeRound([
      A[0] + (B[0] - A[0]) * t,
      A[1] + (B[1] - A[1]) * t,
      A[2] + (B[2] - A[2]) * t,
    ]);
    out.push(fromCube(p));
  }
  return out;
}

/**
 * 视线是否被地形挡断。
 *
 * 规则依据：R-1.2「树林 阻挡（格内不可见）、建筑群 阻挡」。
 * 高地（H）不挡视线——R-1.4.2 说它有「越顶观察」的能力，简单起见按不挡处理。
 * 起终点自身不算遮挡（站在树林边能看见林外）。
 *
 * @param {GameMap} map
 * @param {[number,number]} from
 * @param {[number,number]} to
 */
export function hasLos(map, from, to) {
  const line = hexLine(from, to);
  for (let i = 1; i < line.length - 1; i += 1) {
    if (map.blocksLos(line[i])) return false;
  }
  return true;
}

/** 视线经过的格（调试用）。 */
export function losPath(map, from, to) {
  return hexLine(from, to).map((p) => ({ pos: p, code: map.code(p), blocks: map.blocksLos(p) }));
}

// ---------------------------------------------------------------------------
// 寻路
// ---------------------------------------------------------------------------

/**
 * 六角格 A*（代价用移动力，不是格数——树林、上坡更贵）。
 *
 * 不做堆叠裁决：路能不能走进去由引擎在执行时判（R-2.8），这里只给一条最省移动力的连续路径。
 *
 * @param {GameMap} map
 * @param {[number,number]} from
 * @param {[number,number]} to
 * @param {{maxCost?:number, amphibious?:boolean, foot?:boolean}} [opts]
 * @returns {[number,number][]|null} 含起点的连续路径；不可达返回 null
 */
export function findPath(map, from, to, opts = {}) {
  const { maxCost = Infinity, amphibious = false, foot = false } = opts;
  if (!inMap(map, from) || !inMap(map, to)) return null;
  if (from[0] === to[0] && from[1] === to[1]) return [from];

  const startKey = key(from);
  const goalKey = key(to);
  const open = [{ pos: from, g: 0, f: 0 }];
  const best = new Map([[startKey, 0]]);
  const came = new Map();

  while (open.length > 0) {
    // 小规模地图（900 格），线性取最小即可；代价相同按坐标字典序定序，保证确定性
    let bi = 0;
    for (let i = 1; i < open.length; i += 1) {
      const a = open[i];
      const b = open[bi];
      if (a.f < b.f || (a.f === b.f && (a.pos[0] < b.pos[0] || (a.pos[0] === b.pos[0] && a.pos[1] < b.pos[1])))) bi = i;
    }
    const cur = open.splice(bi, 1)[0];
    const curKey = key(cur.pos);
    if (curKey === goalKey) {
      const path = [cur.pos];
      let k = curKey;
      while (came.has(k)) {
        const prev = came.get(k);
        path.unshift(prev);
        k = key(prev);
      }
      return path;
    }
    if (cur.g > (best.get(curKey) ?? Infinity)) continue;

    for (const nb of neighbors(cur.pos)) {
      if (!inMap(map, nb)) continue;
      const cost = map.moveCost(nb, { amphibious, foot });
      if (!Number.isFinite(cost)) continue;
      const g = cur.g + cost;
      if (g > maxCost) continue;
      const nbKey = key(nb);
      if (g >= (best.get(nbKey) ?? Infinity)) continue;
      best.set(nbKey, g);
      came.set(nbKey, cur.pos);
      open.push({ pos: nb, g, f: g + distance(nb, to) });
    }
  }
  return null;
}

export function inMap(map, [c, r]) {
  return c >= 0 && c < map.grid.cols && r >= 0 && r < map.grid.rows;
}
