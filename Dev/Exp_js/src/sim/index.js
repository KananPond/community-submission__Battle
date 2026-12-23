/**
 * 模拟核心统一出口。
 *
 * 分层（自下而上）：
 *   rng      — 确定性随机
 *   map      — 地形、LOS、寻路
 *   tuning   — 所有【待标定】数值
 *   combat   — 命中/穿甲/毁伤/压制算子
 *   engine   — 四相位回合循环
 *   view     — 单方 State（迷雾裁剪）
 *   scenario — 地图 + 编制 → 部队
 *   match    — 对局与计分
 */

export * from './rng.js';
export * from './map.js';
export * from './tuning.js';
export * from './combat.js';
export * from './engine.js';
export * from './view.js';
export * from './orbat.js';
export * from './scenario.js';
export * from './match.js';
