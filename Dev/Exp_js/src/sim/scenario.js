/**
 * 场景装配：地图 + 编制（ORBAT）→ 一支能上场的部队。
 *
 * 内置三国各一份同档编成（R-6.4：一律外贸型号），以 ORBAT 文档形式给出并走同一套
 * `compileOrbat` 校验（预算 / 单类 / 单型号上限 / 强制要素 / 连排编组，R-6.2）。
 * 也可传入自定义 `blueOrbat` / `redOrbat`；非法编制在装配前被拒。
 *
 * 初始部署按 R-1.5 落在各自的进场区（南 6 行 / 北 6 行）。规则说部署命令由 bot
 * 在第一帧下达，这里先给一个**确定性摆位**当"进场区集结"，第 1 回合 delay=0，
 * bot 有整整一回合把它挪到想去的格子上。
 *
 * 无人机**开局不在图上**：ORBAT 的 `uav_stock` 进 `uav_stock`（R-2.9），
 * 放飞后才变成单位。战机池与反炮兵雷达是场外资产，从想定 config 读，缺省 2 架 / ACM 55 / 每方 1 座。
 */

import { loadCatalog } from '../data/catalog.js';
import { createEngine } from './engine.js';
import { loadMap, inMap } from './map.js';
import { compileOrbat } from './orbat.js';
import { key, distance } from '../protocol/hex.js';
import { AIR, DEPLOY } from './tuning.js';
import {
  zonePlacementContext, placeInZone, resolveDeploymentTargets,
  validateZoneTarget, facingToward,
} from './scenarioSpec.js';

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
    jammer: 'cn_ew_jammer',
    detector: 'cn_ew_detector',
    sam: 'cn_fm90',
    fighters: 'cn_fighter',
    cbRadar: 'cn_cb_radar',
    /** 操作组 + 它能放的型号 + 库存架数 */
    operators: [{ op: 'cn_uav_operator_ch4', uav: 'cn_ch4', n: 1 }],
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
    jammer: 'us_ew_jammer',
    detector: 'us_ew_detector',
    sam: 'us_mshorad',
    fighters: 'us_fighter',
    cbRadar: 'us_cb_radar',
    operators: [
      { op: 'us_uav_operator_mq9b', uav: 'us_mq9b', n: 1 },
      { op: 'us_uav_operator_rq20', uav: 'us_rq20', n: 2 },
    ],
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
    jammer: 'ru_ew_jammer',
    detector: 'ru_ew_detector',
    sam: 'ru_pantsir_s1',
    fighters: 'ru_fighter',
    cbRadar: 'ru_cb_radar',
    operators: [{ op: 'ru_uav_operator_orion', uav: 'ru_orion_e', n: 1 }],
  },
});

/**
 * 把内置编成转成一份 ORBAT 文档（id 不带侧别前缀，装配时按 side prefix 映射）。
 * 结构与 `src/sim/orbat.js` 顶部注释一致。
 */
export function rosterOrbat(country) {
  const r = ROSTERS[country];
  if (!r) throw new Error(`未知来源国 ${country}`);
  const units = [
    { id: 'hq', kind: r.hq },
    { id: 'arty', kind: r.arty },
    { id: 'supply', kind: r.supply },
    { id: 'jam', kind: r.jammer },
    { id: 'det', kind: r.detector },
    { id: 'sam', kind: r.sam },
    { id: 'recon', kind: r.recon },
  ];
  r.operators.forEach((o, i) => units.push({ id: `op${i + 1}`, kind: o.op }));

  const companies = [];
  for (const coId of ['c1', 'c2', 'c3']) {
    const a = `${coId}-a`;
    const b = `${coId}-b`;
    const ifv = `${coId}-ifv`;
    units.push(
      { id: `${coId}hq`, kind: r.coHq },
      { id: a, kind: r.squad },
      { id: b, kind: r.squad },
      { id: ifv, kind: r.ifv },
    );
    companies.push({
      id: coId,
      hq: `${coId}hq`,
      units: [a, b, ifv],
      platoons: [
        { id: 'p1', units: [a, b] },
        { id: 'p2', units: [ifv] },
      ],
    });
  }
  units.push({ id: 'tk1', kind: r.tank }, { id: 'tk2', kind: r.tank });
  companies[0].units.push('tk1', 'tk2');
  companies[0].platoons.push({ id: 'p3', units: ['tk1', 'tk2'] });

  const uav_stock = {};
  for (const o of r.operators) uav_stock[o.uav] = (uav_stock[o.uav] ?? 0) + o.n;

  return {
    version: 1,
    country,
    units,
    companies,
    ...(Object.keys(uav_stock).length ? { uav_stock } : {}),
  };
}

