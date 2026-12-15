import test from 'node:test';
import assert from 'node:assert/strict';

import {
  neighbors,
  isAdjacent,
  distance,
  isContiguousPath,
  inBounds,
  key,
} from '../src/protocol/hex.js';
import { GRID } from '../src/protocol/version.js';

test('六邻格：偶数列与奇数列的偏移不同', () => {
  // 偶数列：邻格在同列 r±1，以及 c±1 的 r 与 r-1
  const even = neighbors([2, 5]).map(key).sort();
  assert.deepEqual(even, ['1,4', '1,5', '2,4', '2,6', '3,4', '3,5'].sort());

  // 奇数列：邻格在 c±1 的 r 与 r+1
  const odd = neighbors([3, 5]).map(key).sort();
  assert.deepEqual(odd, ['2,5', '2,6', '3,4', '3,6', '4,5', '4,6'].sort());
});

test('邻接是对称的', () => {
  for (let c = 0; c < 8; c += 1) {
    for (let r = 0; r < 8; r += 1) {
      for (const n of neighbors([c, r])) {
        assert.ok(isAdjacent(n, [c, r]), `[${c},${r}] → ${key(n)} 应当对称`);
      }
    }
  }
});

test('相邻格距离恒为 1，自身为 0', () => {
  assert.equal(distance([5, 5], [5, 5]), 0);
  for (let c = 0; c < 10; c += 1) {
    for (let r = 0; r < 10; r += 1) {
      for (const n of neighbors([c, r])) {
        assert.equal(distance([c, r], n), 1, `[${c},${r}] → ${key(n)}`);
      }
    }
  }
});

test('距离满足三角不等式的直观用例', () => {
  assert.equal(distance([0, 0], [0, 3]), 3);
  assert.equal(distance([0, 0], [3, 0]), 3);
});

test('路径连续性', () => {
  assert.equal(isContiguousPath([[12, 8], [12, 9], [12, 10]]).ok, true);
  const bad = isContiguousPath([[12, 8], [15, 8]]);
  assert.equal(bad.ok, false);
  assert.equal(bad.index, 1);
});

test('边界判定', () => {
  assert.equal(inBounds([0, 0]), true);
  assert.equal(inBounds([GRID.cols - 1, GRID.rows - 1]), true);
  assert.equal(inBounds([GRID.cols, 0]), false);
  assert.equal(inBounds([0, GRID.rows]), false);
  assert.equal(inBounds([0, -1]), false);
  assert.equal(inBounds([1.5, 2]), false);
});
