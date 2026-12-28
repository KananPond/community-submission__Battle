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
| M3 裁判与 bot 运行 | ✅ 完成（TBD 参数暂用默认值） | 规则草案机制（v0.11，含 v0.12 对空修正）已在 JS 与 Go 两侧落地；`internal/judge` 与 `arena judge` 已实现（子进程监督、逐条校验、超时/崩溃/违规判罚、同种子重跑复核归责、JSON 报告），超时与违规上限暂用 TBD 默认值 |
| M4 编制与平衡 | ✅ 完成 | JS 与 Go 两侧均已完成 ORBAT 校验、混编接入与基准 bot×2；预算/单类上限等 TBD 数值仍留 M7 标定 |
| M5 回放与可视化 | ✅ 完成（范围有调整） | `internal/replay`、确定性复核、`arena replay` 与独立单文件 HTML/SVG viewer 已完成；**视频导出按 2026-12-23 决议移出本期范围** |
| M6 评分与天梯 | ✅ 完成 | Go `internal/rating`（Glicko-2 + R-1.5 小系列 + 状态续算）与 `arena rate` 已实现，产出 JSON / SVG / 单文件 HTML 天梯图 |
| M7 上下半场赛事与本地自测平台 | ✅ 完成 | 按 2026-12-23 确认的上下半场赛制落地于 `裁判台/`（SQLite+JSON+SHA-256、单模型半场切片、自测积分与平台 CLI/debug WebUI）；数值标定仍留待专项执行 |
| M8 选手包与首场试跑 | ⬜ 未开始 | 冻结规则与打包发布、邀请模型首场试跑 |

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
- **已验收**：同种子快照逐字节一致；20 张地图 × 3 组对阵 = 60 局零失败。

## M3 裁判与 bot 运行（已完成，TBD 参数暂用默认值）

- `internal/judge`：启动 bot 进程、stdin/stdout JSON、限时、超时/崩溃判罚、确定性复核。
- `workspace/bot`：可用的模板 bot。
- `cmd/arena check`：编译 + 跑一局。
- 验收：模板 bot 与基准 bot 能对打一局并出结果。
- **已实现**：
  - `internal/judge`：`ProcessBot` 独立子进程托管（整进程树清理、写/读超时、逐行长度限制、stderr 仅尾部诊断）、`InProc` 统一校验内置 bot、`sanitizeOrders` 逐条丢弃非法命令并保留同帧合法命令、违规超限/崩溃/启动失败判罚、用时统计、同种子双跑确定性复核与首差异帧归责、最终裁定（引擎判定或 `J-FORFEIT` / `J-NONDET` / `J-VOID`）及机器可读 JSON 报告；`judge_test.go` 覆盖进程/超时/崩溃/违规/非确定性/双方判罚/引擎异常。
  - `cmd/arena judge`：接入完整裁判流程，支持子进程 bot 或内置 medium/strong 基准、ORBAT/部署/地图参数、策略参数（`--turn-timeout` / `--max-violations` / `--max-line-bytes` / `--no-rerun`）、`--report`、`--record` 与 `--result-json`（非 void 对局输出最终裁定对应的 `MatchRecord`）。
  - `cmd/arena preflight`：统一交卷准入器（ORBAT/部署校验 + 蓝/红双侧实跑 + 任何违规/超时拒绝 + 重跑一致性 + 回放复核 + SHA-256 报告），退出码 `0/3/2`；裁判台自检已接入。
  - `workspace/本地对局.cmd` 已替换为可执行的本地编译/对局/回放脚本（与 `裁判台/赛务.py` 下发脚本一致）。
- **规则草案机制（v0.11 + v0.12）已落地**：协议 v2、L1/L2 目标指示与禁盲打、反炮兵捕获、电战、无人机、战机池与制空检定、
  拔雷达、对空、V1–V5 / C1–C3 / 终局计分，JS 与 Go 两侧一致；地图为 150×150 / 15km 的 20 张图。v0.12 修对空裁决的目标选择与名额。
  决议与落地状态见 [Docs/DRAFT-CONFLICTS.md](Docs/DRAFT-CONFLICTS.md)。
