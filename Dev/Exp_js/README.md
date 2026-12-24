# Dev/Exp_js · 参考实现（协议 + 数据 + 模拟引擎）

火力战的 **JS 参考实现**，覆盖 PLAN.md 的 M1 / M2 与 M4（JS 层）：

- `src/protocol/`：State / Orders 结构、JSON 编解码、版本号、校验
- `src/data/`：平台 / 班组 / 武器三层装备目录，加载与校验
- `src/sim/`：**M2 模拟引擎**——四相位回合、C2 延迟、迷雾、命中/穿甲/压制/解体、间瞄与友伤；**M4 编制**——ORBAT 校验、混编乘数与场景装配
- `src/bots/` + `scripts/match.js`：对局运行器，参考 bot、中等 / 强两档基准 bot 与子进程 bot 走同一个 `plan(view)` 接口

不是玩具：`node scripts/match.js` 能完整打完 60 回合（3 阶段 × 20），20 张地图 × 3 组对阵全部零失败。

> 规则依据：[../Docs/RULES.md](../Docs/RULES.md) v0.12 · 协议条款 `R-9`、时序 `R-3`、战斗 `R-4`、编制 `R-6`

## 跑起来

```bash
cd Dev/Exp_js
node --test                    # 165 个测试（协议 + 数据 + 引擎不变量 + M4 编制/基准 bot）
node scripts/check.js          # 自检：目录 + 协议 + ORBAT 负例
node scripts/demo.js           # 端到端：一帧 State/Orders 往返
node scripts/match.js          # 打一局（默认 c01，12 回合）
node scripts/match.js --turns 60 --verbose   # 打满 3 阶段并逐条打印交火
node scripts/audit_catalog.mjs # 装备数值对账（catalog ↔ Docs/EQUIPMENT.md）
```

无依赖，Node ≥ 20 即可。

## 目录

```
src/protocol/
  version.js   协议版本、线长上限、网格规模、堆叠上限
  enums.js     side / phase / posture / cohesion / form / confidence / 弹种 / 命令类型 / 拒绝码 / 友伤源
  hex.js       平顶六角、奇数列北偏半格；邻接、距离、路径连续性
  errors.js    错误码与收集器（校验结果是数据，不抛异常）
  state.js     State 校验（含 form/strength/parent 自洽、三级可见性一致性）
  orders.js    Orders 校验（含路径起点、目标可见性、补给相邻、conceal 仅步兵）
  codec.js     逐行 JSON 编解码、行长限制、增量切分器
src/data/
  catalog.json 35 平台 / 9 班组 / 46 武器，逐条带置信度与出处
  catalog.js   加载 + 三层引用校验 + 索引
src/sim/
  tuning.js    全部【待标定】数值集中在此，逐条标 RULES 条款——调平衡只动这一个文件
  rng.js       种子随机（R-3.6：同种子必须逐字节复现）
  map.js       地形/掩体/移动代价、六角线 LOS、A* 寻路
  combat.js    命中 CRT → 穿甲 → 毁伤/减员/压制（只算不判，不改状态）
  engine.js    四相位驱动、C2 延迟、move-or-fire、机会射击、迷雾刷新、目标点、解体
  view.js      上帝视角 → 单方 State（按 R-1.4 裁迷雾）
  orbat.js     ORBAT 校验 / 编译 / 混编乘数（R-6）
  scenario.js  地图 + ORBAT → 初始单位（三国内置编成 / 自定义编成）
  match.js     跑完整一局、阶段计分（R-7.2）、逐帧快照
src/bots/
  simple.js    进程内参考 bot（推进 + 交战 + 补给 + 间瞄）
  benchmark.js M4 基准 bot ×2：中等（复用 simple）/ 强（基础战术改进）
  subprocess.js 子进程 bot 适配器（stdin/stdout 逐行 JSON，带超时）
src/fixtures.js          样例 State / Orders / ORBAT
examples/template-bot.js 模板 bot（stdin → stdout）
examples/simple-bot.js   参考 bot 的子进程版
scripts/check.js         自检（协议 / 订单 / ORBAT 负例）
scripts/demo.js          一帧往返回演
scripts/match.js         对局 CLI
scripts/audit_catalog.mjs 装备数值对账
test/                    165 个测试（协议 57 + 数据 11 + 六角 6 + 引擎 78 + M4 13）
```

## 协议要点（实现时最容易踩的几处）

