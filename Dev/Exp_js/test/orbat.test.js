/**
 * M4 · 编制（ORBAT）与混编（R-6）。
 *
 * 覆盖：合法编制可入场（含三国内置编成 / 自定义编成）、非法编制按错误码拒绝、
 * 预算 / 单类 / 单型号 / 强制要素 / 连排编组、混编乘数公式与低 K 的 C2 影响。
 */

import test from 'node:test';
import assert from 'node:assert/strict';

import { loadCatalog } from '../src/data/catalog.js';
import {
  validateOrbat,
  compileOrbat,
  computeMixed,
  ORBAT_VERSION,
} from '../src/sim/orbat.js';
import { ORBAT, MIXED, C2 } from '../src/sim/tuning.js';
import { createScenario, rosterOrbat, ROSTERS } from '../src/sim/scenario.js';
import { createMap } from '../src/sim/map.js';
import { orderDelay } from '../src/sim/engine.js';
import { sampleOrbat } from '../src/fixtures.js';

const catalog = loadCatalog();

function flatMap(cols = 30, rows = 30) {
  return createMap({
    id: 'test-orbat-flat',
    name: 'Test ORBAT Flat',
    grid: { cols, rows, hex_m: 100 },
    terrain: Array.from({ length: rows }, () => Array(cols).fill('O')),
  });
}

const clone = (v) => structuredClone(v);
const codesOf = (res) => res.errors.map((e) => e.code);

function expectRejected(doc, code, opts) {
  const res = validateOrbat(doc, { catalog, ...opts });
  assert.equal(res.ok, false, `应当被拒绝（期望 ${code}）`);
  assert.ok(
    codesOf(res).includes(code),
    `期望错误码包含 ${code}，实际：${res.errors.map((e) => `${e.code} ${e.path}`).join(' | ')}`,
  );
  return res;
}

test('ORBAT：样例合法并产出摘要 / 编译结果', () => {
  assert.equal(ORBAT_VERSION, 1);
  const doc = sampleOrbat();
  const res = validateOrbat(doc, { catalog });
  assert.equal(res.ok, true, JSON.stringify(res.errors));
  const s = res.summary;
  assert.equal(s.unitCount, 7);
  assert.equal(s.costUsd, 7_920_000);
  assert.equal(s.uavCostUsd, 0);
  assert.equal(s.byClass.infantry.count, 2);
  assert.equal(s.byClass.armor.count, 1);
  assert.equal(s.byClass.hq.count, 3, '营部 + 连部 + 补给车都归 hq 类');
  assert.equal(s.byClass.recon.count, 1);
  assert.equal(s.byClass.support.count, 0);
  assert.equal(s.companies, 1);
  assert.equal(s.infantryCount, 2);
  assert.equal(s.infantryRatio, 2 / 7);
  assert.deepEqual(s.countries, ['CN']);
  assert.deepEqual(s.uavStock, {});
  assert.equal(s.mixed.F, 1);
  assert.equal(s.mixed.R, 3 / 7);
  assert.equal(s.mixed.M, 0);
  assert.equal(s.mixed.K, 1);

  const compiled = compileOrbat(doc, { catalog });
  assert.equal(compiled.units.length, 7);
  assert.equal(compiled.companies.length, 1);
  assert.equal(compiled.companies[0].platoons.length, 2);
  assert.equal(compiled.units.find((u) => u.id === 'b-c1hq').co, 'c1');
  assert.equal(compiled.units.find((u) => u.id === 'b-101').co, 'c1');
  assert.equal(compiled.units.find((u) => u.id === 'b-hq').co, null, '未归属连队的单位挂营部（co=null）');
});