- **复核链复用**：回放文件已记录双方实际 `Orders` 与逐帧快照哈希，`arena judge` 已复用 `replay.Verify` 做确定性重算复核。
- **边界**：RULES §10 第 22 项的超时/违规上限等仍为 TBD，暂按默认值 8s / 10 次；M7 裁判台正式局与自测局已统一切到 `arena judge`（J-VOID 不计分/退分），与选手自检共用同一判罚口径。

## M4 编制与平衡（已完成）

- `internal/orbat`：`orbat.json` 解析/校验（预算、单类/单型号上限、强制要素、连/排编组）与混编惩罚 `M=(F−1)(1+βR)`、`K=max(K_floor,1−m·M)`。
- 基准 bot ×2（中等 / 强）。
- 验收：非法编制被拒；合法编制可入场；两档基准有区分度。
- **JS 参考层（`Dev/Exp_js`）**：
  - `src/sim/orbat.js`、`tuning.js`、`scenario.js`：完整 ORBAT 校验、混编乘数、内置 `ROSTERS` 与自定义 `blueOrbat` / `redOrbat` 装配；无人机平台只能进 `uav_stock`，计预算/单型号/来源国和 recon 类造价，不计 100 单位数量上限。
  - `src/bots/benchmark.js`：中等复用 `simple.js`；强档集中夺控 `core`、连部 standoff、建筑群隐蔽与射界、情报过滤与价值排序、补给缺弹排序、无人机前出侦察。
- **Go 交付层（`Dev/Src_go`，本轮补齐）**：
  - `internal/orbat/orbat.go`：`Validate`（返回结构化 `Result`）/ `Compile`（返回带 `Errors` 明细的 `*CompileError`）/ `ComputeMixed` / `LoadDoc` / `DefaultLimits`。支持 `[]byte`、`*orbat.Doc`、`map[string]any` 等输入并保留字段类型错误与 `$` 路径；单位 `pos`/`hex`/`deploy` 与根字段 `deployment` 一律拒绝（R-6.1）。
  - 与 JS 对拍：`internal/orbat/testdata/parity_cases.json` 由 JS `validateOrbat` 生成 **65 组**合法/非法与限额覆盖用例，Go 对拍 OK、错误码与字段路径、单位/造价/无人机/来源国/混编摘要全部通过。
  - 场景与引擎接入：`sim.RosterOrbat` 把三国内置编成走同一套 `orbat.Compile`；`ScenarioConfig` 支持 `Map`（直接传地图对象）、`BlueOrbat` / `RedOrbat`（非法在装配前拒绝）；`cfg` 中保存规范化后的 ORBAT 文档供无外部路径重放。
  - 混编对齐：ORBAT 预算、单位上限、最低步兵比例、五类 `classCaps` 暂沿用 JS 的 TBD 值（如预算 1.2 亿美元、100 单位、最低步兵比例 0.25）。`EngineConfig.Mixed` 接收 ORBAT 编译结果，修正了旧 Go `applyMixedMultiplier` 只统计上图单位来源国、漏掉 `uav_stock` 来源国的问题；命中率 ×K 与 `K<0.8` C2 延迟 +1 联动保持生效。
  - 场景指针修正：`Scenario.Blue/Red` 改为指向 `Engine.Units` 中实际生效的单位，不再返回 `NewEngine` 深拷前的旧切片（旧切片不会带上运行期写入的 K 等状态）。
  - 基准 bot：`internal/bots/benchmark.go` 提供 `NewBenchmark(side, level)`、`NewMediumBot`（复用 `SimpleBot`）、`NewStrongBot`。强档按 JS 策略移植，并实现了按移动力代价的 Dijkstra 代价场寻路。
  - 测试与区分度：强档定向战术单测覆盖核心点分散、行军/战斗切换、连部 6 格 standoff、建筑群隐蔽与射界、无人机前出、情报过期/失效/友伤过滤与补给排序；40×40 正式双向换边（seed 20261204）强档两侧均提前获胜且整帧结构错误为 0。另测 3 种合成地形 ×5 种子 × 换边共 30 局：开阔对称场 20/20 强档提前胜；**已知短板**：自造的 61×61 中心 5×5 密集 `U` 建筑场仅 2/10（同套参数在 JS 侧也非 30/30，说明原 30/30 依赖特定地图几何），密集城区战术与参数标定留后续处理，不虚报为 30/30。
  - CLI：`arena run` 支持 `--orbat-blue <json>` / `--orbat-red <json>`、`--blue-level medium|strong` / `--red-level medium|strong`（以及 `--map-dir <dir>` 方便跑自定义测试图）。规则 TBD 参数仍待 M7 用基准 bot 标定。

