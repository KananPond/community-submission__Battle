/**
 * 空袭 / 制空 / 拔雷达 / 对空（R-4.5 / R-4.8 / R-4.9）的纯算子。
 *
 * 和 combat.js 一样**只算不判**：返回「发生了什么」，由 engine.js 决定什么时候应用、
 * 落到哪条事件上。战机池的状态也在这一层读写（`engine.air[side]`）。
 */

import { distance } from '../protocol/hex.js';
import { AIR, RADAR } from './tuning.js';
import { roll2d6 } from './intel.js';

function other(side) {
  return side === 'blue' ? 'red' : 'blue';
}

/**
 * 建一方战机池。
 * @param {{side:string, fighters?:number, acm?:number}} [cfg]
 */
export function makeAirSide({ side, fighters = AIR.defaultPool, acm = AIR.defaultAcm } = {}) {
  const list = [];
  for (let i = 1; i <= fighters; i += 1) {
    list.push({ id: `${side}-f${i}`, status: 'ready', cooldown_left: 0 });
  }
  return { fighters: list, acm, usedThisTurn: false, reservedThisTurn: false, acmPenalty: 0 };
}

/** 池里还没被打掉的战机数（含冷却中的）。 */
export function airCount(air) {
  return air.fighters.filter((f) => f.status !== 'lost').length;
}

/** 池里已经损失的战机数。 */
export function airLost(air) {
  return air.fighters.filter((f) => f.status === 'lost').length;
}

/** 冷却完毕、可以立刻出击的战机（按 id 升序取第一架，保证确定性）。 */
export function readyFighter(air) {
  return air.fighters.find((f) => f.status === 'ready' && f.cooldown_left <= 0) ?? null;
}

/** 把一架战机置入冷却：使用当回合 + 之后 3 回合 = 4 回合一轮（R-4.5）。 */
export function sendFighter(air, fighter) {
  fighter.status = 'cooling';
  fighter.cooldown_left = AIR.cooldown + 1;
}

/** 回合末统一走冷却；`acmPenalty` 也在回合末清掉（它是「下次制空检定」的一次性修正）。 */
export function tickAir(engine) {
  for (const side of ['blue', 'red']) {
    const air = engine.air[side];
    for (const f of air.fighters) {
      if (f.status !== 'cooling') continue;
      f.cooldown_left = Math.max(0, f.cooldown_left - 1);
      if (f.cooldown_left === 0) f.status = 'ready';
    }
    air.usedThisTurn = false;
    air.reservedThisTurn = false;
    air.acmPenalty = 0;
  }
}

/** 打掉池里一架战机（按 id 升序取第一架还在的）。返回被击落的战机或 null。 */
export function loseFighter(air) {
  const f = air.fighters.find((x) => x.status !== 'lost');
  if (!f) return null;
  f.status = 'lost';
  f.cooldown_left = 0;
  return f;
}

/**
 * 当前生效的 ACM。
 *
 * - 重载对地挂载 −5：**只挂在出击方**（空袭与拔雷达都是对地挂载，恒定生效）；
 *   拦截方是空战挂载，不吃这条。
 * - 每损失 1 架战机 −5（R-4.9「敌方每损失 1 架拦截机 → 敌方 ACM −5」，拦截机与战机同池）。
 * - `acmPenalty` 是上一发「摧毁 + 附带战果」留下的一次性 −5。
 */
export function effectiveAcm(engine, side, { groundLoad = false } = {}) {
  const air = engine.air[side];
  let acm = air.acm + AIR.acmPerLostInterceptor * airLost(air) - air.acmPenalty;
  if (groundLoad) acm += AIR.groundLoadMod;
  return acm;
}

/** 下发给 State 的 ACM：基础值减去已损失战机的永久惩罚（一次性惩罚与挂载修正都不下发）。 */
export function publishedAcm(engine, side) {
  const air = engine.air[side];
  return air.acm + AIR.acmPerLostInterceptor * airLost(air);
}

/**
 * 该方出击是否要过制空检定（R-4.5）。
 * `air_control = contested`（默认）双方都检；`blue` / `red` 时掌握制空的一方**免检定**。
 */
export function needsAirControl(engine, side) {
  const mode = engine.config?.air_control ?? 'contested';
  if (mode === 'contested') return true;
  return mode !== side;
}

/**
 * 阶段一：制空检定（R-4.9）。
 *
 * 我方总分 = 1d100 + 我方 ACM（对地挂载 −5 恒定生效）
 * 敌方总分 = 1d100 + 敌方 ACM
 * D = 敌方 − 我方，分档见 `AIR.controlBands`（照抄 5.4 表）。
 */
export function resolveAirControl(engine, side) {
  const ownRoll = engine.rng.int(100) + 1;
  const enemyRoll = engine.rng.int(100) + 1;
  const ownAcm = effectiveAcm(engine, side, { groundLoad: true });
  const enemyAcm = effectiveAcm(engine, other(side), { groundLoad: false });
  const own = ownRoll + ownAcm;
  const enemy = enemyRoll + enemyAcm;
  const d = enemy - own;
  const band = AIR.controlBands.find((b) => d >= b.min && d <= b.max) ?? AIR.controlBands[3];
  return {
    checked: true,
    ownRoll,
    enemyRoll,
    ownAcm,
    enemyAcm,
    own,
    enemy,
    d,
    result: band.result,
    destroyMod: band.destroyMod,
  };
}