test('ORBAT：内置三国编成合法、摘要一致且能装配入场', () => {
  const expected = {
    CN: { units: 22, cost: 40_590_000 },
    US: { units: 23, cost: 104_390_000 },
    RU: { units: 22, cost: 47_660_000 },
  };
  const map = flatMap();
  for (const country of Object.keys(ROSTERS)) {
    const doc = rosterOrbat(country);
    const res = validateOrbat(doc, { catalog });
    assert.equal(res.ok, true, `${country}: ${JSON.stringify(res.errors)}`);
    assert.equal(res.summary.unitCount, expected[country].units);
    assert.equal(res.summary.costUsd, expected[country].cost);
    assert.deepEqual(res.summary.countries, [country]);
    assert.equal(res.summary.mixed.F, 1);
    assert.equal(res.summary.mixed.K, 1);

    const { engine, orbat, uavStock } = createScenario({
      mapId: 'this-map-id-does-not-exist',
      map,
      blueCountry: country,
      redCountry: country,
      seed: 1,
    });
    const blue = engine.units.filter((u) => u.side === 'blue');
    const red = engine.units.filter((u) => u.side === 'red');
    assert.equal(blue.length, expected[country].units);
    assert.equal(red.length, expected[country].units);
    assert.equal(orbat.blue.costUsd, expected[country].cost);
    assert.ok(blue.every((u) => u.pos[1] < 6), '蓝方落在南侧进场区');
    assert.ok(red.every((u) => u.pos[1] >= map.grid.rows - 6), '红方落在北侧进场区');
    assert.equal(new Set(blue.map((u) => u.id)).size, blue.length);
    assert.equal(new Set(blue.map((u) => `${u.pos[0]},${u.pos[1]}`)).size > 0, true);
    assert.ok(!blue.some((u) => u.isUav || u.operator), '无人机库存开局不上图');
    assert.deepEqual(uavStock.blue, res.summary.uavStock);
    assert.equal(engine.mixed.blue.K, 1);
    assert.equal(engine.mixed.red.K, 1);
  }
});

test('ORBAT：自定义合法编成入场，非法编成在装配前被拒', () => {
  const map = flatMap();
  const scenario = createScenario({
    map,
    blueOrbat: sampleOrbat(),
    redCountry: 'CN',
    seed: 7,
  });
  assert.equal(scenario.map.id, map.id, '直接传 map 优先于 mapId');
  assert.equal(scenario.orbat.blue.unitCount, 7);
  assert.equal(scenario.engine.units.filter((u) => u.side === 'blue').length, 7);

  const bad = clone(rosterOrbat('CN'));
  bad.units = bad.units.filter((u) => u.kind !== 'cn_battalion_hq');
  assert.throws(
    () => createScenario({ map, blueOrbat: bad, redCountry: 'CN', seed: 7 }),
    (err) => /ORBAT 校验失败/.test(err.message)
      && Array.isArray(err.errors)
      && err.errors.some((e) => e.code === 'MISSING'),
  );
});

test('ORBAT：混编乘数公式 M=(F−1)(1+βR)、K=max(K_floor,1−mM)', () => {
  assert.equal(MIXED.m, 0.08);
  assert.equal(MIXED.beta, 2);
  assert.equal(MIXED.floor, 0.6);

  assert.deepEqual(computeMixed(), { F: 1, R: 0, M: 0, K: 1 });
  assert.deepEqual(computeMixed({ F: 1, R: 0.5 }), { F: 1, R: 0.5, M: 0, K: 1 });

  const f2r0 = computeMixed({ F: 2, R: 0 });
  assert.equal(f2r0.M, 1);
  assert.ok(Math.abs(f2r0.K - 0.92) < 1e-12);

  const f2r05 = computeMixed({ F: 2, R: 0.5 });
  assert.equal(f2r05.M, 2);
  assert.ok(Math.abs(f2r05.K - 0.84) < 1e-12);

  const f3r05 = computeMixed({ F: 3, R: 0.5 });
  assert.equal(f3r05.M, 4);
  assert.ok(Math.abs(f3r05.K - 0.68) < 1e-12);

  const floored = computeMixed({ F: 3, R: 1 });
  assert.equal(floored.M, 6, '2 × (1 + 2×1) = 6');
  assert.equal(floored.K, 0.6, '1 − 0.08×6 = 0.52 → 下限 0.6');
});

