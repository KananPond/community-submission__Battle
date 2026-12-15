#!/usr/bin/env node
/**
 * 装备数值审计：把 `src/data/catalog.json` 逐项对照 `Docs/EQUIPMENT.md`（唯一权威）。
 *
 * 用法：node scripts/audit_catalog.mjs
 *
 * `AUTH` 表是把 EQUIPMENT.md 的区间**手工誊抄**过来的（每行带 §节号作凭据）。
 * 区间语义：catalog 的值必须落在 [min,max] 内；单一值写成 [v,v]。
 * `NOSUP` 标记该字段在权威表里**没有可量化数据**（原文写 "—" 或只有定性描述），
 *   此时 catalog 填任何数字都属于「无出处」，不是「错」——但不能声称出自 EQUIPMENT.md。
 */

import { loadCatalog } from '../src/data/catalog.js';

// ── 权威值（誊自 Docs/EQUIPMENT.md） ─────────────────────────────────────────
// range/pen 单位 m / mm；power hp；speed km/h；cost 万美元（USD，RULES R-6.2）
const AUTH_W = {
  // §1.2 / §1.1
  cn_qbz97:        { doc: '§1.2',  range: [400, 400] },
  cn_qbb95:        { doc: '§1.2',  range: [600, 800] },
  cn_pf98:         { doc: '§1.2',  range: [800, 800], pen: [800, 800] },
  cn_qlz04:        { doc: '§1.2',  range: [600, 1750] },
  cn_hj12e:        { doc: '§1.2',  range: [4000, 4000], pen: [1100, 1100] },
  cn_hj73d:        { doc: '§1.2',  range: [3000, 3000], pen: [500, 800] },
  cn_127_rws:      { doc: '§1.1',  range: [1500, 1500], pen: 'NOSUP' },
  cn_hq7:          { doc: '§1.1',  range: [15000, 15000] },
  cn_hj73d:        { doc: '§1.2',  range: [3000, 3000], pen: [500, 800] },
  cn_125_apfsds:   { doc: '§1.1',  range: [2000, 3000], pen: [700, 1000] },
  cn_125_heat:     { doc: '§7.2',  range: [2000, 3000], pen: [600, 600] },
  cn_30mm_ap:      { doc: '§1.1',  range: [2000, 2000], pen: [50, 60] },
  cn_155_he:       { doc: '§1.1',  range: [53000, 53000] },
  cn_120_he:       { doc: '§1.1',  range: [9500, 13500] },
  cn_105_apfsds:   { doc: '§1.1',  range: [3000, 3000], pen: [500, 500] },
  cn_122_rocket:   { doc: '§1.1',  range: [40000, 70000] },
  // §2.2 / §2.1
  us_m4a1:         { doc: '§2.2',  range: [300, 500] },
  us_m249:         { doc: '§2.2',  range: [600, 800] },
  us_m240b:        { doc: '§2.2',  range: [800, 1100] },
  us_mk19:         { doc: '§2.2',  range: [1500, 2212], pen: [75, 75] },
  us_m2hb:         { doc: '§2.2',  range: [2000, 2000], pen: [20, 20] },
  us_m2hb:         { doc: '§2.2',  range: [2000, 2000], pen: [20, 20] },
  us_xm914:        { doc: '§2.1',  range: [3000, 3000], pen: 'NOSUP' },
  us_stinger:      { doc: '§2.2',  range: [8000, 8000] },
  us_at4:          { doc: '§2.2',  range: [300, 500], pen: [400, 420] },
  us_javelin:      { doc: '§2.2',  range: [2500, 2500], pen: [600, 800] },
  us_m107:         { doc: '§2.2',  range: [1800, 2000], pen: [20, 20] },
  us_120_apfsds:   { doc: '§2.2',  range: [3000, 4000], pen: [550, 650] },
  us_25mm_ap:      { doc: '§2.1',  range: [2000, 2000], pen: [50, 70] },
  us_tow2b:        { doc: '§2.2',  range: [200, 3750], pen: [900, 900] },
  us_155_he:       { doc: '§2.1',  range: [22000, 30000] },
  us_gmlrs:        { doc: '§2.1',  range: [70000, 80000] },
  // §3.2 / §3.1
  ru_ak103:        { doc: '§3.2',  range: [300, 500] },
  ru_ak12:         { doc: '§3.2',  range: [400, 600] },
  ru_rpk16:        { doc: '§3.2',  range: [600, 800] },
  ru_pkm:          { doc: '§3.2',  range: [1000, 1500] },
  ru_rpg7v2:       { doc: '§3.2',  range: [250, 500], pen: [500, 750] },
  ru_rpg29:        { doc: '§3.2',  range: [500, 500], pen: [750, 750] },
  ru_kornet_e:     { doc: '§3.2',  range: [5500, 5500], pen: [1200, 1200] },
  ru_9m119:        { doc: '§3.1',  range: [5000, 5000], pen: [700, 800] },
  ru_9m117:        { doc: '§3.1',  range: [5500, 5500], pen: [600, 700] },
  ru_9m331:        { doc: '§3.2',  range: [15000, 15000] },
  ru_57e6e:        { doc: '§3.2',  range: [20000, 20000] },
  ru_125_apfsds:   { doc: '§3.1',  range: [2500, 3000], pen: [600, 700] },
  ru_30mm_ap:      { doc: '§7.2',  range: [3600, 4000], pen: [44, 45] },
  ru_100mm_he:     { doc: '§3.1',  range: [4000, 4000] },
  ru_152_he:       { doc: '§3.1',  range: [29000, 29000] },
  ru_300mm_rocket: { doc: '§3.1',  range: [90000, 90000] },
};