## M5 回放与可视化（已完成；视频导出按决议调整）

- `internal/replay`：记录/重放。
- viewer：web（SVG/HTML），逐回合播放。
- **本期验收口径（按 2026-12-23 本次推进决议调整）**：能回放任意一局（离线、免 bot 逐回合可视化）并通过确定性重算复核。**原「导出视频素材」本轮不做**，不计入本期已完成项；若后续恢复 MP4/PNG 序列导出，另行排期实现。

### 已交付内容

- **回放格式（`format_version=1`）**：单个自包含 JSON 文件内嵌：
  - 场景元信息、双方规范化 `ORBAT` 文档、完整地图 `raw` JSON 与紧凑地形/道路行字符串（换工作目录也不依赖 `map_dir`）；
  - 第 0 帧初始快照 + 每个已结算回合的全量单位快照（含已毁状态、弹药、补给、电战、无人机、pending/active、K）、目标点归属、烟幕、每方 `Sight` 接触与 `Intel`（不含对玩家隐藏的 TruePos/偏差真值）、战机池与雷达状态、当前计分、结算事件；
  - 每回合实际交给 `SubmitOrders` 的蓝/红 `Orders`（经过与 `RunMatch` 相同的空值兜底）、提交回执与摘要，以及每帧稳定内容 SHA-256 `digest`。
- **无侵入录制**：`sim.MatchInput` 新增可选回调 `AfterTurn(e, TurnTrace)`（在 `ResolveTurn` 和 `OnTurn` 后调用）。`replay.RunAndRecord(sc, in)` 通过它录制，**不额外调用非 skipTerrain 的 `ViewFor`**，因此不会推进 `terrainSent` 基线。测试已验证：录制前后 bot 收到的每一帧 `State` 与终局快照完全一致。
- **存取与复核**：`SaveFile`（临时文件 + rename 原子写入，同种子两次录制逐字节相同）、`LoadFile` / `Parse` / `ValidateBasic` / `FrameAt`；`Verify` 先检查每帧内容哈希（防篡改/损坏），再用内嵌地图与 ORBAT 重建场景、以记录 `Orders` 逐回合重算，比对每一帧与终局 `Outcome`。
- **独立性验证**：用真实子进程 bot（编译 `workspace/bot`）录制的回放，在移走 bot 可执行文件后仍可免 bot 播放并通过 `replay.Verify`。JS 侧 M5 未另做一套实现——M5 按 `Src_go` 为交付物的定位落在 Go 层。
- **命令行**：
  ```bash
  cd Dev/Src_go
  # 打一局并录制（可叠加 --orbat-blue / --bot-blue / --blue-level 等参数）
  go run ./cmd/arena run --map c01-burghaun --blue CN --red US --turns 40 --record replays/m1.json

  # 加载、用记录的 Orders 确定性重算复核，并生成单文件 HTML
  go run ./cmd/arena replay --in replays/m1.json --html replays/m1.html --verify

  # 只做复核，不生成 HTML（复核失败退出码非零）
  go run ./cmd/arena replay --in replays/m1.json --verify --no-html
  ```
