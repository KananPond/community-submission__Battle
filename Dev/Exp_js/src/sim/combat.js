/**
 * 战斗结算算子：命中 → 穿甲 → 毁伤 / 压制。
 *
 * 这一层**只算不判**——不决定相位顺序、不修改战场状态，只根据输入返回一个「结算结果」，
 * 由 engine.js 决定什么时候应用。这样同一套算子能同时服务于直射、机会射击、同格混战、间瞄。
 *
 * 所有魔法数字在 tuning.js，这里只写公式。
 */

import { distance } from '../protocol/hex.js';
import { angleBetween, bearing } from './map.js';
import { HIT, PEN, DAMAGE, SUPPRESSION, DETECTION } from './tuning.js';

// ---------------------------------------------------------------------------
// 单位分类与选弹
// ---------------------------------------------------------------------------

/** 武器 kind → 弹种（R-4.6 的五个弹种）。 */
export function weaponAmmo(w) {
  switch (w.kind) {
    case 'atgm':
    case 'rpg':
    case 'sam':
      return 'atgm'; // 防空导弹与 ATGM 同列（R-4.6）
    case 'rifle':
    case 'lmg':
    case 'gpmg':
    case 'hmg':
    case 'anti_materiel':
      return 'small_arms';
    case 'agl':
    case 'gun_he':
    case 'howitzer':
    case 'mortar':
    case 'rocket':
      return 'he';
    case 'tank_gun':
      return /heat|he\b|_he/i.test(`${w.id} ${w.model}`) ? 'he' : 'ap';
    case 'autocannon':
      return 'ap';
    default:
      return 'he';
  }
}

/** 该武器是不是制导武器（影响命中修正）。 */
function isGuided(w) {
  return ['atgm', 'sam'].includes(w.kind) || /guided|beam|fire_and_forget|command_line/i.test(w.guidance ?? '');
}

/**
 * 单位域：`inf` / `vehicle` / `air`。
 *
 * 空中单位没有专门字段，用三条数据特征判：无装甲 + 无武器 + `class=recon`。
 * 补给车也是无装甲无武器，所以必须排除 `unarmored`；Tor 这类「装甲数据缺失」
 * 的单位有武器，也不会被误判成飞机。
 */
export function domainOf(unit) {
  if (unit.form || unit.strength !== undefined) return 'inf';
  const cat = unit.cat ?? {};
  // 无装甲 = 三面装甲全缺。UAV 的 armor_mm 是 {front:null,...} 对象，
  // 非 null 但三面全 null，必须按无装甲处理，否则会被误判成车辆。
  const a = cat.armor_mm;
  const noArmor = a == null || (a.front == null && a.side == null && a.rear == null);
  const noWeapons = (unit.weapons ?? []).length === 0;
  const unarmored = (cat.special ?? []).includes('unarmored');
  if (noArmor && noWeapons && !unarmored && cat.class === 'recon') return 'air';
  return 'vehicle';
}

/** 协议里的 ENEMY_CLASS 粗类，与 domain 一一对应。 */
export function enemyClassOf(unit) {
  return domainOf(unit);
}

/**
 * 选武器：按弹种挑一件最能打的。
 * 优先射程，其次穿深——反坦克导弹和坦克炮都能打 AP 时选射得远的那个。
 *
 * @param {object} unit 引擎单位（`weapons` 已解析成带 count 的武器对象）
 * @param {string} ammoType
 * @returns {object|null}
 */
export function selectWeapon(unit, ammoType) {
  const list = (unit.weapons ?? []).filter((w) => (w.count ?? 1) > 0);
  if (list.length === 0) return null;
  let cand = list.filter((w) => weaponAmmo(w) === ammoType);
  if (cand.length === 0 && ammoType === 'he') {
    // 没有专用榴弹就用机炮/坦克炮的高爆弹凑，压制射击本来就不挑弹
    cand = list.filter((w) => ['autocannon', 'tank_gun'].includes(w.kind));
  }
  if (cand.length === 0) return null;
  return cand.sort((a, b) => b.range_m - a.range_m || (b.pen_mm ?? 0) - (a.pen_mm ?? 0) || cmpId(a.id, b.id))[0];
}

/** 单位有没有间瞄能力（R-4.5）。 */
export function hasIndirectCapability(unit) {
  return (unit.weapons ?? []).some((w) => ['howitzer', 'mortar', 'rocket'].includes(w.kind));
}

/** 单位有没有反装甲手段（同格混战里决定对车辆的威胁）。 */
export function hasAntiArmor(unit) {
  return (unit.weapons ?? []).some((w) => ['atgm', 'rpg'].includes(w.kind) && (w.pen_mm ?? 0) >= 300);
}

function cmpId(a, b) {
  if (a === b) return 0;
  return a < b ? -1 : 1;
}