/** 免检定时的占位结果：任务照常进行，摧毁检定不吃制空修正。 */
export function airSuperiority() {
  return { checked: false, result: 'superiority', destroyMod: 0, d: null };
}

/**
 * 阶段二：摧毁雷达检定（R-4.9）。基础目标值 8+，掷 2d6 + 修正。
 * @param {object} engine
 * @param {object} radar `{id, side, status, sorties, mobile, camouflaged}`
 * @param {number} controlMod 制空分档给出的修正
 * @param {number} [priorSorties] 本架次之前的累计架次；「已被攻击 n 次」按它算，不能用已加过 1 的现值
 */
export function resolveRadarDestroy(engine, radar, controlMod = 0, priorSorties = radar.sorties) {
  const m = AIR.destroyMods;
  const roll = roll2d6(engine.rng);
  const mods = { antiRadiation: m.antiRadiation };
  if (controlMod === m.advantage) mods.advantage = m.advantage;
  else if (controlMod === m.enemyFumble) mods.enemyFumble = m.enemyFumble;
  else if (controlMod === m.scrape) mods.scrape = m.scrape;

  // 同一雷达已被攻击 1 次 → +1，2 次及以上 → +2
  if (priorSorties === 1) mods.repeat1 = m.repeat1;
  else if (priorSorties >= 2) mods.repeat2 = m.repeat2;
  if (radar.mobile) mods.mobile = m.mobile;
  if (radar.camouflaged) mods.camouflaged = m.camouflaged;

  const total = roll + Object.values(mods).reduce((a, b) => a + b, 0);
  let result;
  if (total <= AIR.destroyBands.miss) result = 'miss';
  else if (total <= AIR.destroyBands.damaged) result = 'damaged';
  else if (total <= AIR.destroyBands.destroyed) result = 'destroyed';
  else result = 'destroyed_bonus';

  return { roll, mods, total, result };
}

/**
 * 对空裁决（R-4.5）：移动相位结束时，每个 `air_defense` 单位对范围内的一架无人机掷一次。
 *
 * **目标优先级：敌方优先**。射程内有敌方无人机就一定打敌方；没有敌方目标时才可能误伤友军。
 * 不能只按距离挑：己方无人机通常在本阵地上空放飞、离己方防空更近，按距离选会先把自己的
 * 无人机裁决掉，占掉「每架无人机每回合最多被裁决 1 次」的名额，敌方无人机反而当回合免疫。
 *
 * **友军裁决不占名额**：`adjudicated` 只记敌方裁决。己方防空打过一架己方无人机之后，
 * 敌方防空照样能裁决它——否则己方防空仍能靠抢先开火把它"护"下来。
 * 友军之间另用 `friendlyDone` 去重，同一架己方无人机不会被多台己方防空反复打。
 *
 * 「每单位每回合最多裁决 1 次」不变；「每架无人机每回合最多被裁决 1 次」按**敌我各算一次**。
 *
 * @returns {{shooter:string, uav:string, range:number, hit:boolean}[]}
 */
export function resolveAirDefense(engine, shooters, uavs, adjudicated) {
  const out = [];
  // friendlyDone 只约束友军之间的重复裁决，不进 adjudicated、不占名额。
  const friendlyDone = new Set();
  for (const s of shooters) {
    let best = null;
    let bestD = Infinity;
    let bestRank = 0;
    for (const u of uavs) {
      const enemy = u.side !== s.side;
      // 敌方裁决占名额；友军裁决只防友军自己重复打同一架
      if (enemy) {
        if (adjudicated.has(u.id)) continue;
      } else if (friendlyDone.has(u.id) || adjudicated.has(u.id)) {
        // 已被己方防空打过，或敌方已经裁决过（不必再补一发）→ 跳过
        continue;
      }
      const d = distance(s.pos, u.pos);
      if (d > AIR.defenseRadius) continue;
      // rank 越小越优先：0 = 敌方，1 = 友军
      const rank = enemy ? 0 : 1;
      let better = false;
      if (best === null) better = true;
      else if (rank !== bestRank) better = rank < bestRank;
      else if (d !== bestD) better = d < bestD;
      else better = u.id < best.id;
      if (better) {
        best = u;
        bestD = d;
        bestRank = rank;
      }
    }
    if (!best) continue;
    if (best.side !== s.side) adjudicated.add(best.id);
    else friendlyDone.add(best.id);
    const hit = engine.rng.chance(AIR.defensePk);
    out.push({ shooter: s.id, uav: best.id, range: bestD, hit });
  }
  return out;
}

/** 累计架次是否已触发 4 架次保底（R-4.8）。 */
export function guaranteeReached(radar) {
  return radar.sorties >= RADAR.guaranteeSorties;
}
