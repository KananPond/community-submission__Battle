/**
 * 样例 State / Orders。形状与 RULES.md R-9.1 / R-9.2 一致（协议 v2），用于测试与演示。
 */

import { GRID } from './protocol/version.js';

/**
 * @typedef {Object} Unit
 * @property {string} id
 * @property {string} kind
 * @property {'squad'|'team'|'straggler'} [form]
 * @property {string|null} [parent]
 * @property {[number,number]} pos
 * @property {number} [facing]
 * @property {'march'|'combat'} [posture]
 * @property {boolean} [concealed]
 * @property {number} suppression
 * @property {'formed'|'shaken'|'rout'} cohesion
 * @property {number} [strength]
 * @property {boolean} in_net
 * @property {Record<string,number>} [ammo]
 * @property {Record<string,number>} [supply]
 * @property {{order_id:string, ready_turn:number, delay:number}|null} [pending]
 * @property {{role:string, on:boolean}} [ew] 电战单位专有（R-2.9）
 * @property {number} [endurance_left] 无人机滞空剩余回合
 * @property {string} [operator] 无人机所属操作组 id
 * @property {boolean} [launched_this_turn] 操作组本回合是否已放飞
 * @property {number} [refit] 操作组整备剩余回合
 */

/** 150×150 的行字符串地形：全开阔地，只在中间留一条东西向道路。 */
function sampleTerrain() {
  const rows = Array.from({ length: GRID.rows }, () => 'O'.repeat(GRID.cols));
  const roadRows = Array.from({ length: GRID.rows }, () => '0'.repeat(GRID.cols));
  roadRows[75] = '1'.repeat(GRID.cols);
  return { grid: [GRID.cols, GRID.rows], rows, road_rows: roadRows, changed_rows: {} };
}

/**
 * 一帧完整的 State 样例。
 * @returns {object}
 */
export function sampleState() {
  return {
    version: 2,
    turn: 7,
    phase: 'planning',
    side: 'blue',
    units: /** @type {Unit[]} */ ([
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
        id: 'b-104',
        kind: 'cn_rifle_squad',
        form: 'squad',
        parent: null,
        pos: [11, 9],
        facing: 90,
        posture: 'combat',
        concealed: true,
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
        id: 'b-802',
        kind: 'cn_pg09',
        pos: [13, 6],
        facing: 90,
        posture: 'combat',
        suppression: 0,
        cohesion: 'formed',
        in_net: true,
        ammo: { atgm: 4 },
      },
      {
        id: 'b-601',
        kind: 'cn_ew_jammer',
        pos: [11, 6],
        suppression: 0,
        cohesion: 'formed',
        in_net: true,
        ew: { role: 'ew_jammer', on: true },
      },
      {
        id: 'b-602',
        kind: 'cn_ew_detector',
        pos: [12, 6],
        suppression: 0,
        cohesion: 'formed',
        in_net: true,
        ew: { role: 'ew_detector', on: false },
      },
      {
        id: 'b-701',
        kind: 'cn_uav_operator_ch4',
        pos: [10, 5],
        suppression: 0,
        cohesion: 'formed',
        in_net: true,
        launched_this_turn: false,
        refit: 0,
      },
      {
        id: 'b-701-u1',
        kind: 'cn_ch4',
        pos: [10, 7],
        suppression: 0,
        cohesion: 'formed',
        in_net: true,
        endurance_left: 4,
        operator: 'b-701',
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
    ]),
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
    terrain: sampleTerrain(),
    objectives: [
      { id: 'O1', pos: [75, 75], kind: 'core', owner: 'neutral' },
      { id: 'O2', pos: [100, 50], kind: 'hub', owner: 'blue' },
      { id: 'O3', pos: [65, 140], kind: 'hub', owner: 'neutral' },
      { id: 'O4', pos: [30, 10], kind: 'height', owner: 'red' },
      { id: 'O5', pos: [110, 135], kind: 'height', owner: 'neutral' },
      { id: 'O6', pos: [20, 90], kind: 'edge', owner: 'neutral' },
      { id: 'O7', pos: [135, 60], kind: 'edge', owner: 'neutral' },
    ],
    /** 目标指示（R-1.4.7）：偏差已掷出但不下发，bot 只看到 approx_pos。 */
    intel: [
      {
        id: 'i-1',
        level: 'L1',
        approx_pos: [16, 10],
        expires_turn: 8,
        source: 'cb_radar',
        target_id: 'r-301',
      },
      {
        id: 'i-2',
        level: 'L2',
        approx_pos: [15, 9],
        expires_turn: 9,
        source: 'inf_designate',
        target_id: 'r-204',
      },
    ],
    uav_stock: { cn_ch4: 2 },
    air: {
      fighters: [
        { id: 'b-f1', status: 'ready', cooldown_left: 0 },
        { id: 'b-f2', status: 'cooling', cooldown_left: 2 },
      ],
      acm: 55,
      used_this_turn: false,
    },
    enemy_air: { count: 2, acm: 55 },
    radars: [
      { id: 'b-cb', side: 'blue', status: 'intact', sorties: 0 },
      { id: 'r-cb', side: 'red', status: 'intact', sorties: 1 },
    ],
    friendly_fire_warning: [
      { order_id: 'ind-12', cause: 'FF-IND', friendlies_in_radius: 2, estimated_p_ff: 0.21 },
    ],
    rejections: [{ order_id: 'ind-13', reason: 'FF-BLOCKED' }],
  };
}