const AUTH_P = {
  cn_vt4:       { doc: '§1.1', armor: { front: [600, 700], side: [80, 100], rear: [50, 50] }, power: [1200, 1200], speed: [70, 70], cost: [490, 600] },
  cn_vt5:       { doc: '§1.1', armor: { front: [300, 400], side: [60, 60], rear: [40, 40] }, power: [1000, 1000], speed: [70, 70], cost: [200, 300] },
  cn_vn1:       { doc: '§1.1', armor: { front: [20, 20], side: [10, 10], rear: 'NOSUP' }, power: [440, 440], speed: [100, 100], cost: [150, 200] },
  cn_vn17:      { doc: '§1.1', armor: { front: [100, 100], side: [30, 30], rear: [20, 20] }, power: [883, 883], speed: [70, 70], cost: [300, 300] },
  cn_vn4:       { doc: '§1.1', armor: 'NOSUP', power: [235, 235], speed: [120, 120], cost: [50, 80] },
  cn_plz52:     { doc: '§1.1', armor: 'NOSUP', power: [600, 1000], speed: [55, 60], cost: [400, 800] },
  cn_pll05:     { doc: '§7.1', armor: 'NOSUP', power: [320, 320], speed: [80, 85], cost: [150, 200] },
  cn_sr5:       { doc: '§7.1', armor: 'NOSUP', power: [400, 400], speed: [85, 85], cost: [200, 300] },
  cn_fm90:      { doc: '§7.1', armor: 'NOSUP', power: [300, 300], speed: [80, 80], cost: [250, 250], costNote: '1000 万/连 ÷ 4 车' },
  cn_ch4:       { doc: '§7.1', armor: 'NOSUP', power: 'NOSUP', speed: [235, 235], cost: [400, 400] },

  us_m1a2t:     { doc: '§2.1', armor: { front: [600, 700], side: [80, 150], rear: [40, 60] }, power: [1500, 1500], speed: [67, 67], cost: [1200, 1200] },
  us_m2a3:      { doc: '§2.1', armor: { front: [60, 80], side: [25, 40], rear: [25, 25] }, power: [600, 600], speed: [61, 61], cost: [400, 500] },
  us_m1126:     { doc: '§2.1', armor: 'NOSUP', power: [350, 450], speed: [100, 100], cost: [400, 500] },
  us_m109a7:    { doc: '§2.1', armor: 'NOSUP', power: [675, 675], speed: [61, 61], cost: [182, 182] },
  us_m142:      { doc: '§7.1', armor: 'NOSUP', power: [330, 330], speed: [85, 94], cost: [500, 500] },
  us_mshorad:   { doc: '§2.1', armor: 'NOSUP', power: [450, 450], speed: [100, 100], cost: [1000, 1500] },
  us_mq9b:      { doc: '§2.1', armor: 'NOSUP', power: 'NOSUP', speed: [389, 389], cost: [3000, 4000] },
  us_rq20:      { doc: '§2.1', armor: 'NOSUP', power: 'NOSUP', speed: [83, 83], cost: [20, 40] },

  ru_t90ms:     { doc: '§3.1', armor: { front: [850, 850], side: [80, 80], rear: [50, 50] }, power: [1130, 1130], speed: [60, 60], cost: [410, 450] },
  ru_bmp3m:     { doc: '§3.1', armor: { front: [50, 50], side: [25, 25], rear: [20, 20] }, power: [500, 500], speed: [70, 70], cost: [150, 200] },
  ru_btr82a:    { doc: '§3.1', armor: { front: [30, 30], side: [10, 10], rear: [8, 8] }, power: [300, 300], speed: [80, 100], cost: [50, 50] },
  ru_2s19m2:    { doc: '§3.1', armor: { front: [30, 30], side: 'NOSUP', rear: 'NOSUP' }, power: [840, 840], speed: [60, 60], cost: [400, 400] },
  ru_bm30:      { doc: '§3.1', armor: 'NOSUP', power: [525, 525], speed: [60, 60], cost: [400, 600] },
  ru_tor_m2e:   { doc: '§7.1', armor: 'NOSUP', power: [840, 840], speed: [65, 65], cost: [1500, 2500] },
  ru_pantsir_s1:{ doc: '§7.1', armor: 'NOSUP', power: [400, 400], speed: [90, 90], cost: [1200, 1500] },
  ru_orion_e:   { doc: '§7.1', armor: 'NOSUP', power: 'NOSUP', speed: [200, 200], cost: [500, 500] },

  // §6 指挥与后勤：实体单位，型号与机动参数已调研；造价是平衡参数（R-6.2 待标定），不比对
  cn_battalion_hq: { doc: '§6.1', armor: { front: [12, 12], side: [10, 10], rear: [10, 10] }, power: [320, 320], speed: [65, 65], cost: 'NOSUP' },
  cn_company_hq:   { doc: '§6.1', armor: { front: [8, 8], side: [8, 8], rear: [8, 8] }, power: [300, 300], speed: [120, 120], cost: 'NOSUP' },
  cn_supply_truck: { doc: '§6.2', armor: 'NOSUP', power: [280, 280], speed: [80, 86], cost: 'NOSUP' },
  us_battalion_hq: { doc: '§6.1', armor: { front: [22, 22], side: [16, 16], rear: [16, 16] }, power: [275, 275], speed: [66, 66], cost: 'NOSUP' },
  us_company_hq:   { doc: '§6.1', armor: { front: [30, 30], side: [14, 14], rear: [14, 14] }, power: [350, 350], speed: [100, 100], cost: 'NOSUP' },
  us_supply_truck: { doc: '§6.2', armor: 'NOSUP', power: [500, 505], speed: [100, 100], cost: 'NOSUP' },
  ru_battalion_hq: { doc: '§6.1', armor: { front: [10, 10], side: [10, 10], rear: [7, 7] }, power: [256, 256], speed: [80, 80], cost: 'NOSUP' },
  ru_company_hq:   { doc: '§6.1', armor: { front: [10, 10], side: [10, 10], rear: [7, 7] }, power: [260, 260], speed: [85, 90], cost: 'NOSUP' },
  ru_supply_truck: { doc: '§6.2', armor: 'NOSUP', power: [240, 240], speed: [85, 85], cost: 'NOSUP' },

  // §8 M3 新增资产：干扰组 / 探测组 / 操作组进 ORBAT；雷达站与战机是场外资产（available=0），造价只作参考
  cn_ew_jammer:          { doc: '§8.1', armor: 'NOSUP', power: 'NOSUP', speed: 'NOSUP', cost: [400, 400] },
  us_ew_jammer:          { doc: '§8.1', armor: 'NOSUP', power: 'NOSUP', speed: 'NOSUP', cost: [400, 400] },
  ru_ew_jammer:          { doc: '§8.1', armor: 'NOSUP', power: 'NOSUP', speed: 'NOSUP', cost: [400, 400] },
  cn_ew_detector:        { doc: '§8.2', armor: 'NOSUP', power: 'NOSUP', speed: 'NOSUP', cost: [350, 350] },
  us_ew_detector:        { doc: '§8.2', armor: 'NOSUP', power: 'NOSUP', speed: 'NOSUP', cost: [350, 350] },
  ru_ew_detector:        { doc: '§8.2', armor: 'NOSUP', power: 'NOSUP', speed: 'NOSUP', cost: [350, 350] },
  cn_uav_operator_ch4:   { doc: '§8.5', armor: 'NOSUP', power: 'NOSUP', speed: 'NOSUP', cost: [50, 50] },
  us_uav_operator_mq9b:  { doc: '§8.5', armor: 'NOSUP', power: 'NOSUP', speed: 'NOSUP', cost: [438, 438] },
  us_uav_operator_rq20:  { doc: '§8.5', armor: 'NOSUP', power: 'NOSUP', speed: 'NOSUP', cost: [4, 4] },
  ru_uav_operator_orion: { doc: '§8.5', armor: 'NOSUP', power: 'NOSUP', speed: 'NOSUP', cost: [63, 63] },
  cn_cb_radar:           { doc: '§8.3', armor: 'NOSUP', power: 'NOSUP', speed: 'NOSUP', cost: 'NOSUP' },
  us_cb_radar:           { doc: '§8.3', armor: 'NOSUP', power: 'NOSUP', speed: 'NOSUP', cost: [2980, 2980], costNote: '新加坡外贸版 6 套 1.79 亿 ÷ 6' },
  ru_cb_radar:           { doc: '§8.3', armor: 'NOSUP', power: 'NOSUP', speed: 'NOSUP', cost: [1500, 1500] },
  cn_fighter:            { doc: '§8.4', armor: 'NOSUP', power: 'NOSUP', speed: 'NOSUP', cost: [5150, 5150] },
  us_fighter:            { doc: '§8.4', armor: 'NOSUP', power: 'NOSUP', speed: 'NOSUP', cost: [9700, 9700] },
  ru_fighter:            { doc: '§8.4', armor: 'NOSUP', power: 'NOSUP', speed: 'NOSUP', cost: [4250, 4250] },
};

