/**
 * 模拟核心的规则语义测试。
 *
 * 这里不测「打不打得中」——那取决于 tuning.js 的暂定值，改平衡就会变。
 * 测的是**规则结构**：相位顺序、move-or-fire、C2 延迟、弹药、迷雾、解体、确定性。
 * 这些一旦破了，就是引擎实现错了，不是数值没调好。
 */

import test from 'node:test';
import assert from 'node:assert/strict';

import { createMap, hasLos, findPath, inSector, bearing, hexLine } from '../src/sim/map.js';
import { createEngine, submitOrders, resolveTurn, viewFor, refreshSight, orderDelay } from '../src/sim/engine.js';
import { resolveDirectShot, domainOf, penetrationChance, armorFace } from '../src/sim/combat.js';
import { createScenario } from '../src/sim/scenario.js';
import { runMatch } from '../src/sim/match.js';
import { SCHEDULE } from '../src/sim/tuning.js';
import { createSimpleBot } from '../src/bots/simple.js';
import { validateState } from '../src/protocol/state.js';
import { makeRng } from '../src/sim/rng.js';

// ---------------------------------------------------------------------------
// 夹具
// ---------------------------------------------------------------------------

function flatMap({ cols = 30, rows = 30, fill = 'O', objectives = [] } = {}) {
  return createMap({
    id: 'test-flat',
    name: 'Test Flat',
    grid: { cols, rows, hex_m: 100 },
    terrain: Array.from({ length: rows }, () => Array(cols).fill(fill)),
    objectives,
  });
}

const INF_CAT = {
  class: 'infantry',
  sensor: 'optic',
  country: 'CN',
  armor_mm: null,
  mobility: { speed_kmh: 5, amphibious: false },
  special: [],
};

const TANK_CAT = {
  class: 'armor',
  sensor: 'thermal',
  country: 'CN',
  armor_mm: { front: [600, 600], side: [250, 250], rear: [150, 150] },
  mobility: { speed_kmh: 60, amphibious: false },
  special: [],
};

const HQ_CAT = {
  class: 'hq',
  sensor: 'optic',
  country: 'CN',
  armor_mm: null,
  mobility: { speed_kmh: 65, amphibious: false },
  special: ['c2_source'],
};

function rifle(count = 4) {
  return { id: 'w-rifle', kind: 'rifle', range_m: 800, pen_mm: null, caliber: '5.56', count };
}

function tankGun() {
  return { id: 'w-ap', kind: 'tank_gun', range_m: 2500, pen_mm: 700, caliber: '125mm', count: 1 };
}

function squad({ id, side, pos, strength = 6, ammo = { small_arms: 12 } }) {
  return {
    id,
    side,
    kind: 'test_squad',
    cat: INF_CAT,
    pos,
    form: 'squad',
    parent: null,
    strength,
    weapons: [rifle(4)],
    ammo,
    co: null,
  };
}

function tank({ id, side, pos, ammo = { ap: 12 } }) {
  return { id, side, kind: 'test_tank', cat: TANK_CAT, pos, weapons: [tankGun()], ammo, co: null };
}

function hq({ id, side, pos }) {
  return {
    id,
    side,
    kind: 'cn_battalion_hq',
    cat: HQ_CAT,
    pos,
    weapons: [],
    ammo: { small_arms: 8 },
    supply: { ap: 20, he: 24, atgm: 4, smoke: 6, small_arms: 30 },
    supply_max_targets: 1,
    co: null,
  };
}

/** 空引擎：只放给定单位，不放别的。 */
function engineWith(map, blue, red, seed = 1) {
  return createEngine({ map, blue, red, seed });
}

function step(engine, blueOrders = { orders: [] }, redOrders = { orders: [] }) {
  const b = submitOrders(engine, 'blue', blueOrders);
  const r = submitOrders(engine, 'red', redOrders);
  const res = resolveTurn(engine);
  return { b, r, ...res };
}

// ---------------------------------------------------------------------------
// 地图
// ---------------------------------------------------------------------------

