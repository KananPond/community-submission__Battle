/**
 * 编制（ORBAT）解析、校验与混编乘数（RULES §6）。
 *
 * orbat.json 的结构（只定义编成，不含初始部署，R-6.1）：
 *
 *   {
 *     "version": 1,
 *     "side": "blue",                 // 可选元数据
 *     "country": "CN",                // 可选元数据；允许混编，不参与裁决
 *     "units": [                      // 基层单位清单；id 唯一，kind 指向装备目录
 *       { "id": "hq", "kind": "cn_battalion_hq" },
 *       { "id": "c1hq", "kind": "cn_company_hq" },
 *       { "id": "c1-a", "kind": "cn_rifle_squad" }
 *     ],
 *     "companies": [                  // 连 / 排编组
 *       {
 *         "id": "c1",
 *         "hq": "c1hq",               // 必须是 company_hq 单位
 *         "units": ["c1-a", "c1-b"],  // 编入本连的单位，不含 hq
 *         "platoons": [               // 可选：排编组，成员须在本连 units 内
 *           { "id": "p1", "units": ["c1-a"] }
 *         ]
 *       }
 *     ],
 *     "uav_stock": { "cn_ch4": 1 }    // 无人机平台库存：计预算、计单型号上限，不计入 100 单位上限
 *   }
 *
 * 校验结果始终是数据（`{ ok, errors, summary }`），不抛异常；`compileOrbat` 才把
 * 非法编制变成异常（供场景装配等入口用）。错误码沿用协议层的 `ERR`。
 */

import { loadCatalog } from '../data/catalog.js';
import { ERR, Errors, isPlainObject, isInt } from '../protocol/errors.js';
import { SIDE, UNIT_CLASS, isEnum, enumHint } from '../protocol/enums.js';
import { MIXED, ORBAT } from './tuning.js';

export const ORBAT_VERSION = 1;

const SUPPORTISH_CLASSES = Object.freeze(['support', 'hq']);

/** 这个目录条目是不是无人机平台（库存资源，不是上图的编制单位）。 */
export function isUavPlatform(cat) {
  if (!cat) return false;
  if (cat.role === 'uav' || cat.role === 'recon_uav') return true;
  return cat.layer === 'platforms' && cat.class === 'recon' && cat.sensor === 'air';
}

/**
 * 混编乘数（R-6.3）：
 *   M = (F − 1) × (1 + β·R)
 *   K = max(K_floor, 1 − m·M)
 *
 * @param {object} p
 * @param {number} p.F 来源国数（1~3）
 * @param {number} p.R 支保单位占比（0~1；支援 + 营部后勤）
 * @returns {{F:number, R:number, M:number, K:number}}
 */
export function computeMixed({ F = 1, R = 0 } = {}) {
  const f = Number.isFinite(F) ? Math.max(0, F) : 1;
  const r = Number.isFinite(R) ? Math.max(0, R) : 0;
  const M = f <= 1 ? 0 : (f - 1) * (1 + MIXED.beta * r);
  const K = Math.max(MIXED.floor, 1 - MIXED.m * M);
  return { F: f, R: r, M, K };
}

function resolveLimits(limits) {
  if (!limits) return ORBAT;
  return {
    ...ORBAT,
    ...limits,
    classCaps: { ...ORBAT.classCaps, ...(limits.classCaps ?? {}) },
  };
}

function emptyClassStats() {
  const out = {};
  for (const cls of UNIT_CLASS) out[cls] = { count: 0, costUsd: 0 };
  return out;
}

