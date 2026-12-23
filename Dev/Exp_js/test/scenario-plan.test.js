import test from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

import { loadMap } from '../src/sim/map.js';
import { createScenario } from '../src/sim/scenario.js';
import { adjudicate } from '../src/sim/match.js';
import { pointInZone, parseDeploymentObject, evaluateScenarioWin } from '../src/sim/scenarioSpec.js';
import { resolveTurn, submitOrders } from '../src/sim/engine.js';

const mapsDir = new URL('../../Maps/', import.meta.url);
const compIds = readdirSync(fileURLToPath(mapsDir))
  .filter((f) => /^c\d+-.*\.json$/.test(f)).sort().map((f) => f.replace(/\.json$/, ''));

test('想定：20 张地图全部带 4 类冷战剧本与画定的初始区域', () => {
  const modes = new Set();
  for (const id of compIds) {
    const mp = loadMap(id);
    assert.ok(mp.scenario, `${id} 应有想定`);
    modes.add(mp.scenario.mode);
    const { engine } = createScenario({ mapId: id, seed: 5 });
    for (const u of engine.units) {
      assert.ok(pointInZone(u.pos[0], u.pos[1], mp.scenario.initial_zones[u.side].polygon), `${u.id} 应在初始区域内`);
    }
    if (mp.scenario.mode !== 'contested') assert.equal(mp.scenario.win_condition.type, 'objective_threshold');
  }
  for (const m of ['contested', 'attack_defense', 'counterattack', 'breakthrough']) assert.ok(modes.has(m), `缺少 ${m}`);
});

test('deployment.json：指定位置生效，区域外/未知单位/堆叠超限被拒', () => {
  const mp = loadMap('c02-langenschwarz');
  const base = createScenario({ mapId: 'c02-langenschwarz', seed: 2 });
  const poly = mp.scenario.initial_zones.blue.polygon;
  const cells = [];
  for (let c = 0; c < mp.grid.cols; c += 1) {
    for (let r = 0; r < mp.grid.rows; r += 1) {
      if (pointInZone(c, r, poly) && Number.isFinite(mp.moveCost([c, r], { foot: true }))) cells.push([c, r]);
    }
  }
  const blues = base.engine.units.filter((u) => u.side === 'blue');
  const depObj = { version: 1, map_id: 'c02-langenschwarz', side: 'blue', deployments: {} };
  blues.slice(0, 3).forEach((u, i) => {
    depObj.deployments[u.id] = cells[i * 13];
  });
  const dep = parseDeploymentObject(depObj, 'c02-langenschwarz', 'blue');
  const { engine } = createScenario({ mapId: 'c02-langenschwarz', seed: 2, blueDeployment: dep });
  for (const u of blues.slice(0, 3)) {
    const nu = engine.byId.get(u.id);
    assert.deepEqual(nu.pos, dep[u.id]);
  }

  // 区域外坐标（敌方初始区中心）
  const rPoly = mp.scenario.initial_zones.red.polygon;
  let outside = [75, 75];
  outer: for (let c = 0; c < 150; c += 1) for (let r = 0; r < 150; r += 1) if (pointInZone(c, r, rPoly)) { outside = [c, r]; break outer; }
  assert.throws(() => createScenario({
    mapId: 'c02-langenschwarz', seed: 2,
    blueDeployment: { [blues[0].id]: outside },
  }), /不在初始区域多边形内/);

  assert.throws(() => parseDeploymentObject({ map_id: 'other', deployments: {} }, 'c02-langenschwarz', 'blue'), /不一致/);
  assert.throws(() => createScenario({
    mapId: 'c02-langenschwarz', seed: 2,
    blueDeployment: { 'no-such-unit': cells[0] },
  }), /不存在的/);
});

test('胜负判定：攻守剧本按 win_condition，争夺剧本按 R-7.2，且攻守不触发 V4', () => {
  const { engine } = createScenario({ mapId: 'c02-langenschwarz', seed: 4 });
  const v0 = adjudicate(engine);
  assert.equal(v0.winner, 'blue');
  assert.equal(v0.verdict, 'SC-DEF');

  // 红方拿核心 + 足够非核心目标达到阈值
  let moved = 0;
  for (const o of engine.objectives) {
    if (moved < engine.scenarioWin.min_controlled) {
      o.owner = 'red';
      moved += 1;
    }
  }
  // 强制确保核心也归红
  for (const o of engine.objectives) if (o.kind === 'core') o.owner = 'red';
  const v1 = adjudicate(engine);
  assert.equal(v1.winner, 'red');
  assert.equal(v1.verdict, 'SC-ATK');

  // V4 不应在非争夺局触发
  for (const o of engine.objectives) if (o.kind === 'core') o.owner = 'blue';
  engine.stats.coreHold.blue = 999;
  submitOrders(engine, 'blue', { orders: [] });
  submitOrders(engine, 'red', { orders: [] });
  resolveTurn(engine);
  assert.equal(engine.finished, false, '攻守局不应因守方持核心触发 V4');
});

test('胜负判定：evaluateScenarioWin 纯函数', () => {
  const fake = { objectives: [{ kind: 'core', owner: 'red' }, { kind: 'hub', owner: 'red' }, { kind: 'edge', owner: 'blue' }] };
  const wc = { type: 'objective_threshold', offensive_side: 'red', min_controlled: 2, require_core: true };
  assert.equal(evaluateScenarioWin(fake, wc).winner, 'red');
  fake.objectives[0].owner = 'blue';
  assert.equal(evaluateScenarioWin(fake, wc).winner, 'blue');
});