// ---------------------------------------------------------------------------
// 装甲
// ---------------------------------------------------------------------------

/**
 * 命中面：正面 / 侧面 / 后面（R-4.2）。
 * 以目标朝向为基准，看「目标 → 射手」的方位与朝向差多少度。
 */
export function armorFace(target, fromPos) {
  const facing = target.facing ?? 0;
  const back = bearingTo(target.pos, fromPos);
  const off = angleBetween(facing, back);
  if (off <= PEN.frontArc) return 'front';
  if (off <= PEN.sideArc) return 'side';
  return 'rear';
}

function bearingTo(from, to) {
  return bearing(from, to);
}

/**
 * 取某面的装甲值（mm）。
 * `armor_mm` 的每个面是 `[下限, 上限]`，取中值——本作不玩区间运算。
 */
export function armorValue(unit, face) {
  if ((unit.cat?.special ?? []).includes('unarmored')) return 0;
  const a = unit.cat?.armor_mm;
  if (a === null || a === undefined) return PEN.unknownArmor;
  const v = a[face] ?? a.front;
  if (v === null || v === undefined) return PEN.unknownArmor;
  if (Array.isArray(v)) return (v[0] + v[1]) / 2;
  return Number(v) || PEN.unknownArmor;
}

// ---------------------------------------------------------------------------
// 命中
// ---------------------------------------------------------------------------

/** 射程落在第几段（0..3）。超出射程返回 -1。 */
export function rangeBand(rangeHex, maxRangeHex) {
  if (maxRangeHex <= 0) return -1;
  if (rangeHex > maxRangeHex) return -1;
  const f = rangeHex / maxRangeHex;
  for (let i = 0; i < HIT.bands.length; i += 1) if (f <= HIT.bands[i]) return i;
  return HIT.bands.length - 1;
}

/**
 * 命中率（R-4.1）。
 *
 * @param {object} p
 * @param {object} p.shooter 射手单位
 * @param {object} p.target 目标单位
 * @param {object} p.weapon 武器
 * @param {number} p.rangeHex 距离（格）
 * @param {number} p.coverRank 目标所在格掩体等级 0..3
 * @param {'detected'|'identified'|'last_known'} p.visibility
 * @param {boolean} [p.hasty] 机会射击
 * @returns {number} 0~1
 */
export function hitChance({ shooter, target, weapon, rangeHex, coverRank, visibility, hasty = false }) {
  const maxRangeHex = weapon.range_m / 100; // 1 格 = 100m（R-1.1）
  const band = rangeBand(rangeHex, maxRangeHex);
  if (band < 0) return 0;

  const cls = domainOf(target);
  let p = (HIT.crt[cls] ?? HIT.crt.inf)[band];

  if (target.posture === 'march') p *= HIT.mod.marchTarget;
  if (visibility === 'detected') p *= HIT.mod.detectedOnly;
  if (visibility === 'last_known') p *= HIT.mod.lastKnown;

  // 射手压制：满压制按 mod 折减
  const supp = clamp01(shooter.suppression ?? 0);
  p *= 1 - (1 - HIT.mod.shooterSuppressed) * supp;

  // 掩体：穿甲弹打装甲车辆不靠掩体保护（装甲本身才是保护），其余照乘
  const ammo = weaponAmmo(weapon);
  const coverHelps = !(cls === 'vehicle' && ['ap', 'atgm'].includes(ammo));
  if (coverHelps) p *= HIT.mod.cover[coverRank] ?? 1;

  if (target.concealed) p *= HIT.mod.concealed;
  if (hasty) p *= HIT.mod.hasty;
  if (isGuided(weapon)) p *= HIT.mod.guided;

  // 混编战备乘数 K（R-6.3）：只作用于软因素（命中、C2、机动），不碰装甲与穿深
  p *= clamp(shooter.k ?? 1, 0, 1);

  return clamp(p, HIT.clamp[0], HIT.clamp[1]);
}

// ---------------------------------------------------------------------------
// 穿甲
// ---------------------------------------------------------------------------

/**
 * 穿透概率（R-4.2）。`pen` / `armor` 单位都是 mm。
 *
 * p = clamp(lo, hi, 0.5 + slope × log2(pen / armor)) + 命中面加成
 */
export function penetrationChance(pen, armor, face = 'front') {
  if (armor <= 0) return PEN.unarmored;
  if (!pen || pen <= 0) return 0;
  const base = 0.5 + PEN.slope * Math.log2(pen / armor);
  const p = base + (PEN.faceBonus[face] ?? 0);
  return clamp(p, PEN.clamp[0], PEN.clamp[1]);
}

// ---------------------------------------------------------------------------
// 毁伤
// ---------------------------------------------------------------------------

/**
 * 一次命中的减员期望（只对步兵有意义）。
 * @param {object} weapon
 * @param {number} coverRank
 * @param {object} target
 */