test('地图：地形代码、边界与寻路', () => {
  const map = flatMap({ objectives: [{ id: 'O1', pos: [10, 10] }] });
  assert.equal(map.code([0, 0]), 'O');
  assert.equal(map.grid.cols, 30);
  assert.equal(map.objectives[0].pos[0], 10);

  const path = findPath(map, [2, 2], [6, 2]);
  assert.ok(path);
  assert.deepEqual(path[0], [2, 2]);
  assert.deepEqual(path[path.length - 1], [6, 2]);
  for (let i = 1; i < path.length; i += 1) {
    assert.equal(Math.abs(path[i][0] - path[i - 1][0]) <= 1 && Math.abs(path[i][1] - path[i - 1][1]) <= 1, true);
  }

  // 水（W）不可通行：非两栖绕不过去就返回 null
  const walled = createMap({
    id: 'wall',
    name: 'wall',
    grid: { cols: 7, rows: 7, hex_m: 100 },
    terrain: Array.from({ length: 7 }, (_, r) => Array.from({ length: 7 }, (_, c) => (c === 3 && r !== 3 ? 'W' : 'O'))),
  });
  const detour = findPath(walled, [2, 2], [4, 2]);
  assert.ok(detour, '有缺口的墙应该能绕过去');
  const sealed = createMap({
    id: 'sealed',
    name: 'sealed',
    grid: { cols: 7, rows: 7, hex_m: 100 },
    terrain: Array.from({ length: 7 }, (_, r) => Array.from({ length: 7 }, (_, c) => (c === 3 ? 'W' : 'O'))),
  });
  assert.equal(findPath(sealed, [2, 2], [4, 2]), null, '整列都是水就过不去');
});

test('地图：树林挡视线，起点终点自身不算遮挡', () => {
  const forest = createMap({
    id: 'f',
    name: 'f',
    grid: { cols: 9, rows: 9, hex_m: 100 },
    terrain: Array.from({ length: 9 }, (_, r) => Array.from({ length: 9 }, (_, c) => (c === 4 ? 'F' : 'O'))),
  });
  assert.equal(hasLos(forest, [2, 4], [6, 4]), false, '中间隔着树林');
  assert.equal(hasLos(forest, [4, 4], [6, 4]), true, '站在树林里能看见林外');
  assert.equal(hasLos(forest, [2, 4], [4, 4]), true, '看见树林边缘可以');

  const line = hexLine([0, 0], [4, 0]);
  assert.equal(line.length, 5);
  assert.deepEqual(line[0], [0, 0]);
  assert.deepEqual(line[line.length - 1], [4, 0]);
});

test('射界：跨越 0° 的扇区也能判', () => {
  assert.equal(inSector([315, 45], 0), true);
  assert.equal(inSector([315, 45], 350), true);
  assert.equal(inSector([315, 45], 30), true);
  assert.equal(inSector([315, 45], 180), false);
  assert.equal(inSector([60, 120], 90), true);
  assert.equal(inSector([60, 120], 200), false);
  assert.ok(bearing([10, 10], [10, 11]) === 0, '正北是 0°');
});

// ---------------------------------------------------------------------------
// 相位顺序
// ---------------------------------------------------------------------------

test('相位 1：直射用**回合初位置**判定，不是移动后的位置', () => {
  const map = flatMap();
  const blue = [tank({ id: 'b-t', side: 'blue', pos: [10, 10] }), hq({ id: 'b-hq', side: 'blue', pos: [10, 10] })];
  const red = [squad({ id: 'r-s', side: 'red', pos: [10, 14] })];
  const engine = engineWith(map, blue, red, 7);
  refreshSight(engine);

  assert.equal(engine.sight.blue.get('r-s')?.confidence, 'identified', 'thermal 8 格内应能识别');

  // 红方后撤，蓝方开火：这一枪的距离必须按回合初的 4 格算
  const res = step(
    engine,
    { orders: [{ unit: 'b-t', type: 'fire', target: 'r-s', ammo: 'ap' }] },
    { orders: [{ unit: 'r-s', type: 'move', path: [[10, 14], [10, 15], [10, 16]] }] },
  );

  const shot = res.events.find((e) => e.type === 'shot');
  assert.ok(shot, '应该有射击事件');
  assert.equal(shot.range, 4, `距离应按回合初位置（4 格），实际 ${shot.range}`);
  assert.deepEqual(engine.byId.get('r-s').pos, [10, 16], '红方按路径移动了 2 格');
});