| 约定 | 说明 |
|---|---|
| `pos` 一律 `[col, row]` | 全协议统一，不再有 `target_hex` 那种另一套写法 |
| 步兵三形态 | `form` + `strength` + `parent` 三者必须自洽：squad 5–6、team 2–3、straggler 1；非 squad 必须带 `parent` |
| 三级可见性 | `confidence` 与 `stale` 必须一致：`last_known` ⇔ `stale=true` |
| 命令 id | 可选；引擎缺省生成 `<unit>-<turn>-<index>` 并在 `pending` / `rejections` 回传 |
| 路径 | 必须从单位当前位置起步、逐格相邻；跳格直接 `NOT_ADJACENT` |
| 主行动互斥 | 一个单位每回合只能有一项主行动（move / fire / overwatch / guide / air_strike / conceal / supply / indirect_fire）；`posture` 与 `abort` 不占名额 |
| 单位级禁令 | `straggler` 不接受任何命令（R-2.3.7）；`rout` 不接受任何新命令（R-3.5.2） |
| 补给 | 只有带 `supply` 池的单位能下 `supply`；目标必须相邻；上限由 `supply_max_targets` 给出（营部 1、补给车 3） |
| 拒绝码 | `FF-BLOCKED` / `NO_LOS` / `OUT_OF_RANGE` / `INSUFFICIENT_AMMO` / `INVALID_PATH` / `STACK_FULL` / `C2_DELAYED` / `UNIT_DESTROYED` |

六角格几何与地图管线一致（`tools/atlas_build.py` 的 `hex_m`）：平顶、奇数列向北偏半格。这点搞错的话，路径校验会把所有合法的斜向移动判成跳跃。

## 数据层

三层模型照 [../Docs/EQUIPMENT.md](../Docs/EQUIPMENT.md)：**平台 / 班组 / 武器**。

- 每件装备必带 `confidence`（high / medium / low）与 `source`。**没有出处的不许进目录**，校验器会直接拒。
- 造价 `cost_usd`、可用量 `available` 一并给出，供 M4 的 orbat 预算裁决用。
- 班组校验一条硬规则：**武器件数合计 = strength**（6 人班配 6 件主武器）。这条能挡住"3 人班配 6 支枪"这类抄错。
- 弹种基数 `ammo_base` 是**逐型号的真实载弹量**（Pantsir-S1 12 发、Tor-M2E 8 发、BTR-82A 为 30mm 炮弹），出处见条目上的 `source`。`class` 只做归类，**不参与数值**——同一个 `class` 下不同型号的数值本来就不同。
- `R-4.6` 那张按大类的参考基数表是**缺省兜底值**（某型号没填时才取用），不是权威值，也不构成"同类必须一致"的约束。装备数值的权威是 [Docs/EQUIPMENT.md](../../Docs/EQUIPMENT.md)。
- 轻装甲车辆的 `armor_mm` 给 `null`，防护结论写在 `special`（如 `resists_14.5mm`）——**不把"抗弹口径"伪装成 RHA 厚度**。

覆盖：三国 × 主战坦克 / 步战 / 装输 / 自行炮 / 火箭炮 / 防空 / 无人机 / 营部 / 连部 / 补给车，外加班组三种编成。
**不是全表**——`Docs/EQUIPMENT.md` 里的其余型号按同一 schema 补即可，补完跑 `node scripts/check.js` 就知道有没有抄错。

## 模拟引擎（M2）

**一回合四个相位，顺序是硬约束**（R-3.0）：

1. **直射**——按回合初位置结算，先算完再统一应用（"先死的人不少打一枪"）
2. **移动 + 机会射击**——move-or-fire：开过火的单位本回合不能再动；待机射击每回合最多一次
3. **压制与混战**——同格混战、溃散判定、凝聚力恢复
4. **间瞄落点**——T 下达、T+1 落点，炮兵的"火力准备"因此必须提前规划

几条**只在实现里才看得见**的语义：

- `last_known` 只能对着**过期坐标**做压制射击，不能读真实位置（R-1.4.5）
- C2 延迟只作用于需要指挥的命令，间瞄不吃延迟（R-3.5.4）；替换未生效命令会重置延迟（R-3.5.3）
- 目标点判定是「**本格 + 6 邻格**」——装甲进不了建筑群（`MOVE_COST.U.vehicle = Infinity`），停在邻格同样算占领
- 所有随机走 `rng.js`，同种子逐字节复现；`snapshot()` 就是给复现比对用的

## 编制与基准 bot（M4 · JS 层）

**ORBAT 只定义编成，不含初始部署**（R-6.1）：

```json
{
  "version": 1,
  "side": "blue",
  "country": "CN",
  "units": [
    { "id": "hq", "kind": "cn_battalion_hq" },
    { "id": "c1hq", "kind": "cn_company_hq" },
    { "id": "c1-a", "kind": "cn_rifle_squad" }
  ],
  "companies": [
    {
      "id": "c1",
      "hq": "c1hq",
      "units": ["c1-a"],
      "platoons": [{ "id": "p1", "units": ["c1-a"] }]
    }
  ],
  "uav_stock": { "cn_ch4": 1 }
}
```

