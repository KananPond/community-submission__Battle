/**
 * 对局运行器：两个 commander 轮流看 State、回 Orders，引擎按四相位结算。
 *
 * commander 就是一个对象：`{ name, plan(view) => {orders:[...]} }`。
 * 进程内的脚本 bot 与子进程 bot 都适配这一个接口（见 src/bots/）。
 *
 * 胜负与计分按 §7（v0.11 整体替换）：即时胜利 V1–V5 由引擎在回合末判定；
 * 打满 60 回合后先查妥协胜利 C1–C3，都不成立才按 R-7.4 算总分、按 R-7.6 定等级。
 * 阶段（R-7.1）只是赛程分段——出报告、不重置状态、**不参与计分**。
 */

import { viewFor, submitOrders, resolveTurn, visibilityOf } from './engine.js';
import { hasIndirectCapability } from './combat.js';
import { airCount } from './airwar.js';
import { SCHEDULE, SCORING } from './tuning.js';
import { evaluateScenarioWin } from './scenarioSpec.js';

/**
 * @param {object} p
 * @param {object} p.engine createScenario() 的产物里的 engine
 * @param {{name:string, plan:(view:object)=>{orders:object[]}}} p.blue
 * @param {{name:string, plan:(view:object)=>{orders:object[]}}} p.red
 * @param {number} [p.maxTurns] 最多打几回合，默认 60（3 阶段 × 20）
 * @param {(line:string)=>void} [p.onTurn] 每回合回调，用于渲染进度
 * @param {(e:object)=>void} [p.onEvent] 每条结算事件回调
 */
export async function runMatch({
  engine,
  blue,
  red,
  maxTurns = SCHEDULE.stages * SCHEDULE.turnsPerStage,
  onTurn,
  onEvent,
}) {
  const stages = [];
  const turnLog = [];
  let stageIndex = 0;

  while (!engine.finished && engine.resolved < maxTurns) {
    const views = { blue: viewFor(engine, 'blue'), red: viewFor(engine, 'red') };
    const orders = {
      blue: await safePlan(blue, views.blue),
      red: await safePlan(red, views.red),
    };

    const subs = {
      blue: submitOrders(engine, 'blue', orders.blue),
      red: submitOrders(engine, 'red', orders.red),
    };

    const { turn, events } = resolveTurn(engine);
    if (onEvent) for (const e of events) onEvent(e);

    const line = summarize(engine, turn, events, subs);
    turnLog.push(line);
    if (onTurn) onTurn(line);

    // 阶段报告（R-7.1）：只出态势与当期分数，不参与终局计分
    const stageEnd = (stageIndex + 1) * SCHEDULE.turnsPerStage;
    if (engine.resolved === stageEnd && stageIndex < SCHEDULE.stages) {
      stages.push(stageReport(engine, stageIndex + 1));
      stageIndex += 1;
    }
  }

  const verdict = adjudicate(engine);
  const remaining = {
    blue: remainingStrength(engine, 'blue'),
    red: remainingStrength(engine, 'red'),
  };

  return {
    turns: engine.resolved,
    finished: engine.finished,
    stages,
    totals: verdict.totals,
    score: verdict.blue && verdict.red ? { blue: verdict.blue, red: verdict.red } : null,
    verdict: verdict.verdict,
    grade: verdict.grade,
    remaining,
    winner: verdict.winner,
    log: turnLog,
    snapshot: snapshot(engine),
  };
}

/** bot 抛异常不能把整局带崩——记一次空命令，等价于「这回合它没说话」。 */
async function safePlan(commander, view) {
  try {
    const out = await commander.plan(view);
    if (!out || !Array.isArray(out.orders)) return { orders: [] };
    return out;
  } catch (e) {
    if (typeof commander.onError === 'function') commander.onError(e);
    return { orders: [] };
  }
}