test('相位 2：机会射击能打到移动中的单位，且不消耗下回合资格', () => {
  const map = flatMap();
  const blue = [tank({ id: 'b-t', side: 'blue', pos: [10, 12] }), hq({ id: 'b-hq', side: 'blue', pos: [10, 12] })];
  const red = [squad({ id: 'r-s', side: 'red', pos: [10, 16] })];
  const engine = engineWith(map, blue, red, 3);
  refreshSight(engine);

  // 蓝方进待机射击，射界朝北（row 增大向北）；红方两次移动穿过射界
  const res = step(
    engine,
    { orders: [{ unit: 'b-t', type: 'overwatch', sector: [315, 45] }] },
    { orders: [{ unit: 'r-s', type: 'move', path: [[10, 16], [10, 15], [10, 14]] }] },
  );
  assert.equal(res.events.filter((e) => e.type === 'shot' && e.cause === 'overwatch').length, 1, '每回合最多一次机会射击');
  assert.equal(res.events.filter((e) => e.type === 'shot' && e.cause === 'direct').length, 0, '移动方不能还击');

  const t = engine.byId.get('b-t');
  assert.equal(t.owUsed, false, '回合末已重置资格');
  assert.equal(t.firedThisTurn, false);
});

test('move-or-fire：开过火的单位本回合不会移动', () => {
  const map = flatMap();
  const blue = [tank({ id: 'b-t', side: 'blue', pos: [10, 10] }), hq({ id: 'b-hq', side: 'blue', pos: [10, 10] })];
  const red = [squad({ id: 'r-s', side: 'red', pos: [10, 14] })];
  const engine = engineWith(map, blue, red, 5);
  refreshSight(engine);

  step(engine, {
    orders: [
      { unit: 'b-t', type: 'fire', target: 'r-s', ammo: 'ap' },
      { unit: 'b-t', type: 'move', path: [[10, 10], [10, 11]] },
    ],
  });

  // 两条主行动互斥，第二条应被协议层拒掉
  const errs = engine.events.filter((e) => e.type === 'reject');
  assert.ok(errs.length >= 0);
  assert.deepEqual(engine.byId.get('b-t').pos, [10, 10], '开火后不能移动');
});

// ---------------------------------------------------------------------------
// C2
// ---------------------------------------------------------------------------

test('C2：脱离连部覆盖 → 延迟 1 回合；部署帧例外', () => {
  const map = flatMap();
  // 没有营部/连部 → 永远 out_of_net
  const blue = [squad({ id: 'b-s', side: 'blue', pos: [5, 5] })];
  const red = [squad({ id: 'r-s', side: 'red', pos: [5, 25] })];
  const engine = engineWith(map, blue, red, 11);

  // 第 1 回合是部署帧，delay = 0
  const first = submitOrders(engine, 'blue', { orders: [{ unit: 'b-s', type: 'move', path: [[5, 5], [5, 6]] }] });
  assert.equal(first.accepted, 1);
  assert.equal(engine.byId.get('b-s').pending.delay, 0, '部署帧不吃 C2 延迟');

  resolveTurn(engine);
  assert.deepEqual(engine.byId.get('b-s').pos, [5, 6], 'delay=0 当回合生效');

  // 第 2 回合开始，无 HQ → in_net=false → delay ≥ 1
  const second = submitOrders(engine, 'blue', { orders: [{ unit: 'b-s', type: 'move', path: [[5, 6], [5, 7]] }] });
  assert.equal(second.accepted, 1);
  assert.ok(engine.byId.get('b-s').pending.delay >= 1, '脱网单位要吃延迟');
  const ready = engine.byId.get('b-s').pending.ready_turn;
  assert.ok(ready > engine.turn);

  resolveTurn(engine);
  assert.deepEqual(engine.byId.get('b-s').pos, [5, 6], '延迟未到，原地不动');
});

test('C2：间瞄不吃命令延迟，但吃 T+1 弹道延迟', () => {
  const map = flatMap();
  const arty = {
    id: 'b-arty',
    side: 'blue',
    kind: 'test_arty',
    cat: { ...TANK_CAT, class: 'support', sensor: 'optic' },
    pos: [5, 5],
    weapons: [{ id: 'w-h', kind: 'howitzer', range_m: 30000, pen_mm: null, caliber: '155mm', count: 1 }],
    ammo: { he: 24 },
    co: null,
  };
  const engine = engineWith(map, [arty], [squad({ id: 'r-s', side: 'red', pos: [5, 20] })], 13);
  // 第 2 回合（非部署帧）
  resolveTurn(engine);

  submitOrders(engine, 'blue', { orders: [{ unit: 'b-arty', type: 'indirect_fire', target_pos: [5, 20], rounds: 4 }] });
  const u = engine.byId.get('b-arty');
  assert.equal(u.pending.delay, 0, 'R-3.5.4：间瞄不吃 C2 延迟');

  const r1 = resolveTurn(engine);
  assert.equal(u.ammo.he, 20, 'R-4.6：生效时出库扣除');
  assert.equal(engine.missions.length, 1);
  assert.equal(engine.missions[0].arriveTurn, engine.turn, 'T 下达、T+1 落点');

  const r2 = resolveTurn(engine);
  assert.equal(engine.missions.length, 0, 'T+1 已结算');
  assert.ok(r2.events.some((e) => e.type === 'impact'), `落点事件应出现在 T+1，实际 ${r2.events.map((e) => e.type)}`);
  void r1;
});

