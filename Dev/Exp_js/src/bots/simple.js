/**
 * 参考 bot：只用 State 做决策，不读引擎内部。
 *
 * 它故意写得很朴素——推进到目标点、看得见就打、炮兵照着情报打、补给车贴上去补弹，
 * 顺带把 v2 的电战开关、无人机放飞、防空值班、空袭 / 拔雷达都用上。
 * 目的是**证明协议够用**：如果这份 bot 能打完一局，说明 State 里的信息足够指挥；
 * 如果它频繁因为缺信息而卡住，那是协议的锅，不是 bot 的锅。
 *
 * 唯一记住的东西是地形（R-1.4.6 地形全知，首帧全量下发行字符串，之后只发变化行）。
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

/**
 * 每格移动力代价，抄自 `sim/map.js` 的 `MOVE_COST`（R-1.2）。
 * 两栖单位进水只要 3 点，但 State 不下发两栖信息，bot 一律当水不可进。
 */
const STEP_COST = {
  O: { foot: 1, vehicle: 1 },
  h: { foot: 1.5, vehicle: 1.5 },
  H: { foot: 2, vehicle: 2 },
  F: { foot: 2, vehicle: 2.5 },
  U: { foot: 2.5, vehicle: Infinity }, // 建筑群仅步兵可入
  u: { foot: 1.5, vehicle: 2 },
  W: { foot: Infinity, vehicle: Infinity },
};

/** 防空单位：State 不下发武器表，只能按型号认（和 ARTY_RE 一个路子）。 */
const SAM_RE = /fm90|mshorad|tor_m2|pantsir/i;
const OPERATOR_RE = /uav_operator/;

/** 连部与本连突击目标的距离——太靠前就是送人头（R-3.5.1「连部是目标」）。 */
const COMPANY_STANDOFF = 5;
/** 炮兵与目标区的距离：间瞄射程 30 格，留 5 格余量，别把炮阵地推到敌人直射距离里。 */
const ARTY_STANDOFF = 25;
/** 目视标定的距离上限：步兵光学发现静止目标是 5 格（R-1.4.1），再远会吃 `L2_BLOCKED`。 */
const DESIGNATE_RANGE = 5;

/**
 * @param {{side:'blue'|'red', name?:string, objectiveBias?:number}} opts
 */