function summarize(engine, turn, events, subs) {
  const count = (t) => events.filter((e) => e.type === t).length;
  const blueAlive = engine.units.filter((u) => !u.destroyed && u.side === 'blue').length;
  const redAlive = engine.units.filter((u) => !u.destroyed && u.side === 'red').length;
  const ctx = engine.objectives.filter((o) => o.owner === 'blue').length;
  const ctxR = engine.objectives.filter((o) => o.owner === 'red').length;
  return {
    turn,
    units: { blue: blueAlive, red: redAlive },
    objectives: { blue: ctx, red: ctxR },
    shots: count('shot'),
    hits: events.filter((e) => e.type === 'shot' && e.hit).length,
    kills: count('kill'),
    cqb: count('cqb'),
    casualties: events.reduce((a, e) => a + (e.type === 'casualty' ? e.n : 0), 0),
    splits: count('split'),
    routs: count('rout'),
    impacts: count('impact'),
    rejects: count('reject'),
    rejected: (subs.blue.rejected?.length ?? 0) + (subs.red.rejected?.length ?? 0),
    structureErrors: (subs.blue.errors?.length ?? 0) + (subs.red.errors?.length ?? 0),
  };
}

// ---------------------------------------------------------------------------
// 计分（R-7.4）与判定（R-7.2 / R-7.3 / R-7.5 / R-7.6）
// ---------------------------------------------------------------------------

function other(side) {
  return side === 'blue' ? 'red' : 'blue';
}

/**
 * 一方的终局总分（R-7.4）。分项全部返回，报告里要能对账。
 * @returns {{objective:object, system:object, preserve:object, intel:object, penalty:object, total:number}}
 */
export function scoreSide(engine, side) {
  const foe = other(side);

  // 控点：取终局那一刻的控制状态，按 kind 计
  const objective = { core: 0, edge: 0, hub: 0, height: 0 };
  for (const o of engine.objectives) {
    if (o.owner !== side) continue;
    if (objective[o.kind] === undefined) continue;
    objective[o.kind] += 1;
  }
  const objectiveScore = Object.entries(objective)
    .reduce((a, [k, n]) => a + n * SCORING.objective[k], 0);

  // 体系分：摧毁按**被消灭的实体**计数，每个只计一次
  const foeUnits = engine.units.filter((u) => u.side === foe);
  const destroyedByRole = (role) => foeUnits.filter((u) => u.destroyed && u.cat?.role === role).length;
  const system = {
    radar: engine.radars.filter((r) => r.side === foe && r.status === 'destroyed').length,
    jammer: destroyedByRole('ew_jammer'),
    detector: destroyedByRole('ew_detector'),
    operator: destroyedByRole('uav_operator'),
    enemyFighter: engine.stats.enemyFightersShotDown[side],
  };
  const systemScore = Object.entries(system)
    .reduce((a, [k, n]) => a + n * SCORING.system[k], 0);

  // 资源保存分
  const preserve = {
    fighter: airCount(engine.air[side]),
    battery: engine.units.filter((u) => !u.destroyed && u.side === side && hasIndirectCapability(u)).length,
    uavPair: Math.floor(Object.values(engine.uavStock[side]).reduce((a, b) => a + b, 0) / 2),
  };
  const preserveScore = preserve.fighter * SCORING.preserve.fighter
    + preserve.battery * SCORING.preserve.battery
    + preserve.uavPair * SCORING.preserve.uavPair;

  // 情报分
  const intel = {
    surveillance: engine.stats.surveillanceAwards[side],
    designatedStrike: engine.stats.designatedStrikes[side],
  };
  const intelScore = intel.surveillance * SCORING.intel.surveillance
    + intel.designatedStrike * SCORING.intel.designatedStrike;

  // 减分：按单位计，不按 eq 当量
  const L = engine.stats.losses[side];
  const penalty = {
    infantry: L.infantry,
    armor: L.armor,
    fighter: L.fighter,
    battery: L.battery,
  };
  const penaltyScore = Object.entries(penalty)
    .reduce((a, [k, n]) => a + n * SCORING.penalty[k], 0);

  const total = objectiveScore + systemScore + preserveScore + intelScore + penaltyScore;

  return {
    side,
    objective,
    objectiveScore,
    system,
    systemScore,
    preserve,
    preserveScore,
    intel,
    intelScore,
    penalty,
    penaltyScore,
    total,
  };
}