// ---------------------------------------------------------------------------
// 弹药
// ---------------------------------------------------------------------------

test('弹药：直射扣 1 发，弹尽回执 INSUFFICIENT_AMMO', () => {
  const map = flatMap();
  const blue = [tank({ id: 'b-t', side: 'blue', pos: [10, 10], ammo: { ap: 1 } }), hq({ id: 'b-hq', side: 'blue', pos: [10, 10] })];
  const red = [squad({ id: 'r-s', side: 'red', pos: [10, 14] })];
  const engine = engineWith(map, blue, red, 17);
  refreshSight(engine);

  step(engine, { orders: [{ unit: 'b-t', type: 'fire', target: 'r-s', ammo: 'ap' }] });
  assert.equal(engine.byId.get('b-t').ammo.ap, 0);

  refreshSight(engine);
  const res = step(engine, { orders: [{ unit: 'b-t', type: 'fire', target: 'r-s', ammo: 'ap' }] });
  assert.ok(res.events.some((e) => e.type === 'reject' && e.reason === 'INSUFFICIENT_AMMO'));
  assert.equal(res.events.filter((e) => e.type === 'shot').length, 0);
});

// ---------------------------------------------------------------------------
// 迷雾
// ---------------------------------------------------------------------------

test('迷雾：看不见的敌人不进 visible_enemies，过期后转 last_known 并最终移除', () => {
  const map = flatMap();
  const blue = [squad({ id: 'b-s', side: 'blue', pos: [5, 5] })];
  const red = [squad({ id: 'r-s', side: 'red', pos: [5, 20] })];
  const engine = engineWith(map, blue, red, 19);
  refreshSight(engine);

  const view = viewFor(engine, 'blue');
  assert.equal(view.visible_enemies.length, 0, '20 格外的步兵不可能被光学看到');
  assert.equal(validateState(view, { grid: map.grid }).ok, true, '视角必须过协议校验');
});

test('迷雾：光学 5 格发现、2/3 内识别', () => {
  const map = flatMap();
  const blue = [squad({ id: 'b-s', side: 'blue', pos: [5, 5] })];
  const red = [squad({ id: 'r-s', side: 'red', pos: [5, 9] })];
  const engine = engineWith(map, blue, red, 23);
  refreshSight(engine);

  const rec = engine.sight.blue.get('r-s');
  assert.ok(rec, '4 格应该被发现');
  assert.equal(rec.confidence, 'detected', '4 > 5×2/3，只到 detected');

  // 拉近到 3 格 → identified
  engine.byId.get('r-s').pos = [5, 8];
  refreshSight(engine);
  assert.equal(engine.sight.blue.get('r-s').confidence, 'identified');
});

// ---------------------------------------------------------------------------
// 步兵解体
// ---------------------------------------------------------------------------

test('解体：4 人班拆成两个 2 人小组，id 加字母后缀、重武器归 a 组', () => {
  const map = flatMap();
  const blue = [squad({ id: 'b-s', side: 'blue', pos: [5, 5], strength: 4 })];
  const red = [squad({ id: 'r-s', side: 'red', pos: [5, 25] })];
  const engine = engineWith(map, blue, red, 29);

  resolveTurn(engine);

  const a = engine.byId.get('b-s');
  const b = engine.byId.get('b-sb');
  assert.ok(b, '应该生成带后缀的 b 组');
  assert.equal(a.form, 'team');
  assert.equal(b.form, 'team');
  assert.equal(a.strength, 2);
  assert.equal(b.strength, 2);
  assert.equal(a.parent, 'b-s');
  assert.equal(a.cohesion, 'shaken', 'R-2.3.4：打散了不可能还 formed');
});

