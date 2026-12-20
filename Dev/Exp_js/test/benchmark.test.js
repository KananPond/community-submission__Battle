/**
 * M4 · 基准 bot：中等 / 强两档。
 *
 * 覆盖：档位接口、强档的核心区集中与落点分散、行军/战斗姿态、连部 standoff、
 * 建筑群隐蔽与待机射界、无人机前出侦察、炮兵目标指示过滤、补给排序，
 * 以及同国对称图上强档换边都能战胜中等档（区分度验收）。
 */

import test from 'node:test';
import assert from 'node:assert/strict';

import { createBenchmarkBot, createMediumBot, createStrongBot } from '../src/bots/benchmark.js';
import { createScenario } from '../src/sim/scenario.js';
import { createMap, bearing, inSector } from '../src/sim/map.js';
import { runMatch } from '../src/sim/match.js';
import { distance } from '../src/protocol/hex.js';

function makeView({
  side = 'blue',
  turn = 2,
  cols = 30,
  rows = 30,
  units = [],
  enemies = [],
  objectives = [],
  intel = [],
  cells = {},
} = {}) {
  const lines = Array.from({ length: rows }, (_, r) => (
    Array.from({ length: cols }, (_, c) => cells[`${c},${r}`] ?? 'O').join('')
  ));
  return {
    version: 2,
    turn,
    phase: 'planning',
    side,
    units,
    visible_enemies: enemies,
    terrain: {
      grid: [cols, rows],
      rows: lines,
      road_rows: lines.map((l) => '0'.repeat(l.length)),
      changed_rows: {},
    },
    intel,
    uav_stock: {},
    air: { fighters: [], acm: 55, used_this_turn: true },
    enemy_air: { count: 0, acm: 55 },
    radars: [],
    objectives,
    friendly_fire_warning: [],
    rejections: [],
  };
}

function unit(id, kind, pos, extra = {}) {
  return {
    id,
    kind,
    pos,
    facing: 0,
    posture: 'combat',
    concealed: false,
    suppression: 0,
    cohesion: 'formed',
    in_net: true,
    pending: null,
    ...extra,
  };
}

function enemy(id, pos, extra = {}) {
  return {
    id,
    cls: 'inf',
    kind: 'ru_rifle_squad',
    pos,
    confidence: 'identified',
    facing: 180,
    stale: false,
    last_seen_turn: 1,
    ...extra,
  };
}

const ordersOf = (out, id) => out.orders.filter((o) => o.unit === id);

test('基准 bot：档位接口、未知档位报错与同种子命令确定', () => {
  assert.throws(
    () => createBenchmarkBot({ side: 'blue', level: 'hard' }),
    /未知基准档位/,
  );

  const core = { id: 'O1', pos: [15, 15], kind: 'core', owner: 'neutral' };
  const view = makeView({
    turn: 2,
    objectives: [core],
    units: [unit('b-a', 'cn_rifle_squad', [15, 3], { form: 'squad', strength: 6, ammo: { small_arms: 12 } })],
  });

  const m1 = createBenchmarkBot({ side: 'blue', level: 'medium' });
  const m2 = createMediumBot({ side: 'blue' });
  assert.equal(m1.name, 'benchmark-medium-blue');
  assert.equal(m2.name, 'benchmark-medium-blue');
  assert.equal(m1.side, 'blue');
  assert.deepEqual(m1.plan(view), m2.plan(view), '中等档复用参考 bot');

  const strong = createStrongBot({ side: 'red' });
  assert.equal(strong.name, 'benchmark-strong-red');
  assert.equal(strong.side, 'red');
  assert.equal(strong.turnsPlanned, 0);
  const out = strong.plan(makeView({
    side: 'red',
    turn: 2,
    objectives: [{ id: 'O1', pos: [15, 15], kind: 'core', owner: 'neutral' }],
    units: [unit('r-a', 'cn_rifle_squad', [15, 27], { form: 'squad', strength: 6, ammo: { small_arms: 12 } })],
  }));
  assert.ok(Array.isArray(out.orders));
  assert.equal(strong.turnsPlanned, 1);

  const a = createStrongBot({ side: 'blue' });
  const b = createStrongBot({ side: 'blue' });
  assert.deepEqual(a.plan(structuredClone(view)), b.plan(structuredClone(view)));
});