/** C1 威慑：敌方雷达全部被毁，**或**敌方炮兵算子损失 ≥ 2/3。 */
export function checkC1(engine, side) {
  const foe = other(side);
  const foeRadars = engine.radars.filter((r) => r.side === foe);
  const radarsGone = foeRadars.length > 0 && foeRadars.every((r) => r.status === 'destroyed');

  const init = engine.stats.initial[foe].artillery;
  const alive = engine.units.filter((u) => !u.destroyed && u.side === foe && hasIndirectCapability(u)).length;
  const artyLossRatio = init > 0 ? (init - alive) / init : 0;
  return radarsGone || artyLossRatio >= SCORING.compromise.c1ArtyLossRatio;
}

/** C2 力竭：敌方战机池、无人机库存、炮组**全部**低于初始值的 1/3。 */
export function checkC2(engine, side) {
  const foe = other(side);
  const init = engine.stats.initial[foe];
  const ratio = SCORING.compromise.c2Ratio;
  const fighters = airCount(engine.air[foe]);
  const stock = Object.values(engine.uavStock[foe]).reduce((a, b) => a + b, 0);
  const batteries = engine.units.filter((u) => !u.destroyed && u.side === foe && hasIndirectCapability(u)).length;

  const below = (now, start) => start > 0 && now < start * ratio;
  return below(fighters, init.fighters) && below(stock, init.uavStock) && below(batteries, init.artillery);
}

/** R-7.6 胜负等级：分差 = 己方 − 敌方。 */
export function gradeOf(diff) {
  const g = SCORING.grade;
  if (diff >= g.decisive) return { code: 'decisive', label: '完胜' };
  if (diff >= g.tactical) return { code: 'tactical', label: '战术胜利' };
  if (diff >= g.marginal) return { code: 'marginal', label: '惨胜' };
  if (diff >= -g.drawAbs) return { code: 'draw', label: '平局' };
  return { code: 'defeat', label: '失败' };
}

/**
 * 非计分胜利的判定名（R-7.3 / R-7.5）。
 * V1–V5 与 C1 / C2 都是「成立即结束，不再算总分」，所以不能套 R-7.6 的分差等级——
 * 套了就会出现「判定 C1 · 胜者 red（平局）」这种自相矛盾的结果。
 */
const VERDICT_LABEL = {
  V1: '体系瘫痪',
  V2: '斩首',
  V3: '制空碾压',
  V4: '城镇夺控',
  V5: '全歼',
  C1: '战术威慑胜利',
  C2: '消耗胜利',
};

/**
 * 终局判定（R-7.2 的顺序）。
 * @returns {{totals:{blue:number,red:number}, blue:object, red:object, winner:string, verdict:string, grade:object}}
 */
