/**
 * 场景装配：地图 + 编制 → 一支能上场的部队。
 *
 * 编制（ORBAT）按 R-6.1「营级战斗队」的骨架：营部 1 + 3 个机动连（各 1 连部 +
 * 2 步枪班 + 1 步战车）+ 坦克排 + 火力支援 + 侦察 + 补给。约 19 个基层单位一侧，
 * 远低于 R-6.2 的 100 上限——M2 阶段先把机制跑通，编制平衡是下一步。
 *
 * 初始部署按 R-1.5 落在各自的进场区（南 3 行 / 北 3 行）。规则说部署命令由 bot
 * 在第一帧下达，这里先给一个**确定性摆位**当"进场区集结"，第 1 回合 delay=0，
 * bot 有整整一回合把它挪到想去的格子上。
 */

import { loadCatalog } from '../data/catalog.js';
import { createEngine } from './engine.js';
import { loadMap, inMap } from './map.js';
import { key, distance } from '../protocol/hex.js';

/** 三国各一套同档编成（R-6.4：一律外贸型号）。 */
export const ROSTERS = Object.freeze({
  CN: {
    hq: 'cn_battalion_hq',
    coHq: 'cn_company_hq',
    squad: 'cn_rifle_squad',
    supportSquad: 'cn_support_squad',
    recon: 'cn_recon_squad',
    ifv: 'cn_vn1',
    tank: 'cn_vt4',
    arty: 'cn_plz52',
    supply: 'cn_supply_truck',
    uav: 'cn_ch4',
  },
  US: {
    hq: 'us_battalion_hq',
    coHq: 'us_company_hq',
    squad: 'us_rifle_squad',
    supportSquad: 'us_support_squad',
    recon: 'us_recon_squad',
    ifv: 'us_m2a3',
    tank: 'us_m1a2t',
    arty: 'us_m109a7',
    supply: 'us_supply_truck',
    uav: 'us_mq9b',
  },
  RU: {
    hq: 'ru_battalion_hq',
    coHq: 'ru_company_hq',
    squad: 'ru_rifle_squad',
    supportSquad: 'ru_support_squad',
    recon: 'ru_recon_squad',
    ifv: 'ru_bmp3m',
    tank: 'ru_t90ms',
    arty: 'ru_2s19m2',
    supply: 'ru_supply_truck',
    uav: 'ru_orion_e',
  },
});

/** 一份编成的「条目」：型号 + 编入哪个连 + 进场深度（0 最靠后，2 最靠前）。 */
function rosterEntries(country) {
  const r = ROSTERS[country];
  if (!r) throw new Error(`未知来源国 ${country}`);
  const out = [
    { kind: r.hq, co: null, depth: 0, tag: 'hq' },
    { kind: r.arty, co: null, depth: 0, tag: 'arty' },
    { kind: r.supply, co: null, depth: 0, tag: 'supply' },
    { kind: r.recon, co: null, depth: 2, tag: 'recon' },
    { kind: r.uav, co: null, depth: 0, tag: 'uav' },
  ];
  for (const co of ['c1', 'c2', 'c3']) {
    out.push({ kind: r.coHq, co, depth: 0, tag: `${co}hq` });
    out.push({ kind: r.squad, co, depth: 2, tag: `${co}-a` });
    out.push({ kind: r.squad, co, depth: 2, tag: `${co}-b` });
    out.push({ kind: r.ifv, co, depth: 1, tag: `${co}-ifv` });
  }
  out.push({ kind: r.tank, co: 'c1', depth: 1, tag: 'tk1' });
  out.push({ kind: r.tank, co: 'c1', depth: 1, tag: 'tk2' });
  return out;
}

/**
 * 装配一局。
 *
 * @param {object} p
 * @param {string} [p.mapId]      地图 id，默认 c01-burghaun
 * @param {'CN'|'US'|'RU'} [p.blueCountry]
 * @param {'CN'|'US'|'RU'} [p.redCountry]
 * @param {number|string} [p.seed]
 * @param {string} [p.mapDir]
 */
export function createScenario({ mapId = 'c01-burghaun', blueCountry = 'CN', redCountry = 'RU', seed = 1, mapDir } = {}) {
  const catalog = loadCatalog();
  const map = loadMap(mapId, mapDir ? { dir: mapDir } : {});

  const blue = buildSide({ catalog, map, side: 'blue', country: blueCountry, prefix: 'b' });
  const red = buildSide({ catalog, map, side: 'red', country: redCountry, prefix: 'r' });

  const engine = createEngine({ map, blue, red, seed });
  return { engine, map, catalog, blue, red, config: { mapId, blueCountry, redCountry, seed } };
}

