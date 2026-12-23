/**
 * 模拟核心的规则语义测试。
 *
 * 这里不测「打不打得中」——那取决于 tuning.js 的暂定值，改平衡就会变。
 * 测的是**规则结构**：相位顺序、move-or-fire、C2 延迟、弹药、迷雾、解体、确定性，
 * 以及 M3 的目标指示 / 电子战 / 无人机 / 空袭制空 / 对空 / 胜负计分。
 * 这些一旦破了，就是引擎实现错了，不是数值没调好。
 */

import test from 'node:test';
import assert from 'node:assert/strict';

import { createMap, hasLos, findPath, inSector, bearing, hexLine } from '../src/sim/map.js';
import {
  createEngine,
  submitOrders,
  resolveTurn,
  viewFor,
  refreshSight,
  orderDelay,
  columnShift,
  inEnemyZone,
  isBattalionHq,
} from '../src/sim/engine.js';
import { resolveDirectShot, domainOf, penetrationChance, armorFace } from '../src/sim/combat.js';
import { resolveAirDefense } from '../src/sim/airwar.js';
import { createScenario } from '../src/sim/scenario.js';
import { pointInZone } from '../src/sim/scenarioSpec.js';
import { runMatch, scoreSide, adjudicate, gradeOf, checkC1, checkC2 } from '../src/sim/match.js';
import { SCHEDULE, DEVIATION, HEX_DIRS, UAV, AIR, EW, SCORING, INDIRECT } from '../src/sim/tuning.js';
import { rollDeviation, displace, dirVector } from '../src/sim/intel.js';
import { validateState } from '../src/protocol/state.js';
import { neighbors, key, distance } from '../src/protocol/hex.js';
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

const SUPPORT_CAT = {
  class: 'support',
  sensor: 'optic',
  country: 'CN',
  armor_mm: null,
  mobility: { speed_kmh: 40, amphibious: false },
  special: [],
};

function rifle(count = 4) {
  return { id: 'w-rifle', kind: 'rifle', range_m: 800, pen_mm: null, caliber: '5.56', count };
}

function tankGun() {
  return { id: 'w-ap', kind: 'tank_gun', range_m: 2500, pen_mm: 700, caliber: '125mm', count: 1 };
}

function squad({ id, side, pos, strength = 6, ammo = { small_arms: 12 }, cat = INF_CAT, controls, kind = 'test_squad' }) {
  return {
    id,
    side,
    kind,
    cat,
    pos,
    form: 'squad',
    parent: null,
    strength,
    weapons: [rifle(4)],
    ammo,
    co: null,
    ...(controls ? { controls } : {}),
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

function artyUnit({ id, side = 'blue', pos = [5, 5], ammo = { he: 60, smoke: 6 } }) {
  return {
    id,
    side,
    kind: 'test_arty',
    cat: { ...TANK_CAT, class: 'support', sensor: 'optic' },
    pos,
    weapons: [{ id: 'w-h', kind: 'howitzer', range_m: 30000, pen_mm: null, caliber: '155mm', count: 1 }],
    ammo,
    co: null,
  };
}

function jammer({ id, side, pos, on = false }) {
  return {
    id,
    side,
    kind: 'test_jammer',
    cat: { ...SUPPORT_CAT, role: 'ew_jammer' },
    pos,
    weapons: [],
    ammo: {},
    co: null,
    ew: { role: 'ew_jammer', on },
  };
}

function detector({ id, side, pos, on = false }) {
  return {
    id,
    side,
    kind: 'test_detector',
    cat: { ...SUPPORT_CAT, role: 'ew_detector' },
    pos,
    weapons: [],
    ammo: {},
    co: null,
    ew: { role: 'ew_detector', on },
  };
}

function operator({ id, side, pos, controls }) {
  return {
    id,
    side,
    kind: 'test_operator',
    cat: { ...SUPPORT_CAT, role: 'uav_operator' },
    pos,
    weapons: [],
    ammo: {},
    co: null,
    controls,
  };
}

function samUnit({ id, side, pos }) {
  return {
    id,
    side,
    kind: 'test_sam',
    cat: { ...SUPPORT_CAT, role: 'sam', sensor: 'radar' },
    pos,
    weapons: [{ id: 'w-sam', kind: 'sam', range_m: 8000, pen_mm: null, caliber: 'sam', count: 1 }],
    ammo: { atgm: 4 },
    co: null,
  };
}

const UAV_CAT = {
  id: 'test_uav',
  class: 'recon',
  sensor: 'air',
  role: 'uav',
  country: 'CN',
  armor_mm: null,
  mobility: { speed_kmh: 200, amphibious: false },
  special: [],
};

const SMALL_UAV_CAT = { ...UAV_CAT, id: 'test_small_uav', role: 'recon_uav', special: ['hand_launched'] };

/** 直接放一架已经在空的无人机（跳过放飞流程，专测飞行 / 干扰 / 击落）。 */
function airborneUav({ id, side, pos, operatorId, endurance = 5, cat = UAV_CAT }) {
  return {
    id,
    side,
    kind: cat.id,
    cat,
    pos,
    weapons: [],
    ammo: {},
    co: null,
    isUav: true,
    operator: operatorId,
    endurance_left: endurance,
  };
}

/** 空引擎：只放给定单位，不放别的。 */
function engineWith(map, blue, red, seed = 1, config = {}) {
  return createEngine({ map, blue, red, seed, config });
}

function step(engine, blueOrders = { orders: [] }, redOrders = { orders: [] }) {
  const b = submitOrders(engine, 'blue', blueOrders);
  const r = submitOrders(engine, 'red', redOrders);
  const res = resolveTurn(engine);
  return { b, r, ...res };
}

/**
 * v2 协议下的测试 bot：缓存首帧地形行字符串，之后按 changed_rows 增量更新；
 * 朝敌方推进，看见敌人就开火。`src/bots/simple.js` 还停在 v1（读 terrain.cells），
 * 本文件自备一个，避免测试依赖一个必然报错的 bot。
 */
function testBot(side) {
  let terrain = null;
  return {
    name: `${side}-test`,
    plan(view) {
      if (view.terrain.rows) terrain = view.terrain.rows.slice();
      else if (view.terrain.changed_rows) {
        for (const [r, row] of Object.entries(view.terrain.changed_rows)) terrain[Number(r)] = row;
      }
      const [cols, rows] = view.terrain.grid;
      const fwd = side === 'blue' ? 1 : -1;
      const code = ([c, r]) => terrain[r][c];
      const inBounds = ([c, r]) => c >= 0 && c < cols && r >= 0 && r < rows;

      const orders = [];
      for (const u of view.units) {
        if (u.pending) continue;
        if (u.endurance_left !== undefined) continue; // 无人机不指挥

        // 看得见敌人就开火（HE 缺弹药 / 超射程由引擎回执）
        const foe = view.visible_enemies
          .filter((e) => e.confidence !== 'last_known')
          .sort((a, b) => distance(u.pos, a.pos) - distance(u.pos, b.pos) || (a.id < b.id ? -1 : 1))[0];
        if (foe && distance(u.pos, foe.pos) <= 12) {
          orders.push({ id: `f-${u.id}-${view.turn}`, unit: u.id, type: 'fire', target: foe.id, ammo: 'he' });
          continue;
        }

        // 否则朝敌方贪心走最多 4 格（引擎按 MP 截断）
        const foot = u.form !== undefined;
        const path = [u.pos];
        const seen = new Set([key(u.pos)]);
        let p = u.pos;
        for (let i = 0; i < 4; i += 1) {
          const cands = neighbors(p)
            .filter((n) => inBounds(n) && !seen.has(key(n)))
            .filter((n) => code(n) !== 'W' && (foot || code(n) !== 'U'))
            .sort((a, b) => ((b[1] - p[1]) * fwd) - ((a[1] - p[1]) * fwd) || a[0] - b[0] || a[1] - b[1]);
          if (cands.length === 0) break;
          p = cands[0];
          seen.add(key(p));
          path.push(p);
        }
        if (path.length >= 2) {
          orders.push({ id: `m-${u.id}-${view.turn}`, unit: u.id, type: 'move', path });
        }
      }
      return { orders };
    },
  };
}

// ---------------------------------------------------------------------------
// 地图
// ---------------------------------------------------------------------------

test('地图：地形代码、边界与寻路', () => {
  const map = flatMap({ objectives: [{ id: 'O1', pos: [10, 10], kind: 'core' }] });
  assert.equal(map.code([0, 0]), 'O');
  assert.equal(map.grid.cols, 30);
  assert.equal(map.objectives[0].pos[0], 10);
  assert.equal(map.objectives[0].kind, 'core');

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
    terrain: Array.from({ length: 7 }, () => Array.from({ length: 7 }, (_, c) => (c === 3 ? 'W' : 'O'))),
  });
  assert.equal(findPath(sealed, [2, 2], [4, 2]), null, '整列都是水就过不去');
});

