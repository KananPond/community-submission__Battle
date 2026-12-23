/**
 * 回合引擎：把 RULES.md §3 的四相位真正跑起来。
 *
 * 设计边界：
 * - **不校验协议形状**：进来之前 orders 已经过 `validateOrders`，这里只管规则裁决。
 * - **不做 I/O**：不读文件、不开子进程。地图与单位由调用方准备好（见 scenario.js）。
 * - **确定性**：所有并列按 `unit_id` 升序；随机只走注入的 rng（R-3.6）。
 *
 * 一回合的推进顺序（R-3.0，硬边界）：
 *
 *   收命令 → C2 延迟入队 → 提升到本回合生效
 *   → ① 直射（回合初位置）
 *   → ② 移动（逐格；触发机会射击；移动相位末做对空裁决）
 *   → ③ 压制（同格混战 → 累积 → 凝聚力 → 解体 → 溃退 → 目标点）
 *   → ④ 间瞄（结算 T−1 下达的任务；末尾做反炮兵捕获）
 *   → 回合末：压制衰减、迷雾刷新、电磁探测情报、胜负判定、回合数 +1
 */

import { distance, key, neighbors } from '../protocol/hex.js';
import { validateOrders } from '../protocol/orders.js';
import { STACK_LIMIT } from '../protocol/version.js';
import { makeRng, seedFrom } from './rng.js';
import { bearing, hasLos, findPath, inMap, inSector } from './map.js';
import { computeMixed } from './orbat.js';
import { inEnemyInitialZone } from './scenarioSpec.js';
import {
  AIR,
  C2,
  COHESION,
  DAMAGE,
  DEPLOY,
  DETECTION,
  DEVIATION,
  EW,
  INDICATION,
  INDIRECT,
  MOVEMENT,
  RADAR,
  SCORING,
  SUPPRESSION,
  UAV,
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
} from './combat.js';
import {
  cbRadarMods,
  checkIndication,
  createIntel,
  ewDetectMods,
  pruneIntel,
  rollImpact,
} from './intel.js';
import {
  airCount,
  airSuperiority,
  effectiveAcm,
  guaranteeReached,
  loseFighter,
  makeAirSide,
  needsAirControl,
  readyFighter,
  resolveAirControl,
  resolveAirDefense,
  resolveRadarDestroy,
  sendFighter,
  tickAir,
} from './airwar.js';
import { buildView } from './view.js';

/** R-2.6 之外的自由命令：不占主行动，各有独立次数限制。 */
const FREE_ACTIONS = new Set(['ew_toggle', 'air_strike', 'strike_radar', 'posture', 'abort']);

/** R-3.5.4：间瞄与空袭任务不吃 C2 延迟，只吃 T+1 弹道延迟。 */
const NO_C2_DELAY = new Set(['indirect_fire', 'air_strike', 'strike_radar']);

/**
 * @param {object} p
 * @param {object} p.map loadMap() 的产物
 * @param {object[]} p.blue 蓝方单位（见 scenario.js 的 buildSide）
 * @param {object[]} p.red 红方单位
 * @param {number|string} [p.seed]
 * @param {object} [p.config] 想定 config：`air_control` / `air` / `radars` / `uavStock` / `uavCatalog` / `mixed` / `catalog`
 */
export function createEngine({ map, blue, red, seed = 1, config = {} }) {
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
    objectives: map.objectives.map((o) => ({
      id: o.id,
      pos: o.pos,
      kind: o.kind,
      owner: o.initialOwner === 'blue' || o.initialOwner === 'red' ? o.initialOwner : 'neutral',
    })),
    /** 排队中的间瞄 / 空袭 / 拔雷达任务 */
    missions: [],
    /** 烟幕：hexKey → 剩余回合 */
    smoke: new Map(),
    /** 每方对敌方的观察结果：side → Map<enemyId, 观察记录> */
    sight: { blue: new Map(), red: new Map() },
    /** 本回合被直射暴露的单位：side → Set<unitId>（暴露给该 side） */
    revealed: { blue: new Set(), red: new Set() },
    events: [],

    config: { air_control: 'contested', ...config },

    /** R-1.4.7：本方持有的全部目标指示 */
    intel: { blue: [], red: [] },
    intelSeq: 0,

    /** R-4.5 / R-4.9：双方战机池 */
    air: {
      blue: makeAirSide({ side: 'blue', ...(config.air?.blue ?? {}) }),
      red: makeAirSide({ side: 'red', ...(config.air?.red ?? {}) }),
    },
    /** R-4.8：反炮兵雷达（场外资产，点位不下发） */
    radars: (config.radars ?? defaultRadars()).map((r) => ({
      id: r.id,
      side: r.side,
      name: r.name ?? r.id,
      mobile: Boolean(r.mobile),
      camouflaged: Boolean(r.camouflaged),
      status: 'intact',
      sorties: 0,
    })),
    /** R-2.9：无人机库存（型号 id → 剩余架数）。放飞不扣库存，只有损失才扣。 */
    uavStock: {
      blue: { ...(config.uavStock?.blue ?? {}) },
      red: { ...(config.uavStock?.red ?? {}) },
    },
    /** 放飞时要把型号还原成 catalog 条目，否则算不出域 / 传感器 / 机动 */
    uavCatalog: { ...(config.uavCatalog ?? {}) },
    catalog: config.catalog ?? null,
    /** R-6.3 每方混编信息：initialize 时由 applyMixedMultiplier 填入 {F,R,M,K} */
    mixed: { blue: null, red: null },

    /** 本回合累积的回执；回合末搬到 frameRejections，下一帧 State 下发 */
    rejections: { blue: [], red: [] },
    frameRejections: { blue: [], red: [] },
    /** 待生效的自由命令 */
    freeQueue: [],

    finished: false,
    winner: null,
    /** 触发结束的原因码（V1–V5 / C1–C3 / 'score'） */
    verdict: null,
    defeatedEq: { blue: 0, red: 0 },

    stats: {
      initial: { blue: null, red: null },
      losses: {
        blue: { infantry: 0, armor: 0, fighter: 0, battery: 0 },
        red: { infantry: 0, armor: 0, fighter: 0, battery: 0 },
      },
      /** 制空检定里打掉的敌机数（R-7.4 体系分「击落 1 架敌方战机」） */
      enemyFightersShotDown: { blue: 0, red: 0 },
      /** 持续监视连续计数 / 已得分次数 */
      surveillance: { blue: 0, red: 0 },
      surveillanceAwards: { blue: 0, red: 0 },
      /** L2 标定后成功打击次数 */
      designatedStrikes: { blue: 0, red: 0 },
      /** V4：连续控制全部 core 目标点的回合数 */
      coreHold: { blue: 0, red: 0 },
    },

    _suppBuffer: new Map(),
  };

  engine.stats.initial.blue = countInitial(engine, 'blue');
  engine.stats.initial.red = countInitial(engine, 'red');

  // 初始观察：开局先刷一次，避免第一帧全瞎
  refreshSight(engine);
  applyMixedMultiplier(engine);
  return engine;
}

/** 默认雷达点位（Q14 口径：每方 1 座）。 */
function defaultRadars() {
  return [
    { id: 'CBR-1', side: 'blue' },
    { id: 'CBR-2', side: 'red' },
  ];
}