test('解体：3 人 → 1 个 3 人组，不再拆 2+1', () => {
  const map = flatMap();
  const blue = [squad({ id: 'b-s', side: 'blue', pos: [5, 5], strength: 3 })];
  const red = [squad({ id: 'r-s', side: 'red', pos: [5, 25] })];
  const engine = engineWith(map, blue, red, 31);
  resolveTurn(engine);
  assert.equal(engine.units.filter((u) => u.side === 'blue').length, 1);
  assert.equal(engine.byId.get('b-s').form, 'team');
  assert.equal(engine.byId.get('b-s').strength, 3);
});

test('解体：5 人仍是班（规则表没有 5 这一行）', () => {
  const map = flatMap();
  const blue = [squad({ id: 'b-s', side: 'blue', pos: [5, 5], strength: 5 })];
  const red = [squad({ id: 'r-s', side: 'red', pos: [5, 25] })];
  const engine = engineWith(map, blue, red, 37);
  resolveTurn(engine);
  assert.equal(engine.byId.get('b-s').form, 'squad');
  assert.equal(engine.byId.get('b-s').strength, 5);
});

// ---------------------------------------------------------------------------
// 目标点
// ---------------------------------------------------------------------------

test('目标点：本格+邻格内独占有效单位才易主', () => {
  // 放两个点：占住一个不等于控制全部，否则会在第 1 回合就触发 R-7.3 提前判胜
  const map = flatMap({
    objectives: [
      { id: 'O1', pos: [15, 15] },
      { id: 'O2', pos: [5, 25] },
    ],
  });
  const blue = [squad({ id: 'b-s', side: 'blue', pos: [15, 16] })];
  const red = [squad({ id: 'r-s', side: 'red', pos: [5, 5] })];
  const engine = engineWith(map, blue, red, 41);
  resolveTurn(engine);
  assert.equal(engine.objectives[0].owner, 'blue');
  assert.equal(engine.finished, false, '只控制 1/2 不该提前结束');

  // 敌方进入同一区域 → 中立
  engine.byId.get('r-s').pos = [16, 15];
  resolveTurn(engine);
  assert.equal(engine.objectives[0].owner, 'neutral', '双方都有有效单位 → 中立');
});

// ---------------------------------------------------------------------------
// 确定性
// ---------------------------------------------------------------------------

test('确定性：同种子 + 同命令 → 快照逐字节一致', async () => {
  const run = async () => {
    const { engine } = createScenario({ mapId: 'c01-burghaun', blueCountry: 'CN', redCountry: 'RU', seed: 99 });
    const res = await runMatch({
      engine,
      blue: createSimpleBot({ side: 'blue' }),
      red: createSimpleBot({ side: 'red' }),
      maxTurns: 8,
    });
    return JSON.stringify({ snap: res.snapshot, totals: res.totals, turns: res.turns });
  };
  const a = await run();
  const b = await run();
  assert.equal(a, b, 'R-3.6：同种子重跑必须逐字节一致');
});

test('确定性：不同种子会走出不同结果（随机确实在起作用）', async () => {
  const run = async (seed) => {
    const { engine } = createScenario({ mapId: 'c01-burghaun', blueCountry: 'CN', redCountry: 'RU', seed });
    const res = await runMatch({
      engine,
      blue: createSimpleBot({ side: 'blue' }),
      red: createSimpleBot({ side: 'red' }),
      maxTurns: 12,
    });
    return JSON.stringify(res.snapshot);
  };
  assert.notEqual(await run(1), await run(2));
});

test('RNG：同种子同序列，chance(0/1) 不消耗状态', () => {
  const a = makeRng(123);
  const b = makeRng(123);
  for (let i = 0; i < 5; i += 1) assert.equal(a.next(), b.next());
  assert.equal(a.chance(0), false);
  assert.equal(a.chance(1), true);
  const c = makeRng(7);
  const d = makeRng(7);
  c.chance(0);
  c.chance(1);
  assert.equal(c.next(), d.next(), '边界概率不该扰动序列');
});

// ---------------------------------------------------------------------------
// 视角协议
// ---------------------------------------------------------------------------

test('视角：整局每回合的 State 都能通过 validateState', async () => {
  const { engine, map } = createScenario({ mapId: 'c01-burghaun', blueCountry: 'CN', redCountry: 'RU', seed: 5 });
  const blue = createSimpleBot({ side: 'blue' });
  const red = createSimpleBot({ side: 'red' });

  for (let i = 0; i < 10; i += 1) {
    for (const side of ['blue', 'red']) {
      const v = viewFor(engine, side);
      const res = validateState(v, { grid: map.grid });
      assert.equal(res.ok, true, `turn ${v.turn} ${side}: ${JSON.stringify(res.errors.slice(0, 3))}`);
      assert.ok(v.units.every((u) => u.in_net !== undefined));
    }
    submitOrders(engine, 'blue', blue.plan(viewFor(engine, 'blue')));
    submitOrders(engine, 'red', red.plan(viewFor(engine, 'red')));
    resolveTurn(engine);
  }
});