export function casualtyExpectation(weapon, coverRank, target) {
  const ammo = weaponAmmo(weapon);
  let leth = DAMAGE.infLethality[ammo] ?? 0;
  if (ammo === 'he') {
    const cal = parseFloat(String(weapon.caliber)) || 0;
    leth *= clamp(cal / DAMAGE.heCaliber.divisor, DAMAGE.heCaliber.min, DAMAGE.heCaliber.max);
    if (target.concealed) leth *= DAMAGE.heVsConcealed;
  }
  leth *= DAMAGE.coverFactor[coverRank] ?? 1;
  leth *= DAMAGE.formFactor[target.form ?? 'squad'] ?? 1;
  return Math.max(0, leth);
}

// ---------------------------------------------------------------------------
// 综合：一次直射
// ---------------------------------------------------------------------------

/**
 * 一次「直射」实际打几发。
 *
 * 规则里 `am` 是一次主行动，但一个 6 人班扣扳机的不是一个兵：轻武器按编成件数打，
 * 机炮按点射算。否则一个班每回合只有一次 30% 的判定，打十回合都打不掉对方一个人。
 * 弹药仍按「1 次直射 = 1 发」扣（R-4.6 是抽象发数，不是子弹）。
 */
export function shotsOf(unit, weapon) {
  switch (weapon.kind) {
    case 'rifle':
    case 'lmg':
    case 'gpmg':
    case 'hmg':
    case 'anti_materiel': {
      const n = (unit.weapons ?? [])
        .filter((w) => weaponAmmo(w) === 'small_arms')
        .reduce((a, w) => a + (w.count ?? 1), 0);
      return Math.max(1, Math.min(6, n));
    }
    case 'autocannon':
      return 3;
    case 'agl':
      return 2;
    default:
      return 1;
  }
}

/**
 * 结算一次直射射击，返回「要发生什么」，不改任何状态。
 *
 * @param {object} p
 * @param {object} p.shooter
 * @param {object} p.target
 * @param {object} p.weapon
 * @param {string} p.ammo
 * @param {number} p.rangeHex
 * @param {number} p.coverRank
 * @param {'detected'|'identified'|'last_known'} p.visibility
 * @param {boolean} [p.hasty]
 * @param {object} p.rng
 * @returns {{fired:boolean, hits:number, hit:boolean, pen:boolean, killed:boolean, damaged:boolean, casualties:number, suppression:number, face:string, p:number}}
 */
export function resolveDirectShot({ shooter, target, weapon, ammo, rangeHex, coverRank, visibility, hasty = false, rng }) {
  const p = hitChance({ shooter, target, weapon, rangeHex, coverRank, visibility, hasty });
  const shots = shotsOf(shooter, weapon);
  const out = {
    fired: true,
    shots,
    hits: 0,
    hit: false,
    pen: false,
    killed: false,
    damaged: false,
    casualties: 0,
    suppression: SUPPRESSION.perShot * shots,
    face: 'front',
    p,
  };

  if (p <= 0) return { ...out, fired: false, suppression: 0 };

  const cls = domainOf(target);

  for (let i = 0; i < shots; i += 1) {
    if (!rng.chance(p)) continue;
    out.hits += 1;
    out.suppression += SUPPRESSION.perHit;

    // R-1.4.5：last_known 只能做压制射击——命中只累积压制，不造成任何毁伤
    if (visibility === 'last_known') continue;

    if (cls === 'inf') {
      // 隐蔽步兵挨穿甲弹没有意义（R-2.7）
      if (target.concealed && ammo === 'ap') continue;
      const expect = casualtyExpectation(weapon, coverRank, target);
      const cas = stochasticRound(expect, rng);
      out.casualties += cas;
      out.suppression += cas * SUPPRESSION.perCasualty;
      continue;
    }

    // 车辆 / 空中：走穿甲
    // 只到 detected 时按面积目标结算，不可瞄弱点（R-4.1）→ 一律按正面算
    const face = visibility === 'identified' ? armorFace(target, shooter.pos) : 'front';
    const armor = armorValue(target, face);
    const penChance = penetrationChance(weapon.pen_mm ?? 0, armor, face);
    if (!rng.chance(penChance)) continue;

    out.pen = true;
    out.face = face;
    const kill = DAMAGE.killOnPen[ammo] ?? 0;
    if (rng.chance(kill)) {
      out.killed = true;
      out.suppression += SUPPRESSION.perHit;
      break; // 打爆了就不用继续
    }
    if (DAMAGE.damagedOnPen) out.damaged = true;
  }

  out.hit = out.hits > 0;
  if (out.casualties > 0) out.casualties = Math.min(out.casualties, target.strength ?? out.casualties);
  return out;
}