// ── 检查逻辑 ─────────────────────────────────────────────────────────────────
const hard = [];   // 明显矛盾 / 越界
const soft = [];   // 权威表无此项（不能声称出自 EQUIPMENT.md）
const info = [];   // 区间内取值取向，仅提示

function within(v, r) {
  if (r === 'NOSUP') return null;
  if (typeof v !== 'number') return false;
  return v >= r[0] && v <= r[1];
}
function label(r) {
  return r === 'NOSUP' ? '无数据' : r[0] === r[1] ? `${r[0]}` : `${r[0]}–${r[1]}`;
}

const cat = loadCatalog();
const catW = new Map(cat.weapons().map((w) => [w.id, w]));
const catP = new Map(cat.platforms().map((p) => [p.id, p]));

// 武器层
for (const [id, w] of catW) {
  const a = AUTH_W[id];
  if (!a) { soft.push(`[武器] ${id} 在 EQUIPMENT.md 中无对应行`); continue; }
  if (a.range !== 'NOSUP') {
    if (!within(w.range_m, a.range)) {
      hard.push(`[射程] ${id} ${w.model}：catalog ${w.range_m} 超出权威 ${label(a.range)}（${a.doc}）`);
    } else if (a.range[0] !== a.range[1] && w.range_m !== a.range[0] && w.range_m !== a.range[1]) {
      info.push(`${id} 射程 ${w.range_m} 取权威区间 ${label(a.range)} 的中值`);
    }
  } else {
    soft.push(`[射程] ${id} ${w.model}：catalog ${w.range_m} 在 ${a.doc} 无数据`);
  }  if (a.pen === 'NOSUP') {
    // null 是「明确未知」，不算声称有值
    if (w.pen_mm !== null) soft.push(`[穿深] ${id} ${w.model}：catalog ${w.pen_mm} 在 ${a.doc} 无数据`);
  } else if (a.pen && w.pen_mm !== null && !within(w.pen_mm, a.pen)) {
    hard.push(`[穿深] ${id} ${w.model}：catalog ${w.pen_mm} 超出权威 ${label(a.pen)}（${a.doc}）`);
  }
}
for (const id of Object.keys(AUTH_W)) if (!catW.has(id)) info.push(`权威表有 ${id}，catalog 未收录`);