- **单文件 HTML/SVG viewer（`internal/replay/viewer.go`）**：内嵌数据、CSS 和原生 JS，零外部依赖，离线双击即可打开；也可点「打开 JSON」换载另一份回放文件（校验 `format_version`）。
  - 播放/暂停、0.5–8× 倍速、逐回合步进、首末帧、滑块与帧号跳转、点击比分曲线跳回合、键盘快捷键（Space、←/→、Home/End、1/2/3 切视角、F 聚焦战区）；
  - 全知导演 / 蓝方迷雾 / 红方迷雾三种视角：蓝/红视角只画本方单位、`Sight` 敌方接触（含 `last_known` 虚线幽灵）和本方情报，不泄露隐藏单位的弹药/人数或敌方命令路径；接触详情也只展示观测信息；
  - 战术图层：射击命中/未中连线、间瞄/空袭落点圈、混战圈、烟幕、目标点归属、可选命令路径与情报标记；点击目标点标签快速跳转；
  - 150×150 大地图可读性：静态 2.25 万六角格按地形类别合并成少量 `<path>`，使用无缝平顶正六角几何；支持滚轮缩放、拖拽平移、小地图跳转与「聚焦战区」，无头 Edge 截图与 DOM 运行时已验证（全知、蓝方迷雾、详情页均无 fatal 错误）；
  - 侧栏包含比分与曲线、回合统计、可筛选/搜索事件流、可见算子列表、选中详情、终局 R-7.4 分项对账与阶段报告；
  - 支持 URL 参数分享视图状态：`?frame=5&persp=blue&focus=1&select=<unit-id>&tab=detail`。
- **演示产物（不入库）**：本地运行后可放在已 gitignore 的 `Dev/Src_go/workspace/replays/`。本轮回放演示 `m5-demo.json` / `m5-demo.html` 来自 40×40 对称图、双方 medium、seed=7 的 40 回合实录（含 139 次直射、4 次间瞄、16 次击毁），41 帧全部通过 `Verify`。

## M6 评分与天梯（已完成）

- `internal/rating`：Glicko-2 更新；天梯图数据（排序、RD、可选 S/A/B/C 分档）。
- `cmd/arena rate`。
- 验收：一组对局结果 → 产出天梯图。

### 交付与验收结果（2026-12-23）

- **Glicko-2 核心（`internal/rating/glicko2.go`）**：纯 Go 实现、零第三方依赖（尺度常数 173.7178）。测试对拍 Mark E. Glickman 官方论文 4 人完整向量：玩家 A 由 `1500 / RD 200 / σ 0.06` 更新后得到 `rating=1464.05067`、`RD=151.51652`、`σ=0.05999598`，其余 B/C/D 三人同样吻合；覆盖同分平局、无比赛 RD 增长与 `MaxRD` 封顶、非法参数/自我对局拒绝、批次内输入乱序结果逐位不变。
- **本期用户确认的口径（已写入 [Docs/RULES.md](Docs/RULES.md) R-7.7 暂定实现说明）**：
  - `--unit series`（默认）：按 `(map_id, 无序参赛身份对)` 汇总小系列；系列内部胜 `1` / 平 `0.5` / 负 `0`，先比累计胜利分，平分比两局总剩余战力，再平则系列平局；系列胜平负以 `1 / 0.5 / 0` 输入 Glicko。`--unit match` 直接按单局计。单局胜平负取规则终局 `Winner`（不拿 R-7.4 总分反推，兼容 V/C 非计分胜利）。组内局数不等于 2 时默认记 `Complete=false` 警告，`--strict-complete` 拒绝。
  - `--period batch`（默认）：整批作为一个 rating period 同时更新，结果与输入顺序无关，未参赛者 RD 按 σ 增长且不超过 `MaxRD`；`--period sequential` 逐条更新且只更新当局两方（顺序敏感，其他玩家 RD 不变）。
  - 默认参数：初始 `rating=1500`、`RD=350`、`σ=0.06`、`τ=0.5`、`MaxRD=350`；95% 置信区间 = `rating ± 1.96×RD`。
  - 分档默认 `10% / 20% / 30% / 40%`：排序按评分降序（同分看 RD 升序、ID 升序），累计分位边界用 `ceil(cut×N)`，其余为 C；`--tiers off` 关闭，`--tier-cuts` 自定义三个递增累计分位。
- **结果生产与输入**：
  - `arena run` 新增 `--result-json <json>`、`--blue-name` / `--red-name` 稳定参赛身份；回放 `Scenario.BlueBot/RedBot` 也通过 `namedCommander` 写入同一稳定标签。子进程 bot 默认标签改为可执行文件名去扩展名（不再蓝红都叫 `blue-bot` / `red-bot`），内置 bot 默认 `档位-国家`。
  - `arena rate` 的 `--in`（可重复，也接受位置参数）支持单局 JSON、`MatchRecord` 数组、`{matches:[...]}` / `{results:[...]}` 包装、JSONL、目录（非递归，自动跳过 `ratings.json` / `ladder.json`）以及 M5 回放 JSON。支持 `--state` 读取上一轮 `ratings.json` 续算（生涯 Games/Legs/W/D/L 累加）。
