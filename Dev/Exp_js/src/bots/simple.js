/**
 * 参考 bot：只用 State 做决策，不读引擎内部。
 *
 * 它故意写得很朴素——推进到目标点、看得见就打、炮兵提前一轮呼叫、补给车贴上去补弹。
 * 目的是**证明协议够用**：如果这份 bot 能打完一局，说明 State 里的信息足够指挥；
 * 如果它频繁因为缺信息而卡住，那是协议的锅，不是 bot 的锅。
 *
 * 唯一记住的东西是地形（R-1.4.6 地形全知，首帧全量下发，之后缓存）。
 */

import { distance } from '../protocol/hex.js';

/** 步兵武器 800m 上下，车载炮 2~3km，反坦克导弹 3~5km。这里给个粗略上限，超出就不下令。 */
const ROUGH_RANGE = {
  inf: 8,
  recon: 8,
  vehicle: 18,
  support: 30,
  air: 30,
};

const ARTY_RE = /plz|m109|2s19|msta|pll05|sr5|bm30|m142|himars|smerch|pzh/i;

/** 连部与本连突击目标的距离——太靠前就是送人头（R-3.5.1「连部是目标」）。 */
const COMPANY_STANDOFF = 5;

/**
 * @param {{side:'blue'|'red', name?:string, objectiveBias?:number}} opts
 */
export function createSimpleBot({ side, name = `simple-${side}` } = {}) {
  /** @type {Map<string,string>} 地形缓存：`col,row` → 地形代码 */
  const terrain = new Map();
  let planned = 0;

  return {
    name,
    side,
    plan(view) {
      cacheTerrain(terrain, view);
      const units = view.units ?? [];
      const enemies = view.visible_enemies ?? [];
      const objectives = view.objectives ?? [];
      const orders = [];

      // 目标点分配：优先抢**不属于自己**的点；全占了才驻守。
      // 不然一半单位在自家点上待着，另一半在对面点上待着，两边永远碰不上。
      let targets = objectives.filter((o) => o.owner !== side);
      if (targets.length === 0) targets = objectives.slice();
      const assign = new Map();

      const combat = units.filter((u) => !isSupportRole(u) || isCompanyHq(u));
      combat.sort((a, b) => cmp(a.id, b.id));
      combat.forEach((u, i) => {
        const t = targets[i % Math.max(1, targets.length)];
        // R-1.3 判定区是「本格 + 6 邻格」，不必挤进格子里。
        // 目标点常在村镇（U 建筑群）上，而车辆进不了建筑群——所以车辆取邻格落脚。
        const spot = t ? stagingPos(terrain, t.pos, isFoot(u)) : null;
        if (t && spot) assign.set(u.id, { goal: spot, obj: t.pos });
      });

      for (const u of units) {
        if (u.pending) continue; // 命令还在路上，别再改主意（R-3.5.3 替换会重置延迟）
        if (u.cohesion === 'rout' || u.form === 'straggler') continue;
        const uid = u.id;

        // 1) 补给源：先看有没有相邻的、弹不满的友军
        if (u.supply) {
          const needy = units
            .filter((x) => x.id !== uid && adjacent(u.pos, x.pos) && needsAmmo(x))
            .slice(0, u.supply_max_targets ?? 1)
            .map((x) => x.id);
          if (needy.length > 0) {
            orders.push({ unit: uid, type: 'supply', targets: needy });
            continue;
          }
        }

        // 2) 炮兵：有可见目标就提前一轮呼叫（T 下达、T+1 落点）
        if (isArtillery(u) && (u.ammo?.he ?? 0) >= 2) {
          const spot = pickBombardPoint(u, enemies, units);
          if (spot && distance(u.pos, spot) <= ROUGH_RANGE.support) {
            orders.push({
              unit: uid,
              type: 'indirect_fire',
              target_pos: spot,
              rounds: Math.min(6, u.ammo.he),
              accept_fratricide: false,
              abort_if_warning: true,
            });
            continue;
          }
        }

        // 3) 看得见、够得着就打
        const target = pickTarget(u, enemies, terrain);
        if (target) {
          const ammo = pickAmmo(u, target);
          if (ammo) {
            orders.push({ unit: uid, type: 'fire', target: target.id, ammo });
            continue;
          }
        }

        // 4) 连部：跟着本连往前，但要落在后面一点——它得把单位兜在 8 格网里（R-3.5.1）
        if (isCompanyHq(u)) {
          const a = assign.get(uid);
          if (a && distance(u.pos, a.obj) > COMPANY_STANDOFF) {
            const path = approachPath(terrain, u.pos, a.goal, COMPANY_STANDOFF, isFoot(u));
            if (path) orders.push({ unit: uid, type: 'move', path });
          }
          continue;
        }

        // 5) 营部 / 补给车 / 炮兵：原地待着，别往前凑
        if (isSupportRole(u)) {
          if (u.posture === 'march') orders.push({ unit: uid, type: 'posture', value: 'combat' });
          continue;
        }

        // 6) 推进到目标点区域；已进入判定区就架枪
        const a = assign.get(uid);
        if (!a) continue;
        if (distance(u.pos, a.obj) <= 1) {
          const bearing = guessThreatBearing(u.pos, enemies);
          orders.push({ unit: uid, type: 'overwatch', sector: [norm(bearing - 60), norm(bearing + 60)] });
          continue;
        }
        const path = bfsPath(terrain, u.pos, a.goal, 40, isFoot(u));
        if (path && path.length > 1) {
          orders.push({ unit: uid, type: 'move', path });
        }
      }

      planned += 1;
      return { orders: orders.map((o, i) => ({ id: `${side}-${view.turn}-${i}`, ...o })) };
    },
    get turnsPlanned() {
      return planned;
    },
  };
}

