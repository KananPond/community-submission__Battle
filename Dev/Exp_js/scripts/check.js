/**
 * 自检：目录能加载、样例能通过协议校验。CI/本地都跑这个。
 */

import { loadCatalog } from '../src/data/catalog.js';
import { validateState } from '../src/protocol/state.js';
import { validateOrders } from '../src/protocol/orders.js';
import { encodeLine, decodeLine } from '../src/protocol/codec.js';
import { validateOrbat } from '../src/sim/orbat.js';
import { sampleState, sampleOrders, sampleOrbat } from '../src/fixtures.js';

let failed = 0;
const ok = (msg) => console.log(`  ok   ${msg}`);
const bad = (msg, detail) => {
  failed += 1;
  console.error(`  FAIL ${msg}`);
  for (const e of detail ?? []) console.error(`       ${e.code} ${e.path}: ${e.message}`);
};

console.log('1. 装备目录');
let catalog;
try {
  catalog = loadCatalog();
  const s = catalog.stats();
  ok(`加载 ${s.platforms} 平台 / ${s.squads} 班组 / ${s.weapons} 武器`);
  ok(`三国分布 ${s.byCountry.map((c) => `${c.country}=${c.units}`).join(' ')}`);
} catch (e) {
  bad('目录加载失败', [{ code: 'LOAD', path: '-', message: e.message }]);
}

console.log('2. State');
const state = sampleState();
const stRes = validateState(state);
if (stRes.ok) ok(`turn=${state.turn} units=${state.units.length} enemies=${state.visible_enemies.length}`);
else bad('State 校验失败', stRes.errors);

console.log('3. Orders');
const orders = sampleOrders();
const orRes = validateOrders(orders, { state });
if (orRes.ok) ok(`${orders.orders.length} 条命令全部通过`);
else bad('Orders 校验失败', orRes.errors);

console.log('4. 线格式往返');
try {
  const text = encodeLine(state);
  const back = decodeLine(text);
  if (!back.ok) bad('解码失败', [{ code: back.code, path: '-', message: back.message }]);
  else if (JSON.stringify(back.value) !== JSON.stringify(state)) bad('往返不一致');
  else ok(`往返一致，${new TextEncoder().encode(text).length} 字节`);
} catch (e) {
  bad('编码抛异常', [{ code: 'CODEC', path: '-', message: e.message }]);
}

console.log('5. 负例');
const negCases = [
  ['单位 id 重复', { ...state, units: [...state.units, { ...state.units[0] }] }, (s) => validateState(s)],
  ['pos 越界', { ...state, units: [{ ...state.units[0], pos: [150, 150] }] }, (s) => validateState(s)],
  ['last_known 但 stale=false', { ...state, visible_enemies: [{ ...state.visible_enemies[1], stale: false }] }, (s) => validateState(s)],
  ['team 人数超限', { ...state, units: [{ ...state.units[1], strength: 5 }] }, (s) => validateState(s)],
];
for (const [name, mutated, fn] of negCases) {
  const r = fn(mutated);
  if (r.ok) bad(`${name} 应当被拒绝`);
  else ok(`${name} → ${r.errors[0].code}`);
}

const negOrders = [
  ['路径跳跃', { orders: [{ unit: 'b-101', type: 'move', path: [[12, 8], [15, 8]] }] }, (o) => validateOrders(o, { state })],
  ['路径不从当前位置起步', { orders: [{ unit: 'b-101', type: 'move', path: [[13, 8], [13, 9]] }] }, (o) => validateOrders(o, { state })],
  ['打不可见目标', { orders: [{ unit: 'b-201', type: 'fire', target: 'r-999' }] }, (o) => validateOrders(o, { state })],
  ['非补给源下达 supply', { orders: [{ unit: 'b-201', type: 'supply', targets: ['b-101'] }] }, (o) => validateOrders(o, { state })],
  ['补给目标不相邻', { orders: [{ unit: 'b-901', type: 'supply', targets: ['b-801'] }] }, (o) => validateOrders(o, { state })],
  ['间瞄缺 rounds', { orders: [{ unit: 'b-801', type: 'indirect_fire', indication: { level: 'L1', intel_id: 'i-1' } }] }, (o) => validateOrders(o, { state })],
  ['间瞄仍带 target_pos', { orders: [{ unit: 'b-801', type: 'indirect_fire', target_pos: [16, 10], rounds: 6 }] }, (o) => validateOrders(o, { state })],
  ['远程打击缺 indication', { orders: [{ unit: 'b-801', type: 'indirect_fire', rounds: 6 }] }, (o) => validateOrders(o, { state })],
  ['空袭缺 indication', { orders: [{ unit: 'b-hq', type: 'air_strike' }] }, (o) => validateOrders(o, { state })],
  ['guide 缺 target', { orders: [{ unit: 'b-103', type: 'guide' }] }, (o) => validateOrders(o, { state })],
  ['同一单位两个主行动', { orders: [{ unit: 'b-101', type: 'move', path: [[12, 8], [12, 9]] }, { unit: 'b-101', type: 'fire', target: 'r-204' }] }, (o) => validateOrders(o, { state })],
];
for (const [name, payload, fn] of negOrders) {
  const r = fn(payload);
  if (r.ok) bad(`${name} 应当被拒绝`);
  else ok(`${name} → ${r.errors[0].code}`);
}

console.log('6. 编制（ORBAT）');
const orbat = sampleOrbat();
if (catalog) {
  const res = validateOrbat(orbat, { catalog });
  if (!res.ok) bad('编制样例校验失败', res.errors);
  else {
    const s = res.summary;
    ok(`${s.unitCount} 个单位 · ${s.byClass.armor.count} 装甲 · 预算 ${s.costUsd} USD · 混编 K=${s.mixed.K}`);
  }
  const negOrbat = structuredClone(orbat);
  negOrbat.units = negOrbat.units.filter((u) => u.kind !== 'cn_battalion_hq');
  const neg = validateOrbat(negOrbat, { catalog });
  if (neg.ok) bad('缺营部的编制应当被拒绝');
  else ok(`缺营部编制 → ${neg.errors[0].code}`);
} else {
  bad('目录不可用，跳过编制引用检查');
}

console.log('');
if (failed) {
  console.error(`失败 ${failed} 项`);
  process.exit(1);
}
console.log('全部通过');
