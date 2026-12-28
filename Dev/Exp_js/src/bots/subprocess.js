/**
 * 子进程 bot 适配器：真正走 R-8.4 的 stdin/stdout 逐行 JSON。
 *
 * 一个 bot 进程从开局活到结束，每回合读一帧 State、回一帧 Orders。
 * 进程退出监听 close（stdio 排空后触发），避免 exit 提前关闭等待队列丢掉最后一段输出。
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
  const child = spawn(command, args, {
    stdio: ['pipe', 'pipe', 'inherit'],
    cwd,
    detached: process.platform !== 'win32',
  });
  const rl = createInterface({ input: child.stdout, crlfDelay: Infinity });

  /** @type {((line:string|null)=>void)[]} */
  const waiters = [];
  let closed = false;

  const killChild = () => {
    closed = true;
    try {
      if (process.platform !== 'win32' && child.pid) {
        process.kill(-child.pid, 'SIGKILL');
        return;
      }
    } catch {
      /* 回退到单进程 kill */
    }
    try {
      child.kill('SIGKILL');
    } catch {
      /* 已经退出 */
    }
  };

  rl.on('line', (line) => {
    const w = waiters.shift();
    if (w) w(line);
  });
  const onClose = () => {
    closed = true;
    for (const w of waiters.splice(0)) w(null);
  };
  child.on('close', onClose); // 等 stdout/stderr 都关闭后再唤醒剩余 waiter，避免丢末帧
  child.on('error', onClose);
  child.stdin.on('error', () => {
    /* EPIPE 由 write 回调处理，唤醒当前 waiter */
  });

  return {
    name,
    async plan(view) {
      if (closed) return { orders: [] };
      const line = encodeLine(view);
      const text = await new Promise((resolve) => {
        let settled = false;
        const finish = (val) => {
          if (settled) return;
          settled = true;
          clearTimeout(timer);
          const i = waiters.indexOf(waiter);
          if (i >= 0) waiters.splice(i, 1);
          resolve(val);
        };
        const waiter = (l) => finish(l);
        const timer = setTimeout(() => {
          // 超时即终止进程：协议无帧号，留着进程会让迟到回复永久错位。
          killChild();
          finish(null);
        }, timeoutMs);
        waiters.push(waiter);
        try {
          child.stdin.write(`${line}\n`, (err) => {
            if (err) {
              killChild();
              finish(null);
            }
          });
        } catch {
          killChild();
          finish(null);
        }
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
      } catch {
        /* 已经退出 */
      }
      killChild();
      rl.close();
    },
  };
}