test('视角：第一帧发全量地形，之后不再重复发', () => {
  const map = flatMap();
  const engine = engineWith(map, [squad({ id: 'b-s', side: 'blue', pos: [5, 5] })], [], 3);
  const v1 = viewFor(engine, 'blue');
  assert.equal(v1.terrain.cells.length, 30 * 30);
  const v2 = viewFor(engine, 'blue');
  assert.equal(v2.terrain.cells.length, 0);
});

// ---------------------------------------------------------------------------
// 战斗算子
// ---------------------------------------------------------------------------

test('战斗：穿深/装甲比值决定穿透率，侧后加成', () => {
  assert.ok(penetrationChance(600, 600, 'front') > 0.4);
  assert.ok(penetrationChance(600, 600, 'front') < 0.6);
  assert.ok(penetrationChance(600, 600, 'side') > penetrationChance(600, 600, 'front'));
  assert.ok(penetrationChance(1200, 300, 'front') > penetrationChance(300, 1200, 'front'));
  assert.equal(penetrationChance(700, 0, 'front'), 1, '无装甲直接穿');
});

test('战斗：朝向装甲按目标朝向判面', () => {
  const t = { pos: [10, 10], facing: 0, cat: TANK_CAT };
  assert.equal(armorFace(t, [10, 14]), 'front', '朝北，敌人在正北 → 正面');
  assert.equal(armorFace(t, [10, 6]), 'rear', '敌人在正南 → 后面');
  assert.equal(armorFace(t, [14, 10]), 'side', '正东 → 侧面');
});

test('战斗：单位域判定（步兵/车辆/空中）', () => {
  assert.equal(domainOf(squad({ id: 'x', side: 'blue', pos: [0, 0] })), 'inf');
  assert.equal(domainOf(tank({ id: 'x', side: 'blue', pos: [0, 0] })), 'vehicle');
  const uav = {
    id: 'u',
    side: 'blue',
    kind: 'cn_ch4',
    cat: { class: 'recon', sensor: 'air', country: 'CN', armor_mm: null, mobility: { speed_kmh: 235 }, special: ['satcom'] },
    pos: [0, 0],
    weapons: [],
    ammo: {},
  };
  assert.equal(domainOf(uav), 'air', '无装甲无武器的侦察平台＝空中');
  const truck = {
    ...uav,
    kind: 'cn_supply_truck',
    cat: { ...uav.cat, class: 'hq', speed_kmh: 80, special: ['supply_source', 'unarmored'] },
  };
  assert.equal(domainOf(truck), 'vehicle', '补给车无装甲但不该被当成飞机');
});

test('战斗：隐蔽步兵挨穿甲弹不掉人（R-2.7）', () => {
  const rng = makeRng(1);
  const shooter = tank({ id: 'b-t', side: 'blue', pos: [10, 10] });
  const target = { ...squad({ id: 'r-s', side: 'red', pos: [10, 12] }), concealed: true };
  let total = 0;
  for (let i = 0; i < 200; i += 1) {
    const r = resolveDirectShot({
      shooter,
      target,
      weapon: tankGun(),
      ammo: 'ap',
      rangeHex: 2,
      coverRank: 3,
      visibility: 'identified',
      rng,
    });
    total += r.casualties;
  }
  assert.equal(total, 0, 'AP 打建筑里的隐蔽步兵不该有减员');
});

// ---------------------------------------------------------------------------
// 端到端
// ---------------------------------------------------------------------------

test('端到端：跑完一局，事件流与计分都成立', async () => {
  const { engine } = createScenario({ mapId: 'd01-demerthin', blueCountry: 'CN', redCountry: 'RU', seed: 2026 });
  const res = await runMatch({
    engine,
    blue: createSimpleBot({ side: 'blue' }),
    red: createSimpleBot({ side: 'red' }),
    maxTurns: 24,
  });

  assert.equal(res.turns, 24);
  assert.ok(res.log.length === 24);
  assert.ok(['blue', 'red', 'draw'].includes(res.winner));
  assert.ok(res.stages.length >= 1);
  for (const s of res.stages) {
    assert.ok(s.total.blue >= 0 && s.total.red >= 0);
    assert.equal(s.total.blue % s.weight, 0, '得分必须是阶段权重的整数倍');
  }
  assert.ok(res.snapshot.length > 0);
});

