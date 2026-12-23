# 初始实施计划（PLAN）

> 目标：从工程骨架推进到「可跑一局 → 可办一届比赛」。按里程碑推进，每步可独立验收。
> 设计与数值见 [Docs/DESIGN.md](Docs/DESIGN.md)、规则见 [Docs/RULES.md](Docs/RULES.md)、装备见 [Docs/EQUIPMENT.md](Docs/EQUIPMENT.md)、出处见 [Docs/SOURCES.md](Docs/SOURCES.md)。
> **下文所有代码路径（`internal/`、`cmd/`、`workspace/`）均相对 [Src_go/](Src_go/)。**

## 当前进度

| 里程碑 | 状态 | 说明 |
|---|---|---|
| M0 工程骨架 | ✅ 完成 | |
| M1 接口与数据地基 | ✅ 完成 | Go 与 JS 各一份，字段一致；`catalog.json` 逐字节对拍 |
| M2 模拟核心 | ✅ 完成 | 四相位、C2、迷雾、战斗、解体、间瞄、友伤全部落地；60 局零失败 |
| M3 裁判与 bot 运行 | 🚧 进行中 | 规则草案机制（v0.11，含 v0.12 对空修正）已在 JS 与 Go 两侧落地；子进程 bot 已能跑（`internal/bots`），`internal/judge` 的判罚与复核未接 |
| M4 编制与平衡 | 🚧 进行中 | JS 层已完成（ORBAT 校验 / 混编 / 基准 bot×2）；Go 层 `internal/orbat` 未动 |
| M5–M8 | ⬜ 未开始 | 回放 / 天梯 / 赛事 / 选手包 |

**两条实现的定位**：`Exp_js/` 是**可执行的规则说明书**——改一行就见效，用来试错和标定；
`Src_go/` 是**交付物**——按前者的验证结果重写，两者同种子下统计对齐（射击 91 vs 92、击毁 13 vs 13、胜负 29:31 vs 29:31）。
新增机制先在 JS 里跑通，再搬 Go。

## M0 工程骨架（已完成）

- Go module、`cmd/arena`、`internal/*` 七包、`workspace/`、`Dev/`。
- 验收：`go build ./...` 通过。

## M1 接口与数据地基（已完成）

- `internal/protocol`：`State` / `Orders` 结构 + JSON 编解码 + 版本号。
- `internal/data`：平台/班组/武器三层数据结构；**中美俄外贸型号总表**（见 [../Docs/EQUIPMENT.md](../Docs/EQUIPMENT.md)）；字段含分级、置信度、出处。
- 验收：能序列化一帧 `State` 与 `Orders`；数据表可加载、可校验。

## M2 模拟核心（已完成）

- `internal/sim`：六角地图与地形、LOS、侦察/点亮、单位/武器、直射+穿甲(朝向)、压制、士气/凝聚力、步兵班解体、机会射击、间瞄、空袭、防空、C2 延迟、**友伤**（七类触发源，见 [../Docs/FRIENDLY_FIRE.md](../Docs/FRIENDLY_FIRE.md)）。
- 固定步长 + 种子随机，保证确定性。
- 验收：同种子同输入 → 结果一致；一局能从开始跑到结束。
- **已验收**：`go test ./...` 39 项通过；20 张图 × 3 组对阵 = 60 局零失败；同种子快照逐字节一致。

## M3 裁判与 bot 运行

- `internal/judge`：启动 bot 进程、stdin/stdout JSON、限时、超时/崩溃判罚、确定性复核。
- `workspace/bot`：可用的模板 bot。
- `cmd/arena check`：编译 + 跑一局。
- 验收：模板 bot 与基准 bot 能对打一局并出结果。
- **已完成的部分**：`internal/bots` 的进程内参考 bot 与子进程适配器（含超时与帧对齐）、`workspace/bot` 模板 bot、`arena check`。
  `internal/judge` 仍是桩——判罚规则、用时统计、确定性复核的记录与仲裁还没写。
- **规则草案机制（v0.11 + v0.12）已落地**：协议 v2、L1/L2 目标指示与禁盲打、反炮兵捕获、电战、无人机、战机池与制空检定、
  拔雷达、对空、V1–V5 / C1–C3 / 终局计分，JS 与 Go 两侧一致（JS 165 项测试 + `scripts/check.js`、Go 62 项 `go test ./...` 全通过）；
  地图同步换成 150×150 / 15km 的 20 张图。v0.12 修对空裁决的目标选择（敌方优先）与名额（友军裁决不占名额）。
  决议与落地状态见 [Docs/DRAFT-CONFLICTS.md](Docs/DRAFT-CONFLICTS.md)。

