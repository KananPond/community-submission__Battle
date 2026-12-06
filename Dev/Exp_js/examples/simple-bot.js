#!/usr/bin/env node
/**
 * 子进程 bot：把 `src/bots/simple.js` 的判断接到 stdin/stdout 上。
 *
 * 这是「一个 bot 到底长什么样」的最小完整例子——和将来选手要交的 Go 程序结构相同：
 *   逐行读 State → 想 → 逐行写 Orders。区别只在语言。
 *
 *   node scripts/match.js --bot-blue ./examples/simple-bot.js --bot-red ./examples/simple-bot.js
 */

import { createInterface } from 'node:readline';

import { createSimpleBot } from '../src/bots/simple.js';

const rl = createInterface({ input: process.stdin, crlfDelay: Infinity });

/** @type {{plan:(v:object)=>{orders:object[]}}|null} */
let bot = null;

rl.on('line', (line) => {
  const text = line.trim();
  if (!text) return;

  let state;
  try {
    state = JSON.parse(text);
  } catch {
    process.stderr.write('收到无法解析的 JSON，忽略\n');
    return;
  }

  if (!bot) bot = createSimpleBot({ side: state.side, name: `simple-${state.side}` });
  const { orders } = bot.plan(state);
  process.stdout.write(`${JSON.stringify({ version: 1, orders })}\n`);
});