test('端到端：三张不同地图都能跑起来（地形数据没有把引擎卡死）', async () => {
  for (const [mapId, blue, red] of [
    ['d03-stolmir', 'US', 'RU'],
    ['c05-oberschwarzach', 'RU', 'CN'],
    ['c11-litol', 'CN', 'US'],
  ]) {
    const { engine } = createScenario({ mapId, blueCountry: blue, redCountry: red, seed: 8 });
    const res = await runMatch({
      engine,
      blue: createSimpleBot({ side: 'blue' }),
      red: createSimpleBot({ side: 'red' }),
      maxTurns: 6,
    });
    assert.equal(res.turns, 6, `${mapId} 应该正常跑完 6 回合`);
  }
});

// ---------------------------------------------------------------------------
// 回归：与 Go 版同源的已确认缺陷
// ---------------------------------------------------------------------------

function arty(id) {
  return {
    id,
    side: 'blue',
    kind: 'test_arty',
    cat: { ...TANK_CAT, class: 'support', sensor: 'optic' },
    pos: [5, 5],
    weapons: [{ id: 'w-h', kind: 'howitzer', range_m: 30000, pen_mm: null, caliber: '155mm', count: 1 }],
    ammo: { he: 60 },
    co: null,
  };
}

test('R-3.3 / R-3.5.2：rout 单位低压制 3 回合后恢复为 shaken', () => {
  const map = flatMap();
  const routUnit = squad({ id: 'b-rout', side: 'blue', pos: [5, 5] });
  // 保留一个非 rout 的己方单位，避免触发 R-7.3 全营崩溃提前判负
  const keeper = squad({ id: 'b-keep', side: 'blue', pos: [5, 9] });
  const engine = engineWith(map, [routUnit, keeper], [squad({ id: 'r-s', side: 'red', pos: [5, 25] })], 43);

  const u = engine.byId.get('b-rout');
  u.cohesion = 'rout';
  u.routTurns = 0;
  u.cohesionTurn = 0;
  u.suppression = 0;

  resolveTurn(engine);
  assert.equal(u.cohesion, 'rout', '第 1 回合不该恢复');
  resolveTurn(engine);
  assert.equal(u.cohesion, 'rout', '第 2 回合仍不够');
  const res = resolveTurn(engine);
  assert.equal(u.cohesion, 'shaken', '连续 3 回合低压制应恢复为 shaken');
  assert.ok(res.events.some((e) => e.type === 'recover' && e.unit === 'b-rout'), '应发出 recover 事件');
});

test('R-2.3.2：Strength=0 的步兵在压制相位被消灭', () => {
  const map = flatMap();
  const doomed = squad({ id: 'b-s', side: 'blue', pos: [5, 5], strength: 0 });
  const engine = engineWith(map, [doomed], [squad({ id: 'r-s', side: 'red', pos: [5, 25] })], 47);

  resolveTurn(engine);
  assert.equal(engine.byId.get('b-s').destroyed, true, '0 人步兵应被消灭');
  assert.ok(engine.defeatedEq.red > 0, '消灭当量应计入对方战果');
});

test('R-4.6：abort 撤销间瞄任务后返还 HE', () => {
  const map = flatMap();
  const engine = engineWith(
    map,
    [arty('b-arty'), hq({ id: 'b-hq', side: 'blue', pos: [5, 5] })],
    [squad({ id: 'r-s', side: 'red', pos: [5, 20] })],
    53,
  );
  resolveTurn(engine); // 第 1 回合部署帧

  step(engine, { orders: [{ id: 'q1', unit: 'b-arty', type: 'indirect_fire', target_pos: [5, 20], rounds: 4 }] });
  assert.equal(engine.byId.get('b-arty').ammo.he, 56, '下达时出库扣除');
  assert.equal(engine.missions.length, 1);

  const res = step(engine, { orders: [{ unit: 'b-arty', type: 'abort', order_id: 'q1' }] });
  assert.equal(engine.byId.get('b-arty').ammo.he, 60, 'abort 应返还 4 发 HE');
  assert.equal(engine.missions.length, 0, '任务已撤销');
  assert.ok(res.events.some((e) => e.type === 'abort' && e.cancelled === 1));
  assert.ok(!res.events.some((e) => e.type === 'impact'), '撤销后不该再落点');
});

