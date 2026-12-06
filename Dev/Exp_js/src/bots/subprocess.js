/**
 * 子进程 bot 适配器：真正走 R-8.4 的 stdin/stdout 逐行 JSON。
 *
 * 与 demo.js 的区别是**长连接**——一个 bot 进程从开局活到结束，每回合读一帧 State、
 * 回一帧 Orders。这也是将来 Go 引擎接同一个 bot 的方式。
 */

import { spawn } from 'node:child_process';
import { createInterface } from 'node:readline';

import { encodeLine } from '../protocol/codec.js';

/**
 * @param {object} p
 * @param {string} p.command 可执行文件，如 process.execPath
 * @param {string[]} p.args
 * @param {string} [p.name]
 * @param {number} [p.timeoutMs]
 * @param {string} [p.cwd]
 */
export function createSubprocessBot({ command, args = [], name = 'subprocess', timeoutMs = 8000, cwd }) {
  const child = spawn(command, args, { stdio: ['pipe', 'pipe', 'inherit'], cwd });
  const rl = createInterface({ input: child.stdout, crlfDelay: Infinity });

  /** @type {((line:string)=>void)[]} */
  const waiters = [];
  let closed = false;

  rl.on('line', (line) => {
    const w = waiters.shift();
    if (w) w(line);
  });
  const onClose = () => {
    closed = true;
    for (const w of waiters.splice(0)) w(null);
  };
  child.on('exit', onClose);
  child.on('error', onClose);
  child.stdin.on('error', () => {
    /* 进程刚死，EPIPE：下一帧 closed 兜底 */
  });

  return {
    name,
    async plan(view) {
      if (closed) return { orders: [] };
      const line = encodeLine(view);
      try {
        child.stdin.write(`${line}\n`);
      } catch {
        return { orders: [] }; // 进程刚死，EPIPE
      }

      const text = await new Promise((resolve) => {
        const waiter = (l) => {
          clearTimeout(timer);
          resolve(l);
        };
        const timer = setTimeout(() => {
          const i = waiters.indexOf(waiter);
          if (i >= 0) waiters.splice(i, 1);
          // 超时即终止进程。协议无帧号，迟到回复可能乱序到达，
          // 留着进程无法把它和后续帧的回复区分开，会永久错位一帧；
          // 终止后 closed 兜底，本局后续回合按空命令处理。
          closed = true;
          try {
            child.kill();
          } catch {
            /* 已经退了 */
          }
          resolve(null);
        }, timeoutMs);
        waiters.push(waiter);
      });

      if (text === null) return { orders: [] };
      try {
        return JSON.parse(text);
      } catch {
        return { orders: [] };
      }
    },
    close() {
      try {
        child.stdin.end();
        child.kill();
      } catch {
        /* 已经退了 */
      }
    },
  };
}
