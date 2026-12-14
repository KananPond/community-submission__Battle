import test from 'node:test';
import assert from 'node:assert/strict';

import { validateState } from '../src/protocol/state.js';
import { validateOrders } from '../src/protocol/orders.js';
import { encodeLine, decodeLine, decodeLines, LineSplitter } from '../src/protocol/codec.js';
import { PROTOCOL_VERSION, MAX_LINE_BYTES, GRID } from '../src/protocol/version.js';
import { ORDER_TYPE, REJECT_REASON } from '../src/protocol/enums.js';

const COLS = GRID.cols;
const ROWS = GRID.rows;

const clone = (o) => JSON.parse(JSON.stringify(o));
const fullRows = (fill) => Array.from({ length: ROWS }, () => fill.repeat(COLS));

/** R-9.4 的 v2 新增 15 个回执码。 */
const V2_REASONS = [
  'NO_INDICATION',
  'INTEL_EXPIRED',
  'INTEL_STALE',
  'INTEL_MISMATCH',
  'L2_BLOCKED',
  'NOT_HQ',
  'NO_SORTIE',
  'AIR_COOLDOWN',
  'RADAR_GONE',
  'NO_AD_WEAPON',
  'UAV_STOCK_EMPTY',
  'UAV_BUSY',
  'UAV_MODEL_MISMATCH',
  'UAV_JAMMED',
  'EW_BUSY',
];

// ---------------------------------------------------------------------------
// v2 夹具（形状照 R-9.1 / R-9.2）
// ---------------------------------------------------------------------------