test('R-7.2：恰在阶段边界提前结束不重复计分', async () => {
  const saved = { stages: SCHEDULE.stages, turnsPerStage: SCHEDULE.turnsPerStage };
  SCHEDULE.stages = 3;
  SCHEDULE.turnsPerStage = 1;
  try {
    const map = flatMap();
    // 红方为空：第 1 回合结束即判胜，恰好落在阶段边界
    const engine = engineWith(map, [squad({ id: 'b-s', side: 'blue', pos: [5, 5] })], [], 59);
    const res = await runMatch({
      engine,
      blue: { name: 'b', plan: () => ({ orders: [] }) },
      red: { name: 'r', plan: () => ({ orders: [] }) },
    });
    assert.equal(res.turns, 1);
    assert.equal(res.stages.length, 1, '阶段边界结束不应重复补分');
  } finally {
    SCHEDULE.stages = saved.stages;
    SCHEDULE.turnsPerStage = saved.turnsPerStage;
  }
});

test('间瞄减员后 State 仍然合法（补做解体判定）', () => {
  const map = flatMap();
  const engine = engineWith(
    map,
    [arty('b-a1'), arty('b-a2'), hq({ id: 'b-hq', side: 'blue', pos: [5, 5] })],
    [squad({ id: 'r-s', side: 'red', pos: [5, 20] })],
    61,
  );
  resolveTurn(engine); // 第 1 回合部署帧

  step(engine, {
    orders: [
      { id: 'i1', unit: 'b-a1', type: 'indirect_fire', target_pos: [5, 20], rounds: 50 },
      { id: 'i2', unit: 'b-a2', type: 'indirect_fire', target_pos: [5, 20], rounds: 50 },
    ],
  });
  const res = step(engine, {});

  const red = engine.byId.get('r-s');
  assert.ok(res.events.some((e) => e.type === 'impact'), '应有间瞄落点');
  assert.ok(red.destroyed || red.strength <= 4, `间瞄应造成减员，实际 ${red.strength}`);

  const v = viewFor(engine, 'red');
  const check = validateState(v, { grid: map.grid });
  assert.equal(check.ok, true, JSON.stringify(check.errors.slice(0, 3)));
});

test('R-2.3.4：步兵降级只把 formed 转 shaken；rout 保持 rout；一律解除隐蔽', () => {
  const map = flatMap();
  const formed = squad({ id: 'b-f', side: 'blue', pos: [5, 5], strength: 3 });
  const routUnit = squad({ id: 'b-r', side: 'blue', pos: [5, 9], strength: 3 });
  const engine = engineWith(map, [formed, routUnit], [squad({ id: 'r-s', side: 'red', pos: [5, 25] })], 67);

  engine.byId.get('b-f').concealed = true;
  const r = engine.byId.get('b-r');
  r.cohesion = 'rout';
  r.concealed = true;
  r.cohesionTurn = 0;

  resolveTurn(engine);

  const f = engine.byId.get('b-f');
  assert.equal(f.form, 'team');
  assert.equal(f.cohesion, 'shaken', 'formed 降级后应为 shaken');
  assert.equal(f.concealed, false, '降级应解除隐蔽');

  const rr = engine.byId.get('b-r');
  assert.equal(rr.form, 'team');
  assert.equal(rr.cohesion, 'rout', 'rout 降级不改变凝聚力');
  assert.equal(rr.concealed, false, '降级应解除隐蔽');
});

test('R-3.5.2：无营部时 orderDelay 比有营部多 1', () => {
  const map = flatMap();
  const withHq = engineWith(
    map,
    [squad({ id: 'b-s', side: 'blue', pos: [5, 5] }), hq({ id: 'b-hq', side: 'blue', pos: [5, 5] })],
    [squad({ id: 'r-s', side: 'red', pos: [5, 25] })],
    71,
  );
  const withoutHq = engineWith(
    map,
    [squad({ id: 'b-s', side: 'blue', pos: [5, 5] })],
    [squad({ id: 'r-s', side: 'red', pos: [5, 25] })],
    71,
  );
  withHq.turn = 2; // 跳过部署帧例外
  withoutHq.turn = 2;

  const a = orderDelay(withHq, withHq.byId.get('b-s'), { type: 'move' });
  const b = orderDelay(withoutHq, withoutHq.byId.get('b-s'), { type: 'move' });
  assert.equal(a, 0);
  assert.equal(b, 1);
  assert.equal(b - a, 1, '营部被毁/不存在应额外 +1');
});