/**
 * 一帧 Orders 样例，覆盖全部 14 种命令类型（R-9.3）。
 * @returns {object}
 */
export function sampleOrders() {
  return {
    orders: [
      { id: 'o-1', unit: 'b-101', type: 'move', path: [[12, 8], [12, 9], [12, 10]] },
      { id: 'o-2', unit: 'b-201', type: 'fire', target: 'r-204', ammo: 'ap' },
      { id: 'o-3', unit: 'b-104', type: 'overwatch', sector: [60, 120] },
      { id: 'o-4', unit: 'b-102a', type: 'conceal' },
      { id: 'o-5', unit: 'b-901', type: 'supply', targets: ['b-101', 'b-102a'] },
      {
        id: 'o-6',
        unit: 'b-801',
        type: 'indirect_fire',
        indication: { level: 'L1', intel_id: 'i-1' },
        rounds: 6,
        accept_fratricide: false,
        abort_if_warning: true,
      },
      { id: 'o-7', unit: 'b-201', type: 'posture', value: 'combat' },
      { id: 'o-8', unit: 'b-103', type: 'guide', target: 'r-204' },
      { id: 'o-9', unit: 'b-801', type: 'abort', order_id: 'ind-12' },
      { id: 'o-10', unit: 'b-hq', type: 'air_strike', indication: { level: 'L2', intel_id: 'i-2' } },
      { id: 'o-11', unit: 'b-hq', type: 'strike_radar', radar_id: 'r-cb' },
      { id: 'o-12', unit: 'b-701', type: 'launch_uav', model: 'cn_ch4' },
      { id: 'o-13', unit: 'b-602', type: 'ew_toggle', on: true },
      { id: 'o-14', unit: 'b-802', type: 'air_defense' },
    ],
  };
}

/**
 * 一份最小的合法 orbat（M4：能通过预算 / 上限 / 强制要素 / 连排编组校验）。
 * 仅含 1 个营部、1 个连部、2 个步枪班、1 辆坦克、1 辆补给车、1 个侦察班。
 * @returns {object}
 */
export function sampleOrbat() {
  return {
    version: 1,
    side: 'blue',
    country: 'CN',
    companies: [
      {
        id: 'c1',
        hq: 'b-c1hq',
        units: ['b-101', 'b-102', 'b-201', 'b-901', 'b-301'],
        platoons: [
          { id: 'p1', units: ['b-101', 'b-102'] },
          { id: 'p2', units: ['b-201'] },
        ],
      },
    ],
    units: [
      { id: 'b-hq', kind: 'cn_battalion_hq' },
      { id: 'b-c1hq', kind: 'cn_company_hq' },
      { id: 'b-101', kind: 'cn_rifle_squad' },
      { id: 'b-102', kind: 'cn_rifle_squad' },
      { id: 'b-201', kind: 'cn_vt4' },
      { id: 'b-901', kind: 'cn_supply_truck' },
      { id: 'b-301', kind: 'cn_recon_squad' },
    ],
  };
}