export function adjudicate(engine) {
  const blue = scoreSide(engine, 'blue');
  const red = scoreSide(engine, 'red');
  const totals = { blue: blue.total, red: red.total };
  const byScore = () => (totals.blue === totals.red ? 'draw' : totals.blue > totals.red ? 'blue' : 'red');
  const labelOf = (verdict) => ({ code: verdict, label: VERDICT_LABEL[verdict] ?? verdict });

  // ① 即时触发胜利（引擎在回合末已判）
  if (engine.finished && engine.verdict) {
    if (engine.verdict === 'draw') {
      return { totals, blue, red, winner: 'draw', verdict: 'draw', grade: gradeOf(0) };
    }
    return { totals, blue, red, winner: engine.winner, verdict: engine.verdict, grade: labelOf(engine.verdict) };
  }

  // ② 非争夺剧本：按想定 win_condition 判胜负
  if (engine.scenarioMode && engine.scenarioMode !== 'contested' && engine.scenarioWin?.type === 'objective_threshold') {
    const r = evaluateScenarioWin(engine, engine.scenarioWin);
    return { totals, blue, red, winner: r.winner, verdict: r.verdict, grade: { code: r.verdict, label: r.label } };
  }

  // ③ 妥协胜利 C1 / C2
  const c1 = { blue: checkC1(engine, 'blue'), red: checkC1(engine, 'red') };
  const c2 = { blue: checkC2(engine, 'blue'), red: checkC2(engine, 'red') };
  const claim = (side) => c1[side] || c2[side];
  if (claim('blue') && claim('red')) {
    // 双方同时满足时按总分定胜负（R-7.5）——只有这一支要算等级
    const winner = byScore();
    const diff = winner === 'draw' ? 0 : totals[winner] - totals[other(winner)];
    return { totals, blue, red, winner, verdict: 'C1', grade: gradeOf(diff) };
  }
  if (claim('blue') || claim('red')) {
    const winner = claim('blue') ? 'blue' : 'red';
    const verdict = c1[winner] ? 'C1' : 'C2';
    return { totals, blue, red, winner, verdict, grade: labelOf(verdict) };
  }

  // ③ C3 僵持：控点分差 < 10 → 平局
  const objectiveDiff = Math.abs(blue.objectiveScore - red.objectiveScore);
  if (objectiveDiff < SCORING.compromise.c3ObjectiveDiff) {
    return { totals, blue, red, winner: 'draw', verdict: 'C3', grade: gradeOf(0) };
  }

  // ④ 总分定胜负
  const winner = byScore();
  const diff = winner === 'draw' ? 0 : totals[winner] - totals[other(winner)];
  return { totals, blue, red, winner, verdict: 'score', grade: gradeOf(diff) };
}

/** 阶段报告（R-7.1）：只出态势与当期分数，不参与终局计分。 */
function stageReport(engine, stage) {
  const blue = scoreSide(engine, 'blue');
  const red = scoreSide(engine, 'red');
  const objectives = { blue: 0, red: 0, neutral: 0 };
  for (const o of engine.objectives) objectives[o.owner] += 1;
  return {
    stage,
    turns: engine.resolved,
    objectives,
    total: { blue: blue.total, red: red.total },
    remaining: { blue: remainingStrength(engine, 'blue'), red: remainingStrength(engine, 'red') },
  };
}

/** 剩余战力 = 单位点数 × 凝聚力系数（仅用于展示，不参与 R-7.4 计分）。 */
export function remainingStrength(engine, side) {
  let s = 0;
  for (const u of engine.units) {
    if (u.destroyed || u.side !== side) continue;
    const base = u.form ? (u.strength ?? 0) / 6 : 1;
    s += base * (SCORING.cohesionFactor[u.cohesion] ?? 1);
  }
  return round(s);
}

/** 逐字节可比的快照，用于确定性复核（R-3.6）。 */
export function snapshot(engine) {
  return engine.units
    .slice()
    .sort((a, b) => (a.id < b.id ? -1 : 1))
    .map((u) => ({
      id: u.id,
      pos: [...u.pos],
      str: u.strength ?? null,
      form: u.form ?? null,
      sup: round(u.suppression ?? 0),
      coh: u.cohesion,
      ammo: u.ammo ?? {},
      dead: u.destroyed,
    }));
}

/** 给 CLI 用的一行摘要。 */
export function formatTurn(line) {
  const t = String(line.turn).padStart(2, '0');
  const u = `单位 ${line.units.blue}:${line.units.red}`;
  const o = `目标点 ${line.objectives.blue}:${line.objectives.red}`;
  const c = `交火 ${line.shots}发/${line.hits}中 · 亡 ${line.casualties} · 毁 ${line.kills}`;
  const extra = [line.cqb ? `混战 ${line.cqb}` : '', line.impacts ? `间瞄 ${line.impacts}` : ''].filter(Boolean).join(' · ');
  return `T${t}  ${u}  ${o}  ${c}${extra ? ` · ${extra}` : ''}`;
}

function round(v) {
  return Math.round((v ?? 0) * 100) / 100;
}

export { visibilityOf };