/** 造一侧的全部单位，并完成进场区摆位。 */
export function buildSide({ catalog, map, side, country, prefix }) {
  const units = [];
  const used = new Map(); // hexKey → 计数，做堆叠约束

  for (const entry of rosterEntries(country)) {
    const cat = catalog.must(entry.kind);
    const id = `${prefix}-${entry.tag}`;
    const u = {
      id,
      side,
      kind: entry.kind,
      cat,
      co: entry.co,
      weapons: resolveWeapons(catalog, cat),
      ...(cat.strength !== undefined ? { form: 'squad', parent: null, strength: cat.strength } : {}),
      ammo: { ...(cat.ammo_base ?? {}) },
      ...(cat.supply ? { supply: { ...cat.supply }, supply_max_targets: cat.class === 'hq' && entry.tag === 'hq' ? 1 : 3 } : {}),
      posture: 'combat',
      facing: side === 'blue' ? 0 : 180,
    };
    u.pos = placeUnit({ map, u, side, depth: entry.depth, index: units.length, total: 19, used });
    const k = key(u.pos);
    used.set(k, (used.get(k) ?? 0) + 1);
    units.push(u);
  }
  return units;
}

/** 把 catalog 里的武器引用解析成完整武器对象（班组带件数，平台默认 1 件）。 */
function resolveWeapons(catalog, cat) {
  const list = cat.weapons ?? [];
  const out = [];
  for (const w of list) {
    if (typeof w === 'string') {
      const def = catalog.get(w);
      if (def) out.push({ ...def, count: 1 });
    } else if (w && typeof w === 'object') {
      const def = catalog.get(w.weapon);
      if (def) out.push({ ...def, count: w.count ?? 1 });
    }
  }
  return out;
}

/**
 * 进场区摆位（R-1.5：南 3 行 / 北 3 行）。
 *
 * `depth` 0 = 最靠后（营部、炮兵），2 = 最靠前（步兵班）。同深度按列均摊，
 * 保证同一张图同一编成摆出来的位置逐字节一致（R-3.6 确定性）。
 */
function placeUnit({ map, u, side, depth, index, total, used }) {
  const rows = map.grid.rows;
  const cols = map.grid.cols;
  const row = side === 'blue' ? depth : rows - 1 - depth;

  const colHint = Math.round(3 + ((cols - 6) * (index + 0.5)) / total);
  const foot = Boolean(u.form);
  const amphibious = Boolean(u.cat?.mobility?.amphibious);

  const candidates = [];
  for (let dc = 0; dc < cols; dc += 1) {
    for (let d = 0; d < 3; d += 1) {
      const r = side === 'blue' ? d : rows - 1 - d;
      for (const c of [colHint - dc, colHint + dc]) {
        if (c < 0 || c >= cols) continue;
        candidates.push([c, r]);
      }
    }
  }
  // 深度优先：先找同深度的空位，再往前后各挪一行
  candidates.sort((a, b) => {
    const da = Math.abs(a[1] - row);
    const db = Math.abs(b[1] - row);
    return da - db || Math.abs(a[0] - colHint) - Math.abs(b[0] - colHint) || a[0] - b[0] || a[1] - b[1];
  });

  for (const p of candidates) {
    if (!inMap(map, p)) continue;
    if (!Number.isFinite(map.moveCost(p, { amphibious, foot }))) continue;
    if ((used.get(key(p)) ?? 0) >= 3) continue;
    return p;
  }
  // 兜底：整片进场区都不可用就放最靠后一行（不该发生，但要有个确定性结果）
  return [Math.min(cols - 1, Math.floor(cols / 2)), row];
}

/** 调试用：列出双方初始部署，确认没人落在水里。 */
export function describeDeployment(units) {
  return units.map((u) => `${u.id.padEnd(10)} ${u.kind.padEnd(18)} @ [${u.pos[0]},${u.pos[1]}]`);
}

/**
 * 找一个离目标最近的己方单位（bot 用得上）。
 * @param {object[]} units
 * @param {[number,number]} target
 * @param {string} side
 */
export function nearestUnit(units, target, side) {
  let best = null;
  let bestD = Infinity;
  for (const u of units) {
    if (u.side !== side || u.destroyed) continue;
    const d = distance(u.pos, target);
    if (d < bestD) {
      bestD = d;
      best = u;
    }
  }
  return best;
}