/** 一帧完整的 v2 State：首帧地形全量 + intel + 电战 / 空中 / 雷达状态。 */
function sampleState() {
  return {
    version: 2,
    turn: 7,
    phase: 'planning',
    side: 'blue',
    units: [
      {
        id: 'b-101',
        kind: 'cn_rifle_squad',
        form: 'squad',
        parent: null,
        pos: [12, 8],
        facing: 90,
        posture: 'combat',
        concealed: false,
        suppression: 0.3,
        cohesion: 'formed',
        strength: 6,
        in_net: true,
        ammo: { small_arms: 9, atgm: 1 },
        pending: { order_id: 'o-7', ready_turn: 8, delay: 1 },
      },
      {
        id: 'b-102a',
        kind: 'cn_rifle_squad',
        form: 'team',
        parent: 'b-102',
        pos: [12, 9],
        facing: 90,
        posture: 'combat',
        concealed: false,
        suppression: 0.6,
        cohesion: 'shaken',
        strength: 2,
        in_net: true,
        ammo: { small_arms: 4 },
        pending: null,
      },
      {
        id: 'b-103',
        kind: 'cn_rifle_squad',
        form: 'squad',
        parent: null,
        pos: [11, 8],
        facing: 90,
        posture: 'combat',
        concealed: false,
        suppression: 0,
        cohesion: 'formed',
        strength: 6,
        in_net: true,
        ammo: { small_arms: 12, atgm: 1 },
        pending: null,
      },
      {
        id: 'b-105',
        kind: 'cn_rifle_squad',
        form: 'squad',
        parent: null,
        pos: [13, 10],
        facing: 90,
        posture: 'combat',
        concealed: false,
        suppression: 0,
        cohesion: 'formed',
        strength: 6,
        in_net: true,
        ammo: { small_arms: 12 },
        pending: null,
      },
      {
        id: 'b-201',
        kind: 'cn_vt4',
        pos: [14, 8],
        facing: 90,
        posture: 'combat',
        concealed: false,
        suppression: 0,
        cohesion: 'formed',
        in_net: true,
        ammo: { ap: 12, he: 8, smoke: 2 },
        pending: null,
      },
      {
        id: 'b-801',
        kind: 'cn_plz52',
        pos: [8, 3],
        facing: 90,
        posture: 'combat',
        suppression: 0,
        cohesion: 'formed',
        in_net: true,
        ammo: { he: 24, smoke: 6 },
      },
      {
        id: 'b-901',
        kind: 'cn_supply_truck',
        pos: [13, 8],
        posture: 'march',
        suppression: 0,
        cohesion: 'formed',
        in_net: true,
        supply: { ap: 40, he: 48, atgm: 8, smoke: 12, small_arms: 60 },
        supply_max_targets: 3,
      },
      {
        id: 'b-hq',
        kind: 'cn_battalion_hq',
        pos: [10, 2],
        suppression: 0,
        cohesion: 'formed',
        in_net: true,
        supply: { ap: 20, he: 24, atgm: 4, smoke: 6, small_arms: 30 },
        supply_max_targets: 1,
      },
      {
        id: 'op-1',
        kind: 'cn_uav_operator_ch4',
        pos: [9, 5],
        suppression: 0,
        cohesion: 'formed',
        in_net: true,
        launched_this_turn: false,
        refit: 0,
      },
      {
        id: 'ew-1',
        kind: 'cn_ew_jammer',
        pos: [7, 5],
        suppression: 0,
        cohesion: 'formed',
        in_net: true,
        ew: { role: 'ew_jammer', on: true },
      },
      {
        id: 'ew-2',
        kind: 'cn_ew_detector',
        pos: [6, 5],
        suppression: 0,
        cohesion: 'formed',
        in_net: true,
        ew: { role: 'ew_detector', on: false },
      },
      {
        id: 'ad-1',
        kind: 'cn_sam_launcher',
        pos: [5, 5],
        suppression: 0,
        cohesion: 'formed',
        in_net: true,
        ammo: { atgm: 4 },
      },
      {
        id: 'uav-1',
        kind: 'cn_ch4',
        pos: [9, 6],
        suppression: 0,
        cohesion: 'formed',
        in_net: true,
        endurance_left: 3,
        operator: 'op-1',
      },
    ],
    visible_enemies: [
      {
        id: 'r-204',
        cls: 'vehicle',
        kind: 'mbt',
        pos: [15, 9],
        confidence: 'identified',
        facing: 270,
        stale: false,
        last_seen_turn: 6,
      },
      {
        id: 'r-301',
        cls: 'inf',
        pos: [16, 10],
        confidence: 'last_known',
        stale: true,
        last_seen_turn: 4,
      },
    ],
    terrain: {
      grid: [COLS, ROWS],
      rows: fullRows('O'),
      road_rows: fullRows('.'),
      changed_rows: {},
    },
    intel: [
      {
        id: 'i-3',
        level: 'L1',
        approx_pos: [88, 96],
        expires_turn: 8,
        source: 'ew_detect',
        target_id: 'r-311',
      },
      {
        id: 'i-4',
        level: 'L2',
        approx_pos: [91, 93],
        expires_turn: 9,
        source: 'inf_designate',
        target_id: 'r-204',
      },
    ],
    uav_stock: { cn_ch4: 1 },
    air: {
      fighters: [{ id: 'f-1', status: 'ready', cooldown_left: 0 }],
      acm: 55,
      used_this_turn: false,
    },
    enemy_air: { count: 2, acm: 55 },
    radars: [
      { id: 'CBR-1', side: 'blue', status: 'intact', sorties: 0 },
      { id: 'CBR-2', side: 'red', status: 'damaged', sorties: 2 },
    ],
    objectives: [
      { id: 'O1', pos: [75, 74], kind: 'core', owner: 'neutral' },
      { id: 'O2', pos: [20, 10], kind: 'edge', owner: 'blue' },
      { id: 'O3', pos: [13, 28], kind: 'hub', owner: 'neutral' },
      { id: 'O4', pos: [6, 2], kind: 'height', owner: 'red' },
    ],
    friendly_fire_warning: [
      { order_id: 'ind-12', cause: 'FF-IND', friendlies_in_radius: 2, estimated_p_ff: 0.21 },
    ],
    rejections: [{ order_id: 'ind-13', reason: 'FF-BLOCKED' }],
  };
}

/** 覆盖 v2 全部命令类型的 Orders（R-9.2）。 */
function sampleOrders() {
  return {
    orders: [
      { id: 'o-1', unit: 'b-101', type: 'move', path: [[12, 8], [12, 9], [12, 10]] },
      { id: 'o-2', unit: 'b-201', type: 'fire', target: 'r-204', ammo: 'ap' },
      { id: 'o-3', unit: 'b-103', type: 'overwatch', sector: [60, 120] },
      { id: 'o-4', unit: 'b-102a', type: 'conceal' },
      { id: 'o-5', unit: 'b-901', type: 'supply', targets: ['b-101', 'b-102a'] },
      { id: 'o-6', unit: 'b-105', type: 'guide', target: 'r-204' },
      {
        id: 'o-7',
        unit: 'b-801',
        type: 'indirect_fire',
        indication: { level: 'L1', intel_id: 'i-3' },
        rounds: 6,
        accept_fratricide: false,
        abort_if_warning: true,
      },
      { id: 'o-8', unit: 'b-hq', type: 'air_strike', indication: { level: 'L2', intel_id: 'i-4' } },
      { id: 'o-9', unit: 'b-hq', type: 'strike_radar', radar_id: 'CBR-2' },
      { id: 'o-10', unit: 'op-1', type: 'launch_uav', model: 'cn_ch4' },
      { id: 'o-11', unit: 'ew-1', type: 'ew_toggle', on: true },
      { id: 'o-12', unit: 'ad-1', type: 'air_defense' },
      { id: 'o-13', unit: 'b-201', type: 'posture', value: 'combat' },
      { id: 'o-14', unit: 'b-801', type: 'abort', order_id: 'o-7' },
    ],
  };
}