- **输出四件套（`internal/rating.SaveEvaluation`）**：`ratings.json`（下一 period 续算状态与参数）、`ladder.json`（排序、RD、95% CI、Δ分、分档、战绩、小系列对账与警告）、`ladder.svg`（纯矢量点估计 + 95% CI 误差棒天梯图，无外部依赖）、`index.html`（内嵌 SVG 与数据的单文件交互报告，支持搜索、按档筛选、显示/隐藏分档、下载 JSON/SVG、展开小系列各局）。
- **CLI 示例**：
  ```bash
  cd Dev/Src_go
  # 用明确的参赛身份输出结果（同一名 bot 换边两局都保持同一个 label）
  go run ./cmd/arena run --map m1 --blue-name botA --red-name botB --seed 101 --result-json results/r1.json
  go run ./cmd/arena run --map m1 --blue-name botA --red-name botB --seed 102 --result-json results/r2.json

  # 默认小系列 + 整批 period + S/A/B/C 分档 → JSON / SVG / HTML / 续算状态
  go run ./cmd/arena rate --in results --out-dir ladder-out

  # 严格按单局 + 顺序更新 + 关闭分档 + 自定义 τ
  go run ./cmd/arena rate --in results --unit match --period sequential --tiers off --tau 0.6 --out-dir ladder-alt
  ```
- **端到端实测**：4 个参赛配置（alpha/beta/gamma/delta）在同一自定义图上做循环赛、每对换边两局共 **12 局真实引擎对局**。默认 series/batch 结果：`alpha 1799.63 [S]`、`delta 1599.88 [A]`、`gamma 1400.12 [B]`、`beta 1200.37 [C]`（RD 均约 `227.74`）；同时验证了 `match/sequential/tiers off`、第二轮 `--state` 续算（条目/局数翻倍）、直接读取回放 JSON 出榜、两个不同文件名子进程 bot 身份与本地 gitignore 产物。HTML 经脚本语法检查和无头 Edge 运行时 DOM 与截图验证（4 行榜单、SVG 图和 6 组小系列卡片全部渲染）。
- **边界说明**：M6 按 PLAN 在 Go 交付层完成，**不负责 M7 的赛程生成/编排**；`arena rate` 只消费已有对局结果。M7 的裁判台后端已另行落地（见下文），正式局现统一调用 `arena judge --result-json --report --record`，结果经报告一致性核验后入库；R-1.5 / Glicko-2 保留 Python 参考实现并已过官方算例对拍。

## M7 赛事与标定

- `tournament`：赛程生成、循环赛、换边、多地图（M7 正式赛制采用下述**上下半场赛制**，数值标定仍为后续专项任务）。

### 上下半场赛制（2026-12-23 与主办人逐项确认，已实现）

全部代码在 `裁判台/`（纯 Python 标准库，不新增第三方依赖），正式比赛引擎一律通过 **arena 纯 CLI**（`arena run --result-json --record`）运行，不拉 WebUI。

1. **两半场流程**：
   - **上半场**：各模型限时编写 Go bot（默认 90 分钟目标 / 120 分钟强制收卷，可在 `tournament/config.json` 的 `m7` 字段配置）→ 各自收卷封存 → **全员收卷后**进行循环赛互打（每对选手每张图打换边两局，同种子，R-1.5）→ 产出并冻结**上半场排名**。
   - **下半场**：把上半场排名、S 分、自己的上半场回放索引和**本地对战平台**发给模型，给一段独立的下半场编码计时窗口（默认 45 / 60 分钟）供模型修改 bot；同时给每个模型一笔**按上半场排名分配的自测积分**（第 1 名 `max_points=2400`，末名 `min_points=1200`，中间线性插值，越靠前积分越多；并列同名次给相同积分）。下半场全员收卷后跑**下半场终稿互打循环赛**（换边两局）。
   - **半场得分与总分公式**：
     - 小系列场均分 `S`：按 R-1.5 汇总小系列（累计胜利分胜 1 平 0.5 负 0，平分比两局总剩余战力，再平为系列平局），模型每个小系列胜得 1 / 平得 0.5 / 负得 0，对所有小系列取平均，范围 `0~1`。
     - 进步指数 `D = S下 − S上`（有正有负）；**总分 `= w1·S下 + w2·D`**，默认 `w1=0.8`、`w2=0.2`（裁判台可改）。上半场榜按 `S上` 排名，最终榜按加权总分降序（含 `rank_by_s2` 字段）。