test('ORBAT：混编来源国按单位与无人机库存计，F / R / K 写进摘要', () => {
  const withUs = clone(sampleOrbat());
  withUs.units.push({ id: 'b-us', kind: 'us_rifle_squad' });
  const res = validateOrbat(withUs, { catalog });
  assert.equal(res.ok, true, JSON.stringify(res.errors));
  assert.equal(res.summary.unitCount, 8);
  assert.deepEqual(res.summary.countries, ['CN', 'US']);
  assert.deepEqual(res.summary.byCountry, { CN: 7, US: 1 });
  assert.equal(res.summary.mixed.F, 2);
  assert.equal(res.summary.mixed.R, 3 / 8);
  const expectedM = (2 - 1) * (1 + MIXED.beta * (3 / 8));
  assert.ok(Math.abs(res.summary.mixed.M - expectedM) < 1e-12);
  assert.ok(Math.abs(res.summary.mixed.K - (1 - MIXED.m * expectedM)) < 1e-12);

  const withUav = clone(sampleOrbat());
  withUav.uav_stock = { us_rq20: 1 };
  const uavRes = validateOrbat(withUav, { catalog });
  assert.equal(uavRes.ok, true, JSON.stringify(uavRes.errors));
  assert.equal(uavRes.summary.unitCount, 7, '无人机库存不计入 100 单位上限');
  assert.deepEqual(uavRes.summary.countries, ['CN', 'US'], '库存平台也计入来源国');
  assert.deepEqual(uavRes.summary.uavStock, { us_rq20: 1 });
  assert.equal(uavRes.summary.uavCostUsd, 300_000);
  assert.equal(uavRes.summary.costUsd, 7_920_000 + 300_000);
  assert.equal(uavRes.summary.byClass.recon.count, 1, '平台不计数量');
  assert.equal(uavRes.summary.byClass.recon.costUsd, 260_000 + 300_000, '平台造价计入 recon 类');
  assert.equal(uavRes.summary.byModel.us_rq20, 1);
  assert.equal(uavRes.summary.mixed.F, 2);
  assert.equal(uavRes.summary.mixed.R, 3 / 7);
});