const state = () => sampleState();
const order = (o) => validateOrders({ orders: [o] }, { state: state() });
const hasErr = (r, code, pathRe) =>
  r.errors.some((e) => e.code === code && (pathRe === undefined || pathRe.test(e.path)));

// ---------------------------------------------------------------------------
// State：v2 字段形状（R-9.1）
// ---------------------------------------------------------------------------

test('协议版本是 2', () => {
  assert.equal(PROTOCOL_VERSION, 2);
  assert.equal(state().version, PROTOCOL_VERSION);
});

test('样例 v2 State 合法', () => {
  const r = validateState(state());
  assert.deepEqual(r.errors, []);
  assert.equal(r.ok, true);
});

test('版本号必须匹配（v1 的 State 被拒）', () => {
  const s = state();
  s.version = 1;
  const r = validateState(s);
  assert.equal(r.ok, false);
  assert.equal(r.errors[0].code, 'VERSION');
});

test('地形按行字符串下发，cells 作废（R-9.1）', () => {
  const s = state();
  s.terrain.cells = [{ pos: [0, 0], t: 'O' }];
  const r = validateState(s);
  assert.equal(r.ok, false);
  assert.ok(hasErr(r, 'SCHEMA', /terrain\.cells/));
});

test('首帧 rows / road_rows 必须各是整行字符串', () => {
  const short = state();
  short.terrain.rows[0] = 'O'.repeat(COLS - 1);
  assert.ok(hasErr(validateState(short), 'INCONSISTENT', /terrain\.rows\[0\]/));

  const few = state();
  few.terrain.rows.pop();
  assert.ok(hasErr(validateState(few), 'INCONSISTENT', /terrain\.rows$/));

  const noRoad = state();
  delete noRoad.terrain.road_rows;
  assert.ok(hasErr(validateState(noRoad), 'MISSING', /road_rows/));
});

test('其后每帧只给 changed_rows', () => {
  const s = state();
  s.terrain = { grid: [COLS, ROWS], changed_rows: { 12: 'O'.repeat(COLS) } };
  assert.deepEqual(validateState(s).errors, []);

  const bad = state();
  bad.terrain = { grid: [COLS, ROWS], changed_rows: { 999: 'O'.repeat(COLS) } };
  assert.ok(hasErr(validateState(bad), 'RANGE', /changed_rows/));

  const badRow = state();
  badRow.terrain = { grid: [COLS, ROWS], changed_rows: { 12: 'O' } };
  assert.ok(hasErr(validateState(badRow), 'INCONSISTENT', /changed_rows/));

  const empty = state();
  empty.terrain = { grid: [COLS, ROWS] };
  assert.ok(hasErr(validateState(empty), 'MISSING', /changed_rows/));
});

test('intel 条目形状（R-1.4.7）', () => {
  assert.deepEqual(validateState(state()).errors, []);

  const noDeviation = state();
  noDeviation.intel[0].deviation = { rings: 2, dir: 3 };
  assert.ok(hasErr(validateState(noDeviation), 'SCHEMA', /deviation/), '已掷出的偏差不下发');

  const badLevel = state();
  badLevel.intel[0].level = 'L3';
  assert.ok(hasErr(validateState(badLevel), 'ENUM', /intel\[0\]\.level/));

  const badSource = state();
  badSource.intel[0].source = 'satellite';
  assert.ok(hasErr(validateState(badSource), 'ENUM', /intel\[0\]\.source/));

  const badPos = state();
  badPos.intel[0].approx_pos = [COLS, 0];
  assert.ok(hasErr(validateState(badPos), 'RANGE', /approx_pos/));

  const dup = state();
  dup.intel[1].id = 'i-3';
  assert.ok(hasErr(validateState(dup), 'DUPLICATE', /intel\[1\]\.id/));

  const noTarget = state();
  delete noTarget.intel[0].target_id;
  assert.ok(hasErr(validateState(noTarget), 'MISSING', /target_id/));
});

