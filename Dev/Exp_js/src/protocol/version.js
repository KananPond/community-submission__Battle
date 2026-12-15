/**
 * 协议版本与线格式常量。
 * 对应 RULES.md R-9、R-8.4。
 */

/** 协议版本号。字段语义变化时递增，M1 冻结后不得随意改（R-9）。v2：地形按行字符串、intel 与电战 / 空中状态入协议。 */
export const PROTOCOL_VERSION = 2;

/** 单行 JSON 字节上限。R-8.4 标【待标定】，这里给一个够用的默认值。 */
export const MAX_LINE_BYTES = 1024 * 1024;

/** 地图网格规模（R-1.1：六角 100m，150×150；R-9.1 的 terrain.grid 即 [150, 150]）。 */
export const GRID = Object.freeze({ cols: 150, rows: 150, hexM: 100 });

/** 每格每方堆叠上限（R-2.8）。 */
export const STACK_LIMIT = 3;

/** 步兵班满编人数（R-2.3.1）。 */
export const SQUAD_FULL_STRENGTH = 6;

/** 补给车一次最多补几个单位（R-4.7.1：营部 1 个、补给车 3 个）。 */
export const MAX_SUPPLY_TARGETS = 3;