test('ORBAT：非法编制逐项拒绝（结构 / 预算 / 上限 / 强制要素 / 编组）', () => {
  const cases = [];
  const add = (name, mutate, code, opts) => {
    const doc = clone(sampleOrbat());
    const out = mutate(doc);
    cases.push([name, out === undefined ? doc : out, code, opts]);
  };

  cases.push(['非对象 doc', null, 'TYPE']);
  cases.push(['数组 doc', [], 'TYPE']);

  add('缺 version', (d) => { delete d.version; }, 'RANGE');
  add('version 不匹配', (d) => { d.version = 2; }, 'VERSION');
  add('side 枚举非法', (d) => { d.side = 'green'; }, 'ENUM');
  add('country 空字符串', (d) => { d.country = ''; }, 'TYPE');
  add('units 非数组', (d) => { d.units = {}; }, 'TYPE');
  add('带初始部署 deployment', (d) => { d.deployment = {}; }, 'SCHEMA');
  add('单位带 pos', (d) => { d.units[0].pos = [1, 1]; }, 'SCHEMA');
  add('单位带 hex', (d) => { d.units[0].hex = [1, 1]; }, 'SCHEMA');
  add('单位带 deploy', (d) => { d.units[0].deploy = true; }, 'SCHEMA');

  add('单位缺 id', (d) => { d.units.push({ kind: 'cn_rifle_squad' }); }, 'MISSING');
  add('单位 id 重复', (d) => { d.units.push({ id: 'b-101', kind: 'cn_rifle_squad' }); }, 'DUPLICATE');
  add('单位缺 kind', (d) => { d.units.push({ id: 'b-x' }); }, 'MISSING');
  add('目录无此型号', (d) => { d.units.push({ id: 'b-x', kind: 'nope' }); }, 'UNKNOWN_REF');
  add('武器条目当单位', (d) => { d.units.push({ id: 'b-x', kind: 'cn_qbz97' }); }, 'INCONSISTENT');
  add('场外资产 available=0', (d) => { d.units.push({ id: 'b-x', kind: 'cn_fighter' }); }, 'INCONSISTENT');
  add('无人机平台放进 units', (d) => { d.units.push({ id: 'b-x', kind: 'cn_ch4' }); }, 'INCONSISTENT');

  add('uav_stock 非对象', (d) => { d.uav_stock = []; }, 'TYPE');
  add('uav_stock 未知型号', (d) => { d.uav_stock = { nope: 1 }; }, 'UNKNOWN_REF');
  add('uav_stock 非无人机条目', (d) => { d.uav_stock = { cn_vt4: 1 }; }, 'INCONSISTENT');
  add('uav_stock 负数', (d) => { d.uav_stock = { cn_ch4: -1 }; }, 'RANGE');
  add('uav_stock 非整数', (d) => { d.uav_stock = { cn_ch4: 1.5 }; }, 'RANGE');
  add('uav_stock 超单型号可用量', (d) => { d.uav_stock = { us_rq20: 5 }; }, 'OVERSIZE');

  add('单型号数量超 available', (d) => {
    for (let i = 0; i < 17; i += 1) d.units.push({ id: `b-extra-${i}`, kind: 'cn_rifle_squad' });
  }, 'OVERSIZE');

  add('预算超限', () => {}, 'OVERSIZE', { limits: { budgetUsd: 1000 } });
  add('总数超上限', () => {}, 'OVERSIZE', { limits: { maxUnits: 6 } });
  add('单类数量超上限', () => {}, 'OVERSIZE', {
    limits: { classCaps: { infantry: { count: 1, costUsd: 20_000_000 } } },
  });
  add('单类造价超上限', () => {}, 'OVERSIZE', {
    limits: { classCaps: { recon: { count: 20, costUsd: 100_000 } } },
  });

  add('缺营部', (d) => {
    d.units = d.units.filter((u) => u.kind !== 'cn_battalion_hq');
  }, 'MISSING');
  add('两个营部', (d) => {
    d.units.push({ id: 'b-hq2', kind: 'cn_battalion_hq' });
  }, 'INCONSISTENT');
  add('缺 companies 字段', (d) => { delete d.companies; }, 'MISSING');
  add('companies 非数组', (d) => { d.companies = {}; }, 'TYPE');
  add('companies 为空', (d) => { d.companies = []; }, 'MISSING');
  add('连队缺 id', (d) => { delete d.companies[0].id; }, 'MISSING');
  add('连队 id 重复', (d) => {
    d.companies.push({ id: 'c1', hq: 'b-ghost', units: [] });
  }, 'DUPLICATE');
  add('连队缺连部', (d) => { delete d.companies[0].hq; }, 'MISSING');
  add('连部引用不存在单位', (d) => { d.companies[0].hq = 'ghost'; }, 'UNKNOWN_REF');
  add('连部不是 company_hq', (d) => { d.companies[0].hq = 'b-101'; }, 'INCONSISTENT');
  add('同一连部被两个连引用', (d) => {
    d.companies.push({ id: 'c2', hq: 'b-c1hq', units: [] });
  }, 'DUPLICATE');
  add('连队 units 非数组', (d) => { d.companies[0].units = {}; }, 'TYPE');
  add('连部重复放进 units', (d) => { d.companies[0].units.push('b-c1hq'); }, 'INCONSISTENT');
  add('连成员引用不存在单位', (d) => { d.companies[0].units.push('ghost'); }, 'UNKNOWN_REF');
  add('连成员重复', (d) => { d.companies[0].units.push('b-101'); }, 'DUPLICATE');
  add('单位同时属于两个连', (d) => {
    d.units.push({ id: 'b-c2hq', kind: 'cn_company_hq' });
    d.companies.push({ id: 'c2', hq: 'b-c2hq', units: ['b-101'] });
  }, 'INCONSISTENT');
  add('连部被编入其它连 units', (d) => {
    d.units.push({ id: 'b-c2hq', kind: 'cn_company_hq' });
    d.companies[0].units.push('b-c2hq');
  }, 'INCONSISTENT');

  add('platoons 非数组', (d) => { d.companies[0].platoons = {}; }, 'TYPE');
  add('排缺 id', (d) => { delete d.companies[0].platoons[0].id; }, 'MISSING');
  add('排 id 在连内重复', (d) => { d.companies[0].platoons[1].id = 'p1'; }, 'DUPLICATE');
  add('排没有成员', (d) => { d.companies[0].platoons[0].units = []; }, 'RANGE');
  add('排引用不存在单位', (d) => { d.companies[0].platoons[0].units = ['ghost']; }, 'UNKNOWN_REF');
  add('排成员不在本连 units', (d) => {
    d.units.push({ id: 'b-extra', kind: 'cn_rifle_squad' });
    d.companies[0].platoons[0].units = ['b-extra'];
  }, 'INCONSISTENT');
  add('单位重复编入两个排', (d) => { d.companies[0].platoons[1].units = ['b-101']; }, 'DUPLICATE');

  add('缺补给车', (d) => {
    d.units.find((u) => u.id === 'b-901').kind = 'cn_rifle_squad';
  }, 'MISSING');
  add('缺侦察单位', (d) => {
    d.units.find((u) => u.id === 'b-301').kind = 'cn_rifle_squad';
  }, 'MISSING');
  add('步兵比例低于下限', () => {}, 'INCONSISTENT', { limits: { minInfantryRatio: 0.5 } });
  add('探测组多于干扰组', (d) => {
    d.units.push({ id: 'b-det', kind: 'cn_ew_detector' });
  }, 'INCONSISTENT');

  for (const [name, doc, code, opts] of cases) {
    const res = expectRejected(doc, code, opts);
    assert.equal(res.summary === null || typeof res.summary === 'object', true, name);
  }

  // 正向对照：干扰组与探测组一对一合法
  const validEw = clone(sampleOrbat());
  validEw.units.push(
    { id: 'b-jam', kind: 'cn_ew_jammer' },
    { id: 'b-det', kind: 'cn_ew_detector' },
    { id: 'b-r3', kind: 'cn_rifle_squad' },
  );
  const ok = validateOrbat(validEw, { catalog });
  assert.equal(ok.ok, true, JSON.stringify(ok.errors));
  assert.equal(ok.summary.infantryRatio, 3 / 10);
});

