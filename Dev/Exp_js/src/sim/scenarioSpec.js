/**
 * 推演想定（Cold War 剧本）与赛前自选部署（deployment.json）· JS 参考实现。
 * 与 Dev/Src_go/internal/sim/scenario_spec.go 逻辑对齐。
 */

import { key } from '../protocol/hex.js';

export const MODE_CONTESTED = 'contested';
export const MODE_ATTACK_DEFENSE = 'attack_defense';
export const MODE_COUNTERATTACK = 'counterattack';
export const MODE_BREAKTHROUGH = 'breakthrough';
export const STACK_LIMIT = 3;

/** 判断 (col,row) 是否落在多边形内（射线法，顶点与格心同用 [col,row] 坐标）。 */
export function pointInZone(c, r, poly) {
  if (!Array.isArray(poly) || poly.length < 3) return false;
  const x = c;
  const y = r;
  let inside = false;
  for (let i = 0, j = poly.length - 1; i < poly.length; j = i, i += 1) {
    const [xi, yi] = poly[i];
    const [xj, yj] = poly[j];
    const hit = (yi > y) !== (yj > y) && x < ((xj - xi) * (y - yi)) / (yj - yi) + xi;
    if (hit) inside = !inside;
  }
  return inside;
}

function zonePolygon(map, side) {
  return map?.scenario?.initial_zones?.[side]?.polygon ?? null;
}

export function zoneCells(map, poly) {
  const out = [];
  if (!Array.isArray(poly) || poly.length < 3) return out;
  for (let c = 0; c < map.grid.cols; c += 1) {
    for (let r = 0; r < map.grid.rows; r += 1) {
      if (pointInZone(c, r, poly)) out.push([c, r]);
    }
  }
  return out;
}

function zoneCentroid(cells) {
  if (!cells.length) return [0, 0];
  let sx = 0;
  let sy = 0;
  for (const p of cells) {
    sx += p[0];
    sy += p[1];
  }
  return [Math.round(sx / cells.length), Math.round(sy / cells.length)];
}

function bearing(from, to) {
  const ax = (from[0] + 0.5) * 100;
  const ay = (from[1] + 0.5) * 100 + (from[0] % 2) * 50;
  const bx = (to[0] + 0.5) * 100;
  const by = (to[1] + 0.5) * 100 + (to[0] % 2) * 50;
  let deg = (Math.atan2(bx - ax, by - ay) * 180) / Math.PI;
  deg %= 360;
  if (deg < 0) deg += 360;
  return deg;
}

export function zonePlacementContext(map, side) {
  const poly = zonePolygon(map, side);
  if (!Array.isArray(poly) || poly.length < 3) return null;
  const cells = zoneCells(map, poly);
  const centroid = zoneCentroid(cells);
  const foe = side === 'blue' ? 'red' : 'blue';
  const ePoly = zonePolygon(map, foe);
  const enemyCent = ePoly && ePoly.length >= 3 ? zoneCentroid(zoneCells(map, ePoly)) : [Math.floor(map.grid.cols / 2), Math.floor(map.grid.rows / 2)];
  let dx = enemyCent[0] - centroid[0];
  let dy = enemyCent[1] - centroid[1];
  let n = Math.hypot(dx, dy);
  if (n === 0) {
    dx = 0;
    dy = 1;
    n = 1;
  }
  const ux = dx / n;
  const uy = dy / n;
  const ctx = { poly, cells, centroid, enemyCent, axisX: ux, axisY: uy, projMin: Infinity, projMax: -Infinity, perpMin: Infinity, perpMax: -Infinity };
  for (const p of cells) {
    const rx = p[0] - centroid[0];
    const ry = p[1] - centroid[1];
    const proj = rx * ux + ry * uy;
    const perp = -rx * uy + ry * ux;
    ctx.projMin = Math.min(ctx.projMin, proj);
    ctx.projMax = Math.max(ctx.projMax, proj);
    ctx.perpMin = Math.min(ctx.perpMin, perp);
    ctx.perpMax = Math.max(ctx.perpMax, perp);
  }
  return ctx;
}

export function placeInZone(map, u, ctx, depth, index, total, used) {
  const tot = Math.max(1, total);
  const targetProj = ctx.projMin + ((ctx.projMax - ctx.projMin) * (depth + 0.6)) / 3.2;
  const targetPerp = ctx.perpMin + (ctx.perpMax - ctx.perpMin) * (0.15 + (0.7 * (index + 0.5)) / tot);
  const foot = Boolean(u.form);
  const amphibious = Boolean(u.cat?.mobility?.amphibious);
  const cands = [];
  for (const p of ctx.cells) {
    if ((used.get(key(p)) ?? 0) >= STACK_LIMIT) continue;
    if (!Number.isFinite(map.moveCost(p, { amphibious, foot }))) continue;
    const rx = p[0] - ctx.centroid[0];
    const ry = p[1] - ctx.centroid[1];
    const proj = rx * ctx.axisX + ry * ctx.axisY;
    const perp = -rx * ctx.axisY + ry * ctx.axisX;
    cands.push({ p, d1: Math.abs(proj - targetProj), d2: Math.abs(perp - targetPerp) });
  }
  cands.sort((a, b) => a.d1 - b.d1 || a.d2 - b.d2 || a.p[0] - b.p[0] || a.p[1] - b.p[1]);
  return cands.length ? cands[0].p : ctx.centroid;
}