2. **「所有选手做完才能比赛」与「单独对一个模型只比上半场/下半场」**：
   - 两个半场分别校验：当前半场只要有任何一个已登记选手未收卷封存（`submissions/halfN/`），正式 pipeline 立即拒绝，不生成任何对局。
   - 门控通过后，裁判台比赛页支持**只勾选 1 个模型 + 选择半场（1 或 2）**，只跑该模型在该半场的切片。
   - 半场首次开跑会把 `maps / turns / participants / base_seed` 锁进 SQLite `half_configs`；单局唯一键含 `(half, map_id, seed, turns, blue, red, blue_sha, red_sha)`。
   - 单独跑 A 时若已打过 A vs B，后续单独跑 B 时 B 直接复用这 2 局（先校验文件 SHA-256），只补 B vs C 等未跑对局。所以**分多次单模型跑完与一次全员跑的对局集合、S 分数严格一致**。
   - 正式统计只读取双方「当前 active 冻结快照」的对局；重收卷会产生新 `tree_sha256` 与新冻结快照，旧 bot 版本的对局不会混入新成绩。

3. **三保险存储与冻结**：
   - **SQLite**：`<比赛根>/match-records/tournament.sqlite3`（测试作用域在 `tests/test-results/tournament.sqlite3`），存批次、单局、个人得分快照、榜单、自测预算与哈希链积分账本。
   - **原始 JSON**：每批次目录含 `config.json`、`results.jsonl`（可直接喂 `arena rate`）、`summary.json`、`scores/<模型>.json`（该模型当时得分的冻结记录）、每局 `matches/*.json`（`MatchRecord`）与 `replays/*.json`（M5 回放格式）。
   - **SHA-256**：每批次 `manifest.json` 记录所有文件哈希，其清单摘要写回 SQLite `batches.manifest_sha256`；bot 冻结源码目录有 `tree_sha256`；自测积分账本为哈希链并镜像到 `selftest-ledger.json`（附 `ledger_sha256`）。
   - 校验入口：裁判台「校验三保险」按钮或 `python -X utf8 裁判台/referee_desk.py --verify <比赛根>`（逐文件、逐 DB 字段、bot 树哈希、账本链全部重算核对；发现篡改返回非零退出码）。

4. **本地对战平台（下半场自测，`裁判台/arena_platform.py`）**：
   - 入口随下半场卷下发到选手 `workspace/platform/` 和 `workspace/对战平台.cmd`。
   - **比赛对象**：其他模型**上半场冻结封存**的 bot（只发编译后的可执行文件，不向选手暴露对手源码目录；若全场只有 1 个模型则自动提供官方 `baseline@medium/strong` 陪练）。不允许把自己当前 bot 当对手。
   - **模型可指定**：交战对手 `--opponent`（多个或 `all`）、**轮次 = 单局回合数** `--turns`（1~300），另可选 `--games`（每个对手打几局，默认 2，奇偶自动换边）与 `--map`。
   - **积分扣费**：每开始 1 局在 SQLite 事务里原子扣 `max(1, ceil(turns / turns_per_point))` 积分（`turns_per_point=5`，即 60 回合扣 12 分/局）。余额不足时不超支：中途不够则停手并返回已完成局的结果；一局都付不起返回 `BUDGET_EXHAUSTED`（CLI 退出码 4）。引擎/平台自身故障未出结果的局会全额退款（只追加补偿记录）。自测成绩不进入任何正式分数。
   - **返回内容**：stdout 整体就是一份 JSON（纯 CLI 模式日志只走 stderr），含预算变动、胜负平汇总、每场 `winner_side / result_for_me / verdict / grade_label / totals / remaining / score_breakdown / turn_summaries` 与文件路径；回放文件为 `format_version=1` 的 M5 自包含回放 JSON，可直接用选手包回放器 `arena replay --in <replay.json> --html out.html --verify` 读取并确定性复核（端到端已实测通过）。
   - **两种模式**：`match` 为纯 CLI 比赛模式（永不启动 HTTP 服务）；`serve --debug` 才启动本地 WebUI（强制绑定 `127.0.0.1` 防止他人消耗积分），提供网页勾选对手/填轮次、查看积分、查看全程结果、在线打开回放 JSON 与回放器 HTML。Web 文件接口限制只能读自测结果目录内的 `.json/.html`。