## M4 编制与平衡

- `internal/orbat`：`orbat.json` 解析/校验（预算、单类/单型号上限、强制要素、连排编组）。
- 混编惩罚：全局战备乘数 `M=(F−1)(1+βR)`、`K=max(K_floor,1−m·M)`。
- 基准 bot ×2（中等 / 强）。
- 验收：非法编制被拒；合法编制可入场；两档基准有区分度。
- **已完成（仅 JS 层 `Dev/Exp_js`）**：
  - `src/sim/orbat.js`：`validateOrbat`（结果始终是数据）/ `compileOrbat`（非法抛带明细异常）/ `computeMixed`；校验版本、预算、100 单位上限、五类数量与造价上限、单型号 `available`、营部 1 个、每连 1 个连部、至少 1 补给车、至少 1 侦察、最低步兵比例、探测组 ≤ 干扰组、连排编组引用/重复/跨连，以及禁止 `deployment`/`pos`/`hex`/`deploy`；无人机平台只能进 `uav_stock`（计预算/单型号/来源国，不计 100 单位上限，造价归 recon 类）。
  - `src/sim/tuning.js`：冻结 `ORBAT`（`maxUnits=100`、`budgetUsd=1.2e8`、`minInfantryRatio=0.25`、五类 `classCaps`，后三项标 TBD）与 `MIXED`（`m=0.08, β=2, floor=0.6`，规则值）。
  - `src/sim/scenario.js`：三国内置 `ROSTERS` 转为 `rosterOrbat()` 走同一套校验，支持自定义 `blueOrbat` / `redOrbat` 与直接传 `map`；`engine.js` 按每方 `mixed` 写入 `engine.mixed` 与单位 `k`（命中率 ×K；`K<0.8` 时 C2 延迟 +1）。
  - `src/bots/benchmark.js`：`createBenchmarkBot({side, level})` / `createMediumBot` / `createStrongBot`。中等档复用 `simple.js`；强档集中夺控 `core`（判定区分散落点、行军/战斗姿态）、连部 6 格 standoff、建筑群隐蔽与按威胁方向的待机射界、炮兵/空袭情报过滤与价值排序、补给缺弹排序、无人机前出侦察。
  - 验收：`test/orbat.test.js` 8 项 + `test/benchmark.test.js` 5 项，全量 `node --test` 165 项通过、`scripts/check.js` 通过；同国对称图（40×40 开阔 / 61×61 开阔 / 61×61 中心建筑群）强档 vs 中等档双向各 5 个种子共 30 局，强档 30/30 胜；正式用例还覆盖 40×40 交换强/中边各一局（强档 6 / 19 回合提前 V4 获胜）。
  - **未做**：Go 层 `internal/orbat`、Go 基准 bot 与 M7 的数值标定尚未开始；`ORBAT` 中的预算 / 单类上限 / 最低步兵比例仍是 TBD 暂定值。

## M5 回放与可视化

- `internal/replay`：记录/重放。
- viewer：Ebitengine 或 web（SVG/HTML），逐回合播放。
- 验收：能回放任意一局并导出视频素材。

## M6 评分与天梯

- `internal/rating`：Glicko-2 更新；天梯图数据（排序、RD、可选 S/A/B/C 分档）。
- `cmd/arena rate`。
- 验收：一组对局结果 → 产出天梯图。

## M7 赛事与标定

- `tournament`：赛程生成、循环赛、换边、多地图。
- 标定：用基准 bot 自动对战标定数值/系数（β、m、K_floor、预算、上限、回合数）。
- 验收：跑完一届小规模循环赛并出榜。

## M8 选手包与首场试跑

- 打包 `workspace/`、prompt、开赛/收卷/评分脚本（参照 MOBA / WoD）。
- 首场：邀请 N 个模型限时试跑。
- 验收：真实模型交卷 → 循环赛 → 天梯图 → 回放/视频。

## 待标定清单

承接 DESIGN.md §13：系数、单类上限、预算（USD）、回合数与阶段划分、空袭/防空、地形比例、单位造价（USD）与可用量。

## 风险

- 严格同档下纯中国编成纸面偏弱，可能没人选中国（标定后视数据微调造价，不改原则）。
- 中国外贸数据置信度偏低，需持续补源。
- 营级全单位 WEGO 对 bot 负荷大：限时 90~120 分钟并给足算力。

## 建议顺序

`M1 → M2 → M3 → M4 → M5 → M6 → M7 → M8`；其中 M2 模拟核心与 M4 装备/编制数据可并行准备。