function analyze(doc, catalog, limits) {
  const errs = new Errors();
  const classStats = emptyClassStats();
  const unitById = new Map();
  const modelCounts = new Map();
  const countries = new Set();
  const uavStock = {};
  let totalCost = 0;
  let uavCostUsd = 0;

  if (!isPlainObject(doc)) {
    errs.add(ERR.TYPE, '$', 'ORBAT 必须是对象');
    return { errs, summary: null, compiled: null };
  }
  if (doc.deployment !== undefined) {
    errs.add(ERR.SCHEMA, '$.deployment', 'ORBAT 只定义编成，不含初始部署（R-6.1）');
  }
  if (!isInt(doc.version) || doc.version < 1) {
    errs.add(ERR.RANGE, '$.version', 'version 必须是 ≥1 的整数');
  } else if (doc.version !== ORBAT_VERSION) {
    errs.add(ERR.VERSION, '$.version', `ORBAT version 必须是 ${ORBAT_VERSION}，收到 ${doc.version}`);
  }
  if (doc.side !== undefined && !isEnum(doc.side, SIDE)) {
    errs.add(ERR.ENUM, '$.side', `side 必须是 ${enumHint(SIDE)}`);
  }
  if (doc.country !== undefined && (typeof doc.country !== 'string' || doc.country.length === 0)) {
    errs.add(ERR.TYPE, '$.country', 'country 必须是非空字符串（混编可省略）');
  }
  if (!Array.isArray(doc.units)) {
    errs.add(ERR.TYPE, '$.units', 'units 必须是数组');
    return { errs, summary: null, compiled: null };
  }
  if (doc.companies === undefined) {
    errs.add(ERR.MISSING, '$.companies', '缺少 companies（至少 1 个机动连）');
  } else if (!Array.isArray(doc.companies)) {
    errs.add(ERR.TYPE, '$.companies', 'companies 必须是数组');
  }
  const companiesRaw = Array.isArray(doc.companies) ? doc.companies : [];

  // —— 单位清单 ——
  doc.units.forEach((raw, i) => {
    const p = `$.units[${i}]`;
    if (!isPlainObject(raw)) {
      errs.add(ERR.TYPE, p, '单位必须是对象');
      return;
    }
    if ('pos' in raw || 'hex' in raw || 'deploy' in raw) {
      errs.add(ERR.SCHEMA, p, 'ORBAT 不含初始部署（R-6.1）');
    }
    const idOk = typeof raw.id === 'string' && raw.id.length > 0;
    const dupId = idOk && unitById.has(raw.id);
    if (!idOk) {
      errs.add(ERR.MISSING, `${p}.id`, '缺少 id');
    } else if (dupId) {
      errs.add(ERR.DUPLICATE, `${p}.id`, `单位 id 重复：${raw.id}`);
    }
    if (typeof raw.kind !== 'string' || raw.kind.length === 0) {
      errs.add(ERR.MISSING, `${p}.kind`, '缺少 kind');
      return;
    }
    const cat = catalog.get(raw.kind);
    if (!cat) {
      errs.add(ERR.UNKNOWN_REF, `${p}.kind`, `目录里没有型号：${raw.kind}`);
      return;
    }
    if (cat.layer === 'weapons') {
      errs.add(ERR.INCONSISTENT, `${p}.kind`, `武器条目不能作为编制单位：${raw.kind}`);
      return;
    }
    if (cat.available === 0) {
      errs.add(ERR.INCONSISTENT, `${p}.kind`, `场外资产不进 ORBAT：${raw.kind}`);
      return;
    }
    if (isUavPlatform(cat)) {
      errs.add(ERR.INCONSISTENT, `${p}.kind`, `无人机平台条目请放进 uav_stock：${raw.kind}`);
      return;
    }
    if (!idOk || dupId) return;

    const entry = { id: raw.id, kind: raw.kind, cat };
    unitById.set(raw.id, entry);
    modelCounts.set(raw.kind, (modelCounts.get(raw.kind) ?? 0) + 1);
    const cls = classStats[cat.class];
    if (cls) {
      cls.count += 1;
      cls.costUsd += cat.cost_usd;
    }
    countries.add(cat.country);
    totalCost += cat.cost_usd;
  });

  // —— 无人机平台库存 ——
  if (doc.uav_stock !== undefined) {
    if (!isPlainObject(doc.uav_stock)) {
      errs.add(ERR.TYPE, '$.uav_stock', 'uav_stock 必须是 {型号id: 架数}');
    } else {
      for (const [model, n] of Object.entries(doc.uav_stock)) {
        const p = `$.uav_stock.${model}`;
        if (!isInt(n) || n < 0) {
          errs.add(ERR.RANGE, p, '架数必须是 ≥0 的整数');
          continue;
        }
        const cat = catalog.get(model);
        if (!cat) {
          errs.add(ERR.UNKNOWN_REF, p, `目录里没有型号：${model}`);
          continue;
        }
        if (!isUavPlatform(cat)) {
          errs.add(ERR.INCONSISTENT, p, `不是无人机平台条目：${model}`);
          continue;
        }
        if (cat.available === 0) {
          errs.add(ERR.INCONSISTENT, p, `场外资产不进 ORBAT：${model}`);
          continue;
        }
        if (n === 0) continue;
        uavStock[model] = (uavStock[model] ?? 0) + n;
        modelCounts.set(model, (modelCounts.get(model) ?? 0) + n);
        const cls = classStats[cat.class];
        if (cls) cls.costUsd += n * cat.cost_usd;
        countries.add(cat.country);
        totalCost += n * cat.cost_usd;
        uavCostUsd += n * cat.cost_usd;
      }
    }
  }

  // —— 单型号上限（catalog.available）——
  for (const [kind, n] of modelCounts) {
    const cat = catalog.get(kind);
    if (cat && n > cat.available) {
      errs.add(ERR.OVERSIZE, '$.units', `型号 ${kind} 数量 ${n} 超过可用量 ${cat.available}`);
    }
  }

  // —— 单类上限（数量 / 造价）——
  for (const cls of UNIT_CLASS) {
    const st = classStats[cls];
    const cap = limits.classCaps?.[cls];
    if (!cap) continue;
    if (st.count > cap.count) {
      errs.add(ERR.OVERSIZE, '$.units', `兵种类 ${cls} 数量 ${st.count} 超过上限 ${cap.count}`);
    }
    if (st.costUsd > cap.costUsd) {
      errs.add(ERR.OVERSIZE, '$.units', `兵种类 ${cls} 造价 ${st.costUsd} 超过上限 ${cap.costUsd}`);
    }
  }

  // —— 总量 / 预算 ——
  if (doc.units.length > limits.maxUnits) {
    errs.add(ERR.OVERSIZE, '$.units', `单位总数 ${doc.units.length} 超过上限 ${limits.maxUnits}`);
  }
  if (totalCost > limits.budgetUsd) {
    errs.add(ERR.OVERSIZE, '$', `总造价 ${totalCost} USD 超过预算上限 ${limits.budgetUsd} USD`);
  }

  // —— 连 / 排编组 ——
  const assignedCo = new Map();
  const companyIds = new Set();
  const usedHqs = new Set();
  companiesRaw.forEach((raw, i) => {
    const p = `$.companies[${i}]`;
    if (!isPlainObject(raw)) {
      errs.add(ERR.TYPE, p, '连队必须是对象');
      return;
    }
    const cid = typeof raw.id === 'string' && raw.id.length > 0 ? raw.id : null;
    if (!cid) errs.add(ERR.MISSING, `${p}.id`, '缺少连队 id');
    else if (companyIds.has(cid)) errs.add(ERR.DUPLICATE, `${p}.id`, `连队 id 重复：${cid}`);
    else companyIds.add(cid);

    const hqId = typeof raw.hq === 'string' && raw.hq.length > 0 ? raw.hq : null;
    if (!hqId) {
      errs.add(ERR.MISSING, `${p}.hq`, '缺少连部 id');
    } else {
      const hqUnit = unitById.get(hqId);
      if (!hqUnit) {
        errs.add(ERR.UNKNOWN_REF, `${p}.hq`, `连部引用了不存在的单位：${hqId}`);
      } else {
        if (hqUnit.cat.role !== 'company_hq') {
          errs.add(ERR.INCONSISTENT, `${p}.hq`, `连部必须是 company_hq 单位：${hqId}（实际 role=${hqUnit.cat.role}）`);
        }
        if (usedHqs.has(hqId)) errs.add(ERR.DUPLICATE, `${p}.hq`, `连部被多个连队引用：${hqId}`);
        else usedHqs.add(hqId);
        if (cid) assignedCo.set(hqId, cid);
      }
    }

    if (!Array.isArray(raw.units)) {
      errs.add(ERR.TYPE, `${p}.units`, '连队 units 必须是数组');
    } else {
      const members = new Set();
      raw.units.forEach((uid, k) => {
        const pu = `${p}.units[${k}]`;
        if (typeof uid !== 'string' || uid.length === 0) {
          errs.add(ERR.TYPE, pu, '成员必须是单位 id 字符串');
          return;
        }
        const unit = unitById.get(uid);
        if (!unit) {
          errs.add(ERR.UNKNOWN_REF, pu, `连队成员不存在：${uid}`);
          return;
        }
        if (hqId && uid === hqId) {
          errs.add(ERR.INCONSISTENT, pu, '连部放在 hq 字段，不要重复放进 units');
          return;
        }
        if (members.has(uid)) {
          errs.add(ERR.DUPLICATE, pu, `连队内成员重复：${uid}`);
          return;
        }
        if (assignedCo.has(uid)) {
          errs.add(ERR.INCONSISTENT, pu, `单位不能同时属于多个连队：${uid}`);
          return;
        }
        if (unit.cat.role === 'company_hq') {
          errs.add(ERR.INCONSISTENT, pu, `连部不能编入其它连队 units：${uid}`);
          return;
        }
        members.add(uid);
        if (cid) assignedCo.set(uid, cid);
      });

      if (raw.platoons !== undefined) {
        if (!Array.isArray(raw.platoons)) {
          errs.add(ERR.TYPE, `${p}.platoons`, 'platoons 必须是数组');
        } else {
          const platoonIds = new Set();
          const platoonUnits = new Set();
          raw.platoons.forEach((pl, j) => {
            const pp = `${p}.platoons[${j}]`;
            if (!isPlainObject(pl)) {
              errs.add(ERR.TYPE, pp, '排必须是对象');
              return;
            }
            const pid = typeof pl.id === 'string' && pl.id.length > 0 ? pl.id : null;
            if (!pid) errs.add(ERR.MISSING, `${pp}.id`, '缺少排 id');
            else if (platoonIds.has(pid)) errs.add(ERR.DUPLICATE, `${pp}.id`, `排 id 在连内重复：${pid}`);
            else platoonIds.add(pid);
            if (!Array.isArray(pl.units) || pl.units.length === 0) {
              errs.add(ERR.RANGE, `${pp}.units`, '排必须有 ≥1 个单位');
              return;
            }
            pl.units.forEach((uid, k) => {
              const pu = `${pp}.units[${k}]`;
              if (typeof uid !== 'string' || uid.length === 0) {
                errs.add(ERR.TYPE, pu, '成员必须是单位 id 字符串');
                return;
              }
              if (!unitById.has(uid)) {
                errs.add(ERR.UNKNOWN_REF, pu, `排成员不存在：${uid}`);
                return;
              }
              if (!members.has(uid)) {
                errs.add(ERR.INCONSISTENT, pu, `排成员必须属于本连 units：${uid}`);
                return;
              }
              if (platoonUnits.has(uid)) {
                errs.add(ERR.DUPLICATE, pu, `单位重复编入多个排：${uid}`);
                return;
              }
              platoonUnits.add(uid);
            });
          });
        }
      }
    }
  });

  // —— 强制要素（R-6.2）——
  const units = [...unitById.values()];
  const roleCount = (role) => units.filter((u) => u.cat.role === role).length;
  const classCount = (cls) => classStats[cls]?.count ?? 0;
  const totalUnits = units.length;

  const battalionHq = roleCount('battalion_hq');
  if (battalionHq === 0) errs.add(ERR.MISSING, '$.units', '缺少营部（battalion_hq）');
  else if (battalionHq > 1) errs.add(ERR.INCONSISTENT, '$.units', `营部只能有 1 个，实际 ${battalionHq} 个`);

  if (companiesRaw.length === 0) errs.add(ERR.MISSING, '$.companies', '至少需要 1 个机动连');
  if (roleCount('supply') === 0) errs.add(ERR.MISSING, '$.units', '至少需要 1 辆补给车（role=supply）');
  if (classCount('recon') === 0) errs.add(ERR.MISSING, '$.units', '至少需要 1 个侦察单位（class=recon）');

  const infantryCount = classCount('infantry');
  const infantryRatio = totalUnits > 0 ? infantryCount / totalUnits : 0;
  if (totalUnits > 0 && infantryRatio + 1e-9 < limits.minInfantryRatio) {
    errs.add(
      ERR.INCONSISTENT,
      '$.units',
      `步兵比例 ${infantryRatio.toFixed(3)} 低于下限 ${limits.minInfantryRatio}`,
    );
  }

  const detectors = roleCount('ew_detector');
  const jammers = roleCount('ew_jammer');
  if (detectors > jammers) {
    errs.add(ERR.INCONSISTENT, '$.units', `探测组数量 ${detectors} 不得超过干扰组数量 ${jammers}`);
  }

  // —— 摘要与混编乘数 ——
  const supportish = classStats.support.count + classStats.hq.count;
  const R = totalUnits > 0 ? supportish / totalUnits : 0;
  const mixed = computeMixed({ F: countries.size, R });
  const byCountry = {};
  for (const u of units) byCountry[u.cat.country] = (byCountry[u.cat.country] ?? 0) + 1;

  const summary = {
    unitCount: totalUnits,
    costUsd: totalCost,
    uavCostUsd,
    byClass: Object.fromEntries(UNIT_CLASS.map((cls) => [cls, { ...classStats[cls] }])),
    byCountry,
    byModel: Object.fromEntries([...modelCounts.entries()].sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))),
    countries: [...countries].sort(),
    companies: companiesRaw.length,
    infantryCount,
    infantryRatio,
    uavStock: { ...uavStock },
    mixed,
  };

  let compiled = null;
  if (errs.ok) {
    compiled = {
      doc,
      units: units.map((u) => ({
        id: u.id,
        kind: u.kind,
        cat: u.cat,
        co: assignedCo.get(u.id) ?? null,
      })),
      companies: companiesRaw.map((c) => ({
        id: c.id,
        hq: c.hq,
        units: [...c.units],
        ...(c.platoons ? { platoons: c.platoons.map((p) => ({ id: p.id, units: [...p.units] })) } : {}),
      })),
      uavStock: { ...uavStock },
      summary,
      mixed,
    };
  }
  return { errs, summary, compiled };
}