test('ORBAT：校验结果是数据，compileOrbat 非法时抛出带明细异常', () => {
  for (const bad of [null, [], 'x', 42]) {
    const res = validateOrbat(bad, { catalog });
    assert.equal(res.ok, false);
    assert.equal(res.summary, null);
    assert.equal(res.errors[0].code, 'TYPE');
  }

  const bad = clone(sampleOrbat());
  bad.units = bad.units.filter((u) => u.kind !== 'cn_battalion_hq');
  assert.throws(
    () => compileOrbat(bad, { catalog }),
    (err) => err instanceof Error
      && /ORBAT 校验失败/.test(err.message)
      && Array.isArray(err.errors)
      && err.errors.some((e) => e.code === 'MISSING'),
  );
});

test('混编：K 注入每方单位，K<0.8 触发 C2 延迟 +1 且不影响纯单一来源', () => {
  const map = flatMap();
  const mixedDoc = clone(sampleOrbat());
  mixedDoc.units.push(
    { id: 'b-us', kind: 'us_rifle_squad' },
    { id: 'b-ru', kind: 'ru_rifle_squad' },
  );
  const check = validateOrbat(mixedDoc, { catalog });
  assert.equal(check.ok, true, JSON.stringify(check.errors));
  assert.equal(check.summary.mixed.F, 3);
  assert.equal(check.summary.mixed.R, 3 / 9);
  assert.ok(check.summary.mixed.K < C2.lowKAt, `K=${check.summary.mixed.K} 应低于 ${C2.lowKAt}`);

  const mixedScenario = createScenario({ map, blueOrbat: mixedDoc, redCountry: 'CN', seed: 1 });
  const K = check.summary.mixed.K;
  assert.equal(mixedScenario.engine.mixed.blue.F, 3);
  assert.ok(Math.abs(mixedScenario.engine.mixed.blue.K - K) < 1e-12);
  assert.ok(
    mixedScenario.engine.units.filter((u) => u.side === 'blue').every((u) => Math.abs(u.k - K) < 1e-12),
    '混编方所有单位的 k 都是 K',
  );
  assert.equal(mixedScenario.engine.mixed.red.K, 1);
  assert.ok(mixedScenario.engine.units.filter((u) => u.side === 'red').every((u) => u.k === 1));

  const mixedEngine = mixedScenario.engine;
  mixedEngine.turn = 2;
  const mixedUnit = mixedEngine.byId.get('b-hq');
  mixedUnit.in_net = true;
  mixedUnit.suppression = 0;
  mixedUnit.cohesion = 'formed';
  assert.equal(orderDelay(mixedEngine, mixedUnit, { type: 'move' }), C2.lowKPenalty);

  const pureScenario = createScenario({ map, blueOrbat: sampleOrbat(), redCountry: 'CN', seed: 1 });
  pureScenario.engine.turn = 2;
  const pureUnit = pureScenario.engine.byId.get('b-hq');
  pureUnit.in_net = true;
  pureUnit.suppression = 0;
  pureUnit.cohesion = 'formed';
  assert.equal(pureUnit.k, 1);
  assert.equal(orderDelay(pureScenario.engine, pureUnit, { type: 'move' }), 0);
  assert.ok(ORBAT.classCaps.infantry.count > 0);
});