test('intel 必须存在（v2 必备字段）', () => {
  const s = state();
  delete s.intel;
  assert.ok(hasErr(validateState(s), 'TYPE', /^\$\.intel$/));
});

test('uav_stock 是 {型号id: 剩余架数}', () => {
  const s = state();
  s.uav_stock = { cn_ch4: -1 };
  assert.ok(hasErr(validateState(s), 'RANGE', /uav_stock\.cn_ch4/));

  const empty = state();
  empty.uav_stock = {};
  assert.deepEqual(validateState(empty).errors, [], '没买无人机时是空对象');
});

test('air：战机池状态与本回合架次（R-9.1 / R-4.5）', () => {
  const s = state();
  s.air.fighters[0].status = 'refuelling';
  assert.ok(hasErr(validateState(s), 'ENUM', /fighters\[0\]\.status/));

  const cd = state();
  cd.air.fighters[0].cooldown_left = -1;
  assert.ok(hasErr(validateState(cd), 'RANGE', /cooldown_left/));

  const used = state();
  used.air.used_this_turn = 'yes';
  assert.ok(hasErr(validateState(used), 'TYPE', /used_this_turn/));
});

test('enemy_air 只给数量与 ACM，不给单机冷却', () => {
  const s = state();
  s.enemy_air.fighters = [{ id: 'rf-1', status: 'ready', cooldown_left: 0 }];
  assert.ok(hasErr(validateState(s), 'SCHEMA', /enemy_air\.fighters/));

  const bad = state();
  bad.enemy_air.count = -1;
  assert.ok(hasErr(validateState(bad), 'RANGE', /enemy_air\.count/));
});

test('radars：双方可见、状态与架次，点位不下发（R-4.8 / R-9.1）', () => {
  const s = state();
  s.radars[0].pos = [10, 10];
  assert.ok(hasErr(validateState(s), 'SCHEMA', /radars\[0\]\.pos/));

  const bad = state();
  bad.radars[1].status = 'offline';
  assert.ok(hasErr(validateState(bad), 'ENUM', /radars\[1\]\.status/));

  const sorties = state();
  sorties.radars[1].sorties = 5;
  assert.ok(hasErr(validateState(sorties), 'RANGE', /sorties/));
});

test('objectives 每项必须有 kind（R-1.3）', () => {
  const s = state();
  delete s.objectives[0].kind;
  assert.ok(hasErr(validateState(s), 'ENUM', /objectives\[0\]\.kind/));

  const bad = state();
  bad.objectives[0].kind = 'village';
  assert.ok(hasErr(validateState(bad), 'ENUM', /objectives\[0\]\.kind/));
});

test('单位 M3 字段：ew / endurance_left / operator / launched_this_turn / refit', () => {
  const find = (s, id) => s.units.find((u) => u.id === id);

  const role = state();
  find(role, 'ew-1').ew.role = 'ew_wizard';
  assert.ok(hasErr(validateState(role), 'ENUM', /ew\.role/));

  const on = state();
  delete find(on, 'ew-1').ew.on;
  assert.ok(hasErr(validateState(on), 'MISSING', /ew\.on/));

  const endurance = state();
  find(endurance, 'uav-1').endurance_left = -1;
  assert.ok(hasErr(validateState(endurance), 'RANGE', /endurance_left/));

  const operator = state();
  find(operator, 'uav-1').operator = '';
  assert.ok(hasErr(validateState(operator), 'TYPE', /operator/));

  const launched = state();
  find(launched, 'op-1').launched_this_turn = 1;
  assert.ok(hasErr(validateState(launched), 'TYPE', /launched_this_turn/));

  const refit = state();
  find(refit, 'op-1').refit = -1;
  assert.ok(hasErr(validateState(refit), 'RANGE', /refit/));
});

// ---------------------------------------------------------------------------
// State：v1 既有字段保持不变
// ---------------------------------------------------------------------------

test('单位 id 唯一', () => {
  const s = state();
  s.units.push({ ...s.units[0] });
  assert.equal(validateState(s).errors[0].code, 'DUPLICATE');
});