/**
 * 装配一局。
 *
 * @param {object} p
 * @param {string} [p.mapId]      地图 id，默认 c01-burghaun
 * @param {object} [p.map]        直接传入 createMap() 产出的地图（测试/自定义图用，优先于 mapId）
 * @param {'CN'|'US'|'RU'} [p.blueCountry]
 * @param {'CN'|'US'|'RU'} [p.redCountry]
 * @param {object} [p.blueOrbat]  自定义蓝方 ORBAT 文档（缺省用 blueCountry 的内置编成）
 * @param {object} [p.redOrbat]   自定义红方 ORBAT 文档（缺省用 redCountry 的内置编成）
 * @param {number|string} [p.seed]
 * @param {string} [p.mapDir]
 * @param {'contested'|'blue'|'red'} [p.airControl] 制空归属（R-4.5）
 * @param {number} [p.fighters] 每方战机池规模，默认 2
 * @param {number} [p.acm] 每方 ACM，默认 55
 * @param {number} [p.radars] 每方反炮兵雷达座数，默认 1
 */
export function createScenario({
  mapId = 'c01-burghaun',
  map: providedMap,
  blueCountry = 'CN',
  redCountry = 'RU',
  blueOrbat,
  redOrbat,
  blueDeployment,
  redDeployment,
  seed = 1,
  mapDir,
  airControl = 'contested',
  fighters = AIR.defaultPool,
  acm = AIR.defaultAcm,
  radars = 1,
} = {}) {
  const catalog = loadCatalog();
  const map = providedMap ?? loadMap(mapId, mapDir ? { dir: mapDir } : {});
  // 地图文件可以带一份 `config` 覆盖想定缺省值；现有地图都没有这个键
  const mapCfg = map.raw?.config ?? {};

  const blueCompiled = compileOrbat(blueOrbat ?? rosterOrbat(blueCountry), { catalog });
  const redCompiled = compileOrbat(redOrbat ?? rosterOrbat(redCountry), { catalog });

  const blue = buildSide({ catalog, map, side: 'blue', prefix: 'b', orbat: blueCompiled, deployment: blueDeployment });
  const red = buildSide({ catalog, map, side: 'red', prefix: 'r', orbat: redCompiled, deployment: redDeployment });

  const uavStock = {
    blue: { ...blueCompiled.uavStock },
    red: { ...redCompiled.uavStock },
  };
  const uavCatalog = {};
  for (const model of new Set([...Object.keys(uavStock.blue), ...Object.keys(uavStock.red)])) {
    const cat = catalog.get(model);
    if (cat) uavCatalog[model] = cat;
  }

  const engineConfig = {
    air_control: mapCfg.air_control ?? airControl,
    air: {
      blue: { fighters: mapCfg.blue_fighters ?? fighters, acm: mapCfg.blue_acm ?? acm },
      red: { fighters: mapCfg.red_fighters ?? fighters, acm: mapCfg.red_acm ?? acm },
    },
    radars: buildRadars({ mapCfg, radars, blueCountry, redCountry }),
    uavStock,
    uavCatalog,
    mixed: { blue: blueCompiled.mixed, red: redCompiled.mixed },
    catalog,
  };

  const engine = createEngine({ map, blue, red, seed, config: engineConfig });
  if (map.scenario) {
    engine.scenarioMode = map.scenario.mode ?? 'contested';
    engine.scenarioWin = map.scenario.win_condition ?? null;
  }
  return {
    engine,
    map,
    catalog,
    blue,
    red,
    uavStock,
    orbat: { blue: blueCompiled.summary, red: redCompiled.summary },
    config: { mapId: map.id, blueCountry, redCountry, seed, ...engineConfig },
  };
}

