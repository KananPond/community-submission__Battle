/**
 * 确定性随机数（R-3.6：固定步长 + 种子随机，同种子 + 同输入 → 逐字节一致）。
 *
 * 用 mulberry32：32 位状态、单文件可移植、跨平台结果一致。
 * **不要**用 Math.random()——它不受种子控制，直接把复核机制打穿。
 */

/**
 * @param {number} seed 非负整数
 * @returns {{next:()=>number, int:(n:number)=>number, chance:(p:number)=>boolean, pick:<T>(a:T[])=>T, state:()=>number}}
 */
export function makeRng(seed) {
  let s = (seed >>> 0) || 1;

  const next = () => {
    s = (s + 0x6d2b79f5) >>> 0;
    let t = s;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };

  return {
    next,
    /** 均匀整数 [0, n) */
    int: (n) => Math.floor(next() * n),
    /** 概率判定。p<=0 恒假、p>=1 恒真——不消耗随机数，保证边界情况不扰动序列 */
    chance: (p) => {
      if (p <= 0) return false;
      if (p >= 1) return true;
      return next() < p;
    },
    /** 均匀取一个元素 */
    pick: (a) => a[Math.floor(next() * a.length)],
    /** 当前内部状态，调试与复现用 */
    state: () => s,
  };
}

/**
 * 把字符串折成 32 位种子，方便用地图 id + 对局号当种子。
 * @param {string} text
 */
export function seedFrom(text) {
  let h = 2166136261 >>> 0;
  for (let i = 0; i < text.length; i += 1) {
    h ^= text.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return h >>> 0;
}