test('步兵 form 与 strength 必须自洽', () => {
  const s = clone(state());
  s.units[1].strength = 5; // team 只允许 2~3
  const r = validateState(s);
  assert.equal(r.ok, false);
  assert.equal(r.errors[0].code, 'INCONSISTENT');
});

test('小组必须有 parent', () => {
  const s = clone(state());
  delete s.units[1].parent;
  assert.equal(validateState(s).errors[0].code, 'MISSING');
});

test('车辆不应带 form', () => {
  const s = clone(state());
  s.units[4].form = 'team';
  s.units[4].strength = 3;
  const r = validateState(s);
  assert.ok(r.errors.some((e) => e.path.endsWith('parent') || e.code === 'MISSING'));
});

test('last_known 与 stale 必须一致', () => {
  const s = clone(state());
  s.visible_enemies[1].stale = false;
  assert.equal(validateState(s).errors[0].code, 'INCONSISTENT');
});

test('敌方目标可以是 stale（最后已知位置）', () => {
  const s = state();
  const e = s.visible_enemies[1];
  assert.equal(e.confidence, 'last_known');
  assert.equal(e.stale, true);
  assert.equal(validateState(s).ok, true);
});

test('补给源必须在 State 里显式声明补给上限', () => {
  const s = clone(state());
  delete s.units.find((u) => u.id === 'b-hq').supply_max_targets;
  const r = validateState(s);
  assert.equal(r.ok, false);
  assert.equal(r.errors[0].code, 'MISSING');
  assert.match(r.errors[0].path, /supply_max_targets/);
});

test('supply_max_targets 只允许 1~3', () => {
  const s = clone(state());
  s.units.find((u) => u.id === 'b-hq').supply_max_targets = 5;
  assert.equal(validateState(s).errors[0].code, 'RANGE');
});

test('v2 新增 15 个回执码都在枚举里，且能被 rejections 回执', () => {
  for (const code of V2_REASONS) {
    assert.ok(REJECT_REASON.includes(code), `REJECT_REASON 缺少 ${code}`);
  }
  const s = state();
  s.rejections = V2_REASONS.map((reason, i) => ({ order_id: `x-${i}`, reason }));
  assert.deepEqual(validateState(s).errors, []);

  const bad = state();
  bad.rejections = [{ order_id: 'x', reason: 'NO_SUCH_REASON' }];
  assert.ok(hasErr(validateState(bad), 'ENUM', /rejections\[0\]\.reason/));
});

test('命令类型表含 v2 新增命令', () => {
  for (const t of ['launch_uav', 'ew_toggle', 'air_defense', 'strike_radar', 'air_strike', 'guide']) {
    assert.ok(ORDER_TYPE.includes(t), `ORDER_TYPE 缺少 ${t}`);
  }
});

// ---------------------------------------------------------------------------
// Orders：v2 必填校验（R-9.2 / R-9.3 / R-1.4.7）
// ---------------------------------------------------------------------------

test('样例 v2 Orders 合法（带 state 做引用检查）', () => {
  const r = validateOrders(sampleOrders(), { state: state() });
  assert.deepEqual(r.errors, []);
});

test('间瞄必须带 indication（禁盲打，R-1.4.7）', () => {
  const r = order({ unit: 'b-801', type: 'indirect_fire', rounds: 6 });
  assert.equal(r.ok, false);
  assert.ok(hasErr(r, 'MISSING', /indication$/));

  const noIntel = order({ unit: 'b-801', type: 'indirect_fire', rounds: 6, indication: { level: 'L1' } });
  assert.ok(hasErr(noIntel, 'MISSING', /indication\.intel_id/));

  const badLevel = order({
    unit: 'b-801',
    type: 'indirect_fire',
    rounds: 6,
    indication: { level: 'L3', intel_id: 'i-3' },
  });
  assert.ok(hasErr(badLevel, 'ENUM', /indication\.level/));
});

test('间瞄仍需 rounds ≥ 1', () => {
  const r = order({
    unit: 'b-801',
    type: 'indirect_fire',
    rounds: 0,
    indication: { level: 'L1', intel_id: 'i-3' },
  });
  assert.equal(r.errors[0].code, 'RANGE');
  assert.match(r.errors[0].path, /rounds/);
});