// ---------------------------------------------------------------------------
// 决策片段
// ---------------------------------------------------------------------------

function isArtillery(u) {
  return ARTY_RE.test(u.kind ?? '') || ((u.ammo?.he ?? 0) >= 10 && (u.ammo?.ap ?? 0) === 0 && !u.supply && !u.form);
}

function isSupportRole(u) {
  return Boolean(u.supply) || /battalion_hq/.test(u.kind ?? '') || isArtillery(u);
}

function isCompanyHq(u) {
  return /company_hq/.test(u.kind ?? '');
}

function needsAmmo(u) {
  if (!u.ammo) return false;
  return Object.values(u.ammo).some((v) => v <= 2);
}

/** 挑一个能打的：优先反装甲打车辆，其次近的。看不见的（被树林/建筑挡）不算。 */
function pickTarget(u, enemies, terrain) {
  const limit = ROUGH_RANGE[u.form ? 'inf' : 'vehicle'];
  let best = null;
  let bestScore = Infinity;
  for (const e of enemies) {
    if (e.confidence === 'last_known') continue; // 过期位置只能压制，先不浪费弹药
    const d = distance(u.pos, e.pos);
    if (d > limit) continue;
    // R-1.2：树林、建筑群阻挡视线。不判这条会白白吃 NO_LOS 回执（R-9.2 回执有开销）
    if (!roughLos(terrain, u.pos, e.pos)) continue;
    const score = d - (e.cls === 'vehicle' && hasAtgm(u) ? 2 : 0);
    if (score < bestScore) {
      bestScore = score;
      best = e;
    }
  }
  return best;
}

function hasAtgm(u) {
  return (u.ammo?.atgm ?? 0) > 0;
}