/** 补齐运行时字段，别让算子到处判 undefined。 */
function hydrate(src) {
  const role = src.cat?.role ?? null;
  const isEw = role === 'ew_jammer' || role === 'ew_detector';
  const u = {
    id: src.id,
    side: src.side,
    kind: src.kind,
    cat: src.cat,
    weapons: src.weapons ?? [],
    co: src.co ?? null,
    pos: [src.pos[0], src.pos[1]],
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

    // —— M3 ——
    /** 电战开关状态（仅干扰组 / 探测组有）。状态跨回合保持（R-2.9）。 */
    ew: src.ew ? { role: src.ew.role, on: Boolean(src.ew.on) } : isEw ? { role, on: false } : undefined,
    ewToggledThisTurn: false,
    ewQueuedThisTurn: false,
    ewOnSinceTurn: 0,
    /** 上一次「发射 / 开机」的回合，表 1 的弱信号判定要用 */
    lastEmitTurn: 0,
    /** 同一炮组上一次射击的瞄准点，表 2 的「已校射」判定要用 */
    lastAimKey: null,
    /** 无人机专有 */
    isUav: Boolean(src.isUav),
    endurance_left: src.endurance_left,
    operator: src.operator ?? null,
    /** 操作组专有 */
    controls: src.controls ?? src.cat?.controls ?? null,
    launchedThisTurn: false,
    launchQueuedThisTurn: false,
    refit: src.refit ?? 0,
    launchCount: 0,
    /** 本回合是否被防空裁决过（每架无人机每回合最多 1 次） */
    jammed: false,
    jamSeenTurn: -1,
    /** 本回合开始前的 jamSeenTurn，供移动相位的被迫外移判定使用（R-2.9） */
    jamPrevTurn: -1,
    /** 本回合是否担任对空值班 */
    adActive: false,
  };
  return u;
}

/** 开局快照：胜负判定与 C1/C2 的「初始值」都拿它当分母。 */
function countInitial(engine, side) {
  const mine = engine.units.filter((u) => u.side === side);
  return {
    fighters: engine.air[side].fighters.length,
    radars: engine.radars.filter((r) => r.side === side).length,
    jammers: mine.filter((u) => u.ew?.role === 'ew_jammer').length,
    detectors: mine.filter((u) => u.ew?.role === 'ew_detector').length,
    operators: mine.filter((u) => isOperator(u)).length,
    hq: mine.filter((u) => isBattalionHq(u)).length,
    artillery: mine.filter((u) => hasIndirectCapability(u)).length,
    combat: mine.filter((u) => isCombatUnit(u)).length,
    uavStock: Object.values(engine.uavStock[side]).reduce((a, b) => a + b, 0),
  };
}

// ---------------------------------------------------------------------------
// 视图
// ---------------------------------------------------------------------------

/** 生成某一方在 planning 阶段看到的 State（迷雾按 R-1.4 裁）。 */
export function viewFor(engine, side) {
  return buildView(engine, side);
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
  // 命令校验只要单位表与可见敌人；地形让 view.js 自己按「首帧全量 / 其后变化行」管
  const view = buildView(engine, side, { skipTerrain: true });
  const res = validateOrders(payload, { state: view, grid: engine.map.grid });
  if (!res.ok) {
    // 结构错误整帧退回：宁可这一回合不下命令，也不猜 bot 想干什么
    return { accepted: 0, rejected: [], errors: res.errors };
  }

  let accepted = 0;
  const rejected = [];
  const refuse = (orderId, reason) => {
    rejected.push({ order_id: orderId, reason });
    engine.rejections[side].push({ order_id: orderId, reason });
  };

  for (const o of payload.orders) {
    const orderId = o.id ?? `${side}-${o.unit}-${engine.turn}`;
    const u = engine.byId.get(o.unit);
    if (!u || u.side !== side || u.destroyed) {
      refuse(orderId, 'UNIT_DESTROYED');
      continue;
    }
    if (u.cohesion === 'rout' || u.form === 'straggler') {
      refuse(orderId, 'C2_DELAYED');
      continue;
    }

    // 命令入口的规则裁决：资源类命令（架次 / 冷却 / 库存 / 情报）在这里就判，
    // 免得 bot 等到相位才知道自己白下了一条命令
    const pre = precheck(engine, side, u, o);
    if (pre.reason === null) continue; // 该命令对这个单位不适用，无对应回执码，静默丢弃
    if (!pre.ok) {
      refuse(orderId, pre.reason);
      continue;
    }

    const delay = orderDelay(engine, u, o);
    const order = { ...o, id: orderId, _delay: delay };
    reserve(engine, side, u, o);

    if (FREE_ACTIONS.has(o.type)) {
      // R-3.5.3 去重：与待生效命令完全相同 → 丢弃，不刷新 ready_turn
      const dup = engine.freeQueue.some(
        (e) => e.unitId === u.id && e.ready_turn >= engine.turn && sameOrder(e.order, order),
      );
      if (dup) continue;
      engine.freeQueue.push({ unitId: u.id, order, order_id: orderId, ready_turn: engine.turn + delay, delay });
      accepted += 1;
      continue;
    }

    // R-3.5.3 去重：与待生效命令完全相同 → 丢弃，不刷新 ready_turn
    if (u.pending && sameOrder(u.pending.order, order)) continue;

    u.pending = { order, order_id: orderId, ready_turn: engine.turn + delay, delay };
    accepted += 1;
  }

  return { accepted, rejected, errors: [] };
}

/**
 * 命令被接受时立刻占位。
 *
 * 架次 / 电战切换 / 放飞都是「每回合一次」的资源：bot 可能在同一帧里下两条，
 * 只在相位里判就会让第二条白等到结算才被拒。入口先占位，回执当场给出。
 */
function reserve(engine, side, u, o) {
  switch (o.type) {
    case 'air_strike':
    case 'strike_radar':
      engine.air[side].reservedThisTurn = true;
      break;
    case 'ew_toggle':
      u.ewQueuedThisTurn = true;
      break;
    case 'launch_uav':
      u.launchQueuedThisTurn = true;
      break;
    default:
  }
}

/** 本回合的架次是否已被占用（已出击，或已被同一帧里的另一条命令预定）。 */
function sortieTaken(air) {
  return air.usedThisTurn || air.reservedThisTurn;
}

/**
 * 命令入口的规则裁决（R-9.4）。
 * @returns {{ok:true}|{ok:false, reason:string|null}}
 */
function precheck(engine, side, u, o) {
  switch (o.type) {
    case 'air_strike': {
      if (!isBattalionHq(u)) return { ok: false, reason: 'NOT_HQ' };
      if (sortieTaken(engine.air[side])) return { ok: false, reason: 'NO_SORTIE' };
      if (!readyFighter(engine.air[side])) return { ok: false, reason: 'AIR_COOLDOWN' };
      return checkIndication(engine, side, o, engine.turn);
    }
    case 'strike_radar': {
      if (!isBattalionHq(u)) return { ok: false, reason: 'NOT_HQ' };
      if (sortieTaken(engine.air[side])) return { ok: false, reason: 'NO_SORTIE' };
      if (!readyFighter(engine.air[side])) return { ok: false, reason: 'AIR_COOLDOWN' };
      const radar = engine.radars.find((r) => r.id === o.radar_id);
      // R-4.8 只清除敌方雷达：己方雷达不允许被本方点名（否则会白送对手体系分）
      if (!radar || radar.side === side || radar.status === 'destroyed') {
        return { ok: false, reason: 'RADAR_GONE' };
      }
      return { ok: true };
    }
    case 'ew_toggle': {
      // R-9.4 没有「这个单位不是电战单位」的回执码：不适用就静默丢弃，不编造原因
      if (!u.ew) return { ok: false, reason: null };
      if (u.ewToggledThisTurn || u.ewQueuedThisTurn) return { ok: false, reason: 'EW_BUSY' };
      return { ok: true };
    }
    case 'launch_uav': {
      if (!controlsModel(u, o.model)) return { ok: false, reason: 'UAV_MODEL_MISMATCH' };
      if ((engine.uavStock[side][o.model] ?? 0) <= 0) return { ok: false, reason: 'UAV_STOCK_EMPTY' };
      if ((u.refit ?? 0) > 0 || u.launchedThisTurn || u.launchQueuedThisTurn || hasAirborneUav(engine, u)) {
        return { ok: false, reason: 'UAV_BUSY' };
      }
      return { ok: true };
    }
    case 'air_defense': {
      if (!(u.weapons ?? []).some((w) => w.kind === 'sam' && (w.count ?? 1) > 0)) {
        return { ok: false, reason: 'NO_AD_WEAPON' };
      }
      return { ok: true };
    }
    case 'indirect_fire': {
      // 烟幕是禁盲打的唯一例外（R-1.4.7）
      if (o.ammo !== 'smoke') return checkIndication(engine, side, o, engine.turn);
      return { ok: true };
    }
    default:
      return { ok: true };
  }
}