/** 反炮兵雷达点位（R-4.8：场外资产，点位不下发）。每方 `radars` 座，缺省 1。 */
function buildRadars({ mapCfg, radars, blueCountry, redCountry }) {
  const out = [];
  for (const [side, country] of [['blue', blueCountry], ['red', redCountry]]) {
    const n = mapCfg[`${side}_radars`] ?? radars;
    const model = ROSTERS[country]?.cbRadar ?? null;
    for (let i = 1; i <= n; i += 1) {
      out.push({ id: `CBR-${side === 'blue' ? 'B' : 'R'}${i}`, side, name: model, mobile: false, camouflaged: false });
    }
  }
  return out;
}

/** 造一侧的全部单位，并完成进场区摆位。 */
export function buildSide({ catalog, map, side, country, prefix, orbat, deployment }) {
  const compiled = orbat ?? compileOrbat(rosterOrbat(country), { catalog });
  const units = [];
  const used = new Map(); // hexKey → 计数，做堆叠约束
  const seenIds = new Set();
  const ctx = zonePlacementContext(map, side);

  const mapId = (raw) => (raw.startsWith(`${prefix}-`) ? raw : `${prefix}-${raw}`);

  for (const entry of compiled.units) {
    const id = mapId(entry.id);
    if (seenIds.has(id)) throw new Error(`ORBAT 单位 id 映射到场景后重复：${id}`);
    seenIds.add(id);
    const cat = entry.cat ?? catalog.must(entry.kind);
    const u = {
      id,
      side,
      kind: entry.kind,
      cat,
      co: entry.co ?? null,
      weapons: resolveWeapons(catalog, cat),
      ...(cat.strength !== undefined ? { form: 'squad', parent: null, strength: cat.strength } : {}),
      ammo: { ...(cat.ammo_base ?? {}) },
      ...(cat.supply
        ? { supply: { ...cat.supply }, supply_max_targets: cat.role === 'battalion_hq' ? 1 : 3 }
        : {}),
      posture: 'combat',
      facing: side === 'blue' ? 0 : 180,
      depth: depthFor(cat),
    };
    if (!ctx && !deployment) {
      u.pos = placeUnit({ map, u, side, depth: depthFor(cat), index: units.length, total: compiled.units.length, used });
      const k = key(u.pos);
      used.set(k, (used.get(k) ?? 0) + 1);
    }
    units.push(u);
  }

  if (ctx || (deployment && Object.keys(deployment).length > 0)) {
    if (!ctx) throw new Error(`${side} 方地图没有想定初始区域多边形，无法使用赛前部署文件`);
    const specified = resolveDeploymentTargets(units, side, prefix, deployment);
    const byId = new Map(units.map((u) => [u.id, u]));
    const ids = [...specified.keys()].sort();
    for (const id of ids) {
      const u = byId.get(id);
      const pos = specified.get(id);
      validateZoneTarget(map, side, u, pos, ctx);
      if ((used.get(key(pos)) ?? 0) >= 3) throw new Error(`${side} 方部署格 [${pos}] 堆叠超限`);
      u.pos = pos;
      used.set(key(pos), (used.get(key(pos)) ?? 0) + 1);
    }
    for (let i = 0; i < compiled.units.length; i += 1) {
      const u = units[i];
      if (!specified.has(u.id)) {
        u.pos = placeInZone(map, u, ctx, u.depth, i, compiled.units.length, used);
        used.set(key(u.pos), (used.get(key(u.pos)) ?? 0) + 1);
      }
    }
    for (const u of units) {
      delete u.depth;
      u.facing = facingToward(u.pos, ctx.enemyCent);
    }
  } else {
    for (const u of units) delete u.depth;
  }
  return units;
}

/** 进场区确定性摆位的深度档：步兵/侦察靠前，装甲居中，指挥与支援靠后。 */
function depthFor(cat) {
  if (cat.class === 'infantry' || cat.class === 'recon') return 2;
  if (cat.class === 'armor') return 1;
  if (cat.class === 'support' && cat.role === 'sam') return 1;
  return 0;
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
 * 进场区摆位（R-1.5：南 6 行 / 北 6 行）。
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
    for (let d = 0; d < DEPLOY.entryRows; d += 1) {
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