（以上只示意字段结构；完整合法样例见 `src/fixtures.js` 的 `sampleOrbat()` 与 `scenario.js` 的 `rosterOrbat()`。）

- `validateOrbat(doc)` 结果始终是数据 `{ ok, errors, summary }`；`compileOrbat(doc)` 非法时抛带 `err.errors` 明细的异常（`createScenario` 装配前统一调用，非法编制直接拒）。
- 校验项：版本；`deployment` / 单位 `pos` / `hex` / `deploy` 一律禁止；单位 id / kind 引用与重复；预算（USD）；100 单位硬上限；五类数量与造价上限；单型号 `available`；营部恰 1 个、每连 1 个 `company_hq`、至少 1 辆补给车、至少 1 个侦察单位、最低步兵比例、探测组 ≤ 干扰组；连 / 排编组引用、重复与跨连；`uav_stock` 仅允许 drone 平台（计预算 / 单型号上限 / 来源国，不计 100 单位上限，造价归 `recon` 类）。
- 数值集中在 `src/sim/tuning.js` 的 `ORBAT`（`maxUnits:100` 为规则硬上限；`budgetUsd:1.2e8`、`minInfantryRatio:0.25` 与五类 `classCaps` 标 TBD）与 `MIXED`（`m=0.08, β=2, K_floor=0.6`，规则值）。
- 混编（R-6.3）：`M = (F−1)(1+βR)`、`K = max(K_floor, 1−m·M)`；`F` 为来源国数（含 `uav_stock` 平台），`R` 为 `support + hq` 类单位占比。场景层把每方 `mixed` 传入引擎并写入所有单位 `k`：命中率 ×K，`K < 0.8` 时 C2 延迟 +1；不碰装甲 / 穿深。纯单一来源 `F=1 → M=0 → K=1`。
- `createScenario({ blueOrbat, redOrbat, map, mapId, ... })`：缺省用三国内置同档编成（`ROSTERS` / `rosterOrbat()`，全部走同一套 ORBAT 校验）；可传自定义编制；`map` 参数优先于 `mapId`。
- 基准 bot：`createBenchmarkBot({ side, level: 'medium' | 'strong' })`。中等档直接复用 `simple.js`；强档补：集中夺控 `core`（判定区分散落点、远距切 `march` / 近敌切 `combat`）、连部 6 格 standoff、建筑群隐蔽与按最近威胁方向的待机射界、炮兵 / 空袭情报过滤（过期 / 失效 L2 / 友伤 / 射程）与价值排序、补给按缺弹严重度排序、无人机前出敌半场并绕开已识别防空。
- 验收用例：`test/orbat.test.js`（8 项，合法入场 + 非法拒绝 + 混编公式 / 低 K 延迟）与 `test/benchmark.test.js`（5 项，强档行为 + 同国对称图强档换边两局均胜中等档）。同国对称图 30 局扩展验证（40×40 开阔 / 61×61 开阔 / 61×61 中心建筑群，双向各 5 种子）强档 30/30 胜。

## 有意不做的

- **不裁决规则之外的东西**：`conceal` 只对步兵、`supply` 必须相邻这类**结构上能判的**才校验；"这个目标有没有 LOS"留给引擎，因为协议里没有全量地形。
- **本目录只承担 JS 参考层**：Go 的 `internal/orbat` 与 Go 基准 bot（medium/strong）已经补齐到 `Dev/Src_go`；M7 的数值标定仍未开始。
- **不追求 bot 棋力**：`simple.js` 只是证明协议够用的样例，`benchmark.js` 的中 / 强两档用于 M4 区分度验收——真正的 bot 由比赛选手写。

## 与 Go 版的关系

这份代码是**字段冻结前的参考实现**：先用 JS 把字段和边界情况跑通（改一行就见效），定稿后再把结构体搬进 `Dev/Src_go/internal/protocol`。

移植时只需要照抄三样东西：`State` / `Orders` 的字段表、枚举值、错误码。校验逻辑可以重写，但**校验规则本身**（比如"路径必须从当前位置起步"）是契约，不能各写一套。M4 的 ORBAT 校验规则、混编公式与基准 bot 行为同理：Go 侧已实现并通过 `testdata/parity_cases.json` 的 65 组校验结果对拍；Go 强档沿用本目录 `benchmark.js` 的策略（寻路同样按移动力代价场，但其 `medium` 底层是 Go 现有 `SimpleBot`，所以跨语言同种子局不承诺逐字节相同）。

## 后续

- 回放可视化（M5）：已在 Go 交付层实现（`internal/replay` + 自包含单文件 HTML/SVG viewer，支持全知/蓝/红迷雾视角与 Orders 重算复核；不含视频导出）。本 JS 目录不重复实现一套 viewer。
- 战术调试面板：在现有 viewer 基础上按需补更细的可见性/探测半径图层，方便标定【待标定】数值