test('indirect_fire / air_strike 出现 target_pos 即畸形命令', () => {
  const ind = order({
    unit: 'b-801',
    type: 'indirect_fire',
    target_pos: [16, 10],
    rounds: 6,
    indication: { level: 'L1', intel_id: 'i-3' },
  });
  assert.equal(ind.ok, false);
  assert.ok(hasErr(ind, 'SCHEMA', /target_pos/));

  const air = order({
    unit: 'b-hq',
    type: 'air_strike',
    target_pos: [16, 10],
    indication: { level: 'L2', intel_id: 'i-4' },
  });
  assert.equal(air.ok, false);
  assert.ok(hasErr(air, 'SCHEMA', /target_pos/));
});

test('烟幕任务是禁盲打的唯一例外（R-1.4.7）', () => {
  const smoke = order({ unit: 'b-801', type: 'indirect_fire', ammo: 'smoke', rounds: 1 });
  assert.deepEqual(smoke.errors, []);

  // 豁免只针对 indication；target_pos 依然是畸形命令
  const smokeWithPos = order({
    unit: 'b-801',
    type: 'indirect_fire',
    ammo: 'smoke',
    rounds: 1,
    target_pos: [16, 10],
  });
  assert.ok(hasErr(smokeWithPos, 'SCHEMA', /target_pos/));

  // 空袭没有烟幕豁免
  const air = order({ unit: 'b-hq', type: 'air_strike', ammo: 'smoke' });
  assert.ok(hasErr(air, 'MISSING', /indication$/));
});

test('air_strike 必须带 indication', () => {
  const r = order({ unit: 'b-hq', type: 'air_strike' });
  assert.equal(r.ok, false);
  assert.ok(hasErr(r, 'MISSING', /indication$/));
});

test('strike_radar 必填 radar_id', () => {
  const r = order({ unit: 'b-hq', type: 'strike_radar' });
  assert.equal(r.ok, false);
  assert.ok(hasErr(r, 'MISSING', /radar_id$/));

  const ok = order({ unit: 'b-hq', type: 'strike_radar', radar_id: 'CBR-2' });
  assert.deepEqual(ok.errors, [], '协议层不判架次 / 冷却 / 营部身份');
});

test('guide 必填 target（步兵目视标定，R-1.4.7）', () => {
  const r = order({ unit: 'b-105', type: 'guide' });
  assert.equal(r.ok, false);
  assert.ok(hasErr(r, 'MISSING', /target$/));

  const ok = order({ unit: 'b-105', type: 'guide', target: 'r-204' });
  assert.deepEqual(ok.errors, []);
});

test('launch_uav 必填 model', () => {
  const r = order({ unit: 'op-1', type: 'launch_uav' });
  assert.equal(r.ok, false);
  assert.ok(hasErr(r, 'MISSING', /model$/));

  assert.deepEqual(order({ unit: 'op-1', type: 'launch_uav', model: 'cn_ch4' }).errors, []);
});

test('ew_toggle 必填布尔 on', () => {
  const missing = order({ unit: 'ew-1', type: 'ew_toggle' });
  assert.ok(hasErr(missing, 'MISSING', /on$/));

  const notBool = order({ unit: 'ew-1', type: 'ew_toggle', on: 'yes' });
  assert.ok(hasErr(notBool, 'MISSING', /on$/));

  assert.deepEqual(order({ unit: 'ew-1', type: 'ew_toggle', on: false }).errors, []);
});

test('air_defense 无必填字段', () => {
  assert.deepEqual(order({ unit: 'ad-1', type: 'air_defense' }).errors, []);
});

// ---------------------------------------------------------------------------
// Orders：主行动集合（R-2.6）
// ---------------------------------------------------------------------------

test('一个单位每回合只能选一项主行动（R-2.6）', () => {
  const o = {
    orders: [
      { unit: 'b-101', type: 'move', path: [[12, 8], [12, 9]] },
      { unit: 'b-101', type: 'guide', target: 'r-204' },
    ],
  };
  const r = validateOrders(o, { state: state() });
  assert.equal(r.ok, false);
  assert.equal(r.errors[0].code, 'INCONSISTENT');
  assert.match(r.errors[0].message, /R-2\.6/);
});

test('launch_uav / air_defense 占主行动', () => {
  const uav = {
    orders: [
      { unit: 'op-1', type: 'move', path: [[9, 5], [9, 6]] },
      { unit: 'op-1', type: 'launch_uav', model: 'cn_ch4' },
    ],
  };
  assert.equal(validateOrders(uav, { state: state() }).errors[0].code, 'INCONSISTENT');

  const ad = {
    orders: [
      { unit: 'ad-1', type: 'air_defense' },
      { unit: 'ad-1', type: 'fire', target: 'r-204' },
    ],
  };
  assert.equal(validateOrders(ad, { state: state() }).errors[0].code, 'INCONSISTENT');
});