/** 解析 deployment JSON 对象（支持 deployments 单方形、blue/red 合并形、maps 字典形）。 */
export function parseDeploymentObject(root, mapId, side, depth = 0) {
  if (depth > 4 || !root || typeof root !== 'object') throw new Error('deployment.json 结构无效或嵌套过深');
  if (root.maps && typeof root.maps === 'object') {
    const sub = root.maps[mapId] ?? root.maps['*'];
    if (!sub || typeof sub !== 'object') throw new Error(`deployment.json 的 maps 中没有地图 ${mapId} 的条目`);
    return parseDeploymentObject(sub, mapId, side, depth + 1);
  }
  if (typeof root.map_id === 'string' && root.map_id.trim() && root.map_id !== '*' && root.map_id !== mapId) {
    throw new Error(`deployment.json 绑定地图 ${root.map_id}，与当前地图 ${mapId} 不一致`);
  }
  if (root.blue || root.red) return { ...(root[side] ?? {}) };
  if (typeof root.side === 'string' && root.side.trim() && root.side !== side) {
    throw new Error(`deployment.json 声明的 side=${root.side} 与请求的 ${side} 不一致`);
  }
  const deps = root.deployments ?? root;
  const out = {};
  for (const [k, v] of Object.entries(deps)) {
    if (k === 'version' || k === 'side' || k === 'map_id') continue;
    const pos = Array.isArray(v) ? v : v?.pos;
    if (!Array.isArray(pos) || pos.length !== 2 || !Number.isInteger(pos[0]) || !Number.isInteger(pos[1])) {
      throw new Error(`单位 ${k} 的部署坐标必须是整数 [col,row]`);
    }
    out[k] = [pos[0], pos[1]];
  }
  return out;
}

export function resolveDeploymentTargets(units, side, prefix, deploy) {
  const out = new Map();
  if (!deploy || Object.keys(deploy).length === 0) return out;
  const byKey = new Map();
  for (const u of units) byKey.set(u.id, u);
  for (const u of units) {
    const short = u.id.startsWith(`${prefix}-`) ? u.id.slice(prefix.length + 1) : u.id;
    if (!byKey.has(short)) byKey.set(short, u);
  }
  for (const [k, pos] of Object.entries(deploy)) {
    const u = byKey.get(k);
    if (!u) throw new Error(`deployment.json 引用了不存在的 ${side} 方单位 ${k}`);
    if (out.has(u.id)) {
      const prev = out.get(u.id);
      if (prev[0] !== pos[0] || prev[1] !== pos[1]) throw new Error(`单位 ${u.id} 被重复指定了不同位置`);
    }
    out.set(u.id, pos);
  }
  return out;
}

export function validateZoneTarget(map, side, u, pos, ctx) {
  if (!ctx) throw new Error(`第 ${side} 方地图没有初始区域多边形，无法校验赛前部署文件`);
  if (!inBoundsMap(map, pos) || !pointInZone(pos[0], pos[1], ctx.poly)) {
    throw new Error(`${side} 方单位 ${u.id} 的部署位置 [${pos[0]},${pos[1]}] 不在初始区域多边形内`);
  }
  const foot = Boolean(u.form);
  const amphibious = Boolean(u.cat?.mobility?.amphibious);
  if (!Number.isFinite(map.moveCost(pos, { amphibious, foot }))) {
    throw new Error(`${side} 方单位 ${u.id} 的部署位置 [${pos[0]},${pos[1]}] 地形不可通行`);
  }
}

function inBoundsMap(map, p) {
  return p[0] >= 0 && p[1] >= 0 && p[0] < map.grid.cols && p[1] < map.grid.rows;
}

export function facingToward(from, to) {
  return Math.round(bearing(from, to)) % 360;
}

/** 非争夺剧本目标控制阈值胜负判定。 */
export function evaluateScenarioWin(engine, wc) {
  let side = wc.offensive_side;
  if (side !== 'blue' && side !== 'red') side = 'red';
  let controlled = 0;
  let coreTotal = 0;
  let coreHeld = 0;
  for (const o of engine.objectives) {
    if (o.owner === side) controlled += 1;
    if (o.kind === 'core') {
      coreTotal += 1;
      if (o.owner === side) coreHeld += 1;
    }
  }
  const foe = side === 'blue' ? 'red' : 'blue';
  const coreOK = !wc.require_core || (coreTotal > 0 && coreHeld === coreTotal);
  if (controlled >= wc.min_controlled && coreOK) return { winner: side, verdict: 'SC-ATK', label: '进攻目标达成' };
  if (wc.draw_min_control > 0 && controlled >= wc.draw_min_control) return { winner: 'draw', verdict: 'SC-DRAW', label: '攻守未分' };
  return { winner: foe, verdict: 'SC-DEF', label: '防守目标达成' };
}

export function inEnemyInitialZone(engine, foeSide, pos) {
  const poly = zonePolygon(engine.map, foeSide);
  if (Array.isArray(poly) && poly.length >= 3) return pointInZone(pos[0], pos[1], poly);
  return null; // 调用方回退到旧南北 6 行判定
}