// 平台层
for (const [id, p] of catP) {
  const a = AUTH_P[id];
  if (!a) {
    // 装备表里没有这一条。若 source 又声称出自 EQUIPMENT.md，就是假引用（硬错）；
    // 已声明为设计抽象值的（如营部/连部/补给车）不算错，只登记。
    if (/EQUIPMENT/i.test(p.source ?? '')) soft.push(`[平台] ${id} ${p.model}：source 声称出自 EQUIPMENT.md，但表中无此条目（假引用）`);
    else info.push(`${id} ${p.model}：非装备表条目，依据 ${p.source}`);
    continue;
  }

  if (a.armor === 'NOSUP') {
    const has = p.armor_mm && Object.values(p.armor_mm).some((v) => v !== null && v !== undefined);
    if (has) soft.push(`[防护] ${id}：catalog 给出 ${JSON.stringify(p.armor_mm)}，权威表仅定性描述（${a.doc}）`);
  } else {
    for (const face of ['front', 'side', 'rear']) {
      const av = a.armor[face];
      const cv = p.armor_mm?.[face];
      if (av === 'NOSUP') {
        if (cv) soft.push(`[防护.${face}] ${id}：catalog ${JSON.stringify(cv)}，权威表为「—」`);
      } else if (!cv) {
        hard.push(`[防护.${face}] ${id}：catalog 缺值，权威表为 ${label(av)}`);
      } else if (cv[0] < av[0] || cv[1] > av[1]) {
        hard.push(`[防护.${face}] ${id}：catalog [${cv}] 超出权威 [${av}]`);
      }
    }
  }

  for (const [field, catVal, authVal, unit] of [
    ['功率', p.mobility?.power_hp, a.power, 'hp'],
    ['速度', p.mobility?.speed_kmh, a.speed, 'km/h'],
  ]) {
    if (authVal === 'NOSUP') {
      if (catVal !== null && catVal !== undefined) soft.push(`[${field}] ${id}：catalog ${catVal}${unit}，权威表无数据`);
    } else if (!within(catVal, authVal)) {
      hard.push(`[${field}] ${id}：catalog ${catVal}${unit} 超出权威 ${label(authVal)}${unit}`);
    }
  }

  const costWan = Math.round(p.cost_usd / 10000);
  if (a.cost === 'NOSUP') {
    // 指挥/后勤类的造价是平衡参数（R-6.2 预算待标定），不拿采购价当权威
  } else if (!within(costWan, a.cost)) {
    hard.push(`[造价] ${id}：catalog ${costWan} 万 USD 超出权威 ${label(a.cost)} 万${a.costNote ? `（口径：${a.costNote}）` : ''}`);
  }
}