test('air_strike / strike_radar / ew_toggle / abort / posture 不占主行动', () => {
  const o = {
    orders: [
      { unit: 'b-hq', type: 'air_strike', indication: { level: 'L2', intel_id: 'i-4' } },
      { unit: 'b-hq', type: 'strike_radar', radar_id: 'CBR-2' },
      { unit: 'b-hq', type: 'supply', targets: ['b-101'] },
      { unit: 'b-hq', type: 'abort', order_id: 'o-8' },
      { unit: 'ew-1', type: 'ew_toggle', on: true },
      { unit: 'b-201', type: 'fire', target: 'r-204', ammo: 'ap' },
      { unit: 'b-201', type: 'posture', value: 'combat' },
    ],
  };
  const s = state();
  s.units.find((u) => u.id === 'b-hq').pos = [11, 8]; // 与 b-101 相邻，供 supply 引用检查
  assert.deepEqual(validateOrders(o, { state: s }).errors, []);
});

test('overwatch 与 conceal 互斥（R-2.6 / R-2.7）', () => {
  const o = {
    orders: [
      { unit: 'b-103', type: 'overwatch', sector: [0, 90] },
      { unit: 'b-103', type: 'conceal' },
    ],
  };
  assert.equal(validateOrders(o, { state: state() }).ok, false);
});

// ---------------------------------------------------------------------------
// Orders：v1 既有校验
// ---------------------------------------------------------------------------

test('路径必须从当前位置起步', () => {
  const o = { orders: [{ unit: 'b-101', type: 'move', path: [[13, 8], [13, 9]] }] };
  const r = validateOrders(o, { state: state() });
  assert.equal(r.ok, false);
  assert.equal(r.errors[0].code, 'INCONSISTENT');
});

test('路径必须逐格相邻', () => {
  const o = { orders: [{ unit: 'b-101', type: 'move', path: [[12, 8], [12, 12]] }] };
  const r = validateOrders(o, { state: state() });
  assert.equal(r.errors[0].code, 'NOT_ADJACENT');
});

test('只能打可见目标', () => {
  const o = { orders: [{ unit: 'b-201', type: 'fire', target: 'r-999' }] };
  const r = validateOrders(o, { state: state() });
  assert.equal(r.errors[0].code, 'UNKNOWN_REF');
});

test('supply 只能由补给源下达，目标必须相邻', () => {
  const bad1 = validateOrders({ orders: [{ unit: 'b-201', type: 'supply', targets: ['b-101'] }] }, { state: state() });
  assert.equal(bad1.errors[0].code, 'INCONSISTENT');

  const bad2 = validateOrders({ orders: [{ unit: 'b-901', type: 'supply', targets: ['b-801'] }] }, { state: state() });
  assert.equal(bad2.errors[0].code, 'NOT_ADJACENT');
});

test('supply 目标上限 3 个', () => {
  const o = {
    orders: [{ unit: 'b-901', type: 'supply', targets: ['b-101', 'b-102a', 'b-201', 'b-hq'] }],
  };
  const r = validateOrders(o, { state: state() });
  assert.equal(r.errors[0].code, 'RANGE');
});

test('conceal 只对步兵', () => {
  const o = { orders: [{ unit: 'b-201', type: 'conceal' }] };
  const r = validateOrders(o, { state: state() });
  assert.equal(r.errors[0].code, 'INCONSISTENT');
});

test('散兵不接受任何命令（R-2.3.7）', () => {
  const s = clone(state());
  s.units.push({
    id: 'b-str',
    kind: 'cn_rifle_squad',
    form: 'straggler',
    parent: 'b-102',
    pos: [12, 10],
    suppression: 0,
    cohesion: 'shaken',
    strength: 1,
    in_net: true,
    ammo: { small_arms: 2 },
    pending: null,
  });
  for (const o of [
    { unit: 'b-str', type: 'fire', target: 'r-204' },
    { unit: 'b-str', type: 'move', path: [[12, 10], [12, 11]] },
  ]) {
    const r = validateOrders({ orders: [o] }, { state: s });
    assert.equal(r.ok, false, `${o.type} 应被拒`);
    assert.match(r.errors[0].message, /R-2\.3\.7/);
  }
});