test('地图：目标点缺 kind 时按 R-1.3 自动分类（四类各至少 1 个）', () => {
  const map = createMap({
    id: 'auto',
    name: 'auto',
    grid: { cols: 10, rows: 10, hex_m: 100 },
    terrain: Array.from({ length: 10 }, () => Array(10).fill('O')),
    objectives: [
      { id: 'O1', hex: [2, 2] },
      { id: 'O2', hex: [5, 5] },
      { id: 'O3', hex: [7, 7] },
      { id: 'O4', hex: [8, 2] },
    ],
    building_density: Array.from({ length: 10 }, (_, r) => Array.from({ length: 10 }, (_, c) => (r === 2 && c === 2 ? 3 : 0))),
    elevation_m: Array.from({ length: 10 }, (_, r) => Array.from({ length: 10 }, (_, c) => (r === 7 && c === 7 ? 100 : 0))),
  });
  const kinds = map.objectives.map((o) => o.kind).sort();
  assert.equal(map.objectives.find((o) => o.id === 'O1').kind, 'core', '建筑密度最高者为 core');
  assert.equal(map.objectives.find((o) => o.id === 'O3').kind, 'height', '高程归一 ≥0.7 为 height');
  assert.ok(kinds.includes('hub'), '四类每类至少 1 个，缺的那类由次高点补齐');
  assert.ok(kinds.includes('edge'));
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
  const engine = engineWith(
    map,
    [
      artyUnit({ id: 'b-arty', pos: [5, 5] }),
      hq({ id: 'b-hq', side: 'blue', pos: [5, 18] }),
      squad({ id: 'b-obs', side: 'blue', pos: [5, 18] }),
    ],
    [squad({ id: 'r-s', side: 'red', pos: [5, 20] })],
    13,
  );
  resolveTurn(engine); // 跳过部署帧

  // 先让观察员标定出 L2
  step(engine, { orders: [{ id: 'g', unit: 'b-obs', type: 'guide', target: 'r-s' }] });
  const intelId = engine.intel.blue.find((i) => i.level === 'L2')?.id;
  assert.ok(intelId, '蓝方应持有 L2 情报');

  const sub = submitOrders(engine, 'blue', {
    orders: [{ id: 'i1', unit: 'b-arty', type: 'indirect_fire', indication: { level: 'L2', intel_id: intelId }, rounds: 4 }],
  });
  assert.equal(sub.rejected.length, 0, JSON.stringify(sub.rejected));
  const u = engine.byId.get('b-arty');
  assert.equal(u.pending.delay, 0, 'R-3.5.4：间瞄不吃 C2 延迟（炮组此时还在连部覆盖之外）');

  resolveTurn(engine);
  assert.equal(u.ammo.he, 56, 'R-4.6：生效时出库扣除');
  assert.equal(engine.missions.length, 1);
  assert.equal(engine.missions[0].arriveTurn, engine.turn, 'T 下达、T+1 落点');

  const r2 = resolveTurn(engine);
  assert.equal(engine.missions.length, 0, 'T+1 已结算');
  assert.ok(r2.events.some((e) => e.type === 'impact'), `落点事件应出现在 T+1，实际 ${r2.events.map((e) => e.type)}`);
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

test('迷雾：看不见的敌人不进 visible_enemies', () => {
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
  // 放两个点：占住一个不等于控制全部，否则会在第 3 回合就触发 R-7.3 V4
  const map = flatMap({
    objectives: [
      { id: 'O1', pos: [15, 15], kind: 'edge' },
      { id: 'O2', pos: [5, 25], kind: 'height' },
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
    const { engine } = createScenario({ mapId: 'd01-demerthin', blueCountry: 'CN', redCountry: 'RU', seed: 99 });
    const res = await runMatch({
      engine,
      blue: testBot('blue'),
      red: testBot('red'),
      maxTurns: 12,
    });
    return JSON.stringify({ snap: res.snapshot, totals: res.totals, turns: res.turns });
  };
  const a = await run();
  const b = await run();
  assert.equal(a, b, 'R-3.6：同种子重跑必须逐字节一致');
});

test('确定性：不同种子会走出不同结果（随机确实在起作用）', async () => {
  // 150×150 的真实图上两军从南北进场区走到接触要一百多个回合，靠它碰运气既慢又脆；
  // 这里用一张贴脸的小图保证几回合内必定交火。真实图的确定性由上一条用例覆盖。
  const run = async (seed) => {
    const engine = engineWith(
      flatMap(),
      // testBot 开火只带 he，弹药里没有 he 就永远打不起来
      [squad({ id: 'b-s', side: 'blue', pos: [8, 11], ammo: { small_arms: 12, he: 12 } }), tank({ id: 'b-t', side: 'blue', pos: [8, 12], ammo: { ap: 12, he: 12 } })],
      [squad({ id: 'r-s', side: 'red', pos: [15, 11], ammo: { small_arms: 12, he: 12 } }), tank({ id: 'r-t', side: 'red', pos: [15, 12], ammo: { ap: 12, he: 12 } })],
      seed,
    );
    const res = await runMatch({
      engine,
      blue: testBot('blue'),
      red: testBot('red'),
      maxTurns: 20,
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
// 视角协议（v2）
// ---------------------------------------------------------------------------

test('视角：整局每回合的 State 都能通过 validateState', async () => {
  const { engine, map } = createScenario({ mapId: 'c01-burghaun', blueCountry: 'CN', redCountry: 'RU', seed: 5 });
  const blue = testBot('blue');
  const red = testBot('red');

  for (let i = 0; i < 10; i += 1) {
    // 同一个视角对象既校验又给 bot：bot 需要首帧的全量行字符串来建地形缓存
    const views = { blue: viewFor(engine, 'blue'), red: viewFor(engine, 'red') };
    for (const side of ['blue', 'red']) {
      const v = views[side];
      const res = validateState(v, { grid: map.grid });
      assert.equal(res.ok, true, `turn ${v.turn} ${side}: ${JSON.stringify(res.errors.slice(0, 3))}`);
      assert.ok(v.units.every((u) => u.in_net !== undefined));
    }
    submitOrders(engine, 'blue', blue.plan(views.blue));
    submitOrders(engine, 'red', red.plan(views.red));
    resolveTurn(engine);
  }
});

test('视角：第一帧发全量地形行字符串，其后只发变化行', () => {
  const map = flatMap();
  const engine = engineWith(map, [squad({ id: 'b-s', side: 'blue', pos: [5, 5] })], [], 3);
  const v1 = viewFor(engine, 'blue');
  assert.equal(v1.terrain.rows.length, 30);
  assert.equal(v1.terrain.rows[0].length, 30);
  assert.equal(v1.terrain.road_rows.length, 30, '首帧必须同时给道路叠加层');
  assert.deepEqual(v1.terrain.changed_rows, {});
  assert.equal(v1.terrain.cells, undefined, 'v2 起 cells 作废');

  const v2 = viewFor(engine, 'blue');
  assert.equal(v2.terrain.rows, undefined, '之后不再重复发全量');
  assert.deepEqual(v2.terrain.changed_rows, {}, '没变化就是空对象');

  // 烟幕生灭 → 该行进入 changed_rows
  engine.smoke.set(key([7, 5]), 2);
  const v3 = viewFor(engine, 'blue');
  assert.deepEqual(Object.keys(v3.terrain.changed_rows), ['5']);
  assert.equal(v3.terrain.changed_rows['5'][7], 'S', '烟幕叠在地形代码上');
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
// M3 · 目标指示（R-1.4.7）
// ---------------------------------------------------------------------------

test('intel：步兵目视标定产出 L2，approx_pos 就是真实格，偏差不下发', () => {
  const map = flatMap();
  const blue = [squad({ id: 'b-s', side: 'blue', pos: [5, 5] }), hq({ id: 'b-hq', side: 'blue', pos: [5, 5] })];
  const red = [squad({ id: 'r-s', side: 'red', pos: [5, 9] })];
  const engine = engineWith(map, blue, red, 101);
  refreshSight(engine);

  const res = step(engine, { orders: [{ id: 'g1', unit: 'b-s', type: 'guide', target: 'r-s' }] });
  const created = res.events.find((e) => e.type === 'intel_created');
  assert.ok(created, '应产出 intel_created 事件');
  assert.equal(created.level, 'L2');
  assert.equal(created.source, 'inf_designate');
  assert.equal(created.deviation, 0, 'L2 不掷表 1');
  assert.deepEqual(created.approx_pos, [5, 9]);

  const it = engine.intel.blue[0];
  assert.equal(it.expires_turn, it.created_turn + INDICATION_L2_TTL, 'L2 = 生成回合 + 2');
  assert.deepEqual(it.approx_pos, [5, 9]);

  const view = viewFor(engine, 'blue');
  assert.equal(view.intel[0].deviation, undefined, 'R-1.4.7：偏差不下发到 State');
  assert.equal(validateState(view, { grid: map.grid }).ok, true);
});
const INDICATION_L2_TTL = 2;

test('intel：反炮兵雷达捕获产出 L1，偏差落在表 1 + 来源修正上', () => {
  const map = flatMap();
  const engine = engineWith(
    map,
    [artyUnit({ id: 'b-arty', pos: [5, 5] }), hq({ id: 'b-hq', side: 'blue', pos: [5, 5] })],
    [squad({ id: 'r-s', side: 'red', pos: [5, 20] })],
    103,
  );
  resolveTurn(engine);

  // 蓝方先标定出 L2，再开炮 → 红方雷达在落点相位末捕获蓝方炮兵
  submitOrders(engine, 'blue', { orders: [{ id: 'g', unit: 'b-s-proxy', type: 'guide', target: 'r-s' }] });
  // 上面那条没有这个单位，会整帧被拒；改用直接造 L2 的方式
  engine.intel.blue.push({
    id: 'i-manual',
    side: 'blue',
    level: 'L2',
    source: 'inf_designate',
    target_id: 'r-s',
    approx_pos: [5, 20],
    true_pos: [5, 20],
    deviation: 0,
    dir: 0,
    roll: null,
    created_turn: engine.turn,
    expires_turn: engine.turn + 2,
  });

  step(engine, {
    orders: [{ id: 'f', unit: 'b-arty', type: 'indirect_fire', indication: { level: 'L2', intel_id: 'i-manual' }, rounds: 2 }],
  });
  const res = step(engine);

  const capture = res.events.find((e) => e.type === 'intel_created' && e.source === 'cb_radar');
  assert.ok(capture, `应有反炮兵捕获，实际 ${res.events.map((e) => e.type)}`);
  assert.equal(capture.side, 'red');
  assert.equal(capture.target, 'b-arty');
  assert.deepEqual(capture.true_pos, [5, 5], '捕获的是开火时所在格');
  // 表 1 基础值 + cb_radar(−1)，不小于 0
  assert.ok(capture.deviation >= 0 && capture.deviation <= 5);
  assert.equal(engine.intel.red[0].expires_turn, engine.turn - 1 + 1, 'L1 = 生成回合 + 1');
});

test('intel：禁盲打——未知 intel_id / 级别不符 / 过期 / L2 失效各回执不同码', () => {
  const map = flatMap();
  const blue = [squad({ id: 'b-s', side: 'blue', pos: [5, 5] }), artyUnit({ id: 'b-arty', pos: [5, 5] }), hq({ id: 'b-hq', side: 'blue', pos: [5, 5] })];
  const red = [squad({ id: 'r-s', side: 'red', pos: [5, 9] })];
  const engine = engineWith(map, blue, red, 107);
  refreshSight(engine);

  const fire = (indication) => submitOrders(engine, 'blue', {
    orders: [{ id: `f-${Math.random()}`, unit: 'b-arty', type: 'indirect_fire', indication, rounds: 1 }],
  });

  // ① intel_id 不存在 → NO_INDICATION
  assert.equal(fire({ level: 'L1', intel_id: 'i-999' }).rejected[0]?.reason, 'NO_INDICATION');

  // ② 造一条 L2，级别故意报 L1 → INTEL_MISMATCH
  step(engine, { orders: [{ id: 'g', unit: 'b-s', type: 'guide', target: 'r-s' }] });
  const l2 = engine.intel.blue.find((i) => i.level === 'L2');
  assert.ok(l2);
  assert.equal(fire({ level: 'L1', intel_id: l2.id }).rejected[0]?.reason, 'INTEL_MISMATCH');

  // ③ L2 目标移动 → INTEL_STALE
  engine.byId.get('r-s').pos = [6, 9];
  assert.equal(fire({ level: 'L2', intel_id: l2.id }).rejected[0]?.reason, 'INTEL_STALE');

  // ④ 过期 → INTEL_EXPIRED（expires_turn < 本回合）
  engine.byId.get('r-s').pos = [5, 9];
  l2.expires_turn = engine.turn - 1;
  assert.equal(fire({ level: 'L2', intel_id: l2.id }).rejected[0]?.reason, 'INTEL_EXPIRED');
});

test('intel：标定条件不满足回执 L2_BLOCKED（超观察距离 / 目标在树林内且距离 >1）', () => {
  const map = createMap({
    id: 'f2',
    name: 'f2',
    grid: { cols: 20, rows: 20, hex_m: 100 },
    terrain: Array.from({ length: 20 }, (_, r) => Array.from({ length: 20 }, (_, c) => (c === 5 && r === 9 ? 'F' : 'O'))),
  });
  const blue = [squad({ id: 'b-s', side: 'blue', pos: [5, 5] }), hq({ id: 'b-hq', side: 'blue', pos: [5, 5] })];
  const red = [squad({ id: 'r-s', side: 'red', pos: [5, 14] })];
  const engine = engineWith(map, blue, red, 109);
  refreshSight(engine);

  let res = step(engine, { orders: [{ unit: 'b-s', type: 'guide', target: 'r-s' }] });
  assert.ok(res.events.some((e) => e.type === 'reject' && e.reason === 'L2_BLOCKED'), '9 格外的步兵不该标定成功');

  // 目标挪进树林，2 格距离也标定不了（R-1.4.7 ④）
  engine.byId.get('r-s').pos = [5, 9];
  refreshSight(engine);
  res = step(engine, { orders: [{ unit: 'b-s', type: 'guide', target: 'r-s' }] });
  assert.ok(res.events.some((e) => e.type === 'reject' && e.reason === 'L2_BLOCKED'));
});

test('intel：烟幕是禁盲打的唯一例外，但 v2 没有 target_pos，无情报时回执 NO_INDICATION', () => {
  const map = flatMap();
  const engine = engineWith(
    map,
    [artyUnit({ id: 'b-arty', pos: [5, 5] }), hq({ id: 'b-hq', side: 'blue', pos: [5, 5] })],
    [squad({ id: 'r-s', side: 'red', pos: [5, 20] })],
    113,
  );
  resolveTurn(engine);

  // 协议层：烟幕不带 indication 也过得了结构校验
  const sub = submitOrders(engine, 'blue', {
    orders: [{ id: 's1', unit: 'b-arty', type: 'indirect_fire', ammo: 'smoke', rounds: 2 }],
  });
  assert.equal(sub.errors.length, 0, JSON.stringify(sub.errors));
  // 引擎层：没有可用的瞄准点，仍然不能盲打
  const res = resolveTurn(engine);
  assert.ok(res.events.some((e) => e.type === 'reject' && e.reason === 'NO_INDICATION'));
});

// ---------------------------------------------------------------------------
// M3 · 双层偏差（R-3.4）
// ---------------------------------------------------------------------------

test('偏差：两张表的频率与规则一致，修正只平移格数', () => {
  const rng = makeRng(2024);
  const n = 60000;
  const freq = new Array(11).fill(0);
  for (let i = 0; i < n; i += 1) freq[rollDeviation(rng, DEVIATION.locate.table).roll - 2] += 1;
  for (let k = 0; k < 11; k += 1) {
    const p = freq[k] / n;
    const expect = [1, 2, 3, 4, 5, 6, 5, 4, 3, 2, 1][k] / 36;
    assert.ok(Math.abs(p - expect) < 0.01, `2d6=${k + 2} 频率 ${p.toFixed(4)} 应≈${expect.toFixed(4)}`);
  }

  // 表 1：2d6=7 → 基础 2；cb_radar −1 → 1；再叠 +1 地形遮蔽 → 2
  assert.equal(rollDeviation(makeRng(1), DEVIATION.locate.table, {}).base >= 0, true);
  const probe = (table, mods) => {
    const r = makeRng(99);
    let found = null;
    for (let i = 0; i < 200 && !found; i += 1) {
      const out = rollDeviation(r, table, mods);
      if (out.roll === 7) found = out;
    }
    return found;
  };
  const t1 = probe(DEVIATION.locate.table, {});
  assert.equal(t1.base, 2, '表 1 的 2d6=7 → 2 格');
  assert.equal(probe(DEVIATION.locate.table, { cbRadar: -1 }).deviation, 1);
  assert.equal(probe(DEVIATION.locate.table, { cbRadar: -1, terrainMasked: 1 }).deviation, 2);

  // 表 2：2d6=7 → 基础 1；炮兵 +1 → 2；空袭 −1 → 0
  assert.equal(probe(DEVIATION.delivery.table, {}).base, 1, '表 2 的 2d6=7 → 1 格');
  assert.equal(probe(DEVIATION.delivery.table, { artillery: 1 }).deviation, 2);
  assert.equal(probe(DEVIATION.delivery.table, { airStrike: -1 }).deviation, 0);
});

test('偏差：L2 只吃投送一层，但落点仍会偏——两层互相独立', () => {
  const map = flatMap({ cols: 60, rows: 60 });
  const engine = engineWith(
    map,
    [artyUnit({ id: 'b-arty', pos: [5, 5] }), hq({ id: 'b-hq', side: 'blue', pos: [5, 5] })],
    [squad({ id: 'r-s', side: 'red', pos: [30, 30] })],
    127,
  );
  resolveTurn(engine);

  engine.intel.blue.push({
    id: 'i-l2',
    side: 'blue',
    level: 'L2',
    source: 'inf_designate',
    target_id: 'r-s',
    approx_pos: [30, 30],
    true_pos: [30, 30],
    deviation: 0,
    dir: 0,
    roll: null,
    created_turn: engine.turn,
    expires_turn: engine.turn + 2,
  });

  step(engine, {
    orders: [{ id: 'f', unit: 'b-arty', type: 'indirect_fire', indication: { level: 'L2', intel_id: 'i-l2' }, rounds: 1 }],
  });
  const res = step(engine);
  const impact = res.events.find((e) => e.type === 'impact');
  assert.ok(impact);
  assert.deepEqual(impact.aim, [30, 30], 'L2 的瞄准点就是真实格');
  assert.ok(distance(impact.aim, impact.impact) <= impact.deviation, '落点不会超出掷出的格数');
  assert.ok(impact.deviation <= 3 + 1, '表 2 最大 3 格 + 炮兵修正 1');
});

test('偏差：方向骰按列奇偶取向量，沿同一方向走出来的确实是一条直线', () => {
  for (let dir = 1; dir <= 6; dir += 1) {
    const map = flatMap({ cols: 60, rows: 60 });
    const start = [20, 20];
    const end = displace(map, start, dir, 6);
    assert.equal(distance(start, end), 6, `方向 ${dir} 走 6 格应该离起点 6 格`);
    // 中途每一步都在同一条 cube 直线上：逐格位移的列/行增量方向一致
    let p = start;
    for (let i = 0; i < 6; i += 1) {
      const v = dirVector(p, dir);
      p = [p[0] + v[0], p[1] + v[1]];
    }
    assert.deepEqual(p, end);
  }
  assert.deepEqual(HEX_DIRS.even[0], [0, 1], '方向 1 = 正上');
  assert.deepEqual(HEX_DIRS.odd[1], [1, 1], '奇数列的方向 2 = 右上');
  assert.deepEqual(HEX_DIRS.even[1], [1, 0], '偶数列的方向 2 = 右上');
});

test('偏差：偏出地图贴边，不重掷、不回绕', () => {
  const map = flatMap({ cols: 10, rows: 10 });
  // 起点在最北一行，方向 1（正上）偏 3 格 → 只能走到 row 9
  assert.deepEqual(displace(map, [4, 9], 1, 3), [4, 9]);
  assert.deepEqual(displace(map, [4, 8], 1, 3), [4, 9]);
  assert.deepEqual(displace(map, [0, 5], 6, 3), [0, 5], '最西一列往左上只能贴边');
  assert.deepEqual(displace(map, [3, 3], 4, 0), [3, 3], '0 格位移不消耗方向');
});

// ---------------------------------------------------------------------------
// M3 · 电子战（R-2.9）
// ---------------------------------------------------------------------------

test('电战：干扰组开机形成半径 2 格（19 格）禁飞区，状态跨回合保持', () => {
  const map = flatMap({ cols: 30, rows: 30 });
  const engine = engineWith(
    map,
    [hq({ id: 'b-hq', side: 'blue', pos: [5, 5] }), jammer({ id: 'b-jam', side: 'blue', pos: [5, 5] })],
    [squad({ id: 'r-s', side: 'red', pos: [5, 25] })],
    131,
  );
  resolveTurn(engine);

  assert.equal(inEnemyZone(engine, 'red', [10, 10]), false, '没开机就没有禁飞区');
  step(engine, { orders: [{ id: 'e1', unit: 'b-jam', type: 'ew_toggle', on: true }] });
  const jam = engine.byId.get('b-jam');
  assert.equal(jam.ew.on, true);

  // 19 格：中心 + 6 + 12
  let zone = 0;
  for (let c = 0; c < 30; c += 1) {
    for (let r = 0; r < 30; r += 1) if (inEnemyZone(engine, 'red', [c, r])) zone += 1;
  }
  assert.equal(zone, EW.jamHexes, `禁飞区应恰为 ${EW.jamHexes} 格，实际 ${zone}`);
  assert.equal(inEnemyZone(engine, 'red', [5, 7]), true);
  assert.equal(inEnemyZone(engine, 'red', [5, 8]), false, '半径 2 是硬边界');

  // 关机后消失；状态跨回合保持
  step(engine, { orders: [{ id: 'e2', unit: 'b-jam', type: 'ew_toggle', on: false }] });
  assert.equal(inEnemyZone(engine, 'red', [5, 7]), false);
});

test('电战：同一电战单位每回合只能切一次（EW_BUSY）', () => {
  const map = flatMap();
  const engine = engineWith(
    map,
    [hq({ id: 'b-hq', side: 'blue', pos: [5, 5] }), jammer({ id: 'b-jam', side: 'blue', pos: [5, 5] })],
    [squad({ id: 'r-s', side: 'red', pos: [5, 25] })],
    133,
  );
  resolveTurn(engine);

  const res = step(engine, {
    orders: [
      { id: 'e1', unit: 'b-jam', type: 'ew_toggle', on: true },
      { id: 'e2', unit: 'b-jam', type: 'ew_toggle', on: false },
    ],
  });
  assert.equal(res.b.rejected.length, 1);
  assert.equal(res.b.rejected[0].reason, 'EW_BUSY');
  assert.equal(engine.byId.get('b-jam').ew.on, true, '第二次切换被拒，状态保持第一次的结果');
});

test('电战：无人机路径在禁飞区边缘被截断，回执 UAV_JAMMED；干扰组被毁后禁飞区消失', () => {
  const map = flatMap({ cols: 30, rows: 30 });
  const engine = engineWith(
    map,
    [hq({ id: 'b-hq', side: 'blue', pos: [5, 5] }), operator({ id: 'b-op', side: 'blue', pos: [5, 2], controls: 'test_uav' })],
    [
      squad({ id: 'r-s', side: 'red', pos: [25, 25] }),
      jammer({ id: 'r-jam', side: 'red', pos: [10, 12], on: true }),
    ],
    137,
    { uavStock: { blue: { test_uav: 1 }, red: {} }, uavCatalog: { test_uav: UAV_CAT } },
  );
  const uav = airborneUav({ id: 'b-uav', side: 'blue', pos: [10, 5], operatorId: 'b-op', endurance: 6 });
  engine.units.push(uav);
  engine.units.sort((a, b) => (a.id < b.id ? -1 : 1));
  engine.byId.set(uav.id, uav);
  // hydrate 过的字段补齐（测试里直接塞对象，走的是引擎内部结构）
  uav.form = undefined;
  uav.strength = undefined;
  uav.cohesion = 'formed';
  uav.suppression = 0;
  uav.moveQueue = [];
  uav.movedThisTurn = false;
  uav.firedThisTurn = false;
  uav.owUsed = false;
  uav.concealed = false;
  uav.in_net = true;
  uav.pending = null;
  uav.active = null;
  uav.overwatch = null;
  uav.damaged = false;
  uav.destroyed = false;
  uav.routTurns = 0;
  uav.k = 1;
  uav.jammed = false;
  uav.jamSeenTurn = -1;
  uav.adActive = false;
  uav.launchedThisTurn = false;
  uav.refit = 0;
  uav.launchCount = 0;
  uav.ewToggledThisTurn = false;
  uav.lastEmitTurn = 0;
  uav.lastAimKey = null;

  // 一路往北，禁飞区中心在 [10,12]，半径 2 → 走到 [10,9] 就得停
  const res = step(engine, {
    orders: [{ id: 'm1', unit: 'b-uav', type: 'move', path: [[10, 5], [10, 6], [10, 7], [10, 8], [10, 9], [10, 10], [10, 11]] }],
  });
  assert.ok(res.events.some((e) => e.type === 'reject' && e.reason === 'UAV_JAMMED'), '应回执 UAV_JAMMED');
  assert.deepEqual(engine.byId.get('b-uav').pos, [10, 9], '停在禁飞区边缘（离中心 3 格）');

  // 干扰组被毁 → 禁飞区消失，无人机可以穿过去
  engine.byId.get('r-jam').destroyed = true;
  step(engine, {
    orders: [{ id: 'm2', unit: 'b-uav', type: 'move', path: [[10, 9], [10, 10], [10, 11]] }],
  });
  assert.deepEqual(engine.byId.get('b-uav').pos, [10, 11]);
});

test('电战：已在圈内的无人机本回合失效（不提供观察）', () => {
  const map = flatMap({ cols: 30, rows: 30 });
  const engine = engineWith(
    map,
    [hq({ id: 'b-hq', side: 'blue', pos: [5, 5] }), operator({ id: 'b-op', side: 'blue', pos: [5, 2], controls: 'test_uav' })],
    [
      squad({ id: 'r-s', side: 'red', pos: [12, 20] }),
      jammer({ id: 'r-jam', side: 'red', pos: [10, 12], on: true }),
    ],
    139,
    { uavStock: { blue: { test_uav: 1 }, red: {} }, uavCatalog: { test_uav: UAV_CAT } },
  );
  const uav = airborneUav({ id: 'b-uav', side: 'blue', pos: [10, 11], operatorId: 'b-op', endurance: 6 });
  engine.units.push(uav);
  engine.units.sort((a, b) => (a.id < b.id ? -1 : 1));
  engine.byId.set(uav.id, uav);
  for (const [k, v] of Object.entries({
    form: undefined, strength: undefined, cohesion: 'formed', suppression: 0, moveQueue: [],
    movedThisTurn: false, firedThisTurn: false, owUsed: false, concealed: false, in_net: true,
    pending: null, active: null, overwatch: null, damaged: false, destroyed: false, routTurns: 0, k: 1,
    jammed: false, jamSeenTurn: -1, adActive: false, launchedThisTurn: false, refit: 0, launchCount: 0,
    ewToggledThisTurn: false, lastEmitTurn: 0, lastAimKey: null,
  })) uav[k] = v;

  resolveTurn(engine);
  assert.equal(engine.byId.get('b-uav').jammed, true, '圈内的无人机本回合失效');
  assert.equal(engine.sight.blue.get('r-s'), undefined, '失效的无人机不提供观察');
});

// ---------------------------------------------------------------------------
// M3 · 无人机（R-2.9）
// ---------------------------------------------------------------------------

function uavEngine(seed, stock = { test_uav: 2, test_small_uav: 2 }, controls = 'test_uav') {
  const map = flatMap({ cols: 30, rows: 30 });
  return engineWith(
    map,
    [hq({ id: 'b-hq', side: 'blue', pos: [5, 5] }), operator({ id: 'b-op', side: 'blue', pos: [5, 5], controls })],
    [squad({ id: 'r-s', side: 'red', pos: [25, 25] })],
    seed,
    {
      uavStock: { blue: stock, red: {} },
      uavCatalog: { test_uav: UAV_CAT, test_small_uav: SMALL_UAV_CAT },
    },
  );
}

test('无人机：放飞落在操作组所在格，滞空按机型给 6 / 3 回合', () => {
  const engine = uavEngine(149);
  const sub = submitOrders(engine, 'blue', { orders: [{ id: 'l1', unit: 'b-op', type: 'launch_uav', model: 'test_uav' }] });
  assert.equal(sub.accepted, 1);
  assert.equal(
    viewFor(engine, 'blue').units.find((u) => u.id === 'b-op').launched_this_turn,
    true,
    '命令一被接受就占位，同一帧里第二条放飞要能看出冲突',
  );

  const res = resolveTurn(engine);
  assert.ok(res.events.some((e) => e.type === 'uav_launch'));

  const uav = engine.byId.get('b-op-u1');
  assert.ok(uav, '应生成无人机单位');
  assert.deepEqual(uav.pos, [5, 5], '在操作组所在格起飞');
  assert.equal(uav.endurance_left, UAV.endurance.medium);
  assert.equal(uav.operator, 'b-op');
  assert.equal(domainOf(uav), 'air');

  const view = viewFor(engine, 'blue');
  assert.equal(view.units.find((u) => u.id === 'b-op-u1').endurance_left, UAV.endurance.medium);
  assert.equal(validateState(view, { grid: engine.map.grid }).ok, true);

  // 小型机：只有 recon_uav / hand_launched 才算小型
  const small = uavEngine(151, { test_small_uav: 1 }, 'test_small_uav');
  step(small, { orders: [{ id: 'l2', unit: 'b-op', type: 'launch_uav', model: 'test_small_uav' }] });
  assert.equal(small.byId.get('b-op-u1').endurance_left, UAV.endurance.small);
});

test('无人机：库存 / 型号 / 重复放飞的回执各不相同', () => {
  const engine = uavEngine(153);
  resolveTurn(engine);

  const launch = (model, id) => submitOrders(engine, 'blue', {
    orders: [{ id, unit: 'b-op', type: 'launch_uav', model }],
  });
  assert.equal(launch('test_small_uav', 'a').rejected[0]?.reason, 'UAV_MODEL_MISMATCH', '型号不归该操作组 controls');

  const empty = uavEngine(157, { test_uav: 0 });
  resolveTurn(empty);
  assert.equal(
    submitOrders(empty, 'blue', { orders: [{ id: 'b', unit: 'b-op', type: 'launch_uav', model: 'test_uav' }] })
      .rejected[0]?.reason,
    'UAV_STOCK_EMPTY',
  );

  // 同一回合分两帧各放一架：第二条被拒（launch_uav 是主行动，一帧两条会被协议整帧退回）
  const two = uavEngine(159);
  resolveTurn(two);
  const first = submitOrders(two, 'blue', { orders: [{ id: 'c1', unit: 'b-op', type: 'launch_uav', model: 'test_uav' }] });
  assert.equal(first.accepted, 1);
  const second = submitOrders(two, 'blue', { orders: [{ id: 'c2', unit: 'b-op', type: 'launch_uav', model: 'test_uav' }] });
  assert.equal(second.rejected[0]?.reason, 'UAV_BUSY');
});

test('无人机：滞空每回合 −1，归零自动返航（库存保留）且操作组整备 1 回合', () => {
  const engine = uavEngine(163);
  step(engine, { orders: [{ id: 'l1', unit: 'b-op', type: 'launch_uav', model: 'test_uav' }] });
  const uav = engine.byId.get('b-op-u1');
  assert.equal(uav.endurance_left, UAV.endurance.medium);

  for (let i = 0; i < UAV.endurance.medium - 1; i += 1) {
    resolveTurn(engine);
    assert.equal(uav.destroyed, false, `第 ${i + 2} 回合还在空中`);
  }
  const res = resolveTurn(engine);
  assert.ok(res.events.some((e) => e.type === 'uav_return'), '归零应自动返航');
  assert.equal(uav.destroyed, true);
  assert.equal(engine.uavStock.blue.test_uav, 2, '返航库存保留');
  assert.equal(engine.byId.get('b-op').refit, 1, '操作组进入 1 回合整备');

  // 整备中的下一回合仍不能放飞
  const blocked = submitOrders(engine, 'blue', { orders: [{ id: 'l2', unit: 'b-op', type: 'launch_uav', model: 'test_uav' }] });
  assert.equal(blocked.rejected[0]?.reason, 'UAV_BUSY');
  resolveTurn(engine);
  const ok = submitOrders(engine, 'blue', { orders: [{ id: 'l3', unit: 'b-op', type: 'launch_uav', model: 'test_uav' }] });
  assert.equal(ok.rejected.length, 0);
});

test('无人机：被防空击落 → 库存 −1，敌方拿到操作组所在格的 L2（source: uav_loss）', () => {
  const map = flatMap({ cols: 30, rows: 30 });
  const engine = engineWith(
    map,
    [hq({ id: 'b-hq', side: 'blue', pos: [5, 5] }), operator({ id: 'b-op', side: 'blue', pos: [5, 5], controls: 'test_uav' })],
    [hq({ id: 'r-hq', side: 'red', pos: [9, 9] }), samUnit({ id: 'r-sam', side: 'red', pos: [8, 8] }), squad({ id: 'r-s', side: 'red', pos: [25, 25] })],
    167,
    { uavStock: { blue: { test_uav: 2 }, red: {} }, uavCatalog: { test_uav: UAV_CAT } },
  );
  resolveTurn(engine);
  step(engine, { orders: [{ id: 'l1', unit: 'b-op', type: 'launch_uav', model: 'test_uav' }] });

  const saved = AIR.defensePk;
  AIR.defensePk = 1; // 必中，避免测试依赖随机
  try {
    const res = step(engine, { orders: [] }, { orders: [{ id: 'ad', unit: 'r-sam', type: 'air_defense' }] });
    assert.ok(res.events.some((e) => e.type === 'air_defense' && e.hit));
    assert.equal(engine.byId.get('b-op-u1').destroyed, true);
    assert.equal(engine.uavStock.blue.test_uav, 1, '击落扣库存');

    const intel = engine.intel.red.find((i) => i.source === 'uav_loss');
    assert.ok(intel, '敌方应获得 uav_loss 情报');
    assert.equal(intel.level, 'L2');
    assert.equal(intel.target_id, 'b-op');
    assert.deepEqual(intel.approx_pos, [5, 5]);
    assert.ok(
      engine.intel.red.every((i) => i.target_id !== 'r-sam'),
      'R-4.5：击落不暴露防空单位本身',
    );
  } finally {
    AIR.defensePk = saved;
  }
});

test('对空：敌方优先——己方无人机更近也不能抢走裁决名额（R-4.5）', () => {
  // 己方无人机在本阵地上空放飞，通常离己方防空更近。若按距离挑目标，己方防空会先把自己的
  // 无人机裁决掉，占掉「每架无人机每回合最多被裁决 1 次」的名额，敌方无人机当回合反而免疫。
  const engine = { rng: makeRng(1) };
  const sam = { id: 'b-sam', side: 'blue', pos: [10, 10] };
  const own = { id: 'b-op-u1', side: 'blue', pos: [10, 11] }; // 1 格
  const foe = { id: 'r-op-u1', side: 'red', pos: [10, 13] }; // 3 格

  const shots = resolveAirDefense(engine, [sam], [own, foe], new Set());
  assert.equal(shots.length, 1, '每单位每回合最多裁决 1 次');
  assert.equal(shots[0].uav, 'r-op-u1', '应优先裁决敌方无人机');
  assert.equal(shots[0].range, 3);

  // 覆盖半径内只有友军 → 仍会误伤（友伤保留为设计的一部分）
  const only = resolveAirDefense(engine, [sam], [own], new Set());
  assert.equal(only.length, 1);
  assert.equal(only[0].uav, 'b-op-u1', '无敌方目标时才打友军');
});

test('对空：友军裁决不占名额——己方防空打过，敌方防空仍能打（R-4.5）', () => {
  // 否则己方防空可以靠抢先开火把己方无人机"护"下来：友伤从代价变成护盾。
  const engine = { rng: makeRng(1) };
  const bAd = { id: 'b-ad', side: 'blue', pos: [10, 10] };
  const rAd = { id: 'r-ad', side: 'red', pos: [10, 12] };
  const own = { id: 'b-op-u1', side: 'blue', pos: [10, 11] }; // 两台防空都够得着
  const foe = { id: 'r-op-u1', side: 'red', pos: [25, 25] }; // 谁都不打它

  const adjudicated = new Set();
  const shots = resolveAirDefense(engine, [bAd, rAd], [own, foe], adjudicated);
  const byShooter = Object.fromEntries(shots.map((s) => [s.shooter, s.uav]));

  assert.equal(byShooter['b-ad'], 'b-op-u1', '蓝方防空范围内无敌方无人机 → 打己方无人机');
  assert.equal(byShooter['r-ad'], 'b-op-u1', '友军裁决不该占名额，红方防空仍能打它');
  assert.ok(adjudicated.has('b-op-u1'), '敌方裁决写入名额');
  assert.ok(!adjudicated.has('r-op-u1'), '没被裁决的不该进名额');
});

test('对空：友军之间仍去重——两台己方防空不会围着同一架己方无人机打', () => {
  const engine = { rng: makeRng(1) };
  const ad1 = { id: 'b-ad1', side: 'blue', pos: [10, 10] };
  const ad2 = { id: 'b-ad2', side: 'blue', pos: [10, 12] };
  const own = { id: 'b-op-u1', side: 'blue', pos: [10, 11] };

  const shots = resolveAirDefense(engine, [ad1, ad2], [own], new Set());
  assert.equal(shots.length, 1, '友军之间应去重');
});

test('无人机：没有 sam 武器不能下达 air_defense（NO_AD_WEAPON）', () => {
  const map = flatMap();
  const engine = engineWith(
    map,
    [hq({ id: 'b-hq', side: 'blue', pos: [5, 5] }), tank({ id: 'b-t', side: 'blue', pos: [5, 5] })],
    [squad({ id: 'r-s', side: 'red', pos: [25, 25] })],
    173,
  );
  resolveTurn(engine);
  const sub = submitOrders(engine, 'blue', { orders: [{ id: 'ad', unit: 'b-t', type: 'air_defense' }] });
  assert.equal(sub.rejected[0]?.reason, 'NO_AD_WEAPON');
});

test('无人机：操作组被毁 → 它在空的无人机全部失控坠毁（每架库存 −1）', () => {
  const map = flatMap({ cols: 30, rows: 30 });
  const engine = engineWith(
    map,
    [
      hq({ id: 'b-hq', side: 'blue', pos: [5, 5] }),
      // 操作组用步兵班顶：strength=0 会在压制相位被消灭，走 killUnit
      squad({ id: 'b-op', side: 'blue', pos: [5, 5], strength: 0, controls: 'test_uav' }),
    ],
    [squad({ id: 'r-s', side: 'red', pos: [25, 25] })],
    179,
    { uavStock: { blue: { test_uav: 2 }, red: {} }, uavCatalog: { test_uav: UAV_CAT } },
  );
  const uav = airborneUav({ id: 'b-op-u1', side: 'blue', pos: [6, 6], operatorId: 'b-op', endurance: 6 });
  engine.units.push(uav);
  engine.units.sort((a, b) => (a.id < b.id ? -1 : 1));
  engine.byId.set(uav.id, uav);
  for (const [k, v] of Object.entries({
    form: undefined, strength: undefined, cohesion: 'formed', suppression: 0, moveQueue: [],
    movedThisTurn: false, firedThisTurn: false, owUsed: false, concealed: false, in_net: true,
    pending: null, active: null, overwatch: null, damaged: false, destroyed: false, routTurns: 0, k: 1,
    jammed: false, jamSeenTurn: -1, adActive: false, launchedThisTurn: false, refit: 0, launchCount: 0,
    ewToggledThisTurn: false, lastEmitTurn: 0, lastAimKey: null,
  })) uav[k] = v;

  const res = resolveTurn(engine);
  assert.equal(engine.byId.get('b-op').destroyed, true);
  assert.ok(res.events.some((e) => e.type === 'uav_lost' && e.cause === 'operator_destroyed'));
  assert.equal(uav.destroyed, true);
  assert.equal(engine.uavStock.blue.test_uav, 1);
});

// ---------------------------------------------------------------------------
// M3 · 空袭 / 制空 / 拔雷达（R-4.5 / R-4.8 / R-4.9）
// ---------------------------------------------------------------------------

function airEngine(seed, config = {}) {
  const map = flatMap({ cols: 30, rows: 30 });
  return engineWith(
    map,
    [hq({ id: 'b-hq', side: 'blue', pos: [5, 5] }), squad({ id: 'b-s', side: 'blue', pos: [5, 5] })],
    [hq({ id: 'r-hq', side: 'red', pos: [25, 25] }), squad({ id: 'r-s', side: 'red', pos: [25, 25] })],
    seed,
    { air_control: 'blue', ...config },
  );
}

/** 给蓝方塞一条指向红方某单位的 L2，供空袭引用。 */
function seedL2(engine, targetId = 'r-s') {
  const t = engine.byId.get(targetId);
  engine.intel.blue.push({
    id: `i-${engine.intelSeq += 1}`,
    side: 'blue',
    level: 'L2',
    source: 'inf_designate',
    target_id: targetId,
    approx_pos: [...t.pos],
    true_pos: [...t.pos],
    deviation: 0,
    dir: 0,
    roll: null,
    created_turn: engine.turn,
    expires_turn: engine.turn + 5,
  });
  return engine.intel.blue[engine.intel.blue.length - 1].id;
}

test('空袭：只能由本方营部下达（NOT_HQ），每回合 1 架次（NO_SORTIE）', () => {
  const engine = airEngine(191);
  resolveTurn(engine);
  const id = seedL2(engine);

  const notHq = submitOrders(engine, 'blue', {
    orders: [{ id: 'a0', unit: 'b-s', type: 'air_strike', indication: { level: 'L2', intel_id: id } }],
  });
  assert.equal(notHq.rejected[0]?.reason, 'NOT_HQ');

  const both = submitOrders(engine, 'blue', {
    orders: [{ id: 'a1', unit: 'b-hq', type: 'air_strike', indication: { level: 'L2', intel_id: id } }],
  });
  assert.equal(both.accepted, 1);

  // 第二条空袭（不同 order_id）：架次已用
  const again = submitOrders(engine, 'blue', {
    orders: [{ id: 'a2', unit: 'b-hq', type: 'air_strike', indication: { level: 'L2', intel_id: id } }],
  });
  assert.equal(again.rejected[0]?.reason, 'NO_SORTIE');
  assert.equal(again.errors.length, 0, '两条都是自由命令，不该整帧被拒');
});

test('空袭：战机池按单机冷却轮转，4 回合一轮；池空回执 AIR_COOLDOWN', () => {
  const engine = airEngine(193);
  resolveTurn(engine);
  const radar = engine.radars.find((r) => r.id === 'CBR-2');

  // 只测战机池：每回合把雷达复位，免得摧毁检定把它提前打掉
  const strike = (id) => {
    radar.status = 'intact';
    radar.sorties = 0;
    return submitOrders(engine, 'blue', { orders: [{ id, unit: 'b-hq', type: 'strike_radar', radar_id: 'CBR-2' }] });
  };

  assert.equal(strike('s1').accepted, 1, 'T：第一架出击');
  resolveTurn(engine);
  assert.equal(engine.air.blue.fighters[0].cooldown_left, AIR.cooldown, '使用当回合 + 之后 3 回合');

  assert.equal(strike('s2').accepted, 1, 'T+1：第二架出击');
  resolveTurn(engine);
  assert.equal(engine.air.blue.fighters[1].cooldown_left, AIR.cooldown);

  assert.equal(strike('s3').rejected[0]?.reason, 'AIR_COOLDOWN', 'T+2：两架都在冷却');
  resolveTurn(engine);
  assert.equal(strike('s4').rejected[0]?.reason, 'AIR_COOLDOWN', 'T+3：仍不够');
  resolveTurn(engine);
  assert.equal(strike('s5').accepted, 1, 'T+4：第一架冷却完毕');
});

test('拔雷达：累计 4 个架次保底摧毁（不看摧毁检定掷出什么）', () => {
  const engine = airEngine(197);
  resolveTurn(engine);

  const radar = engine.radars.find((r) => r.id === 'CBR-2');
  assert.equal(radar.status, 'intact');

  // 前 3 个架次已经打完（可能一发都没打掉），第 4 个架次按 R-4.8 必定摧毁
  radar.sorties = 3;
  submitOrders(engine, 'blue', { orders: [{ id: 's4', unit: 'b-hq', type: 'strike_radar', radar_id: 'CBR-2' }] });
  resolveTurn(engine); // T：任务入列
  const res = resolveTurn(engine); // T+1：结算

  assert.equal(radar.status, 'destroyed', '第 4 架次保底');
  assert.equal(radar.sorties, 4);
  assert.ok(res.events.some((e) => e.type === 'radar_strike'));

  // 已摧毁的雷达不能再打
  resolveTurn(engine);
  const sub = submitOrders(engine, 'blue', { orders: [{ id: 'x', unit: 'b-hq', type: 'strike_radar', radar_id: 'CBR-2' }] });
  assert.equal(sub.rejected[0]?.reason, 'RADAR_GONE');
});

test('制空：contested 想定下双方都掷 1d100 + ACM，重载对地挂载恒定 −5', () => {
  const map = flatMap({ cols: 30, rows: 30 });
  const engine = engineWith(
    map,
    [hq({ id: 'b-hq', side: 'blue', pos: [5, 5] }), squad({ id: 'b-s', side: 'blue', pos: [5, 5] })],
    [hq({ id: 'r-hq', side: 'red', pos: [25, 25] }), squad({ id: 'r-s', side: 'red', pos: [25, 25] })],
    199,
  );
  resolveTurn(engine);
  const id = seedL2(engine);

  submitOrders(engine, 'blue', { orders: [{ id: 'a', unit: 'b-hq', type: 'air_strike', indication: { level: 'L2', intel_id: id } }] });
  resolveTurn(engine); // T：任务入列
  const res = resolveTurn(engine); // T+1：制空检定 + 落点
  const ac = res.events.find((e) => e.type === 'air_control');
  assert.ok(ac, 'contested 下必须做制空检定');
  assert.equal(ac.checked, true);
  assert.ok(ac.d >= -100 && ac.d <= 110, `D 应落在 1d100±ACM 的范围内，实际 ${ac.d}`);
  assert.ok(['own_fumble', 'intercepted', 'scrape', 'barely', 'normal', 'advantage', 'enemy_fumble'].includes(ac.result));

  // 掌握制空的一方免检定
  const superior = airEngine(211, { air_control: 'blue' });
  resolveTurn(superior);
  const sid = seedL2(superior);
  submitOrders(superior, 'blue', { orders: [{ id: 'a', unit: 'b-hq', type: 'air_strike', indication: { level: 'L2', intel_id: sid } }] });
  resolveTurn(superior);
  const res2 = resolveTurn(superior);
  const ac2 = res2.events.find((e) => e.type === 'air_control');
  assert.equal(ac2.checked, false);
  assert.equal(ac2.result, 'superiority');
});

test('空袭：毁伤只在中心格，邻格只吃压制（R-3.4 覆盖模板）', () => {
  assert.equal(INDIRECT.air.damageRadius, 0, 'v0.10 的 splashRadius: 2 占位值已按规则改掉');
  assert.equal(INDIRECT.air.suppressionRadius, 1);
  assert.equal(INDIRECT.scatter, undefined, '散布模型已废除');
  assert.equal(INDIRECT.scatterBias, undefined);

  // 列偏移：设施 ×1.5 / 硬目标 ×1.25 / 软目标 ×0.75
  assert.equal(columnShift({ cat: { role: 'battalion_hq', class: 'hq', armor_mm: null }, form: undefined }), AIR.columnShift.facility);
  assert.equal(columnShift({ cat: TANK_CAT, weapons: [tankGun()] }), AIR.columnShift.hard);
  assert.equal(columnShift(squad({ id: 'x', side: 'blue', pos: [0, 0] })), AIR.columnShift.soft);
});

// ---------------------------------------------------------------------------
// M3 · 即时胜利 V1–V5（R-7.3）
// ---------------------------------------------------------------------------

test('V1 体系瘫痪：敌方雷达 + 干扰组全灭即判胜', () => {
  const map = flatMap({ cols: 30, rows: 30 });
  const engine = engineWith(
    map,
    [hq({ id: 'b-hq', side: 'blue', pos: [5, 5] }), squad({ id: 'b-s', side: 'blue', pos: [5, 5] })],
    [hq({ id: 'r-hq', side: 'red', pos: [25, 25] }), jammer({ id: 'r-jam', side: 'red', pos: [25, 25] }), squad({ id: 'r-s', side: 'red', pos: [25, 25] })],
    223,
  );
  resolveTurn(engine);
  assert.equal(engine.finished, false);

  engine.radars.find((r) => r.side === 'red').status = 'destroyed';
  resolveTurn(engine);
  assert.equal(engine.finished, false, '干扰组还在，不算 V1');

  engine.byId.get('r-jam').destroyed = true;
  const res = resolveTurn(engine);
  assert.equal(engine.finished, true);
  assert.equal(engine.verdict, 'V1');
  assert.equal(engine.winner, 'blue');
  assert.ok(res.events.some((e) => e.type === 'victory'));
});

test('V2 斩首：敌方营部被毁即判胜', () => {
  const map = flatMap();
  const engine = engineWith(
    map,
    [squad({ id: 'b-s', side: 'blue', pos: [5, 5] })],
    [
      // 营部用 0 人步兵班顶，第 1 回合压制相位就被消灭
      squad({ id: 'r-hq', side: 'red', pos: [5, 20], strength: 0, cat: { ...INF_CAT, class: 'hq' }, kind: 'ru_battalion_hq' }),
      squad({ id: 'r-s', side: 'red', pos: [5, 25] }),
    ],
    227,
  );
  assert.ok(isBattalionHq(engine.byId.get('r-hq')));

  const res = resolveTurn(engine);
  assert.equal(engine.finished, true);
  assert.equal(engine.verdict, 'V2');
  assert.equal(engine.winner, 'blue');
  void res;
});

test('V3 制空碾压：敌机全灭且己方仍有 ≥2 架可用战机', () => {
  const engine = airEngine(229);
  resolveTurn(engine);
  for (const f of engine.air.red.fighters) {
    f.status = 'lost';
    f.cooldown_left = 0;
  }
  resolveTurn(engine);
  assert.equal(engine.finished, true);
  assert.equal(engine.verdict, 'V3');
  assert.equal(engine.winner, 'blue');
});

test('V3：己方可用战机不足 2 架时不算', () => {
  const engine = airEngine(233);
  resolveTurn(engine);
  for (const f of engine.air.red.fighters) {
    f.status = 'lost';
    f.cooldown_left = 0;
  }
  engine.air.blue.fighters[0].status = 'lost';
  resolveTurn(engine);
  assert.equal(engine.finished, false);
});

test('V4 城镇夺控：连续 3 回合控制全部 core 目标点', () => {
  const map = flatMap({
    objectives: [
      { id: 'O1', pos: [15, 15], kind: 'core' },
      { id: 'O2', pos: [5, 25], kind: 'edge' },
    ],
  });
  const engine = engineWith(
    map,
    [squad({ id: 'b-s', side: 'blue', pos: [15, 16] })],
    [squad({ id: 'r-s', side: 'red', pos: [5, 5] })],
    239,
  );
  resolveTurn(engine);
  assert.equal(engine.finished, false, '第 1 回合');
  resolveTurn(engine);
  assert.equal(engine.finished, false, '第 2 回合');
  resolveTurn(engine);
  assert.equal(engine.finished, true, '第 3 回合');
  assert.equal(engine.verdict, 'V4');

  // 中断连续性后重新计数
  const again = engineWith(
    map,
    [squad({ id: 'b-s', side: 'blue', pos: [15, 16] })],
    [squad({ id: 'r-s', side: 'red', pos: [5, 5] })],
    241,
  );
  resolveTurn(again);
  resolveTurn(again);
  again.byId.get('b-s').pos = [1, 1]; // 离开目标点
  resolveTurn(again);
  assert.equal(again.finished, false, '中断后计数清零');
});

test('V5 全歼：敌方侦察 / 步兵 / 战车 / 支援四类算子全灭（营部不计）', () => {
  const map = flatMap();
  const engine = engineWith(
    map,
    [squad({ id: 'b-s', side: 'blue', pos: [5, 5] })],
    [
      hq({ id: 'r-hq', side: 'red', pos: [5, 25] }),
      squad({ id: 'r-s', side: 'red', pos: [5, 22], strength: 0 }),
    ],
    251,
  );
  const res = resolveTurn(engine);
  assert.equal(engine.byId.get('r-s').destroyed, true);
  assert.equal(engine.finished, true);
  assert.equal(engine.verdict, 'V5', '营部还在，但作战算子全灭');
  assert.ok(res.events.some((e) => e.type === 'victory' && e.verdict === 'V5'));
});

// ---------------------------------------------------------------------------
// M3 · 终局计分（R-7.4 / R-7.5 / R-7.6）
// ---------------------------------------------------------------------------

test('计分：R-7.4 的每一项分值都对得上', () => {
  const map = flatMap({
    objectives: [
      { id: 'O1', pos: [5, 5], kind: 'core' },
      { id: 'O2', pos: [10, 5], kind: 'edge' },
      { id: 'O3', pos: [15, 5], kind: 'hub' },
      { id: 'O4', pos: [20, 5], kind: 'height' },
    ],
  });
  const engine = engineWith(
    map,
    [
      hq({ id: 'b-hq', side: 'blue', pos: [5, 6] }),
      squad({ id: 'b-s', side: 'blue', pos: [5, 6] }),
      artyUnit({ id: 'b-arty', pos: [20, 6] }),
    ],
    [
      hq({ id: 'r-hq', side: 'red', pos: [10, 25] }),
      squad({ id: 'r-s', side: 'red', pos: [10, 25] }),
      jammer({ id: 'r-jam', side: 'red', pos: [10, 25] }),
      detector({ id: 'r-det', side: 'red', pos: [10, 25] }),
      operator({ id: 'r-op', side: 'red', pos: [10, 25], controls: 'test_uav' }),
    ],
    257,
    { uavStock: { blue: { test_uav: 2 }, red: {} } },
  );

  // 控点：core + height 归蓝，edge 归红，hub 中立
  engine.objectives.find((o) => o.id === 'O1').owner = 'blue';
  engine.objectives.find((o) => o.id === 'O4').owner = 'blue';
  engine.objectives.find((o) => o.id === 'O2').owner = 'red';

  // 体系分：红方雷达被毁 + 干扰组 / 探测组 / 操作组被毁 + 击落 1 架敌机
  engine.radars.find((r) => r.side === 'red').status = 'destroyed';
  for (const id of ['r-jam', 'r-det', 'r-op']) engine.byId.get(id).destroyed = true;
  engine.stats.enemyFightersShotDown.blue = 1;

  // 情报分
  engine.stats.surveillanceAwards.blue = 1;
  engine.stats.designatedStrikes.blue = 2;

  // 减分
  engine.stats.losses.blue = { infantry: 2, armor: 1, fighter: 0, battery: 1 };

  const s = scoreSide(engine, 'blue');
  assert.equal(s.objectiveScore, SCORING.objective.core + SCORING.objective.height, 'core 30 + height 8');
  assert.equal(s.systemScore, 25 + 10 + 8 + 8 + 20, '雷达 25 + 干扰 10 + 探测 8 + 操作 8 + 敌机 20');
  assert.equal(s.preserveScore, 2 * 10 + 1 * 5 + 1 * 3, '战机 2×10 + 炮组 1×5 + 无人机 ⌊2/2⌋×3');
  assert.equal(s.intelScore, 6 + 2 * 5, '监视 6 + 标定打击 2×5');
  assert.equal(s.penaltyScore, -6 - 5 - 8, '步兵 2×−3 + 装甲 1×−5 + 炮组 1×−8');
  assert.equal(s.total, 38 + 71 + 28 + 16 - 19);

  const r = scoreSide(engine, 'red');
  assert.equal(r.objectiveScore, SCORING.objective.edge, '红方只控住 1 个 edge');
  assert.equal(r.systemScore, 0, '蓝方没有损失被摧毁的体系资产');
});

test('等级：R-7.6 的分差阈值', () => {
  assert.equal(gradeOf(60).label, '完胜');
  assert.equal(gradeOf(59).label, '战术胜利');
  assert.equal(gradeOf(30).label, '战术胜利');
  assert.equal(gradeOf(29).label, '惨胜');
  assert.equal(gradeOf(10).label, '惨胜');
  assert.equal(gradeOf(9).label, '平局');
  assert.equal(gradeOf(-9).label, '平局');
  assert.equal(gradeOf(-10).label, '失败');
});

test('妥协胜利：C1 威慑 / C2 力竭 / C3 僵持', () => {
  const map = flatMap({
    objectives: [
      { id: 'O1', pos: [5, 5], kind: 'edge' },
      { id: 'O2', pos: [10, 5], kind: 'edge' },
    ],
  });
  const base = () => engineWith(
    map,
    [hq({ id: 'b-hq', side: 'blue', pos: [5, 6] }), artyUnit({ id: 'b-arty', pos: [5, 6] })],
    [hq({ id: 'r-hq', side: 'red', pos: [25, 25] }), artyUnit({ id: 'r-arty', side: 'red', pos: [25, 25] }), squad({ id: 'r-s', side: 'red', pos: [25, 25] })],
    263,
    { uavStock: { blue: { test_uav: 2 }, red: { test_uav: 2 } } },
  );

  // C1：敌方雷达全毁
  let e = base();
  assert.equal(checkC1(e, 'blue'), false);
  e.radars.find((r) => r.side === 'red').status = 'destroyed';
  assert.equal(checkC1(e, 'blue'), true);

  // C1：敌方炮兵损失 ≥ 2/3（这里 1/1 = 100%）
  e = base();
  e.byId.get('r-arty').destroyed = true;
  assert.equal(checkC1(e, 'blue'), true);

  // C2：敌方战机 / 无人机 / 炮组全部低于初始值的 1/3
  e = base();
  assert.equal(checkC2(e, 'blue'), false);
  for (const f of e.air.red.fighters) f.status = 'lost';
  e.uavStock.red.test_uav = 0;
  e.byId.get('r-arty').destroyed = true;
  assert.equal(checkC2(e, 'blue'), true);

  // C3：都不满足且控点分差 < 10 → 平局
  e = base();
  e.objectives[0].owner = 'blue';
  e.objectives[1].owner = 'red';
  const v = adjudicate(e);
  assert.equal(v.verdict, 'C3');
  assert.equal(v.winner, 'draw');
});

// ---------------------------------------------------------------------------
// 端到端
// ---------------------------------------------------------------------------

test('端到端：跑完一局，事件流与终局判定都成立', async () => {
  const { engine } = createScenario({ mapId: 'd01-demerthin', blueCountry: 'CN', redCountry: 'RU', seed: 2026 });
  const res = await runMatch({
    engine,
    blue: testBot('blue'),
    red: testBot('red'),
    maxTurns: 24,
  });

  assert.ok(res.turns >= 1 && res.turns <= 24, `回合数应在 1..24，实际 ${res.turns}`);
  assert.equal(res.log.length, res.turns);
  assert.ok(['blue', 'red', 'draw'].includes(res.winner));
  assert.equal(res.stages.length, Math.floor(res.turns / SCHEDULE.turnsPerStage), '阶段报告只在阶段边界出');
  for (const s of res.stages) {
    assert.equal(typeof s.total.blue, 'number');
    assert.equal(typeof s.total.red, 'number');
  }
  assert.ok(res.snapshot.length > 0);
  assert.ok(['V1', 'V2', 'V3', 'V4', 'V5', 'C1', 'C2', 'C3', 'score'].includes(res.verdict));
});

test('端到端：双方都不下命令时打满 60 回合（3 阶段 × 20）', async () => {
  const { engine } = createScenario({ mapId: 'd01-demerthin', blueCountry: 'CN', redCountry: 'RU', seed: 7 });
  const res = await runMatch({
    engine,
    blue: { name: 'b', plan: () => ({ orders: [] }) },
    red: { name: 'r', plan: () => ({ orders: [] }) },
  });
  assert.equal(res.turns, SCHEDULE.stages * SCHEDULE.turnsPerStage);
  assert.equal(res.turns, 60);
  assert.equal(res.stages.length, 3);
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
      blue: testBot('blue'),
      red: testBot('red'),
      maxTurns: 6,
    });
    assert.equal(res.turns, 6, `${mapId} 应该正常跑完 6 回合`);
  }
});

test('想定：无人机开局不在图上，进 uav_stock；初始区域由想定多边形给出；战机池与雷达取缺省值', () => {
  const { engine, uavStock } = createScenario({ mapId: 'c01-burghaun', blueCountry: 'US', redCountry: 'RU', seed: 3 });
  assert.equal(engine.units.some((u) => u.isUav), false, '开局图上没有无人机');
  assert.deepEqual(uavStock.blue, { us_mq9b: 1, us_rq20: 2 });
  assert.deepEqual(uavStock.red, { ru_orion_e: 1 });
  assert.equal(engine.air.blue.fighters.length, AIR.defaultPool);
  assert.equal(engine.air.blue.acm, AIR.defaultAcm);
  assert.equal(engine.radars.filter((r) => r.side === 'blue').length, 1);

  // 初始区域由地图推演想定的多边形决定（非南北固定 6 行）
  const zones = engine.map.scenario?.initial_zones;
  assert.ok(zones?.blue?.polygon?.length >= 3, 'c01 应带推演想定初始区域多边形');
  for (const u of engine.units) {
    assert.ok(pointInZone(u.pos[0], u.pos[1], zones[u.side].polygon),
      `${u.id} 应在${u.side}想定初始区域内，实际 pos=${u.pos}`);
  }
  assert.equal(engine.map.grid.cols, 150, '网格规模从地图文件读，不是写死的 30');
});

// ---------------------------------------------------------------------------
// 回归：与 Go 版同源的已确认缺陷
// ---------------------------------------------------------------------------

test('R-3.3 / R-3.5.2：rout 单位低压制 3 回合后恢复为 shaken', () => {
  const map = flatMap();
  const routUnit = squad({ id: 'b-rout', side: 'blue', pos: [5, 5] });
  // 保留一个非 rout 的己方单位，避免触发 R-7.3 V5 提前判胜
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
    [artyUnit({ id: 'b-arty' }), hq({ id: 'b-hq', side: 'blue', pos: [5, 5] }), squad({ id: 'b-s', side: 'blue', pos: [5, 4] })],
    [squad({ id: 'r-s', side: 'red', pos: [5, 9] })],
    53,
  );
  refreshSight(engine);
  // 标定一次拿 L2
  step(engine, { orders: [{ id: 'g', unit: 'b-s', type: 'guide', target: 'r-s' }] });
  const l2 = engine.intel.blue.find((i) => i.level === 'L2');
  assert.ok(l2);

  step(engine, {
    orders: [{ id: 'q1', unit: 'b-arty', type: 'indirect_fire', indication: { level: 'L2', intel_id: l2.id }, rounds: 4 }],
  });
  assert.equal(engine.byId.get('b-arty').ammo.he, 56, '下达时出库扣除');
  assert.equal(engine.missions.length, 1);

  const res = step(engine, { orders: [{ id: 'ab', unit: 'b-arty', type: 'abort', order_id: 'q1' }] });
  assert.equal(engine.byId.get('b-arty').ammo.he, 60, 'abort 应返还 4 发 HE');
  assert.equal(engine.missions.length, 0, '任务已撤销');
  assert.ok(res.events.some((e) => e.type === 'abort' && e.cancelled === 1));
  assert.ok(!res.events.some((e) => e.type === 'impact'), '撤销后不该再落点');
});

test('R-7.1 / R-7.2：阶段只出报告不参与计分；即时胜利直接结束', async () => {
  const saved = { stages: SCHEDULE.stages, turnsPerStage: SCHEDULE.turnsPerStage };
  SCHEDULE.stages = 3;
  SCHEDULE.turnsPerStage = 1;
  try {
    // ① 打满 3 个阶段 → 3 份阶段报告
    const full = engineWith(flatMap(), [squad({ id: 'b-s', side: 'blue', pos: [5, 5] })], [squad({ id: 'r-s', side: 'red', pos: [5, 25] })], 59);
    const res = await runMatch({
      engine: full,
      blue: { name: 'b', plan: () => ({ orders: [] }) },
      red: { name: 'r', plan: () => ({ orders: [] }) },
    });
    assert.equal(res.turns, 3);
    assert.equal(res.stages.length, 3, '每阶段结束出一份报告');

    // ② 即时胜利：第 1 回合就 V2
    const early = engineWith(
      flatMap(),
      [squad({ id: 'b-s', side: 'blue', pos: [5, 5] })],
      [
        squad({ id: 'r-hq', side: 'red', pos: [5, 20], strength: 0, cat: { ...INF_CAT, class: 'hq' }, kind: 'ru_battalion_hq' }),
        squad({ id: 'r-s', side: 'red', pos: [5, 25] }),
      ],
      61,
    );
    const res2 = await runMatch({
      engine: early,
      blue: { name: 'b', plan: () => ({ orders: [] }) },
      red: { name: 'r', plan: () => ({ orders: [] }) },
    });
    assert.equal(res2.turns, 1, '即时胜利当回合结束');
    assert.equal(res2.verdict, 'V2');
    assert.equal(res2.winner, 'blue');
  } finally {
    SCHEDULE.stages = saved.stages;
    SCHEDULE.turnsPerStage = saved.turnsPerStage;
  }
});

test('间瞄：覆盖模板只作用到落点 1 格内；减员 / 解体后 State 仍然合法', () => {
  const map = flatMap({ cols: 40, rows: 40 });
  const aim = [20, 20];
  // 落点会偏（表 2 最大 3 格 + 炮兵修正 1），所以在瞄准点周围铺满红方单位，
  // 这样无论落在哪一格，中心格与 6 个邻格都有东西可判
  const red = [];
  for (let c = 0; c < 40; c += 1) {
    for (let r = 0; r < 40; r += 1) {
      if (distance([c, r], aim) <= 4) red.push(squad({ id: `r-${c}-${r}`, side: 'red', pos: [c, r] }));
    }
  }
  const engine = engineWith(
    map,
    [artyUnit({ id: 'b-a1', pos: [5, 5] }), artyUnit({ id: 'b-a2', pos: [5, 5] }), hq({ id: 'b-hq', side: 'blue', pos: [5, 5] })],
    red,
    61,
  );
  resolveTurn(engine);

  engine.intel.blue.push({
    id: 'i-cover',
    side: 'blue',
    level: 'L2',
    source: 'inf_designate',
    target_id: 'r-20-20',
    approx_pos: [...aim],
    true_pos: [...aim],
    deviation: 0,
    dir: 0,
    roll: null,
    created_turn: engine.turn,
    expires_turn: engine.turn + 5,
  });

  step(engine, {
    orders: [
      { id: 'i1', unit: 'b-a1', type: 'indirect_fire', indication: { level: 'L2', intel_id: 'i-cover' }, rounds: 50 },
      { id: 'i2', unit: 'b-a2', type: 'indirect_fire', indication: { level: 'L2', intel_id: 'i-cover' }, rounds: 50 },
    ],
  });
  const res = step(engine);

  const impacts = res.events.filter((e) => e.type === 'impact');
  assert.equal(impacts.length, 2, '两条任务各一个落点');
  for (const im of impacts) {
    assert.ok(distance(im.aim, im.impact) <= im.deviation, '落点不超出掷出的格数');
  }

  const touched = new Set();
  for (const im of impacts) {
    for (const u of engine.units) {
      if (u.side !== 'red' || u.destroyed) continue;
      if (distance(u.pos, im.impact) <= INDIRECT.splashRadius) touched.add(u.id);
    }
  }
  assert.ok(touched.size > 0, '落点 1 格内应该有人中招');

  for (const u of engine.units) {
    if (u.side !== 'red') continue;
    if (touched.has(u.id)) continue;
    if (u.parent && touched.has(u.parent)) continue; // 解体出来的子组跟着父组算
    assert.equal(u.strength, 6, `${u.id} 在覆盖半径外，不该减员`);
    assert.equal(u.suppression, 0, `${u.id} 在覆盖半径外，不该吃压制`);
  }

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

test('R-3.5.3 惯性：已生效的命令在下一帧以 units[].active 下发', () => {
  const map = flatMap();
  const engine = engineWith(map, [squad({ id: 'b-s', side: 'blue', pos: [5, 5] })], [], 11);

  assert.equal(viewFor(engine, 'blue').units[0].active, undefined, '没执行过命令时不该有 active');

  submitOrders(engine, 'blue', {
    orders: [{ id: 'o-1', unit: 'b-s', type: 'move', path: [[5, 5], [6, 5], [7, 5]] }],
  });
  let view;
  for (let i = 0; i < 4; i++) {
    resolveTurn(engine);
    view = viewFor(engine, 'blue');
    if (view.units[0].active) break;
  }

  const act = view.units[0].active;
  assert.ok(act, '命令生效后应下发 active');
  assert.equal(act.type, 'move');
  assert.equal(act.order_id, 'o-1');
  assert.equal(act.steps_left, engine.byId.get('b-s').moveQueue.length);
  assert.equal(validateState(view, { grid: map.grid }).ok, true, '带 active 的视角必须过协议校验');

  submitOrders(engine, 'blue', { orders: [{ id: 'o-2', unit: 'b-s', type: 'overwatch', sector: [0, 120] }] });
  for (let i = 0; i < 4; i++) {
    resolveTurn(engine);
    view = viewFor(engine, 'blue');
    if (view.units[0].active?.type === 'overwatch') break;
  }
  assert.equal(view.units[0].active.type, 'overwatch', '非移动命令同样下发 active');
  assert.equal(view.units[0].active.steps_left, 0, '非移动命令没有剩余路径');
});

// ---------------------------------------------------------------------------
// 回归：M3 修复项
// ---------------------------------------------------------------------------

test('R-2.9：干扰区内的无人机在下回合被迫向外挪 1 格', () => {
  const map = flatMap({ cols: 20, rows: 20 });
  const j = jammer({ id: 'r-jam', side: 'red', pos: [12, 10], on: true });
  const op = operator({ id: 'b-op', side: 'blue', pos: [5, 5], controls: 'test_uav' });
  const uav = airborneUav({ id: 'b-uav', side: 'blue', pos: [10, 10], operatorId: 'b-op', endurance: 6 });
  const engine = engineWith(map, [op, uav], [j], 7);

  step(engine);
  assert.deepEqual(engine.byId.get('b-uav').pos, [10, 10], 'T1 刚被干扰，本回合不移动');

  const res = step(engine);
  const pos = engine.byId.get('b-uav').pos;
  assert.notDeepEqual(pos, [10, 10], 'T2 应被迫向外挪 1 格');
  assert.ok(res.events.some((e) => e.type === 'uav_forced_out'), '应产生 uav_forced_out 事件');
  assert.equal(distance(pos, [12, 10]), 3, '外移后与干扰机距离应 +1');
});

test('R-9.3：abort 只能撤销本方的任务', () => {
  const map = flatMap({ cols: 10, rows: 10 });
  const bArty = artyUnit({ id: 'b-arty', side: 'blue', pos: [2, 2], ammo: { he: 24 } });
  const rArty = artyUnit({ id: 'r-arty', side: 'red', pos: [8, 8], ammo: { he: 24 } });
  const engine = engineWith(map, [bArty], [rArty], 3);
  engine.missions.push({
    id: 'b-m1', order_id: 'shared-1', side: 'blue', shooter: 'b-arty',
    kind: 'indirect', rounds: 3, arriveTurn: 99, aim: [8, 8],
  });

  step(engine, { orders: [] }, { orders: [{ id: 'a-red', unit: 'r-arty', type: 'abort', order_id: 'shared-1' }] });
  assert.equal(engine.missions.length, 1, '敌方无法撤销本方任务');

  // 无营部时 C2 延迟可能 >1，本方 abort 需要等到 promoteFree 落到才生效
  step(engine, { orders: [{ id: 'a-blue', unit: 'b-arty', type: 'abort', order_id: 'shared-1' }] }, { orders: [] });
  for (let i = 0; i < 5 && engine.missions.length > 0; i += 1) step(engine);
  assert.equal(engine.missions.length, 0, '本方可以撤销自己的任务');
  assert.equal(engine.byId.get('b-arty').ammo.he, 27, '撤销后返还 3 发 HE');
});

test('R-4.8：strike_radar 不接受本方雷达', () => {
  const map = flatMap({ cols: 10, rows: 10 });
  const engine = createEngine({
    map,
    blue: [hq({ id: 'b-hq', side: 'blue', pos: [2, 2] })],
    red: [],
    seed: 5,
    config: { radars: [{ id: 'CBR-B1', side: 'blue' }, { id: 'CBR-R1', side: 'red' }] },
  });

  const own = submitOrders(engine, 'blue', {
    orders: [{ id: 's-own', unit: 'b-hq', type: 'strike_radar', radar_id: 'CBR-B1' }],
  });
  assert.equal(own.rejected.length, 1);
  assert.equal(own.rejected[0].reason, 'RADAR_GONE');

  const foe = submitOrders(engine, 'blue', {
    orders: [{ id: 's-foe', unit: 'b-hq', type: 'strike_radar', radar_id: 'CBR-R1' }],
  });
  assert.deepEqual(foe.rejected, [], '敌方雷达仍可点名');
});

test('R-4.6：被拒绝的间瞄命令不扣弹、不产生任务', () => {
  const map = flatMap({ cols: 40, rows: 40 });
  const arty = artyUnit({ id: 'b-arty', side: 'blue', pos: [2, 2], ammo: { he: 24 } });
  arty.weapons[0].range_m = 1000; // 10 格，目标在 36 格外
  const engine = engineWith(map, [arty], [], 3);
  engine.intel.blue.push({
    id: 'i-x', side: 'blue', level: 'L1', source: 'ew_detect', target_id: 'r-x',
    approx_pos: [38, 38], true_pos: [38, 38], deviation: 0, dir: 0,
    created_turn: 1, expires_turn: 9,
  });

  const res = step(engine, {
    orders: [{
      id: 'fire-1', unit: 'b-arty', type: 'indirect_fire', ammo: 'he', rounds: 2,
      indication: { level: 'L1', intel_id: 'i-x' },
    }],
  });

  assert.equal(engine.byId.get('b-arty').ammo.he, 24, '被拒绝不应扣弹');
  assert.equal(engine.missions.length, 0, '被拒绝不应产生任务');
  assert.ok(
    res.events.some((e) => e.type === 'reject' && e.reason === 'OUT_OF_RANGE'),
    '应回执 OUT_OF_RANGE',
  );
});

test('R-3.4：开机中的电战目标不会吃到「无线电静默 + 机动」修正', () => {
  const build = (moved) => {
    const map = flatMap({ cols: 30, rows: 30 });
    const det = detector({ id: 'b-det', side: 'blue', pos: [11, 10], on: true });
    const jam = jammer({ id: 'r-jam', side: 'red', pos: [10, 10], on: true });
    const engine = engineWith(map, [det], [jam], 11);
    engine.byId.get('r-jam').movedThisTurn = moved;
    step(engine);
    return engine;
  };

  const staticEngine = build(false);
  const movingEngine = build(true);
  const ia = staticEngine.intel.blue[0];
  const ib = movingEngine.intel.blue[0];
  assert.ok(ia && ib, '应各产生 1 条 L1');
  assert.equal(ia.deviation, ib.deviation, '开机目标移动与否不应改变偏差');
  assert.equal(ia.dir, ib.dir);
});