/** C2 延迟（R-3.5.2）。 */
export function orderDelay(engine, unit, order) {
  // R-3.5.4：间瞄与空袭任务不吃 C2 延迟
  if (NO_C2_DELAY.has(order.type)) return 0;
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
  return !engine.units.some((u) => !u.destroyed && u.side === side && isBattalionHq(u));
}

function sameOrder(a, b) {
  const norm = (o) =>
    JSON.stringify([
      o.type,
      o.target ?? null,
      o.path ?? null,
      o.sector ?? null,
      o.targets ?? null,
      o.value ?? null,
      o.indication ?? null,
      o.radar_id ?? null,
      o.model ?? null,
      o.on ?? null,
      o.ammo ?? null,
      o.order_id ?? null,
    ]);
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

  pruneIntel(engine, engine.turn);
  tickOperators(engine);
  tickUavs(engine);

  promotePending(engine);
  promoteFree(engine);
  updateNet(engine);
  tickUavJamming(engine);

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

/** 待生效主行动 → 本回合生效（R-3.5.3）。 */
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
          reject(engine, u, order, 'INVALID_PATH');
          break;
        }
        u.active = order;
        u.moveQueue = path.slice(1);
        break;
      }
      case 'indirect_fire':
        queueIndirect(engine, u, order);
        break;
      case 'guide':
        applyGuide(engine, u, order);
        break;
      case 'launch_uav':
        applyLaunchUav(engine, u, order);
        break;
      case 'air_defense':
        u.active = order;
        u.adActive = true;
        break;
      case 'conceal':
        u.concealed = canConceal(engine, u);
        // 隐蔽失败的原因不是「路径」——早先复用了 INVALID_PATH，回执会误导 bot
        if (!u.concealed) reject(engine, u, order, 'CONCEAL_FAILED');
        u.active = order;
        break;
      case 'overwatch':
        u.overwatch = { sector: order.sector };
        u.active = order;
        break;
      case 'supply':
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

/** 待生效自由命令 → 本回合生效。排序按 (unit_id, order_id) 升序，保证确定性。 */
function promoteFree(engine) {
  const due = engine.freeQueue.filter((e) => e.ready_turn <= engine.turn);
  engine.freeQueue = engine.freeQueue.filter((e) => e.ready_turn > engine.turn);
  due.sort((a, b) => cmpId(a.unitId, b.unitId) || cmpId(a.order_id, b.order_id));

  for (const e of due) {
    const u = engine.byId.get(e.unitId);
    if (!u || u.destroyed) continue;
    switch (e.order.type) {
      case 'ew_toggle':
        applyEwToggle(engine, u, e.order);
        break;
      case 'air_strike':
        queueAirMission(engine, u, e.order);
        break;
      case 'strike_radar':
        queueRadarMission(engine, u, e.order);
        break;
      case 'posture':
        u.posture = e.order.value;
        break;
      case 'abort':
        applyAbort(engine, u, e.order);
        break;
      default:
        break;
    }
  }
}

/** 连部覆盖 → in_net（R-3.5.1）。未编入机动连的单位挂营部。 */
function updateNet(engine) {
  for (const u of sortedUnits(engine)) {
    if (u.destroyed) continue;
    if (isBattalionHq(u)) {
      u.in_net = true;
      continue;
    }
    const anchor = u.co
      ? engine.units.find((h) => !h.destroyed && h.side === u.side && h.co === u.co && isCompanyHq(h))
      : engine.units.find((h) => !h.destroyed && h.side === u.side && isBattalionHq(h));
    u.in_net = Boolean(anchor) && distance(u.pos, anchor.pos) <= C2.companyRadius;
  }
}

// ---------------------------------------------------------------------------
// 电战 / 无人机（R-2.9）
// ---------------------------------------------------------------------------

function applyEwToggle(engine, u, order) {
  if (!u.ew) return;
  if (u.ewToggledThisTurn) {
    reject(engine, u, order, 'EW_BUSY');
    return;
  }
  u.ew.on = Boolean(order.on);
  u.ewToggledThisTurn = true;
  if (u.ew.on) u.ewOnSinceTurn = engine.turn;
  pushEvent(engine, { type: 'ew_toggle', unit: u.id, role: u.ew.role, on: u.ew.on });
}

/** 某一方视角下，敌方开机干扰组（禁飞区中心）。 */
export function enemyJammers(engine, side) {
  return engine.units.filter(
    (u) => !u.destroyed && u.side !== side && u.ew?.role === 'ew_jammer' && u.ew.on,
  );
}

/** 该格是否落在敌方的禁飞区内（半径 2 格 = 19 格）。 */
export function inEnemyZone(engine, side, pos) {
  return enemyJammers(engine, side).some((j) => distance(j.pos, pos) <= EW.jamRadius);
}

function isOperator(u) {
  return u.cat?.role === 'uav_operator' || u.controls != null;
}

function controlsModel(u, model) {
  const c = u.controls;
  if (c == null) return false;
  return Array.isArray(c) ? c.includes(model) : c === model;
}

function hasAirborneUav(engine, operator) {
  return engine.units.some((x) => x.isUav && !x.destroyed && x.operator === operator.id);
}

/** 小型机判定：catalog 的 role / special（RULES 未逐型号给定，按角色与特性区分）。 */
export function uavSize(cat) {
  if (UAV.smallRoles.includes(cat?.role)) return 'small';
  if ((cat?.special ?? []).some((s) => UAV.smallSpecials.includes(s))) return 'small';
  return 'medium';
}

function fallbackUavCat(model) {
  return {
    id: model,
    model,
    class: 'recon',
    sensor: 'air',
    role: 'uav',
    country: null,
    armor_mm: null,
    mobility: { speed_kmh: 200, amphibious: false },
    special: [],
  };
}

function applyLaunchUav(engine, u, order) {
  const model = order.model;
  if (!controlsModel(u, model)) return reject(engine, u, order, 'UAV_MODEL_MISMATCH');
  if ((engine.uavStock[u.side][model] ?? 0) <= 0) return reject(engine, u, order, 'UAV_STOCK_EMPTY');
  if ((u.refit ?? 0) > 0 || u.launchedThisTurn || hasAirborneUav(engine, u)) {
    return reject(engine, u, order, 'UAV_BUSY');
  }

  const cat = engine.uavCatalog[model] ?? engine.catalog?.get?.(model) ?? fallbackUavCat(model);
  const size = uavSize(cat);
  u.launchCount += 1;
  const uav = hydrate({
    id: `${u.id}-u${u.launchCount}`,
    side: u.side,
    kind: model,
    cat,
    pos: [...u.pos],
    weapons: [],
    ammo: {},
    isUav: true,
    operator: u.id,
    endurance_left: UAV.endurance[size],
  });
  uav.facing = u.facing;
  engine.units.push(uav);
  engine.units.sort((x, y) => cmpId(x.id, y.id));
  engine.byId.set(uav.id, uav);

  u.launchedThisTurn = true;
  u.active = order;
  pushEvent(engine, {
    type: 'uav_launch',
    unit: u.id,
    uav: uav.id,
    model,
    size,
    endurance: uav.endurance_left,
  });
}

/** 回合开始：操作组整备递减。 */
function tickOperators(engine) {
  for (const u of sortedUnits(engine)) {
    if ((u.refit ?? 0) > 0) u.refit -= 1;
  }
}

/** 回合开始：在空无人机滞空 −1，归零自动返航（库存保留，操作组进入 1 回合整备）。 */
function tickUavs(engine) {
  for (const u of sortedUnits(engine)) {
    if (!u.isUav || u.destroyed) continue;
    u.endurance_left -= 1;
    if (u.endurance_left > 0) continue;
    const op = engine.byId.get(u.operator);
    u.destroyed = true;
    if (op && !op.destroyed) op.refit = UAV.refitTurns;
    pushEvent(engine, { type: 'uav_return', unit: u.id, operator: u.operator });
  }
}