test('rout 不接受任何新命令，不只是 fire（R-3.5.2）', () => {
  const s = clone(state());
  s.units[0].cohesion = 'rout';
  for (const o of [
    { unit: 'b-101', type: 'move', path: [[12, 8], [12, 9]] },
    { unit: 'b-101', type: 'overwatch', sector: [0, 90] },
    { unit: 'b-101', type: 'posture', value: 'march' },
    { unit: 'b-101', type: 'fire', target: 'r-204' },
  ]) {
    const r = validateOrders({ orders: [o] }, { state: s });
    assert.equal(r.ok, false, `${o.type} 应被拒`);
    assert.match(r.errors[0].message, /R-3\.5\.2/);
  }
});

test('营部一次只能补 1 个单位，补给车能补 3 个（R-4.7.1）', () => {
  const s = clone(state());
  // 三个目标贴在营部 / 补给车周围，只留数量这一个变量
  const hq = s.units.find((u) => u.id === 'b-hq');
  hq.pos = [10, 8];
  s.units.find((u) => u.id === 'b-103').pos = [11, 8];
  s.units.find((u) => u.id === 'b-101').pos = [10, 8];
  s.units.find((u) => u.id === 'b-102a').pos = [10, 9];

  const hqTwo = validateOrders({ orders: [{ unit: 'b-hq', type: 'supply', targets: ['b-103', 'b-101'] }] }, { state: s });
  assert.equal(hqTwo.ok, false);
  assert.match(hqTwo.errors[0].message, /营部 1 个/);

  const truck = s.units.find((u) => u.id === 'b-901');
  truck.pos = [10, 8];
  const truckTwo = validateOrders({ orders: [{ unit: 'b-901', type: 'supply', targets: ['b-103', 'b-101'] }] }, { state: s });
  assert.deepEqual(truckTwo.errors, []);
});

test('未知命令类型被拒', () => {
  const o = { orders: [{ unit: 'b-101', type: 'teleport' }] };
  assert.equal(validateOrders(o, { state: state() }).errors[0].code, 'ENUM');
});

test('命令 id 可选，但重复不行', () => {
  const o = {
    orders: [
      { id: 'x', unit: 'b-101', type: 'guide', target: 'r-204' },
      { id: 'x', unit: 'b-105', type: 'guide', target: 'r-204' },
    ],
  };
  assert.equal(validateOrders(o, { state: state() }).errors[0].code, 'DUPLICATE');
});

test('Orders 里的 version 必须是 2', () => {
  const r = validateOrders({ version: 1, orders: [] }, { state: state() });
  assert.ok(hasErr(r, 'VERSION', /version/));
});

// ---------------------------------------------------------------------------
// 线格式（R-8.4）
// ---------------------------------------------------------------------------

test('线格式往返一致', () => {
  const s = state();
  const text = encodeLine(s);
  assert.equal(text.includes('\n'), false, 'encodeLine 不应附带换行');
  const back = decodeLine(text);
  assert.equal(back.ok, true);
  assert.deepEqual(back.value, s);
});

test('解码容忍 CRLF 与 BOM', () => {
  const text = encodeLine({ a: 1 });
  assert.equal(decodeLine(`${text}\r\n`).ok, true);
  assert.equal(decodeLine(`\uFEFF${text}`).ok, true);
});

test('空行与坏 JSON 被拒', () => {
  assert.equal(decodeLine('').ok, false);
  assert.equal(decodeLine('{oops}').code, 'SCHEMA');
});

test('超长行被拒', () => {
  const big = { blob: 'x'.repeat(MAX_LINE_BYTES + 10) };
  assert.throws(() => encodeLine(big), RangeError);
});

test('首帧地形（行字符串）仍在单行上限内', () => {
  const text = encodeLine(state());
  assert.ok(text.length < MAX_LINE_BYTES, `首帧 ${text.length} 字节应远小于 ${MAX_LINE_BYTES}`);
});

test('批量解码与增量切分', () => {
  const lines = [encodeLine({ i: 1 }), encodeLine({ i: 2 })].join('\n');
  const all = decodeLines(`${lines}\n`);
  assert.equal(all.length, 2);
  assert.equal(all[1].value.i, 2);

  const sp = new LineSplitter();
  const out = [...sp.push('{"a":1}\n{"b"'), ...sp.push(':2}\n')];
  assert.equal(out.length, 2);
  assert.equal(sp.flush(), '');
});