### 裁判台使用与无头 CLI

- 双击 `裁判台/裁判台.bat`（或 `py -3 -X utf8 裁判台/referee_desk.py`）：
  - **编码页签**：左上角选 `半场 1` 或 `2`。五步按钮（自检 / 发卷 / 提示词 / 开始计时 / 收卷）均按所选半场独立工作。上半场全赛程跑完冻结榜后，选半场 2 点「② 发卷」即为该模型下发下半场卷（也可在比赛页点「下发下半场卷」一键发给全员）。
  - **比赛页签**：列表可多选；只勾 1 个模型即只跑它，选 `半场(1上/2下)` 与单局回合数、权重 `w1/w2` 后点「开始对战」。「平台WebUI(调试)」按钮可为选中模型拉起浏览器界面；「校验三保险」立即做全库校验。
  - 正式成绩归档在 `<比赛根>/match-records/`，「测试」页签全部写入 `<比赛根>/tests/test-results/`，互不污染。

无头 CLI（裁判或自动化脚本用，正式跑局全部纯 CLI）：

```bash
# 初始化赛事数据库并登记比赛根目录下的选手工作区（目录名形如 firefight@模型名）
py -3 -X utf8 裁判台/referee_desk.py --init <比赛根>

# 工作区自检：补选手包 + 编译 bot/arena + arena check + 实跑 2 回合并 replay --verify
py -3 -X utf8 裁判台/referee_desk.py --selfcheck <选手工作区>

# 全员收卷后：跑某模型上半场的单独切片（去掉 --models 则全员补缺）
py -3 -X utf8 裁判台/referee_desk.py --run-half <比赛根> 1 --models firefight@modelA --maps 3 --turns 60

# 上半场榜冻结后：发下半场卷（--models 可只发某一个模型）
py -3 -X utf8 裁判台/referee_desk.py --issue-half2 <比赛根>

# 下半场单独跑某模型切片 / 全量三保险校验
py -3 -X utf8 裁判台/referee_desk.py --run-half <比赛根> 2 --models firefight@modelA
py -3 -X utf8 裁判台/referee_desk.py --verify <比赛根>

# 给选手在本地终端直接用的对战平台命令（在选手 workspace/ 下，也可用 对战平台.cmd）
python platform/platform.py status
python platform/platform.py opponents
python platform/platform.py match --opponent all --turns 60 --games 2 --html   # 纯 CLI
python platform/platform.py serve --debug --port 0                             # 调试模式 WebUI（仅 127.0.0.1）
```