// 弹药 ↔ 武器 自洽。
// 判据只抓「有弹打不出去」的真问题：
//   · 坦克炮/机关炮同时具备 ap 与 he 能力（同管多弹种），故 DIRECT 覆盖 ap/he 两者；
//   · 烟幕来自烟幕发射器，不是武器层条目，一律视为可覆盖；
//   · atgm 必须真有 atgm/rpg 武器——导弹没法靠炮管打出去，这是硬约束。
const DIRECT = new Set(['tank_gun', 'autocannon', 'gun_he']);
const INDIRECT = new Set(['howitzer', 'mortar', 'rocket', 'agl']);
const SMALL = new Set(['rifle', 'lmg', 'gpmg', 'anti_materiel', 'hmg']);
const ANTI_TANK = new Set(['atgm', 'rpg', 'sam']);

for (const p of cat.platforms()) {
  const kinds = new Set((p.weapons ?? []).map((wid) => catW.get(wid)?.kind).filter(Boolean));
  const has = (set) => [...kinds].some((k) => set.has(k));
  for (const [ammo, n] of Object.entries(p.ammo_base ?? {})) {
    if (n <= 0) continue;
    const ok =
      ammo === 'smoke' ||
      (ammo === 'ap' && has(DIRECT)) ||
      (ammo === 'he' && (has(DIRECT) || has(INDIRECT))) ||
      (ammo === 'small_arms' && (has(SMALL) || p.class === 'hq')) ||
      (ammo === 'atgm' && has(ANTI_TANK));
    if (!ok) hard.push(`[弹药] ${p.id}：有 ${ammo}×${n} 但没有任何能发射它的武器（weapons=${JSON.stringify(p.weapons)}）`);
  }
}
for (const s of cat.squads()) {
  const kinds = new Set(s.weapons.map((e) => catW.get(e.weapon)?.kind).filter(Boolean));
  const hasAt = kinds.has('atgm') || kinds.has('rpg');
  const ammoAt = (s.ammo_base?.atgm ?? 0) > 0;
  if (hasAt && !ammoAt) hard.push(`[弹药] ${s.id}：编成含反装甲武器（${[...kinds].join('/')}）却无 atgm 弹药`);
  if (!hasAt && ammoAt) hard.push(`[弹药] ${s.id}：有 atgm 弹药但编成无反装甲武器`);
}

// ── 报告 ─────────────────────────────────────────────────────────────────────
const push = (t, lines) => { if (lines.length) { console.log(`\n${t}（${lines.length}）`); for (const l of lines) console.log('  · ' + l); } };
push('✗ 硬冲突：数值与权威表不符', hard);
push('△ 无权威出处：EQUIPMENT.md 查不到（不算错，但不能标注出自它）', soft);
push('ℹ 提示', info);

const total = hard.length;
console.log(`\n${total === 0 ? '✓ 硬冲突 0 处' : `✗ 硬冲突 ${total} 处`}；无出处 ${soft.length} 处；提示 ${info.length} 处`);
process.exit(total === 0 ? 0 : 1);