export function createSimpleBot({ side, name = `simple-${side}` } = {}) {
  /** 地形缓存 `col,row` → 地形代码，外加按目标点预计算的距离场（150×150 上逐单位 BFS 太贵） */
  const nav = { cells: new Map(), fields: new Map() };
  /** 上一帧自己发出去的 order_id → 单位，放飞被拒时要靠它认领回执 */
  const lastOrderUnits = new Map();
  /** 操作组 → 试到第几个型号（State 不下发 controls，只能轮着试） */
  const modelCursor = new Map();
  /**
   * 单位 → 上一次下的移动路径。
   *
   * R-3.5.3 的惯性：新命令生效前，单位继续执行上一条已生效命令。一条 40 格的路径会跨好几个回合
   * 才走完，这时再下一条新路径，等它生效时人已经走开，`path[0]` 不在脚下 → `INVALID_PATH`。
   * 所以行进中的单位不再改下移动命令（要改主意就等它走到头，或者直接下开火——开火会清掉残留路径）。
   */
  const marches = new Map();
  let planned = 0;

  return {
    name,
    side,
    plan(view) {
      cacheTerrain(nav, view);
      const units = view.units ?? [];
      const enemies = view.visible_enemies ?? [];
      const objectives = view.objectives ?? [];
      const intel = view.intel ?? [];
      const air = view.air ?? null;
      const radars = view.radars ?? [];
      const stock = view.uav_stock ?? {};
      const orders = [];

      // 上一帧被引擎拒掉的放飞：型号不对就换下一个型号试（R-9.4 的回执在下一帧的 rejections 里）
      for (const r of view.rejections ?? []) {
        const uid = lastOrderUnits.get(r.order_id);
        if (uid && r.reason === 'UAV_MODEL_MISMATCH') {
          modelCursor.set(uid, (modelCursor.get(uid) ?? 0) + 1);
        }
      }

      let guideIssued = false;

      const assign = new Map();
      const combat = units.filter((u) => !isSupportRole(u) || isCompanyHq(u));
      combat.sort((a, b) => cmp(a.id, b.id));

      // 目标点分配：已经在判定区里的就地守住（否则一点刚占住就全员开拔，下回合又丢了）；
      // 其余的抢离自己最近的、还不属于己方的点，每个点的人数有上限，免得全挤在一处。
      const open = objectives.filter((o) => o.owner !== side);
      const cap = Math.max(2, Math.ceil(combat.length / Math.max(1, open.length)));
      const load = new Map();
      for (const u of combat) {
        let t = objectives.find((o) => distance(u.pos, o.pos) <= 1) ?? null;
        if (!t) {
          let bestScore = Infinity;
          for (const o of open) {
            if ((load.get(o.id) ?? 0) >= cap) continue;
            const score = distance(u.pos, o.pos) - (o.kind === 'core' ? 15 : 0);
            if (score < bestScore) {
              bestScore = score;
              t = o;
            }
          }
          t = t ?? open[0] ?? objectives[0] ?? null;
        }
        if (!t) continue;
        load.set(t.id, (load.get(t.id) ?? 0) + 1);
        // R-1.3 判定区是「本格 + 6 邻格」，不必挤进格子里。
        // 目标点常在村镇（U 建筑群）上，而车辆进不了建筑群——所以车辆取邻格落脚。
        const spot = stagingPos(nav, t.pos, isFoot(u));
        if (spot) assign.set(u.id, { goal: spot, obj: t.pos });
      }

      // 炮兵没有自己的目标点，跟着大部队的目标区走（取各班组落脚点的重心）。
      const artyGoal = centroidOf([...assign.values()].map((a) => a.goal));

      /** 下命令的同时记账：移动要记住路径（见 marches），其它主行动会把残留路径作废。 */
      const issue = (u, order) => {
        orders.push(order);
        if (order.type === 'move') marches.set(u.id, { path: order.path, lastPos: [...u.pos] });
        else marches.delete(u.id);
      };

      for (const u of units) {
        if (u.pending) continue; // 命令还在路上，别再改主意（R-3.5.3 替换会重置延迟）
        if (u.cohesion === 'rout' || u.form === 'straggler') continue;
        const uid = u.id;
        // 延迟 0 的命令在四相位开始前就生效，那时人还站在 State 给的位置上——可以放心每回合改主意。
        // 延迟 ≥1 的命令要等几回合，期间单位照旧走（R-3.5.3 惯性），新路径生效时首格已经不在脚下。
        const marching = estimateDelay(u, units) > 0 ? marchState(marches, u) : null;

        // 0) 营部：空袭与拔雷达合计每回合 1 架次（R-4.5 / R-4.8）。
        // 不占主行动，所以排在补给判断前面——营部自己就带补给能力，不能被它盖掉。
        if (isBattalionHq(u)) {
          const strike = pickHqStrike(air, radars, intel, units, side);
          if (strike) orders.push({ unit: uid, ...strike });
        }

        // 1) 补给源：先看有没有相邻的、弹不满的友军；没有就贴上去
        if (u.supply) {
          const needy = units
            .filter((x) => x.id !== uid && adjacent(u.pos, x.pos) && needsAmmo(x))
            .slice(0, u.supply_max_targets ?? 1)
            .map((x) => x.id);
          if (needy.length > 0) {
            issue(u, { unit: uid, type: 'supply', targets: needy });
            continue;
          }
          const ward = pickWard(u, units);
          // 营部自己带补给，但它是全营的指挥节点——只补身边的，不跟着部队跑
          if (ward && !marching && !isBattalionHq(u)) {
            const path = pathToward(nav, u.pos, ward.pos, 1, 40, isFoot(u));
            if (path) issue(u, { unit: uid, type: 'move', path });
          }
          continue;
        }

        // 2) 电战组：开机是常态（不占主行动），开机才有禁飞区 / 探测能力（R-2.9）
        if (u.ew) {
          if (!u.ew.on) orders.push({ unit: uid, type: 'ew_toggle', on: true });
          continue;
        }

        // 3) 无人机操作组：有库存、没在空、不在整备就放飞（R-2.9）
        if (OPERATOR_RE.test(u.kind ?? '')) {
          if ((u.refit ?? 0) > 0 || u.launched_this_turn) continue;
          if (units.some((x) => x.operator === uid)) continue;
          const model = pickUavModel(stock, uid, modelCursor);
          if (model) issue(u, { unit: uid, type: 'launch_uav', model });
          continue;
        }

        // 4) 防空：对空值班（R-4.5，占主行动）
        if (SAM_RE.test(u.kind ?? '')) {
          issue(u, { unit: uid, type: 'air_defense' });
          continue;
        }

        // 5) 炮兵：禁盲打——只打有目标指示的点（R-1.4.7）
        if (isArtillery(u) && (u.ammo?.he ?? 0) >= 2) {
          const ind = pickIndication(intel, units);
          if (ind && distance(u.pos, ind.approx_pos) <= ROUGH_RANGE.support) {
            issue(u, {
              unit: uid,
              type: 'indirect_fire',
              indication: { level: ind.level, intel_id: ind.id },
              rounds: Math.min(6, u.ammo.he),
              accept_fratricide: false,
              abort_if_warning: true,
            });
            continue;
          }
        }

        // 6) 没有 L2 标定时，让一个步兵去目视标定——L2 只有投送一层偏差，比 L1 准得多
        if (!guideIssued && !intel.some((it) => it.level === 'L2') && isFoot(u) && hasReadyArtillery(units)) {
          // 标定要走 canDesignate 的口径：看得见、够得着、目标不在树林 / 建筑群里（R-1.4.7 ④）
          const t = pickTarget(u, enemies, nav, DESIGNATE_RANGE);
          if (t && nav.cells.get(`${t.pos[0]},${t.pos[1]}`) !== 'F' && nav.cells.get(`${t.pos[0]},${t.pos[1]}`) !== 'U') {
            issue(u, { unit: uid, type: 'guide', target: t.id });
            guideIssued = true;
            continue;
          }
        }

        // 7) 看得见、够得着就打（开火会清掉残留路径，所以行进中也能打）
        const target = pickTarget(u, enemies, nav);
        if (target) {
          const ammo = pickAmmo(u, target);
          if (ammo) {
            issue(u, { unit: uid, type: 'fire', target: target.id, ammo });
            continue;
          }
        }

        // 9) 连部：跟着本连往前，但要落在后面一点——它得把单位兜在 8 格网里（R-3.5.1）
        if (isCompanyHq(u)) {
          const a = assign.get(uid);
          if (a && !marching && distance(u.pos, a.obj) > COMPANY_STANDOFF) {
            const path = approachPath(nav, u.pos, a.goal, COMPANY_STANDOFF, isFoot(u));
            if (path) issue(u, { unit: uid, type: 'move', path });
          }
          continue;
        }

        // 10) 炮兵：推进到间瞄射程内就停；其它支援单位原地待着
        if (isArtillery(u)) {
          if (artyGoal && !marching && distance(u.pos, artyGoal) > ARTY_STANDOFF) {
            const path = pathToward(nav, u.pos, artyGoal, ARTY_STANDOFF, 40, isFoot(u));
            if (path) issue(u, { unit: uid, type: 'move', path });
          } else if (u.posture === 'march') {
            issue(u, { unit: uid, type: 'posture', value: 'combat' });
          }
          continue;
        }
        if (isSupportRole(u)) {
          if (u.posture === 'march') issue(u, { unit: uid, type: 'posture', value: 'combat' });
          continue;
        }

        // 11) 推进到目标点区域；已进入判定区就架枪
        const a = assign.get(uid);
        if (!a || marching) continue;
        if (distance(u.pos, a.obj) <= 1) {
          const bearing = guessThreatBearing(u.pos, enemies);
          issue(u, { unit: uid, type: 'overwatch', sector: [norm(bearing - 60), norm(bearing + 60)] });
          continue;
        }
        const path = pathTo(nav, u.pos, a.goal, 40, isFoot(u));
        if (path && path.length > 1) {
          issue(u, { unit: uid, type: 'move', path });
        }
      }

      // 记账：下一回合靠「位置变没变」判断上一条路径还在不在走
      const byId = new Map(units.map((u) => [u.id, u]));
      for (const [uid, m] of marches) {
        const u = byId.get(uid);
        if (u) m.lastPos = [...u.pos];
        else marches.delete(uid);
      }

      planned += 1;
      const out = orders.map((o, i) => ({ id: `${side}-${view.turn}-${i}`, ...o }));
      lastOrderUnits.clear();
      for (const o of out) lastOrderUnits.set(o.id, o.unit);
      return { orders: out };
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
  return Boolean(u.supply)
    || /battalion_hq/.test(u.kind ?? '')
    || isArtillery(u)
    || Boolean(u.ew)
    || OPERATOR_RE.test(u.kind ?? '')
    || SAM_RE.test(u.kind ?? '');
}

function isBattalionHq(u) {
  return /battalion_hq/.test(u.kind ?? '');
}

function hasReadyArtillery(units) {
  return units.some((x) => isArtillery(x) && (x.ammo?.he ?? 0) >= 2);
}

function isCompanyHq(u) {
  return /company_hq/.test(u.kind ?? '');
}

function needsAmmo(u) {
  if (!u.ammo) return false;
  return Object.values(u.ammo).some((v) => v <= 2);
}

/**
 * 上一条移动命令还在不在走。
 *
 * 判据是观察而不是查引擎：位置比上回合变了、且还落在当初那条路径上、且没走到头 → 还在走。
 * 任一条不成立（没动 / 被推离路径 / 到头了）就当它已经作废，bot 可以重新下命令。
 */
function marchState(marches, u) {
  const m = marches.get(u.id);
  if (!m) return null;
  const moved = u.pos[0] !== m.lastPos[0] || u.pos[1] !== m.lastPos[1];
  const idx = m.path.findIndex((p) => p[0] === u.pos[0] && p[1] === u.pos[1]);
  if (!moved || idx < 0 || idx >= m.path.length - 1) {
    marches.delete(u.id);
    return null;
  }
  return m;
}

/**
 * 估一下这条命令要几回合才生效（R-3.5.2）。
 *
 * State 给了 `in_net` / `suppression` / `cohesion`，唯独混编系数 `K` 不下发——
 * 所以这是**下界**：真实延迟可能再多 1（K < 0.8）。宁可少估，不可多估：
 * 估低了只是照旧改主意，估高了会白白让单位停摆。
 */
function estimateDelay(u, units) {
  let d = 0;
  if (!u.in_net) d += 1;
  if ((u.suppression ?? 0) >= 0.5) d += 1;
  if (u.cohesion === 'shaken') d += 1;
  if (!units.some((x) => isBattalionHq(x))) d += 1;
  return Math.min(3, d);
}

/** 补给车该去跟谁：优先弹快打光的，其次离得近的；自己人和自己除外。 */
function pickWard(u, units) {
  let best = null;
  let bestScore = Infinity;
  for (const x of units) {
    if (x.id === u.id || x.supply) continue;
    if (x.cohesion === 'rout' || x.form === 'straggler') continue;
    const d = distance(u.pos, x.pos);
    if (d <= 1) continue;
    const score = d - (needsAmmo(x) ? 20 : 0);
    if (score < bestScore) {
      bestScore = score;
      best = x;
    }
  }
  return best;
}

/** 一组格子的重心，四舍五入到格——炮兵据此判断该往哪推进。 */
function centroidOf(positions) {
  if (positions.length === 0) return null;
  let c = 0;
  let r = 0;
  for (const p of positions) {
    c += p[0];
    r += p[1];
  }
  return [Math.round(c / positions.length), Math.round(r / positions.length)];
}

/** 挑一个能打的：优先反装甲打车辆，其次近的。看不见的（被树林/建筑挡）不算。 */
function pickTarget(u, enemies, nav, limit = ROUGH_RANGE[u.form ? 'inf' : 'vehicle']) {
  let best = null;
  let bestScore = Infinity;
  for (const e of enemies) {
    if (e.confidence === 'last_known') continue; // 过期位置只能压制，先不浪费弹药
    const d = distance(u.pos, e.pos);
    if (d > limit) continue;
    // R-1.2：树林、建筑群阻挡视线。不判这条会白白吃 NO_LOS 回执（R-9.2 回执有开销）
    if (!roughLos(nav, u.pos, e.pos)) continue;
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

/**
 * 挑一条能用的目标指示：友军不在落点 1 格内（免得吃友伤预警），L2 优先，同级按 id 定序。
 */
function pickIndication(intel, units) {
  const safe = intel.filter((it) => units.every((x) => distance(x.pos, it.approx_pos) > 1));
  if (safe.length === 0) return null;
  safe.sort((a, b) => (a.level === b.level ? cmp(a.id, b.id) : a.level === 'L2' ? -1 : 1));
  return safe[0];
}

/** 营部这回合的架次给谁：敌雷达还在就拔雷达（体系分 25），否则拿情报打空袭。 */
function pickHqStrike(air, radars, intel, units, side) {
  if (!air || air.used_this_turn) return null;
  if (!(air.fighters ?? []).some((f) => f.status === 'ready')) return null;
  const foeRadar = radars.find((r) => r.side !== side && r.status !== 'destroyed');
  if (foeRadar) return { type: 'strike_radar', radar_id: foeRadar.id };
  const ind = pickIndication(intel, units);
  return ind ? { type: 'air_strike', indication: { level: ind.level, intel_id: ind.id } } : null;
}

/**
 * 操作组能放哪个型号：State 不下发 `controls`，只能按库存里的型号轮着试，
 * 收到 `UAV_MODEL_MISMATCH` 回执就换下一个（回执在下一帧的 `rejections` 里）。
 */
function pickUavModel(stock, uid, cursor) {
  const models = Object.entries(stock)
    .filter(([, n]) => n > 0)
    .map(([m]) => m)
    .sort(cmp);
  if (models.length === 0) return null;
  return models[(cursor.get(uid) ?? 0) % models.length];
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

/**
 * 地形缓存：v2 首帧给 `rows` / `road_rows` 整行字符串，其后只给 `changed_rows`（R-9.1）。
 * 道路叠加层这里用不上，只吃地形层。整帧重发时距离场要一起作废。
 */
export function cacheTerrain(nav, view) {
  const t = view.terrain;
  if (!t) return;
  if (Array.isArray(t.rows)) {
    nav.cells.clear();
    nav.fields.clear();
    t.rows.forEach((line, r) => {
      for (let c = 0; c < line.length; c += 1) nav.cells.set(`${c},${r}`, line[c]);
    });
    return;
  }
  for (const [r, line] of Object.entries(t.changed_rows ?? {})) {
    const row = Number(r);
    for (let c = 0; c < line.length; c += 1) nav.cells.set(`${c},${row}`, line[c]);
  }
}

/**
 * 进这一格要花多少移动力。
 *
 * 必须和 `sim/map.js` 的 `MOVE_COST` 对齐，否则 bot 会算出引擎拒收的路径
 * （`U` 建筑群车辆 `Infinity`、`W` 水除非两栖 `Infinity`）。
 * 两栖信息不在 State 里，所以车辆一律避水——宁可绕路，不要吃 INVALID_PATH。
 * 烟幕（`S`）会把底下的静态地形盖掉，State 里看不出底下是水还是建筑群，一律当不可进。
 */
function stepCost(nav, pos, foot = false) {
  const t = nav.cells.get(`${pos[0]},${pos[1]}`);
  const row = t === undefined ? null : STEP_COST[t];
  if (!row) return Infinity;
  return foot ? row.foot : row.vehicle;
}

export function passable(nav, pos, foot = false) {
  return Number.isFinite(stepCost(nav, pos, foot));
}

/** 树林 / 建筑群挡视线（R-1.2）。只看中间格，起终点本身不算。 */
export function roughLos(nav, from, to) {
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
    const code = nav.cells.get(`${p[0]},${p[1]}`);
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

/** 最小堆，代价场的 Dijkstra 用。 */
class MinHeap {
  constructor() {
    this.items = [];
  }

  get size() {
    return this.items.length;
  }

  push(cost, pos) {
    const a = this.items;
    a.push([cost, pos]);
    let i = a.length - 1;
    while (i > 0) {
      const p = (i - 1) >> 1;
      if (a[p][0] <= a[i][0]) break;
      [a[p], a[i]] = [a[i], a[p]];
      i = p;
    }
  }

  pop() {
    const a = this.items;
    const top = a[0];
    const last = a.pop();
    if (a.length > 0) {
      a[0] = last;
      let i = 0;
      for (;;) {
        const l = i * 2 + 1;
        const r = l + 1;
        let m = i;
        if (l < a.length && a[l][0] < a[m][0]) m = l;
        if (r < a.length && a[r][0] < a[m][0]) m = r;
        if (m === i) break;
        [a[m], a[i]] = [a[i], a[m]];
        i = m;
      }
    }
    return top;
  }
}

/**
 * 以目标点为源做一次 Dijkstra，得到「走到目标还要花多少移动力」的代价场。
 *
 * 按步数搜（纯 BFS）会让步兵一头扎进树林——`F` 每格 2 点而 `O` 只要 1 点，
 * 3 点移动力的班在林子里每回合只能挪 1 格。按代价搜才会为了省移动力绕开林子。
 * 150×150 上逐单位搜会搜穿整张图（两万多格 × 22 个单位 × 60 回合），
 * 而目标点只有 7 个、地形又是静态的——所以按目标缓存一份，所有单位共用。
 */
function fieldFor(nav, goal, foot) {
  const key = `${goal[0]},${goal[1]}|${foot ? 'f' : 'v'}`;
  const hit = nav.fields.get(key);
  if (hit) return hit;

  // 补给车 / 炮兵的目标每回合都在动，字段会越攒越多；超量就整体作废重来。
  if (nav.fields.size >= 32) nav.fields.clear();

  const dist = new Map([[`${goal[0]},${goal[1]}`, 0]]);
  const heap = new MinHeap();
  heap.push(0, goal);
  while (heap.size > 0) {
    const [d, cur] = heap.pop();
    if (d > dist.get(`${cur[0]},${cur[1]}`)) continue; // 过期条目
    for (const nb of neighbors(cur)) {
      const step = stepCost(nav, nb, foot);
      if (!Number.isFinite(step)) continue;
      const nd = d + step;
      const k = `${nb[0]},${nb[1]}`;
      if (nd < (dist.get(k) ?? Infinity)) {
        dist.set(k, nd);
        heap.push(nd, nb);
      }
    }
  }
  nav.fields.set(key, dist);
  return dist;
}

/** 沿代价场下坡走出一条连续路径（bot 自己算，不依赖引擎的寻路）。 */
export function pathTo(nav, from, to, maxLen, foot = false) {
  const field = fieldFor(nav, to, foot);
  if (!field.has(`${from[0]},${from[1]}`)) {
    // 起点到不了目标（被水 / 建筑群围死）：退回一步朝目标的贪心走法
    const cands = neighbors(from)
      .filter((p) => passable(nav, p, foot))
      .sort((a, b) => distance(a, to) - distance(b, to) || a[0] - b[0] || a[1] - b[1]);
    return cands.length ? [from, cands[0]] : null;
  }

  const path = [from];
  let cur = from;
  while (path.length <= maxLen) {
    const d = field.get(`${cur[0]},${cur[1]}`);
    if (d === 0) break;
    const next = neighbors(cur)
      .filter((p) => {
        const v = field.get(`${p[0]},${p[1]}`);
        return v !== undefined && v < d;
      })
      // 先比代价、再按坐标定序，保证同种子可复现
      .sort((a, b) => field.get(`${a[0]},${a[1]}`) - field.get(`${b[0]},${b[1]}`) || a[0] - b[0] || a[1] - b[1])[0];
    if (!next) break;
    path.push(next);
    cur = next;
  }
  return path.length > 1 ? path : null;
}

/** 走到离目标 `standoff` 格就停——连部不该顶到最前面。 */
function approachPath(nav, from, to, standoff, foot = false) {
  const path = pathTo(nav, from, to, 40, foot);
  if (!path || path.length <= standoff + 2) return null;
  const trimmed = path.slice(0, path.length - standoff);
  return trimmed.length > 1 ? trimmed : null;
}

/**
 * 朝目标走，走到距离 ≤ `stopDist` 就收住。
 *
 * 和 approachPath 的区别：approachPath 是「按格数砍尾巴」，目标点本身就在路径上；
 * 这里的目标是**移动中的单位**或**重心**，路径未必经过它，所以按距离截断。
 */
function pathToward(nav, from, to, stopDist, maxLen = 40, foot = false) {
  const path = pathTo(nav, from, to, maxLen, foot);
  if (!path) return null;
  const out = [path[0]];
  for (let i = 1; i < path.length; i += 1) {
    out.push(path[i]);
    if (distance(path[i], to) <= stopDist) break;
  }
  return out.length > 1 ? out : null;
}

function adjacent(a, b) {
  return neighbors(a).some(([c, r]) => c === b[0] && r === b[1]);
}

/**
 * 落脚点：目标格本身能走就用它；走不进去（建筑群对车辆封闭，`MOVE_COST.U.vehicle = Infinity`）
 * 就取 6 邻格里第一个可走的。R-1.3 的判定区是本格 + 邻格，停在邻格同样算占领。
 * 整个区域都进不去就返回 null——宁可不派，也别让它一路贪心卡在半路。
 */
export function stagingPos(nav, objPos, foot) {
  if (passable(nav, objPos, foot)) return objPos;
  const ring = neighbors(objPos)
    .filter((p) => passable(nav, p, foot))
    .sort((a, b) => a[0] - b[0] || a[1] - b[1]); // 定序，保证同种子可复现
  return ring.length ? ring[0] : null;
}

function norm(deg) {
  return ((Math.round(deg) % 360) + 360) % 360;
}

function cmp(a, b) {
  return a < b ? -1 : a > b ? 1 : 0;
}
