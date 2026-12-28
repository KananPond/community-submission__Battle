import test from 'node:test';
import assert from 'node:assert/strict';

import { createSubprocessBot } from '../src/bots/subprocess.js';

test('子进程 bot：进程立即 exit(0) 时大响应仍在 close 后排空送达', async () => {
  const script = [
    "process.stdin.resume();",
    "process.stdin.once('data', () => {",
    "  process.stdout.write(JSON.stringify({orders: [], pad: 'x'.repeat(400000)}) + '\\n', () => process.exit(0));",
    "});",
  ].join('\n');
  const bot = createSubprocessBot({ command: process.execPath, args: ['-e', script], timeoutMs: 3000 });
  try {
    const out = await bot.plan({ turn: 1 });
    assert.deepEqual(out.orders, []);
    assert.equal(out.pad.length, 400000);
  } finally {
    bot.close();
  }
});

test('子进程 bot：超时杀进程后后续回合直接空命令且不串帧', async () => {
  const script = "process.stdin.resume(); process.stdin.on('data', () => {});";
  const bot = createSubprocessBot({ command: process.execPath, args: ['-e', script], timeoutMs: 200 });
  try {
    assert.deepEqual(await bot.plan({ turn: 1 }), { orders: [] });
    assert.deepEqual(await bot.plan({ turn: 2 }), { orders: [] });
  } finally {
    bot.close();
  }
});