test('基准 bot（强）：集中 core、判定区内分散落点、远距离切行军态', () => {
  const core = { id: 'O1', pos: [15, 15], kind: 'core', owner: 'neutral' };
  const view = makeView({
    turn: 2,
    objectives: [core],
    units: [
      unit('b-a', 'cn_rifle_squad', [15, 3], { form: 'squad', strength: 6, ammo: { small_arms: 12 } }),
      unit('b-b', 'cn_rifle_squad', [14, 3], { form: 'squad', strength: 6, ammo: { small_arms: 12 } }),
    ],
  });
  const bot = createStrongBot({ side: 'blue' });
  const out = bot.plan(view);

  const ends = [];
  for (const id of ['b-a', 'b-b']) {
    const orders = ordersOf(out, id);
    const moves = orders.filter((o) => o.type === 'move');
    assert.equal(moves.length, 1, `${id} 应只有一条 move`);
    const path = moves[0].path;
    assert.ok(path.length > 1);
    assert.deepEqual(path[0], view.units.find((u) => u.id === id).pos);
    const end = path[path.length - 1];
    assert.ok(distance(end, core.pos) <= 1, `${id} 的落点应在 core 判定区内`);
    ends.push(end);
    const posture = orders.find((o) => o.type === 'posture');
    assert.equal(posture?.value, 'march', '远距且无敌情时切行军态');
  }
  assert.notDeepEqual(ends[0], ends[1], '两个单位在判定区内分散落户');

  const near = makeView({
    turn: 2,
    objectives: [core],
    units: [
      unit('b-a', 'cn_rifle_squad', [15, 3], {
        form: 'squad',
        strength: 6,
        posture: 'march',
        ammo: { small_arms: 12 },
      }),
    ],
    enemies: [enemy('r-near', [15, 13])],
  });
  const nearOut = createStrongBot({ side: 'blue' }).plan(near);
  assert.ok(ordersOf(nearOut, 'b-a').some((o) => o.type === 'move'));
  assert.equal(
    ordersOf(nearOut, 'b-a').find((o) => o.type === 'posture')?.value,
    'combat',
    '18 格内出现可见敌人时切回战斗态',
  );
});

test('基准 bot（强）：核心区隐蔽 / 待机射界，连部保持 6 格 standoff 且不直射', () => {
  const core = { id: 'O1', pos: [15, 15], kind: 'core', owner: 'neutral' };

  const hideOut = createStrongBot({ side: 'blue' }).plan(makeView({
    turn: 2,
    cols: 24,
    rows: 24,
    cells: { '15,15': 'U' },
    objectives: [core],
    units: [unit('b-s', 'cn_rifle_squad', [15, 15], { form: 'squad', strength: 6, ammo: { small_arms: 12 } })],
  }));
  const hideOrders = ordersOf(hideOut, 'b-s');
  assert.ok(hideOrders.some((o) => o.type === 'conceal'), '建筑群内无敌情应隐蔽驻守');
  assert.ok(!hideOrders.some((o) => o.type === 'overwatch' || o.type === 'move'));

  const owOut = createStrongBot({ side: 'blue' }).plan(makeView({
    turn: 2,
    objectives: [core],
    units: [unit('b-s', 'cn_rifle_squad', [15, 15], { form: 'squad', strength: 6, ammo: { small_arms: 12 } })],
    enemies: [enemy('r-ow', [24, 15])],
  }));
  const ow = ordersOf(owOut, 'b-s').find((o) => o.type === 'overwatch');
  assert.ok(ow, '开阔地应待机射击');
  assert.equal(ow.sector.length, 2);
  const dir = bearing([15, 15], [24, 15]);
  assert.equal(inSector(ow.sector, dir), true, '射界应覆盖最近威胁方向');
  assert.equal(inSector(ow.sector, (dir + 180) % 360), false, '射界不应覆盖反方向');

  const hqOut = createStrongBot({ side: 'blue' }).plan(makeView({
    turn: 2,
    objectives: [core],
    units: [unit('b-hq', 'cn_company_hq', [15, 3], { ammo: { he: 4 } })],
    enemies: [enemy('r-hq', [15, 8])],
  }));
  const hqOrders = ordersOf(hqOut, 'b-hq');
  assert.ok(!hqOrders.some((o) => o.type === 'fire'), '连部不参与直射');
  const hqMove = hqOrders.find((o) => o.type === 'move');
  assert.ok(hqMove, '连部应跟到目标区附近');
  const end = hqMove.path[hqMove.path.length - 1];
  assert.ok(distance(end, core.pos) >= 6, '连部在目标区外 6 格止步');
});