/**
 * 同格混战（R-4.4）。
 *
 * 「近距离火力 × 人数 × 掩体」。步兵在近距离对装甲有反制手段，装甲对步兵有面杀伤但受建筑限制。
 * 返回每一方的结算结果，由引擎应用。
 *
 * @param {{blue:object[], red:object[], coverRank:number, rng:object}} p
 */
export function resolveCqb({ blue, red, coverRank, rng }) {
  const power = (list) =>
    list.reduce((acc, u) => {
      if (domainOf(u) === 'inf') {
        const at = hasAntiArmor(u) ? 1.6 : 1;
        return acc + (u.strength ?? 1) * 0.35 * at * (1 + coverRank * 0.1);
      }
      // 车辆进不了建筑群，所以掩体只对步兵加权
      return acc + 1.2 * (hasAntiArmor(u) || (u.weapons ?? []).some((w) => w.kind === 'autocannon') ? 1.5 : 1);
    }, 0);

  const pb = power(blue);
  const pr = power(red);
  const total = pb + pr || 1;

  const side = (attackers, defenders, atkPower, defPower) => {
    const risk = atkPower / (atkPower + defPower || 1); // 我方造成伤害的能力占比
    return attackers.map((u) => {
      const r = clamp01(1 - risk); // 被打的程度
      if (domainOf(u) === 'inf') {
        const expect = 1.8 * r * (DAMAGE.formFactor[u.form ?? 'squad'] ?? 1);
        return { unit: u, casualties: stochasticRound(expect, rng), killed: false, suppression: SUPPRESSION.cqb };
      }
      const atgmThreat = defenders.some((d) => domainOf(d) === 'inf' && hasAntiArmor(d));
      const armor = armorValue(u, 'side');
      const p = clamp(0.04 + 0.6 * r * (atgmThreat ? 1 : 0.35) * (armor < 30 ? 1.6 : 1), 0, 0.85);
      return { unit: u, casualties: 0, killed: rng.chance(p), suppression: SUPPRESSION.cqb };
    });
  };

  return {
    power: { blue: pb, red: pr, total },
    blue: side(blue, red, pb, pr),
    red: side(red, blue, pr, pb),
  };
}

// ---------------------------------------------------------------------------
// 间瞄
// ---------------------------------------------------------------------------

/**
 * 间瞄齐射的单格毁伤（R-4.5：齐射按 `1-(1-p)^n` 合成）。
 *
 * @param {object} p
 * @param {object} p.target 落在该格的单位
 * @param {object} p.weapon 火炮武器
 * @param {number} p.rounds 发数
 * @param {number} p.pk 单发命中概率
 * @param {number} p.splashFactor 溅射折减（落点格 = 1）
 * @param {number} p.coverRank
 * @param {object} p.rng
 */
export function resolveIndirectHit({ target, weapon, rounds, pk, splashFactor, coverRank, rng }) {
  const pAtLeastOne = 1 - Math.pow(1 - pk * splashFactor, Math.max(1, rounds));
  const out = { hit: false, casualties: 0, killed: false, damaged: false, suppression: SUPPRESSION.splash * splashFactor, p: pAtLeastOne };
  if (!rng.chance(pAtLeastOne)) return out;
  out.hit = true;

  const cls = domainOf(target);
  if (cls === 'inf') {
    let expect = casualtyExpectation(weapon, coverRank, target) * splashFactor;
    if (target.concealed) expect *= DAMAGE.concealedVsIndirect.damage;
    out.casualties = Math.min(stochasticRound(expect, rng), target.strength ?? 0);
    out.suppression += out.casualties * SUPPRESSION.perCasualty;
    if (target.concealed) out.suppression *= DAMAGE.concealedVsIndirect.suppression;
    return out;
  }

  // 车辆：间瞄靠顶甲与近失，穿深按武器（没有就给一个 HE 等效值）
  const pen = weapon.pen_mm ?? 45;
  const topArmor = Math.max(8, armorValue(target, 'front') * 0.4);
  const pPen = penetrationChance(pen, topArmor, 'front') * splashFactor;
  if (rng.chance(pPen)) {
    if (rng.chance(DAMAGE.killOnPen.he)) out.killed = true;
    else out.damaged = true;
  }
  return out;
}

// ---------------------------------------------------------------------------
// 工具
// ---------------------------------------------------------------------------

export function clamp(v, lo, hi) {
  return v < lo ? lo : v > hi ? hi : v;
}

export function clamp01(v) {
  return clamp(v, 0, 1);
}

/** 按期望值取整：小数部分按概率进位，保持确定性。 */
export function stochasticRound(x, rng) {
  if (!Number.isFinite(x) || x <= 0) return 0;
  const base = Math.floor(x);
  return base + (rng.chance(x - base) ? 1 : 0);
}

/** 两格距离（协议口径，格）。 */
export function distHex(a, b) {
  return distance(a, b);
}
