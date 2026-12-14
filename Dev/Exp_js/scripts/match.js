#!/usr/bin/env node
/**
 * 跑一整局。
 *
 *   node scripts/match.js                              # c01，CN vs RU，打满 60 回合
 *   node scripts/match.js --turns 36                   # 只打 36 回合
 *   node scripts/match.js --map c05 --blue US --red CN
 *   node scripts/match.js --seed 7 --verbose           # 逐条打印交火事件
 *   node scripts/match.js --bot-blue ./examples/template-bot.js   # 换成子进程 bot
 *
 * 进程内 bot 与子进程 bot 走的是同一个 `plan(view)` 接口，区别只在传输层。
 */

import { resolve } from 'node:path';

import { createScenario } from '../src/sim/scenario.js';
import { runMatch, formatTurn } from '../src/sim/match.js';
import { createSimpleBot } from '../src/bots/simple.js';
import { createSubprocessBot } from '../src/bots/subprocess.js';

const argv = parseArgs(process.argv.slice(2));
if (argv.help) {
  console.log(`用法: node scripts/match.js [选项]

  --map <id>        地图 id（默认 c01-burghaun）
  --blue <CN|US|RU> 蓝方来源国（默认 CN）
  --red  <CN|US|RU> 红方来源国（默认 RU）
  --turns <n>       最多打几回合（默认 60，3 阶段 × 20）
  --seed <n>        随机种子（默认 20261204）
  --bot-blue <js>   蓝方 bot 脚本路径（子进程）；省略则用内置 simple
  --bot-red  <js>   红方 bot 脚本路径
  --verbose         逐条打印交火/毁伤事件
  --json            只输出结果 JSON
  --help            本帮助`);
  process.exit(0);
}

const seed = Number(argv.seed ?? 20261204);
const { engine, config } = createScenario({
  mapId: argv.map ?? 'c01-burghaun',
  blueCountry: (argv.blue ?? 'CN').toUpperCase(),
  redCountry: (argv.red ?? 'RU').toUpperCase(),
  seed,
});

const blue = argv['bot-blue']
  ? createSubprocessBot({ command: process.execPath, args: [resolve(argv['bot-blue'])], name: 'blue-bot' })
  : createSimpleBot({ side: 'blue' });
const red = argv['bot-red']
  ? createSubprocessBot({ command: process.execPath, args: [resolve(argv['bot-red'])], name: 'red-bot' })
  : createSimpleBot({ side: 'red' });

if (!argv.json) {
  console.log(`地图 ${config.mapId}（${engine.map.name}） · ${config.blueCountry} vs ${config.redCountry} · 种子 ${seed}`);
  console.log(`编成 蓝 ${engine.units.filter((u) => u.side === 'blue').length} / 红 ${engine.units.filter((u) => u.side === 'red').length} 个单位`);
  console.log('');
}

const t0 = Date.now();
const result = await runMatch({
  engine,
  blue,
  red,
  maxTurns: Number(argv.turns ?? 60),
  onTurn: argv.json ? undefined : (line) => console.log(formatTurn(line)),
  onEvent: argv.verbose
    ? (e) => {
        if (['shot', 'kill', 'rout', 'split', 'impact', 'objective'].includes(e.type)) console.log(`      ${fmtEvent(e)}`);
      }
    : undefined,
});
const elapsed = Date.now() - t0;

blue.close?.();
red.close?.();

if (argv.json) {
  console.log(JSON.stringify({ result, config }, null, 2));
} else {
  console.log('');
  for (const s of result.stages) {
    console.log(`阶段 ${s.stage}（至第 ${s.turns} 回合）  目标点 蓝${s.objectives.blue}/红${s.objectives.red}/中${s.objectives.neutral}  ·  当期分 蓝 ${s.total.blue} : 红 ${s.total.red}`);
  }
  console.log('');
  for (const side of ['blue', 'red']) {
    const sc = result.score?.[side];
    if (!sc) continue;
    console.log(`${side === 'blue' ? '蓝' : '红'}  控点 ${sc.objectiveScore} · 体系 ${sc.systemScore} · 保存 ${sc.preserveScore} · 情报 ${sc.intelScore} · 减分 ${sc.penaltyScore}  =  ${sc.total}`);
  }
  console.log(`累计  蓝 ${result.totals.blue}  :  红 ${result.totals.red}`);
  console.log(`剩余战力  蓝 ${result.remaining.blue}  :  红 ${result.remaining.red}`);
  console.log(`回合 ${result.turns} · 用时 ${elapsed}ms · 判定 ${result.verdict} · 胜者 ${result.winner}（${result.grade?.label ?? '-'}）${result.finished ? ' · 提前结束' : ''}`);
}

function fmtEvent(e) {
  switch (e.type) {
    case 'shot':
      return `${e.shooter} → ${e.target} ${e.ammo} ${e.range}格 ${e.hit ? '命中' : '未中'}${e.pen ? ` 穿透(${e.face})` : ''} [p=${e.p}]`;
    case 'kill':
      return `击毁 ${e.unit}（${e.by}，当量 ${e.eq}）`;
    case 'rout':
      return `溃散 ${e.unit}`;
    case 'split':
      return `解体 ${e.unit} → ${e.into.join(' / ')}`;
    case 'impact':
      return `间瞄落点 [${e.impact}]（${e.unit}，${e.rounds} 发）`;
    case 'objective':
      return `目标点 ${e.id} ${e.from} → ${e.to}`;
    default:
      return e.type;
  }
}

function parseArgs(list) {
  const out = {};
  for (let i = 0; i < list.length; i += 1) {
    const a = list[i];
    if (!a.startsWith('--')) continue;
    const name = a.slice(2);
    const next = list[i + 1];
    if (next === undefined || next.startsWith('--')) out[name] = true;
    else {
      out[name] = next;
      i += 1;
    }
  }
  return out;
}