test('基准 bot（强）：无人机前出敌半场，炮兵过滤情报，补给按缺弹排序', () => {
  const uavOut = createStrongBot({ side: 'blue' }).plan(makeView({
    turn: 2,
    objectives: [
      { id: 'O1', pos: [10, 20], kind: 'core', owner: 'neutral' },
      { id: 'O2', pos: [10, 25], kind: 'edge', owner: 'neutral' },
    ],
    units: [unit('b-uav', 'cn_ch4', [10, 5], { endurance_left: 4, operator: 'b-op' })],
  }));
  const uavOrders = ordersOf(uavOut, 'b-uav');
  assert.equal(uavOrders.length, 1);
  assert.equal(uavOrders[0].type, 'move');
  const uavPath = uavOrders[0].path;
  assert.deepEqual(uavPath[0], [10, 5]);
  assert.ok(uavPath.length > 1 && uavPath.length <= 11, '无人机单回合最多 10 步');
  assert.ok(distance(uavPath.at(-1), [10, 20]) < distance([10, 5], [10, 20]), '朝敌方半场高价值目标前出');

  const expiredOut = createStrongBot({ side: 'blue' }).plan(makeView({
    turn: 10,
    units: [unit('b-arty', 'cn_plz52', [2, 2], { ammo: { he: 24, smoke: 6 } })],
    enemies: [enemy('r1', [10, 10])],
    intel: [
      { id: 'i-old', level: 'L1', approx_pos: [10, 10], expires_turn: 9, source: 'cb_radar', target_id: 'r1' },
    ],
  }));
  assert.equal(ordersOf(expiredOut, 'b-arty').length, 0, '过期情报不能作为间瞄输入');

  const filteredOut = createStrongBot({ side: 'blue' }).plan(makeView({
    turn: 10,
    cols: 40,
    rows: 40,
    units: [
      unit('b-arty', 'cn_plz52', [2, 2], { ammo: { he: 24, smoke: 6 } }),
      unit('b-friend', 'cn_rifle_squad', [8, 10], { form: 'squad', strength: 6, ammo: {} }),
    ],
    enemies: [enemy('r1', [10, 10]), enemy('r2', [8, 10]), enemy('r3', [35, 35])],
    intel: [
      { id: 'i-old', level: 'L1', approx_pos: [10, 10], expires_turn: 9, source: 'cb_radar', target_id: 'r1' },
      { id: 'i-stale', level: 'L2', approx_pos: [11, 11], expires_turn: 12, source: 'inf_designate', target_id: 'r1' },
      { id: 'i-ff', level: 'L2', approx_pos: [8, 10], expires_turn: 12, source: 'inf_designate', target_id: 'r2' },
      { id: 'i-z-far', level: 'L2', approx_pos: [35, 35], expires_turn: 12, source: 'inf_designate', target_id: 'r3' },
      { id: 'i-a-ok', level: 'L2', approx_pos: [10, 10], expires_turn: 12, source: 'inf_designate', target_id: 'r1' },
    ],
  }));
  const indirect = ordersOf(filteredOut, 'b-arty').find((o) => o.type === 'indirect_fire');
  assert.ok(indirect, '应有合法的间瞄命令');
  assert.deepEqual(indirect.indication, { level: 'L2', intel_id: 'i-a-ok' });

  const supplyOut = createStrongBot({ side: 'blue' }).plan(makeView({
    turn: 2,
    cols: 20,
    rows: 20,
    units: [
      unit('b-truck', 'cn_supply_truck', [5, 5], {
        supply: { small_arms: 60, he: 48, atgm: 8 },
        supply_max_targets: 3,
      }),
      unit('b-u1', 'cn_rifle_squad', [5, 6], { form: 'squad', strength: 6, ammo: { small_arms: 2, he: 10 } }),
      unit('b-u2', 'cn_rifle_squad', [6, 5], { form: 'squad', strength: 6, ammo: { small_arms: 1, atgm: 4 } }),
      unit('b-u3', 'cn_rifle_squad', [4, 5], { form: 'squad', strength: 6, ammo: { small_arms: 0, he: 0 } }),
    ],
  }));
  const supply = ordersOf(supplyOut, 'b-truck').find((o) => o.type === 'supply');
  assert.ok(supply);
  assert.deepEqual(supply.targets, ['b-u3', 'b-u2', 'b-u1'], '缺弹最严重的先补');
});

test('基准 bot：同国对称图强档换边均胜中等档（两档有区分度）', async () => {
  const size = 40;
  const terrain = Array.from({ length: size }, () => Array(size).fill('O'));
  const map = createMap({
    id: 'sym-40',
    name: 'sym-40',
    grid: { cols: size, rows: size, hex_m: 100 },
    terrain,
    objectives: [
      { id: 'O1', hex: [19, 19], kind: 'core' },
      { id: 'O2', hex: [19, 12], kind: 'hub' },
      { id: 'O3', hex: [19, 27], kind: 'hub' },
      { id: 'O4', hex: [8, 10], kind: 'height' },
      { id: 'O5', hex: [8, 29], kind: 'height' },
      { id: 'O6', hex: [29, 10], kind: 'edge' },
      { id: 'O7', hex: [29, 29], kind: 'edge' },
    ],
  });

  for (const [blueLevel, redLevel, expected] of [
    ['strong', 'medium', 'blue'],
    ['medium', 'strong', 'red'],
  ]) {
    const { engine } = createScenario({
      map,
      seed: 20261204,
      blueCountry: 'CN',
      redCountry: 'CN',
    });
    const result = await runMatch({
      engine,
      blue: createBenchmarkBot({ side: 'blue', level: blueLevel }),
      red: createBenchmarkBot({ side: 'red', level: redLevel }),
      maxTurns: 40,
    });
    assert.equal(result.winner, expected, `${blueLevel}(蓝) vs ${redLevel}(红) 应由强档获胜`);
    assert.equal(result.finished, true, '强档应提前达成即时胜利');
    assert.ok(result.turns < 40);
    assert.ok(
      result.log.every((line) => line.structureErrors === 0),
      '基准 bot 的命令必须全部通过协议校验',
    );
  }
});