5. **地图推演想定与赛前自选部署（Cold War scenarios + `deployment.json`）**：
   - 全部 **20 张图**（`c01`–`c15` + `d01`–`d05`）均配一份参考真实冷战计划与真实经纬度/地貌制定的推演想定（`map.json` 的 `scenario` 字段），分四类：`contested` 争夺（6 图）、`attack_defense` 攻守（5 图）、`counterattack` 反击（4 图）、`breakthrough` 突破-阻截（5 图）。
   - 想定规定 `initial_zones`（蓝/红初始区域多边形，画在地图 SVG 上并带进攻箭头与想定信息条）和战斗目标 `objectives`（替换原自动 7 点，仍满足四类配额与间距规则）及任务简报、真实冷战参考计划与地理方向。蓝红多边形锚定真实冷战方向不翻转，换边交换 bot 蓝红身份。
   - **自选部署方式（赛前交 `deployment.json`）**：模型把己方单位映射到本方初始区域多边形内的 `[col,row]`（放在源码目录或包根目录，收卷随 `orbat.json` 一起冻结并计入树哈希）。引擎校验多边形归属、可通行与堆叠 ≤3；未指定单位在区域内自动兜底。支持单方、`blue/red` 合并、`maps` 多地图三种 JSON 外形。
   - **多剧本胜负判定**：`contested` 沿用 R-7.2（初始目标全中立）；其余三类按想定 `win_condition`（`objective_threshold`，如攻方终局控制 ≥4 目标且含 `core` 否则守方胜）与 `initial_owner` 判胜负，非争夺局关闭 V4 提前触发、保留其他 V 类，输出 `SC-ATK`/`SC-DEF`/`SC-DRAW` 与 `blue/red/draw` 兼容 M7 的 S。Go 与 JS 双实现均已同步。
   - **工具与回放**：`arena run` 支持 `--deployment` / `--deployment-blue` / `--deployment-red`；新增 `arena scenario` 查询想定/多边形/单位 ID 并校验 `deployment.json`。回放 `Scenario` 记录开局实际落位（`blue_deployment`/`red_deployment`），`arena replay --verify` 不依赖外部文件即可逐字节复核。Go/JS 均新增专项测试；裁判台/自测平台自动从冻结快照读取 `deployment.json` 按图按方传给 `arena run`。

### 验收测试

- `python -X utf8 裁判台/test_m7.py -v`：9 项单元测试（计分公式与排名积分分配、Glicko/小系列、上下半场独立计时与收卷、`deployment.json` 冻结与按图按方提取、全员收卷门控、单模型切片与一次全员跑的等价性与去重、三保险与文件篡改检测、下半场加权总分、自测积分扣费与中途停手/拒绝、WebUI API 与路径越权拦截、纯 CLI stdout JSON 契约）。
- `python -X utf8 裁判台/test_m7_e2e.py`：真实 Go 引擎与 bot 编译 + 想定 `deployment.json` 校验与正式/自测首帧落位验证 + 上下半场全流程 + `arena replay --verify` 回放复核 + 三保险校验。
- `py -3 -X utf8 裁判台/referee_desk.py --selftest`：真实 Tk GUI 实例化检查；`--smoke` 校验 3 页签。

- **原 M7 数值标定任务（未在本轮改动数值）**：用基准 bot 自动对战标定 β、m、K_floor、预算 USD、单类上限、最低步兵比例与回合数。`arena run --result-json` + `arena rate` 与裁判台的正式/测试比赛页均可直接用于跑标定对局。

## M8 选手包与首场试跑

- 打包 `workspace/`、prompt、开赛/收卷/评分脚本（参照 MOBA / WoD）。
- 首场：邀请 N 个模型限时试跑。
- 验收：真实模型交卷 → 循环赛 → 天梯图 → 回放可视化（回放能力已就绪；若届时需要视频素材再补导出器）。

## 待标定清单

承接 DESIGN.md §13：系数、单类上限、预算（USD）、回合数与阶段划分、空袭/防空、地形比例、单位造价（USD）与可用量、ORBAT 最低步兵比例。

## 风险

- 严格同档下纯中国编成纸面偏弱，可能没人选中国（标定后视数据微调造价，不改原则）。
- 中国外贸数据置信度偏低，需持续补源。
- 营级全单位 WEGO 对 bot 负荷大：限时 90~120 分钟并给足算力。
- 150×150 大地图在现有 simple / strong 基准下前中期接触较慢，回放时长偏长；正式赛事地图/回合数与 bot 战术标定需在 M7 后续标定专项一并观察。
- M3 的 `internal/judge` / `arena judge` 与 M7 裁判台已统一判罚口径（正式局与自测局均走 `arena judge`）；正式赛前仍需完成 RULES §10 的 TBD 标定（超时、违规上限等暂用默认值），并补齐选手 bot 运行沙箱（禁网/文件隔离）而非仅靠判罚兜底。

## 建议顺序

`M1 → M2 → M3 → M4 → M5 → M6 → M7 → M8`。当前 M1–M7 工程能力已落地（M3 判罚参数与 M4 预算等 TBD 仍待标定；M5 不含视频导出）；下一步是 M8 规则冻结、数值标定、选手包打包与首场试跑，裁判台已切换到 `arena judge`；正式赛前重点是 TBD 标定与进程沙箱。