/** State 里只有步兵班/组带 `form`，车辆没有——用这个区分脚力与轮履。 */
function isFoot(u) {
  return u.form !== undefined;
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

/** 炮兵打哪：只打看得见的敌人，挑扎堆的。看不见就不浪费弹药。 */
function pickBombardPoint(u, enemies, units) {
  const safe = (pos) => units.every((x) => distance(x.pos, pos) > 1);

  let best = null;
  let bestN = 0;
  for (const e of enemies) {
    if (!safe(e.pos)) continue;
    const n = enemies.filter((o) => distance(o.pos, e.pos) <= 1).length;
    if (n > bestN) {
      bestN = n;
      best = e.pos;
    }
  }
  return best ? [...best] : null;
}

function guessThreatBearing(pos, enemies) {
  if (enemies.length === 0) return 0;
  const e = enemies.reduce((a, b) => (distance(pos, a.pos) <= distance(pos, b.pos) ? a : b));
  const dx = e.pos[0] - pos[0];
  const dy = e.pos[1] - pos[1];
  return norm((Math.atan2(dx, dy) * 180) / Math.PI);
}

// ---------------------------------------------------------------------------
// 地图（只用 State 里拿到的地形）
// ---------------------------------------------------------------------------

function cacheTerrain(cache, view) {
  const cells = view.terrain?.cells ?? [];
  for (const c of cells) cache.set(`${c.pos[0]},${c.pos[1]}`, c.t);
}

/**
 * 能不能进这一格。
 *
 * 必须和 `sim/map.js` 的 `MOVE_COST` 对齐，否则 bot 会算出引擎拒收的路径
 * （`U` 建筑群车辆 `Infinity`、`W` 水除非两栖 `Infinity`）。
 * 两栖信息不在 State 里，所以车辆一律避水——宁可绕路，不要吃 INVALID_PATH。
 */
function passable(terrain, pos, foot = false) {
  const t = terrain.get(`${pos[0]},${pos[1]}`);
  if (t === undefined) return false; // 没地形数据就不冒险
  if (t === 'W') return false;
  if (t === 'U' && !foot) return false; // 建筑群仅步兵可入（R-1.2）
  return true;
}

/** 树林 / 建筑群挡视线（R-1.2）。只看中间格，起终点本身不算。 */
function roughLos(terrain, from, to) {
  const a = offsetToCube(from);
  const b = offsetToCube(to);
  const n = Math.max(Math.abs(a[0] - b[0]), Math.abs(a[1] - b[1]), Math.abs(a[2] - b[2]));
  if (n <= 1) return true;
  for (let i = 1; i < n; i += 1) {
    const t = i / n;
    const p = cubeRoundOffset([
      a[0] + (b[0] - a[0]) * t,
      a[1] + (b[1] - a[1]) * t,
      a[2] + (b[2] - a[2]) * t,
    ]);
    const code = terrain.get(`${p[0]},${p[1]}`);
    if (code === 'F' || code === 'U') return false;
    if (code === undefined) return true; // 没数据的格不阻断，交给引擎判
  }
  return true;
}

function offsetToCube([c, r]) {
  const q = c;
  const rr = r - Math.floor(c / 2);
  return [q, rr, -q - rr];
}

function cubeRoundOffset([q, r, s]) {
  let rq = Math.round(q);
  let rr = Math.round(r);
  let rs = Math.round(s);
  const dq = Math.abs(rq - q);
  const dr = Math.abs(rr - r);
  const ds = Math.abs(rs - s);
  if (dq > dr && dq > ds) rq = -rr - rs;
  else if (dr > ds) rr = -rq - rs;
  else rs = -rq - rr;
  return [rq, rr + Math.floor(rq / 2)];
}

/** 六邻格，与 RULES R-1.1 的平顶六角一致。 */
function neighbors([c, r]) {
  const odd = ((c % 2) + 2) % 2 === 1;
  return odd
    ? [[c, r + 1], [c, r - 1], [c + 1, r + 1], [c + 1, r], [c - 1, r + 1], [c - 1, r]]
    : [[c, r + 1], [c, r - 1], [c + 1, r], [c + 1, r - 1], [c - 1, r], [c - 1, r - 1]];
}

/** BFS 找一条连续路径（bot 自己算，不依赖引擎的 A*）。 */
function bfsPath(terrain, from, to, maxLen, foot = false) {
  const startKey = `${from[0]},${from[1]}`;
  const goalKey = `${to[0]},${to[1]}`;
  if (startKey === goalKey) return [from];
  const prev = new Map([[startKey, null]]);
  const queue = [from];
  let head = 0;

  while (head < queue.length) {
    const cur = queue[head];
    head += 1;
    if (queue.length > maxLen * 40) break;
    for (const nb of neighbors(cur)) {
      const k = `${nb[0]},${nb[1]}`;
      if (prev.has(k) || !passable(terrain, nb, foot)) continue;
      prev.set(k, cur);
      if (k === goalKey) {
        const path = [nb];
        let p = cur;
        while (p) {
          path.unshift(p);
          p = prev.get(`${p[0]},${p[1]}`);
        }
        return path.length > maxLen ? path.slice(0, maxLen) : path;
      }
      queue.push(nb);
    }
  }
  // 到不了就退回一步朝目标的贪心走法
  const cands = neighbors(from)
    .filter((p) => passable(terrain, p, foot))
    .sort((a, b) => distance(a, to) - distance(b, to) || a[0] - b[0] || a[1] - b[1]);
  return cands.length ? [from, cands[0]] : null;
}

/** 走到离目标 `standoff` 格就停——连部不该顶到最前面。 */
function approachPath(terrain, from, to, standoff, foot = false) {
  const path = bfsPath(terrain, from, to, 40, foot);
  if (!path || path.length <= standoff + 2) return null;
  const trimmed = path.slice(0, path.length - standoff);
  return trimmed.length > 1 ? trimmed : null;
}

function adjacent(a, b) {
  return neighbors(a).some(([c, r]) => c === b[0] && r === b[1]);
}

/**
 * 落脚点：目标格本身能走就用它；走不进去（建筑群对车辆封闭，`MOVE_COST.U.vehicle = Infinity`）
 * 就取 6 邻格里第一个可走的。R-1.3 的判定区是本格 + 邻格，停在邻格同样算占领。
 * 整个区域都进不去就返回 null——宁可不派，也别让它一路贪心卡在半路。
 */
function stagingPos(terrain, objPos, foot) {
  if (passable(terrain, objPos, foot)) return objPos;
  const ring = neighbors(objPos)
    .filter((p) => passable(terrain, p, foot))
    .sort((a, b) => a[0] - b[0] || a[1] - b[1]); // 定序，保证同种子可复现
  return ring.length ? ring[0] : null;
}

function norm(deg) {
  return ((Math.round(deg) % 360) + 360) % 360;
}

function cmp(a, b) {
  return a < b ? -1 : a > b ? 1 : 0;
}