/**
 * 校验一份 ORBAT。结果始终是数据，不抛异常。
 *
 * @param {unknown} doc
 * @param {{catalog?:object, limits?:object}} [opts]
 * @returns {{ok:boolean, errors:{code:string,path:string,message:string}[], summary:object|null}}
 */
export function validateOrbat(doc, opts = {}) {
  const catalog = opts.catalog ?? loadCatalog();
  const limits = resolveLimits(opts.limits);
  const { errs, summary } = analyze(doc, catalog, limits);
  return { ...errs.result(), summary };
}

/**
 * 校验并编译一份 ORBAT；非法时抛出带明细的异常（`err.errors` 是结构化错误列表）。
 *
 * @param {unknown} doc
 * @param {{catalog?:object, limits?:object}} [opts]
 */
export function compileOrbat(doc, opts = {}) {
  const catalog = opts.catalog ?? loadCatalog();
  const limits = resolveLimits(opts.limits);
  const { errs, compiled } = analyze(doc, catalog, limits);
  if (!errs.ok) {
    const detail = errs.list.map((e) => `  ${e.code} ${e.path}: ${e.message}`).join('\n');
    const err = new Error(`ORBAT 校验失败（${errs.count} 处）：\n${detail}`);
    err.errors = errs.list.slice();
    throw err;
  }
  return compiled;
}

export { SUPPORTISH_CLASSES };
