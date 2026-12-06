/**
 * 对局运行器：两个 commander 轮流看 State、回 Orders，引擎按四相位结算。
 *
 * commander 就是一个对象：`{ name, plan(view) => {orders:[...]} }`。
 * 进程内的脚本 bot 与子进程 bot 都适配这一个接口（见 src/bots/）。
 *
 * 计分按 R-7.1 / R-7.2：3 个阶段，每阶段结束结算 6 个战争目标 × 阶段权重。
 */

import { viewFor, submitOrders, resolveTurn, visibilityOf } from './engine.js';
import { SCHEDULE, SCORING } from './tuning.js';

/**
 * @param {object} p
 * @param {object} p.engine createScenario() 的产物里的 engine
 * @param {{name:string, plan:(view:object)=>{orders:object[]}}} p.blue
 * @param {{name:string, plan:(view:object)=>{orders:object[]}}} p.red
 * @param {number} [p.maxTurns] 最多打几回合，默认 3 阶段 × 12
 * @param {(line:string)=>void} [p.onTurn] 每回合回调，用于渲染进度
 * @param {(e:object)=>void} [p.onEvent] 每条结算事件回调
 */
export async function runMatch({ engine, blue, red, maxTurns = SCHEDULE.stages * SCHEDULE.turnsPerStage, onTurn, onEvent }) {
  const stages = [];
  let stageIndex = 0;
  let stageStartKills = { blue: 0, red: 0 };
  let stageRouts = { blue: 0, red: 0 };
  const totals = { blue: 0, red: 0 };
  const turnLog = [];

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
    for (const e of events) {
      if (e.type === 'rout') {
        const u = engine.byId.get(e.unit);
        if (u) stageRouts[u.side === 'blue' ? 'red' : 'blue'] += 1;
      }
      if (onEvent) onEvent(e);
    }

    const line = summarize(engine, turn, events, subs);
    turnLog.push(line);
    if (onTurn) onTurn(line);

    // 阶段结算
    const stageEnd = (stageIndex + 1) * SCHEDULE.turnsPerStage;
    if (engine.resolved === stageEnd && stageIndex < SCHEDULE.stages) {
      const score = scoreStage({
        engine,
        stageIndex,
        killsBefore: stageStartKills,
        routs: stageRouts,
      });
      stages.push(score);
      totals.blue += score.total.blue;
      totals.red += score.total.red;
      stageStartKills = { blue: engine.defeatedEq.blue, red: engine.defeatedEq.red };
      stageRouts = { blue: 0, red: 0 };
      stageIndex += 1;
    }
  }

  // 没打满 3 阶段就结束（提前判胜）：补一个即时结算，比分照记
  // 恰在阶段边界结束时该阶段已结算，不再重复补分。
  if (
    stages.length === 0 ||
    (engine.finished && stageIndex < SCHEDULE.stages && engine.resolved > stageIndex * SCHEDULE.turnsPerStage)
  ) {
    const score = scoreStage({
      engine,
      stageIndex,
      killsBefore: stageStartKills,
      routs: stageRouts,
      partial: engine.finished,
    });
    stages.push(score);
    totals.blue += score.total.blue;
    totals.red += score.total.red;
  }

  const remaining = {
    blue: remainingStrength(engine, 'blue'),
    red: remainingStrength(engine, 'red'),
  };

  let winner = engine.winner;
  if (!winner) {
    if (totals.blue !== totals.red) winner = totals.blue > totals.red ? 'blue' : 'red';
    else if (remaining.blue !== remaining.red) winner = remaining.blue > remaining.red ? 'blue' : 'red';
    else winner = 'draw';
  }

  return {
    turns: engine.resolved,
    finished: engine.finished,
    stages,
    totals,
    remaining,
    winner,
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

/**
 * 阶段结算（R-7.2）。6 个战争目标，每个达成 = 1 分 × 阶段权重。
 */
export function scoreStage({ engine, stageIndex, killsBefore, routs, partial = false }) {
  const weight = SCHEDULE.stageWeight[Math.min(stageIndex, SCHEDULE.stageWeight.length - 1)];
  const obj = { blue: 0, red: 0 };
  for (const o of engine.objectives) if (o.owner === 'blue' || o.owner === 'red') obj[o.owner] += 1;

  const killed = {
    blue: engine.defeatedEq.blue - (killsBefore.blue ?? 0), // 蓝方造成的毁伤当量
    red: engine.defeatedEq.red - (killsBefore.red ?? 0),
  };

  const goals = [];
  const award = (side, name) => {
    goals.push({ side, name });
  };

  // 占领 1/2/3
  if (obj.blue >= SCORING.objectiveMajority) award('blue', '占领 1：控制过半');
  if (obj.red >= SCORING.objectiveMajority) award('red', '占领 1：控制过半');
  if (obj.blue > obj.red) award('blue', '占领 2：控制领先');
  if (obj.red > obj.blue) award('red', '占领 2：控制领先');
  if (obj.blue === engine.objectives.length && obj.blue > 0) award('blue', '占领 3：全部控制');
  if (obj.red === engine.objectives.length && obj.red > 0) award('red', '占领 3：全部控制');

  // 歼敌 1/2/3（按当量）
  if (killed.blue >= SCORING.killEqThreshold) award('blue', '歼敌 1：毁伤达标');
  if (killed.red >= SCORING.killEqThreshold) award('red', '歼敌 1：毁伤达标');
  if (killed.blue - killed.red >= SCORING.killLeadThreshold) award('blue', '歼敌 2：毁伤领先');
  if (killed.red - killed.blue >= SCORING.killLeadThreshold) award('red', '歼敌 2：毁伤领先');
  if ((routs.blue ?? 0) >= SCORING.routThreshold) award('blue', '歼敌 3：致溃散达标');
  if ((routs.red ?? 0) >= SCORING.routThreshold) award('red', '歼敌 3：致溃散达标');

  const total = { blue: 0, red: 0 };
  for (const g of goals) total[g.side] += weight;

  return {
    stage: stageIndex + 1,
    weight,
    partial,
    objectives: obj,
    killed: { blue: round(killed.blue), red: round(killed.red) },
    routs: { ...routs },
    goals,
    total,
  };
}

/** 剩余战力 = 单位点数 × 凝聚力系数（R-7.4）。 */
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