/** 回合开始：已在敌方禁飞区内的无人机本回合失效（不提供观察）。 */
// jamPrevTurn 必须保留「本回合开始前」的值：移动相位的被迫外移要据此判断上回合是否被干扰。
function tickUavJamming(engine) {
  for (const u of sortedUnits(engine)) {
    if (!u.isUav || u.destroyed) continue;
    u.jamPrevTurn = u.jamSeenTurn;
    u.jammed = inEnemyZone(engine, u.side, u.pos);
    if (u.jammed) u.jamSeenTurn = engine.turn;
  }
}

/** 无人机被击落 / 失控坠毁：库存 −1，敌方获得操作组所在格的 L2。 */
function loseUav(engine, u, cause) {
  if (u.destroyed) return;
  u.destroyed = true;
  const stock = engine.uavStock[u.side];
  stock[u.kind] = Math.max(0, (stock[u.kind] ?? 0) - 1);

  const op = engine.byId.get(u.operator);
  if (op && !op.destroyed) {
    createIntel(engine, other(u.side), {
      level: 'L2',
      source: 'uav_loss',
      targetId: op.id,
      truePos: op.pos,
    });
  }
  pushEvent(engine, { type: 'uav_lost', unit: u.id, operator: u.operator, cause });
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
      reject(engine, u, order, 'UNIT_DESTROYED');
      continue;
    }
    // R-4.4：同格不适用直射，交给压制相位的混战
    if (target.pos[0] === u.pos[0] && target.pos[1] === u.pos[1]) continue;

    const vis = visibilityOf(engine, u.side, target.id);
    if (!vis) {
      reject(engine, u, order, 'NO_LOS');
      continue;
    }

    // last_known 只能对着**过期位置**做压制射击（R-1.4.5），不能读真实坐标
    const rec = engine.sight[u.side].get(target.id);
    const aimPos = vis === 'last_known' ? rec.pos : target.pos;
    if (!hasLos(engine.map, u.pos, aimPos)) {
      reject(engine, u, order, 'NO_LOS');
      continue;
    }

    const ammo = order.ammo ?? 'he'; // R-4.6：未指定默认 HE
    const weapon = selectWeapon(u, ammo);
    if (!weapon) {
      reject(engine, u, order, 'INSUFFICIENT_AMMO');
      continue;
    }
    if ((u.ammo[ammo] ?? 0) <= 0) {
      reject(engine, u, order, 'INSUFFICIENT_AMMO');
      continue;
    }
    const rangeHex = distance(u.pos, aimPos);
    if (rangeHex > weapon.range_m / 100) {
      reject(engine, u, order, 'OUT_OF_RANGE');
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
// 相位 2：移动 + 机会射击 + 对空
// ---------------------------------------------------------------------------

function phaseMovement(engine) {
  for (const u of sortedUnits(engine)) {
    if (u.destroyed) continue;
    u.mp = allowance(u);
  }

  // R-2.9：上回合被干扰的无人机，本回合移动相位被迫向外挪 1 格
  // 用 jamPrevTurn 而不是 jamSeenTurn：后者在 tickUavJamming 里已被刷新成本回合值。
  for (const u of sortedUnits(engine)) {
    if (!u.isUav || u.destroyed) continue;
    if (u.jamPrevTurn !== engine.turn - 1) continue;
    if (!inEnemyZone(engine, u.side, u.pos)) continue;
    const out = outwardStep(engine, u);
    if (!out) continue;
    const prev = u.pos;
    u.pos = out;
    u.movedThisTurn = true;
    u.facing = Math.round(bearing(prev, out));
    pushEvent(engine, { type: 'uav_forced_out', unit: u.id, pos: [...out] });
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
        reject(engine, u, u.active, 'INVALID_PATH');
        u.moveQueue = [];
        continue;
      }
      // 行军态的机动加成已经在 allowance() 里乘到 mp 上了，这里不能再除一次
      const eff = cost;
      if (eff > u.mp + 1e-9) {
        u.moveQueue = []; // 本回合走不到了，下回合重新下命令
        continue;
      }
      // R-2.9 硬边界：无人机在敌方禁飞区边缘终止，不能穿越
      if (u.isUav && inEnemyZone(engine, u.side, next)) {
        reject(engine, u, u.active, 'UAV_JAMMED');
        u.moveQueue = [];
        continue;
      }
      if (!u.isUav && stackCount(engine, next, u.side) >= STACK_LIMIT) {
        reject(engine, u, u.active, 'STACK_FULL');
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

  // R-4.5：对空裁决在移动相位结束时做
  phaseAirDefense(engine);
}

/** 无人机往外挪一格：选离最近敌方干扰组最远、且不在任何禁飞区内的邻格。 */
function outwardStep(engine, u) {
  const jammers = enemyJammers(engine, u.side);
  const cands = neighbors(u.pos)
    .filter((p) => inMap(engine.map, p) && !inEnemyZone(engine, u.side, p))
    .map((p) => {
      const nearest = jammers.reduce((m, j) => Math.min(m, distance(j.pos, p)), Infinity);
      return { p, d: nearest };
    })
    .sort((a, b) => b.d - a.d || a.p[0] - b.p[0] || a.p[1] - b.p[1]);
  return cands.length > 0 ? cands[0].p : null;
}

function allowance(u) {
  const dom = domainOf(u);
  if (dom === 'air') return UAV.mp[uavSize(u.cat)];
  let mp = dom === 'inf'
    ? MOVEMENT.footMp
    : clamp(Math.round((u.cat?.mobility?.speed_kmh ?? 60) / MOVEMENT.vehicleMp.divisor), MOVEMENT.vehicleMp.min, MOVEMENT.vehicleMp.max);
  if (u.posture === 'march') mp *= MOVEMENT.marchBonus;
  if (u.damaged) mp *= MOVEMENT.damagedPenalty;
  mp *= 1 - MOVEMENT.suppressionPenalty * clamp01(u.suppression ?? 0);
  return mp;
}

function stepCost(engine, u, pos) {
  // 空中单位不受地面地形限制（R-2.9）
  if (domainOf(u) === 'air') return 1;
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

/**
 * 对空裁决（R-4.5）。
 * 防空单位不暴露自身位置——击落事件里不带 shooter 坐标，State 也不因此把它标成 revealed。
 */
function phaseAirDefense(engine) {
  const shooters = sortedUnits(engine).filter((u) => !u.destroyed && u.adActive);
  if (shooters.length === 0) return;
  const uavs = sortedUnits(engine).filter((u) => u.isUav && !u.destroyed);
  if (uavs.length === 0) return;

  const adjudicated = new Set();
  const rolls = resolveAirDefense(engine, shooters, uavs, adjudicated);
  for (const r of rolls) {
    const uav = engine.byId.get(r.uav);
    // 友军裁决不占名额，同一架无人机可能被友军与敌方各裁决一次；
    // 若前一发已把它打下来，后一发不该再记一条命中事件。
    if (!uav || uav.destroyed) continue;
    pushEvent(engine, { type: 'air_defense', shooter: r.shooter, uav: r.uav, range: r.range, hit: r.hit });
    if (!r.hit) continue;
    loseUav(engine, uav, 'shot_down');
  }
}

// ---------------------------------------------------------------------------
// 相位 3：压制
// ---------------------------------------------------------------------------

function phaseSuppression(engine) {
  // 第 1 步：同格混战（R-4.4）。空中单位不进混战
  const hexes = new Map();
  for (const u of sortedUnits(engine)) {
    if (u.destroyed || domainOf(u) === 'air') continue;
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

  // 第 3 步：凝聚力（空中单位没有凝聚力）
  for (const u of sortedUnits(engine)) {
    if (u.destroyed || domainOf(u) === 'air') continue;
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
    if (u.destroyed || u.cohesion !== 'rout' || domainOf(u) === 'air') continue;
    const back = retreatStep(engine, u);
    if (back) u.pos = back;
  }

  // 目标点控制（R-1.3：压制相位之后结算）
  updateObjectives(engine);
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
    launchedThisTurn: false,
    adActive: false,
  };

  engine.units.push(twin);
  engine.units.sort((x, y) => cmpId(x.id, y.id));
  engine.byId.set(twin.id, twin);

  pushEvent(engine, { type: 'split', unit: u.id, into: [u.id, twin.id], strength: 2 });

  // R-2.8：解体导致超限 → 把多出来的推到相邻空格
  resolveStackOverflow(engine, u.pos, u.side);
}

function resolveStackOverflow(engine, pos, side) {
  const here = engine.units.filter(
    (x) => !x.destroyed && !x.isUav && x.side === side && x.pos[0] === pos[0] && x.pos[1] === pos[1],
  );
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
// 目标指示：步兵目视标定（R-1.4.7）
// ---------------------------------------------------------------------------

/** L2 生成条件（R-1.4.7 的四条）。返回 true 表示可以标定。 */
export function canDesignate(engine, side, observer, target) {
  if (!observer.form) return false; // 标定者必须是徒步步兵（班 / 小组）
  const d = distance(observer.pos, target.pos);
  if (!hasLos(engine.map, observer.pos, target.pos)) return false;
  const r = detectRange(engine, observer, target);
  if (r <= 0 || d > r) return false;
  const vis = engine.sight[side].get(target.id);
  if (!vis || vis.confidence === 'last_known') return false;
  const code = engine.map.code(target.pos);
  if (INDICATION.l2BlindTerrain.includes(code) && d > INDICATION.l2BlindExemptRange) return false;
  return true;
}

function applyGuide(engine, u, order) {
  const target = engine.byId.get(order.target);
  if (!target || target.destroyed || target.side === u.side) {
    reject(engine, u, order, 'UNIT_DESTROYED');
    return;
  }
  if (!canDesignate(engine, u.side, u, target)) {
    reject(engine, u, order, 'L2_BLOCKED');
    return;
  }
  u.active = order;
  createIntel(engine, u.side, {
    level: 'L2',
    source: 'inf_designate',
    targetId: target.id,
    truePos: target.pos,
  });
}

// ---------------------------------------------------------------------------
// 相位 4：间瞄 / 空袭 / 拔雷达（结算 T−1 下达的任务）
// ---------------------------------------------------------------------------

function queueIndirect(engine, u, order) {
  if (!hasIndirectCapability(u)) {
    reject(engine, u, order, 'OUT_OF_RANGE');
    return;
  }

  const isSmoke = order.ammo === 'smoke';
  let intel = null;
  if (isSmoke) {
    // 烟幕是禁盲打的唯一例外，但 v2 协议把 target_pos 整个移除了——瞄准点仍然只能取情报的 approx_pos。
    const ind = order.indication;
    intel = ind ? engine.intel[u.side].find((x) => x.id === ind.intel_id) ?? null : null;
    if (!intel) {
      reject(engine, u, order, 'NO_INDICATION');
      return;
    }
  } else {
    const chk = checkIndication(engine, u.side, order, engine.turn);
    if (!chk.ok) {
      reject(engine, u, order, chk.reason);
      return;
    }
    intel = chk.intel;
  }

  const aim = [intel.approx_pos[0], intel.approx_pos[1]];
  const weapon = (u.weapons ?? [])
    .filter((w) => ['howitzer', 'mortar', 'rocket'].includes(w.kind))
    .sort((a, b) => b.range_m - a.range_m)[0];
  if (!weapon) {
    reject(engine, u, order, 'OUT_OF_RANGE');
    return;
  }

  const ammoType = isSmoke ? 'smoke' : 'he';
  const rounds = Math.min(order.rounds ?? 1, u.ammo[ammoType] ?? 0);
  if (rounds <= 0) {
    reject(engine, u, order, 'INSUFFICIENT_AMMO');
    return;
  }
  const rangeHex = distance(u.pos, aim);
  if (rangeHex > weapon.range_m / 100) {
    reject(engine, u, order, 'OUT_OF_RANGE');
    return;
  }

  // 友伤预警（R-5.2）：默认 accept_fratricide=false → 半径内有友军就拒绝
  if (!isSmoke) {
    const friendlies = engine.units.filter(
      (x) => !x.destroyed && x.side === u.side && distance(x.pos, aim) <= INDIRECT.ffWarningRadius,
    );
    if (friendlies.length > 0 && !order.accept_fratricide) {
      reject(engine, u, order, 'FF-BLOCKED');
      return;
    }
  }

  // R-4.6：全部校验通过后才出库扣除并占用主行动；被拒绝的命令不消耗 move-or-fire
  u.ammo[ammoType] -= rounds;
  u.firedThisTurn = true;

  const repeat = u.lastAimKey === key(aim);
  u.lastAimKey = key(aim);

  engine.missions.push({
    id: `${u.id}-m${engine.turn}`,
    order_id: order.id,
    side: u.side,
    shooter: u.id,
    /** 反炮兵捕获要报「开火时所在格」，所以这里存一份 */
    shooterPos: [u.pos[0], u.pos[1]],
    weapon,
    rounds,
    aim,
    level: intel.level,
    intelId: intel.id,
    targetId: intel.target_id,
    arriveTurn: engine.turn + 1, // R-3.4：T 下达、T+1 落点
    kind: isSmoke ? 'smoke' : 'indirect',
    repeat,
    acceptFratricide: Boolean(order.accept_fratricide),
    abortIfWarning: order.abort_if_warning !== false,
  });
  pushEvent(engine, {
    type: 'mission-queued',
    unit: u.id,
    aim: [...aim],
    rounds,
    arrive: engine.turn + 1,
    kind: isSmoke ? 'smoke' : 'indirect',
    level: intel.level,
  });
}

function queueAirMission(engine, u, order) {
  if (!isBattalionHq(u)) return reject(engine, u, order, 'NOT_HQ');
  const air = engine.air[u.side];
  if (air.usedThisTurn) return reject(engine, u, order, 'NO_SORTIE');
  const fighter = readyFighter(air);
  if (!fighter) return reject(engine, u, order, 'AIR_COOLDOWN');
  const chk = checkIndication(engine, u.side, order, engine.turn);
  if (!chk.ok) return reject(engine, u, order, chk.reason);

  sendFighter(air, fighter);
  air.usedThisTurn = true;

  const intel = chk.intel;
  engine.missions.push({
    id: `${u.id}-air${engine.turn}`,
    order_id: order.id,
    side: u.side,
    shooter: u.id,
    fighter: fighter.id,
    // 空袭是离场支援（R-4.5）：不占本单位弹药，只耗架次；威力按航空炸弹算
    weapon: { id: 'air_bomb', kind: 'rocket', model: '航空炸弹', caliber: '250mm', range_m: 999999, pen_mm: 90 },
    rounds: 1,
    aim: [intel.approx_pos[0], intel.approx_pos[1]],
    level: intel.level,
    intelId: intel.id,
    targetId: intel.target_id,
    arriveTurn: engine.turn + 1,
    kind: 'air',
    repeat: false,
    acceptFratricide: Boolean(order.accept_fratricide),
    abortIfWarning: order.abort_if_warning !== false,
  });
  pushEvent(engine, {
    type: 'mission-queued',
    unit: u.id,
    aim: [...engine.missions[engine.missions.length - 1].aim],
    rounds: 1,
    arrive: engine.turn + 1,
    kind: 'air',
    level: intel.level,
    fighter: fighter.id,
  });
}

function queueRadarMission(engine, u, order) {
  if (!isBattalionHq(u)) return reject(engine, u, order, 'NOT_HQ');
  const air = engine.air[u.side];
  // 这里只看「已经真的出击过」：入口的 reservedThisTurn 正是本条命令自己占的位
  if (air.usedThisTurn) return reject(engine, u, order, 'NO_SORTIE');
  const fighter = readyFighter(air);
  if (!fighter) return reject(engine, u, order, 'AIR_COOLDOWN');
  const radar = engine.radars.find((r) => r.id === order.radar_id);
  if (!radar || radar.side === u.side || radar.status === 'destroyed') {
    return reject(engine, u, order, 'RADAR_GONE');
  }

  sendFighter(air, fighter);
  air.usedThisTurn = true;

  engine.missions.push({
    id: `${u.id}-radar${engine.turn}`,
    order_id: order.id,
    side: u.side,
    shooter: u.id,
    fighter: fighter.id,
    radarId: radar.id,
    arriveTurn: engine.turn + 1,
    kind: 'radar',
  });
  pushEvent(engine, { type: 'mission-queued', unit: u.id, radar: radar.id, arrive: engine.turn + 1, kind: 'radar', fighter: fighter.id });
}

function applyAbort(engine, u, order) {
  // R-4.6：撤销未结算的间瞄任务要返还已出库的 HE；空袭耗的是架次，不返弹药
  const kept = [];
  let cancelled = 0;
  for (const m of engine.missions) {
    // R-9.3：order_id 由选手自由命名，只在本方任务内匹配，避免跨方撤销
    if (m.side !== u.side || m.order_id !== order.order_id) {
      kept.push(m);
      continue;
    }
    cancelled += 1;
    if (m.kind === 'indirect' || m.kind === 'smoke') {
      const shooter = engine.byId.get(m.shooter);
      const ammoType = m.kind === 'smoke' ? 'smoke' : 'he';
      if (shooter) shooter.ammo[ammoType] = (shooter.ammo[ammoType] ?? 0) + m.rounds;
    }
  }
  engine.missions = kept;
  pushEvent(engine, { type: 'abort', unit: u.id, cancelled });
}

function phaseIndirect(engine) {
  const due = engine.missions.filter((m) => m.arriveTurn === engine.turn);
  engine.missions = engine.missions.filter((m) => m.arriveTurn > engine.turn);

  /** 本相位完成射击的炮兵任务，反炮兵捕获要用 */
  const shots = [];

  for (const m of due.sort((a, b) => cmpId(a.id, b.id))) {
    if (m.kind === 'radar') {
      resolveRadarMission(engine, m);
      continue;
    }
    const fired = resolveStrike(engine, m);
    if (fired && m.kind !== 'air') shots.push(m);
  }

  // 间瞄在压制相位之后结算，补做一次 R-2.3.2 判定，避免下一帧 State 出现 squad 3 人这类非法组合。
  if (due.length > 0) {
    for (const u of sortedUnits(engine)) {
      if (domainOf(u) !== 'inf') continue;
      maybeBreakUp(engine, u);
    }
  }

  // R-3.4「反炮兵捕获（本相位末尾）」
  for (const m of shots) counterBatteryCapture(engine, m);
}

/** 结算一次炮击 / 空袭 / 烟幕。返回是否真的打出了这一发。 */
function resolveStrike(engine, m) {
  // 空袭先过制空检定（R-4.5 / R-4.9）
  if (m.kind === 'air') {
    const control = needsAirControl(engine, m.side) ? resolveAirControl(engine, m.side) : airSuperiority();
    pushEvent(engine, {
      type: 'air_control',
      side: m.side,
      fighter: m.fighter,
      checked: control.checked,
      d: control.d ?? null,
      result: control.result,
    });
    if (control.result === 'own_fumble') {
      markFighterLost(engine, m.side, m.fighter);
      return false;
    }
    if (control.result === 'intercepted') return false;
    if (control.result === 'enemy_fumble') loseEnemyFighter(engine, m.side);
  }

  // abort_if_warning：结算前一刻有友军进入半径则自动撤销（R-5.2）
  if (m.kind !== 'smoke' && m.abortIfWarning) {
    const friendlies = engine.units.filter(
      (x) => !x.destroyed && x.side === m.side && distance(x.pos, m.aim) <= INDIRECT.ffWarningRadius,
    );
    if (friendlies.length > 0 && !m.acceptFratricide) {
      pushEvent(engine, { type: 'mission-aborted', unit: m.shooter, reason: 'FF-BLOCKED' });
      return false;
    }
  }

  const roll = rollImpact(engine, m.aim, {
    kind: m.kind === 'air' ? 'air' : 'indirect',
    observerCorrection: hasObserverCorrection(engine, m),
    interference: hasInterference(engine, m),
    repeat: Boolean(m.repeat),
  });
  const impact = roll.impact;

  pushEvent(engine, {
    type: 'impact',
    unit: m.shooter,
    kind: m.kind,
    aim: [...m.aim],
    impact: [...impact],
    deviation: roll.deviation,
    dir: roll.dir,
    roll: roll.roll,
    rounds: m.rounds,
    level: m.level,
  });

  if (m.kind === 'smoke') {
    engine.smoke.set(key(impact), INDIRECT.smokeTurns);
    pushEvent(engine, { type: 'smoke', pos: [...impact], turns: INDIRECT.smokeTurns });
    return true;
  }

  const radius = m.kind === 'air' ? INDIRECT.air.suppressionRadius : INDIRECT.splashRadius;
  let designatedHit = false;

  for (const u of sortedUnits(engine)) {
    if (u.destroyed) continue;
    const d = distance(u.pos, impact);
    if (d > radius) continue;
    const center = d === 0;
    const splashFactor = center ? 1 : INDIRECT.splashFactor;

    let pk = m.kind === 'air' ? INDIRECT.air.roundPk : INDIRECT.roundPk;
    if (m.kind === 'air') {
      // R-3.4：空袭毁伤**仅中心格**，邻格只吃压制；中心格再吃列偏移
      pk = center ? pk * columnShift(u) : 0;
    }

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

    // R-7.4「有效标定后成功打击」：L2 下达、覆盖模板盖住目标真实格、且造成命中
    if (!friendly && m.level === 'L2' && r.hit && u.id === m.targetId) designatedHit = true;
  }

  if (designatedHit) {
    engine.stats.designatedStrikes[m.side] += 1;
    pushEvent(engine, { type: 'designated_strike', side: m.side, target: m.targetId });
  }
  return true;
}

/** 表 2 的弹着校正：己方观测员在落点 3 格内且有通视。 */
function hasObserverCorrection(engine, m) {
  const radius = DEVIATION.delivery.observerRadius;
  return engine.units.some(
    (x) => !x.destroyed && x.side === m.side && x.id !== m.shooter
      && distance(x.pos, m.aim) <= radius
      && hasLos(engine.map, x.pos, m.aim),
  );
}

/** 表 2 的落点区干扰：烟幕格，或 2 格内有敌方开机干扰组。 */
function hasInterference(engine, m) {
  if (engine.smoke.has(key(m.aim))) return true;
  const radius = DEVIATION.delivery.jamRadius;
  return engine.units.some(
    (x) => !x.destroyed && x.side !== m.side && x.ew?.role === 'ew_jammer' && x.ew.on
      && distance(x.pos, m.aim) <= radius,
  );
}

/** 列偏移（R-3.4）：空袭的 Pk 乘数，每列 ±25%。 */
export function columnShift(u) {
  if (AIR.facilityRoles.includes(u.cat?.role)) return AIR.columnShift.facility;
  const a = u.cat?.armor_mm;
  const armored = a != null && !(a.front == null && a.side == null && a.rear == null);
  if (armored) return AIR.columnShift.hard;
  if (domainOf(u) === 'inf') return AIR.columnShift.soft;
  // 无装甲的非步兵、非设施（如补给车）：规则表没给归类，按中性处理
  return 1;
}

/** 反炮兵捕获：敌方每座未摧毁雷达各掷一次表 1。 */
function counterBatteryCapture(engine, m) {
  const foe = other(m.side);
  for (const radar of engine.radars) {
    if (radar.side !== foe || radar.status === 'destroyed') continue;
    createIntel(engine, foe, {
      level: 'L1',
      source: 'cb_radar',
      targetId: m.shooter,
      truePos: m.shooterPos,
      mods: cbRadarMods({ damaged: radar.status === 'damaged' }),
    });
  }
}

/** 结算一次拔雷达任务（R-4.8 / R-4.9）。 */
function resolveRadarMission(engine, m) {
  const radar = engine.radars.find((r) => r.id === m.radarId);
  if (!radar || radar.status === 'destroyed') {
    pushEvent(engine, { type: 'mission-aborted', unit: m.shooter, reason: 'RADAR_GONE' });
    return;
  }

  // Q7：制空失败时架次照常消耗，且计入 4 架次进度
  const priorSorties = radar.sorties;
  radar.sorties = Math.min(RADAR.guaranteeSorties, priorSorties + 1);

  const control = needsAirControl(engine, m.side) ? resolveAirControl(engine, m.side) : airSuperiority();
  pushEvent(engine, {
    type: 'air_control',
    side: m.side,
    fighter: m.fighter,
    checked: control.checked,
    d: control.d ?? null,
    result: control.result,
  });

  let terminated = false;
  if (control.result === 'own_fumble') {
    markFighterLost(engine, m.side, m.fighter);
    terminated = true;
  } else if (control.result === 'intercepted') {
    terminated = true;
  } else if (control.result === 'enemy_fumble') {
    loseEnemyFighter(engine, m.side);
  }

  let destroy = null;
  if (!terminated) {
    destroy = resolveRadarDestroy(engine, radar, control.destroyMod, priorSorties);
    if (destroy.result === 'miss') {
      // 雷达完好
    } else if (destroy.result === 'damaged') {
      radar.status = 'damaged';
    } else {
      radar.status = 'destroyed';
      if (destroy.result === 'destroyed_bonus') {
        engine.air[other(m.side)].acmPenalty += AIR.bonusAcmPenalty;
      }
    }
  }

  // 4 架次保底：累计满 4 个架次，无论历次摧毁检定结果如何，雷达必被摧毁
  const guaranteed = guaranteeReached(radar);
  if (guaranteed) radar.status = 'destroyed';

  pushEvent(engine, {
    type: 'radar_strike',
    side: m.side,
    radar: radar.id,
    sorties: radar.sorties,
    control: control.result,
    destroy: destroy?.result ?? null,
    roll: destroy?.roll ?? null,
    total: destroy?.total ?? null,
    status: radar.status,
    guaranteed,
  });
}

function markFighterLost(engine, side, fighterId) {
  const air = engine.air[side];
  const f = air.fighters.find((x) => x.id === fighterId && x.status !== 'lost') ?? loseFighter(air);
  if (!f) return;
  f.status = 'lost';
  f.cooldown_left = 0;
  // 己方大失败是**自己**掉飞机：只记己方损失（R-7.4 减分），不算「击落敌机」
  engine.stats.losses[side].fighter += 1;
  pushEvent(engine, { type: 'fighter_lost', side, fighter: f.id, cause: 'own_fumble' });
}

function loseEnemyFighter(engine, side) {
  const foe = other(side);
  const f = loseFighter(engine.air[foe]);
  if (!f) return;
  engine.stats.losses[foe].fighter += 1;
  engine.stats.enemyFightersShotDown[side] += 1;
  pushEvent(engine, { type: 'fighter_lost', side: foe, fighter: f.id, cause: 'enemy_fumble' });
}

// ---------------------------------------------------------------------------
// 回合末
// ---------------------------------------------------------------------------

function endOfTurn(engine) {
  for (const u of sortedUnits(engine)) {
    if (u.destroyed || domainOf(u) === 'air') continue;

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

  // R-2.9：开机探测组对 8 格内、开机中的敌方电战单位掷概略偏差
  generateEwIntel(engine);

  // 表 1 的弱信号判定要「距上次发射 / 开机多久」，所以先记账再清标志
  for (const u of engine.units) {
    if (u.destroyed) continue;
    if (u.firedThisTurn || u.ew?.on) u.lastEmitTurn = engine.turn;
  }

  for (const u of engine.units) {
    u.movedThisTurn = false;
    u.firedThisTurn = false;
    u.owUsed = false;
    u.ewToggledThisTurn = false;
    u.ewQueuedThisTurn = false;
    u.launchedThisTurn = false;
    u.launchQueuedThisTurn = false;
    u.adActive = false;
  }

  tickAir(engine);
  trackSurveillance(engine);
  trackCoreHold(engine);
  checkVictory(engine);

  engine.frameRejections = engine.rejections;
  engine.rejections = { blue: [], red: [] };
}

/** R-7.4 持续监视：己方有在空无人机位于敌方初始区域（或旧南北进场区）→ 计数 +1，满 3 得 6 分并清零重计。 */
function trackSurveillance(engine) {
  for (const side of ['blue', 'red']) {
    const zone = enemyEntryRows(engine, side);
    const foe = side === 'blue' ? 'red' : 'blue';
    const covering = engine.units.some((u) => {
      if (!(u.isUav && !u.destroyed && u.side === side && !u.jammed)) return false;
      if (inEnemyInitialZone(engine, foe, u.pos) !== null) return inEnemyInitialZone(engine, foe, u.pos);
      return u.pos[1] >= zone[0] && u.pos[1] <= zone[1];
    });
    if (!covering) {
      engine.stats.surveillance[side] = 0;
      continue;
    }
    engine.stats.surveillance[side] += 1;
    if (engine.stats.surveillance[side] >= SCORING.intel.surveillanceTurns) {
      engine.stats.surveillanceAwards[side] += 1;
      engine.stats.surveillance[side] = 0;
      pushEvent(engine, { type: 'surveillance', side });
    }
  }
}

/** 敌方进场区的行区间（R-1.5：南缘 / 北缘各 6 行）。 */
export function enemyEntryRows(engine, side) {
  const rows = engine.map.grid.rows;
  return side === 'blue'
    ? [rows - DEPLOY.entryRows, rows - 1] // 蓝方的敌人（红方）从北缘进场
    : [0, DEPLOY.entryRows - 1];
}

/** V4：连续控制全部 core 目标点的回合数。 */
function trackCoreHold(engine) {
  const cores = engine.objectives.filter((o) => o.kind === 'core');
  if (cores.length === 0) return;
  for (const side of ['blue', 'red']) {
    const all = cores.every((o) => o.owner === side);
    engine.stats.coreHold[side] = all ? engine.stats.coreHold[side] + 1 : 0;
  }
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

    const observers = engine.units.filter((u) => !u.destroyed && u.side === side && !u.jammed);
    const targets = engine.units.filter((u) => !u.destroyed && u.side !== side);

    for (const t of targets) {
      let best = null;
      for (const o of observers) {
        const r = detectRange(engine, o, t);
        if (r <= 0) continue;
        const dist = distance(o.pos, t.pos);
        if (dist > r) continue;
        // R-2.9：air 传感器不受地面地形遮蔽影响
        if ((o.cat?.sensor ?? 'optic') !== 'air' && !hasLos(engine.map, o.pos, t.pos)) continue;
        const conf = dist <= r * DETECTION.identifyFactor ? 'identified' : 'detected';
        if (!best || rank(conf) > rank(best)) best = conf;
      }

      const forced = engine.revealed[side].has(t.id);
      const old = prev.get(t.id);

      // 滞后（R-1.4.5）：上回合已发现，本回合即使略微超出 20% 以内仍保持
      let held = null;
      if (!best && old && !old.stale && old.confidence !== 'last_known' && observers.length > 0) {
        for (const o of observers) {
          const r = detectRange(engine, o, t);
          if (r <= 0) continue;
          const air = (o.cat?.sensor ?? 'optic') === 'air';
          if (distance(o.pos, t.pos) <= r * DETECTION.hysteresis && (air || hasLos(engine.map, o.pos, t.pos))) {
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

  // R-2.9 顶部遮蔽：air 传感器看不到 U / F 格内部
  if (sensor === 'air' && DETECTION.airBlindTerrain.includes(engine.map.code(target.pos))) return 0;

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

/** R-2.9：开机探测组对 8 格内、开机中的敌方电战单位掷概略偏差，产出 L1。 */
function generateEwIntel(engine) {
  for (const side of ['blue', 'red']) {
    const detectors = engine.units.filter(
      (u) => !u.destroyed && u.side === side && u.ew?.role === 'ew_detector' && u.ew.on,
    );
    if (detectors.length === 0) continue;

    // 对称：探测组本身也可被反探测
    const targets = engine.units
      .filter((u) => !u.destroyed && u.side !== side && u.ew?.on && (u.ew.role === 'ew_jammer' || u.ew.role === 'ew_detector'))
      .sort((a, b) => cmpId(a.id, b.id));

    for (const t of targets) {
      const covering = detectors
        .filter((d) => distance(d.pos, t.pos) <= EW.detectRange)
        .sort((a, b) => cmpId(a.id, b.id));
      if (covering.length === 0) continue;

      const nearest = covering[0];
      const justEmitted = t.firedThisTurn || (t.ew?.on && t.ewOnSinceTurn === engine.turn);
      const weakSignal = !justEmitted
        && engine.turn - (t.lastEmitTurn ?? 0) >= DEVIATION.locate.weakSignalTurns;
      // R-3.4 表 1「无线电静默 + 机动」以目标不在辐射为前提；本函数的候选目标
      // 全部是开机中的电战单位（R-2.9：关机 = 无信号 = 探测不到），因此该修正不适用。
      const silentManeuver = t.movedThisTurn && !t.ew?.on;

      createIntel(engine, side, {
        level: 'L1',
        source: 'ew_detect',
        targetId: t.id,
        truePos: t.pos,
        mods: ewDetectMods({
          terrainMasked: !hasLos(engine.map, nearest.pos, t.pos),
          justEmitted,
          weakSignal,
          crossFix: covering.length >= 2,
          silentManeuver,
        }),
      });
    }
  }
}

// ---------------------------------------------------------------------------
// 目标点与胜负
// ---------------------------------------------------------------------------

function updateObjectives(engine) {
  for (const o of engine.objectives) {
    const zone = [o.pos, ...neighbors(o.pos)];
    const count = { blue: 0, red: 0 };
    for (const u of engine.units) {
      if (u.destroyed || u.isUav) continue; // 无人机不占地面目标点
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

export function isBattalionHq(u) {
  return u.cat?.role === 'battalion_hq' || (u.kind ?? '').includes('battalion_hq');
}

function isCompanyHq(u) {
  return u.cat?.role === 'company_hq' || (u.kind ?? '').includes('company_hq');
}

/** R-7.3 V5：侦察 / 步兵 / 战车 / 支援四类算子（营部后勤类不计；无人机是装备库存，不算作战算子）。 */
function isCombatUnit(u) {
  if (u.isUav) return false;
  return ['recon', 'infantry', 'armor', 'support'].includes(u.cat?.class);
}

/**
 * 即时触发胜利（R-7.3 V1–V5）。
 *
 * 每条都要求「初始值 > 0」——否则空编制会在开局就「达成」条件，判出荒谬的胜利。
 * 双方同一回合各自达成条件时规则没给裁决，引擎按平局处理（见回复里的疑问清单）。
 */
function checkVictory(engine) {
  if (engine.finished) return;
  const triggered = { blue: [], red: [] };

  for (const side of ['blue', 'red']) {
    const foe = other(side);
    const foeInit = engine.stats.initial[foe];

    // V1 体系瘫痪：敌方全部反炮兵雷达 + 全部电子干扰组被摧毁
    if (foeInit.radars > 0 && foeInit.jammers > 0) {
      const radarsGone = engine.radars.filter((r) => r.side === foe).every((r) => r.status === 'destroyed');
      const jammersGone = !engine.units.some((u) => !u.destroyed && u.side === foe && u.ew?.role === 'ew_jammer');
      if (radarsGone && jammersGone) triggered[side].push('V1');
    }

    // V2 斩首：摧毁敌方营部
    if (foeInit.hq > 0 && !engine.units.some((u) => !u.destroyed && u.side === foe && isBattalionHq(u))) {
      triggered[side].push('V2');
    }

    // V3 制空碾压：敌方拦截机全部被击落，且己方仍保有 ≥2 架可用战机
    if (foeInit.fighters > 0 && airCount(engine.air[foe]) === 0
      && airCount(engine.air[side]) >= SCORING.victory.minOwnFighters) {
      triggered[side].push('V3');
    }

    // V4 城镇夺控：连续 3 回合控制全部 core 目标点
    if ((engine.scenarioMode ?? 'contested') === 'contested' && engine.stats.coreHold[side] >= SCORING.victory.coreHoldTurns) triggered[side].push('V4');

    // V5 全歼：敌方全部作战算子被消灭
    if (foeInit.combat > 0 && !engine.units.some((u) => !u.destroyed && u.side === foe && isCombatUnit(u))) {
      triggered[side].push('V5');
    }
  }

  const blue = triggered.blue.length > 0;
  const red = triggered.red.length > 0;
  if (!blue && !red) return;

  engine.finished = true;
  if (blue && red) {
    engine.winner = 'draw';
    engine.verdict = 'draw';
  } else {
    const side = blue ? 'blue' : 'red';
    engine.winner = side;
    engine.verdict = triggered[side][0];
  }
  pushEvent(engine, { type: 'victory', winner: engine.winner, verdict: engine.verdict, triggered });
}

// ---------------------------------------------------------------------------
// 工具
// ---------------------------------------------------------------------------

function killUnit(engine, u, bySide) {
  if (u.destroyed) return;
  if (u.isUav) {
    loseUav(engine, u, 'destroyed');
    return;
  }
  const eq = eqOf(u); // 先算当量再清零人数
  u.destroyed = true;
  u.strength = domainOf(u) === 'inf' ? 0 : undefined;
  engine.defeatedEq[other(u.side)] += eq;
  recordLoss(engine, u);
  if (isOperator(u)) crashUavsOf(engine, u);
  pushEvent(engine, { type: 'kill', unit: u.id, by: bySide, eq: round(eq) });
}

/** 操作组被毁 → 其控制的所有在空无人机失控坠毁（每架库存 −1）。 */
function crashUavsOf(engine, operator) {
  for (const u of engine.units) {
    if (!u.isUav || u.destroyed || u.operator !== operator.id) continue;
    loseUav(engine, u, 'operator_destroyed');
  }
}

/** R-7.4 减分：按**单位**计（不按 eq 当量）。 */
function recordLoss(engine, u) {
  const L = engine.stats.losses[u.side];
  if (domainOf(u) === 'inf') L.infantry += 1;
  if (u.cat?.class === 'armor') L.armor += 1;
  if (hasIndirectCapability(u)) L.battery += 1;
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
    if (!u.destroyed && !u.isUav && u.side === side && u.pos[0] === pos[0] && u.pos[1] === pos[1]) n += 1;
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

/** 命令被拒：事件流留痕 + 下一帧 State 的 rejections 回执。 */
function reject(engine, u, order, reason) {
  const orderId = order?.id ?? `${u.id}-${engine.turn}`;
  engine.rejections[u.side].push({ order_id: orderId, reason });
  pushEvent(engine, { type: 'reject', unit: u.id, order_id: orderId, reason });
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
 *
 * 场景层会用 ORBAT 校验得到的 `mixed` 传入（来源国数包含无人机库存）；
 * 直接 createEngine 的调用方没传时按单位目录的 country 现算。
 */
function applyMixedMultiplier(engine) {
  for (const side of ['blue', 'red']) {
    const list = engine.units.filter((u) => u.side === side);
    if (list.length === 0) {
      engine.mixed[side] = computeMixed({ F: 0, R: 0 });
      continue;
    }
    const preset = engine.config?.mixed?.[side];
    let info;
    if (preset && Number.isFinite(preset.K)) {
      info = {
        F: Number.isFinite(preset.F) ? preset.F : 1,
        R: Number.isFinite(preset.R) ? preset.R : 0,
        M: Number.isFinite(preset.M) ? preset.M : 0,
        K: preset.K,
      };
    } else {
      const F = new Set(list.map((u) => u.cat?.country).filter(Boolean)).size;
      const supportish = list.filter((u) => ['support', 'hq'].includes(u.cat?.class)).length;
      const R = supportish / list.length;
      info = computeMixed({ F, R });
    }
    engine.mixed[side] = info;
    for (const u of list) u.k = info.K;
  }
}

export { findPath, hasAntiArmor, effectiveAcm, airCount, armorFace, enemyClassOf };
