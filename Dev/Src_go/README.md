# Dev/Src_go · 火力战引擎

Go 工程，`Battle/` 冻结版的代码来源。

**当前进度**：M2 模拟核心、M3 v0.12 规则草案机制与裁判链（`internal/judge` + `arena judge`）、**M4 Go ORBAT 与两档基准 bot**、**M5 回放与单文件 HTML 可视化**、**M6 Glicko-2 天梯**、**M7 推演想定与赛前 `deployment.json` 自选部署**已落地（M7 上下半场赛程与自测积分平台在仓库根 `裁判台/` 实现）。
规则仍为 v0.12 草案；单回合限时/违规上限等 TBD 参数暂按默认值（8s / 10 次），ORBAT 预算等 TBD 数值仍待标定。M5 按决议**不含视频导出**。

> 规则见 [../Docs/RULES.md](../Docs/RULES.md) · 设计见 [../Docs/DESIGN.md](../Docs/DESIGN.md) · 计划与验收口径见 [../PLAN.md](../PLAN.md)

## 跑起来

```bash
cd Dev/Src_go
go build ./...
go vet ./...

go run ./cmd/arena check                       # 自检：装备目录 + 20 张地图 + 协议往返 + 跑三回合
go run ./cmd/arena run                         # 打一局（c01，CN vs RU，12 回合）
go run ./cmd/arena run --turns 60 --verbose    # 打满 3 阶段并打印交火/态势事件
go run ./cmd/arena run --map c11-litol --blue US --red CN --seed 7
go run ./cmd/arena judge --turns 20 --report judge-report.json --record replay.json  # 完整裁判（判罚 + 确定性复核 + 用时统计）
go test ./...                                  # 全量测试（含 65 组 ORBAT 对拍、回放重算、Glicko 官方向量）
```

接自己的 bot（子进程，stdin/stdout 逐行 JSON）：

```bash
go build -o mybot.exe ./workspace/bot
go run ./cmd/arena run --bot-blue ./mybot.exe --turns 60
```

### 完整裁判与确定性复核（M3）

```bash
go run ./cmd/arena judge --turns 20 --report judge-report.json --record replay.json
go run ./cmd/arena judge --bot-blue ./mybot.exe --red-level strong --turns 60 \
  --turn-timeout 8s --max-violations 10 --report judge-report.json
```

`arena judge` 用全新场景与 bot 实例跑两遍（`--no-rerun` 可关闭复核，仅供调试，正式赛应开启）：超时按 R-8.3 终止进程并对该回合及后续回合下发空命令；崩溃/非零退出/对局中途提前退出/累计违规超过上限判负；坏 JSON 行/超长行/非法帧记一次违规并立即结束本回合（下一行进入下一回合，不再拖成超时）；命令字段类型错误与内容非法都逐条丢弃并保留同帧合法命令；两次结果不一致时按首差异帧命令归责，双方判罚或引擎不一致判 `J-VOID`；stderr 只收尾部诊断，不影响判定。`--result-json` 在非 void 对局输出按 `Final` 裁定改写的 `MatchRecord`（J-VOID 以退出码 4 拒绝产出计分文件，但保留 `--report` 和 `--record`）。

### 交卷准入预检 `arena preflight`

```bash
go run ./cmd/arena preflight --bot ./mybot.exe --orbat orbat.json --deployment deployment.json \
  --map-pool d01,d02,d03 --probe-turns 4 --turn-timeout 3s --out admission.json
```

预检先用 ORBAT 校验器与逐图/逐方部署解析检查配置（不适用的地图或单方条目回退默认摆位），再以候选 bot 的蓝、红两种身份各跑一遍，检查超时、崩溃/判负、任何协议违规、两次运行是否逐帧一致，以及两跑 `replay.Verify` 回放复核。`admission.json` 固化 bot / ORBAT / deployment 的 SHA-256、策略快照与逐图逐项原因。退出码：`0` ADMIT、`3` REJECT（选手不合格）、`2` 参数或引擎基础设施故障。裁判台 `check_workspace` 自检直接使用该预检；裁判台正式局与自测局统一使用 `arena judge`。

Go 最低版本为 **1.25**（`go.mod` 与 CI 同步），无第三方 Go 依赖。

### 自定义 ORBAT 与基准档位

```bash
go run ./cmd/arena run --orbat-blue my-blue.json --orbat-red my-red.json --turns 40
go run ./cmd/arena run --blue-level strong --red-level medium --seed 20261204 --turns 40
go run ./cmd/arena run --map-dir /path/to/custom/maps --map my-map --turns 40
```

`--blue-level` / `--red-level` 取 `medium`（复用参考 `SimpleBot`）或 `strong`；传了 `--bot-blue` / `--bot-red` 子进程可执行文件时优先用子进程 bot。

`orbat.json` 结构（只定义编成，禁止写 `deployment`、`pos`、`hex`、`deploy`，R-6.1）：

```json
{
  "version": 1,
  "side": "blue",
  "country": "CN",
  "units": [
    { "id": "hq", "kind": "cn_battalion_hq" },
    { "id": "c1hq", "kind": "cn_company_hq" },
    { "id": "s1", "kind": "cn_rifle_squad" },
    { "id": "s2", "kind": "cn_rifle_squad" },
    { "id": "ifv", "kind": "cn_vn1" },
    { "id": "sup", "kind": "cn_supply_truck" },
    { "id": "rec", "kind": "cn_recon_squad" }
  ],
  "companies": [
    {
      "id": "c1",
      "hq": "c1hq",
      "units": ["s1", "s2", "ifv", "sup", "rec"],
      "platoons": [
        { "id": "p1", "units": ["s1", "s2"] },
        { "id": "p2", "units": ["ifv"] }
      ]
    }
  ],
  "uav_stock": { "cn_ch4": 1 }
}
```

约束要点：版本为 1；预算（暂 TBD 1.2 亿美元）、100 个基层单位上限、五类数量/造价上限、`catalog.available` 单型号上限；1 个 `battalion_hq`、至少 1 个连、每连独立 `company_hq`、至少 1 补给车（`role=supply`）、至少 1 侦察（`class=recon`）、最低步兵比例、探测组数 ≤ 干扰组数、连/排成员引用与排内去重。
无人机平台型号（`role=uav` / `recon_uav` 等）只能放 `uav_stock`：计预算、单型号可用量和来源国 `F`、recon 类造价，不占 100 单位数量与步兵比例分母。混编乘数 `K` 写入每方单位并作用于命中率和 `K<0.8` 的 C2 延迟。

### 回放、复核与可视化（M5）

```bash
# 录制自包含回放 JSON（可叠加任意编制/bot/地图参数）
go run ./cmd/arena run --map c01-burghaun --blue CN --red US --turns 40 --record replays/game1.json

# 确定性重算复核 + 生成独立单文件 HTML viewer
go run ./cmd/arena replay --in replays/game1.json --html replays/game1.html --verify

# 只做复核，不生成 HTML（篡改或重算不一致时退出码非零）
go run ./cmd/arena replay --in replays/game1.json --verify --no-html
```

也可以先把查看器一次生成好，之后直接双击 HTML 离线播放（零外部 JS/CSS 依赖，也可在页面里点「打开 JSON」换载另一份回放）。`workspace/replays/` 已被 `.gitignore` 忽略，可放本地回放产物，不进版本库。

viewer 功能：
- 逐回合播放/暂停、0.5–8× 倍速、滑块/帧号/首末帧跳转、点击比分曲线跳回合；
- 全知导演 / 蓝方迷雾 / 红方迷雾视角切换（蓝/红视角只画本方、可见接触与 `last_known` 幽灵位置及本方情报，不泄露隐藏详情或敌方命令路径）；
- 射击命中/未中连线、间瞄与空袭落点圈、烟幕、目标点归属、可选命令路径与情报圈；
- 滚轮缩放、拖拽平移、小地图跳转、聚焦战区，适合 150×150 大地图，也支持自定义小图；
- 事件筛选/搜索、算子列表与详情、终局 R-7.4 分项对账与阶段报告；
- 可用 URL 参数分享状态：`replay.html?frame=5&persp=blue&focus=1&select=<unit-id>&tab=detail`。

Go API（`firefight/internal/replay`）：
- `RunAndRecord(sc *sim.Scenario, in sim.MatchInput) (*File, *sim.MatchResult, error)`：内部走 `MatchInput.AfterTurn` 回调记录真实 Orders 与引擎快照，不额外推进 bot 的地形下发基线。
- `SaveFile` / `LoadFile` / `Parse` / `File.ValidateBasic` / `File.FrameAt`。
- `Verify(f *File) VerifyResult`：先比对每帧 SHA-256 内容哈希抓文件篡改，再以内嵌地图与规范化 ORBAT 重建场景，用记录的 Orders 逐回合重算并比对快照、事件、回执和终局判定。播放回放本身不依赖 `Verify` 或原 bot 进程。
- `RenderHTML(f)` / `SaveHTML(path, f)`：输出单文件 HTML viewer。

### Glicko-2 天梯与结果汇总（M6）

```bash
# 1) 打对局并输出机器可读单局结果；同一 bot 的身份标签跨换边两局保持一致
go run ./cmd/arena run --map m1 --blue-name botA --red-name botB --seed 101 --turns 40 --result-json results/r1.json
go run ./cmd/arena run --map m1 --blue-name botA --red-name botB --seed 102 --turns 40 --result-json results/r2.json

# 2) 汇总为 Glicko-2 天梯（默认 R-1.5 小系列 + 整批 period + S/A/B/C 分位）
go run ./cmd/arena rate --in results --out-dir ladder-out

# 严格单局、逐条顺序更新、关闭分档
go run ./cmd/arena rate --in results --unit match --period sequential --tiers off --out-dir ladder-alt

# 下一轮 rating period 续算（携带上一轮 ratings.json）
go run ./cmd/arena rate --in results_period2 --state ladder-out/ratings.json --out-dir ladder-period2
```

`arena rate` 输入支持 `--in` 重复传路径（也支持逗号分隔或选项后的位置参数）：
- 单个 `MatchRecord` JSON、`MatchRecord` JSON 数组、`{"matches":[...]}` / `{"results":[...]}` 包装；
- `.jsonl`（每行一条结果）、目录（非递归扫描 `.json`/`.jsonl`，自动跳过 `ratings.json` 与 `ladder.json`）；
- M5 回放 JSON（直接取其 `Outcome` 与 `Scenario.BlueBot/RedBot`；身份缺失或相同会提示改用 `--result-json --blue-name`）。

输出目录下固定生成四个文件：
- `ratings.json`：可持久化续算的 `StateFile`（参数 + 玩家 `Rating/RD/Volatility` 和生涯 `Games/Legs/W/D/L`）；
- `ladder.json`：排序后的 `players`（rank、tier、rating、rating_before、rating_delta、RD、CI95 上下界、volatility、W/D/L、legs）与 `series`（小系列胜利分、总剩余、判定方法、逐局对账）、`warnings`；
- `ladder.svg`：纯 Go 矢量天梯图（点估计圆点 + 95% CI 误差棒与端帽、分档色标、基准 1500 参考线），可独立嵌入报告或文档；
- `index.html`：单文件交互天梯报告（内嵌 SVG 与数据，零外部依赖；支持名称搜索、档位筛选、显示/隐藏分档、下载 JSON/SVG、展开小系列各局）。

本期确认并写入 `RULES.md` R-7.7 的暂定口径：
- 默认 `--unit series`：按 `(map_id, 无序参赛对)` 汇总；小系列内部胜 `1` / 平 `0.5` / 负 `0`，先比累计胜利分，平分比总剩余战力，再平则系列平；系列结果按 `1 / 0.5 / 0` 输入 Glicko。`--unit match` 切单局。单局 Glicko 胜平负依据终局 `Winner`（兼容 V/C 非计分胜利），不由总分差反推。组内不是恰好两局默认警告，`--strict-complete` 报错。
- 默认 `--period batch`：整批一个 rating period 同时更新，结果与输入顺序无关，批次未参赛者 RD 按 σ 增长并受 `max_rd` 限制；`--period sequential` 逐条更新、只更新当局两方，结果依赖输入顺序。
- 默认参数：`rating=1500`、`RD=350`、`σ=0.06`、`τ=0.5`、`max_rd=350`（对应 flag `--rating --rd --vol --tau --max-rd`），CI 取 `rating ± 1.96×RD`。
- 默认分档 `S/A/B/C = 10% / 20% / 30% / 40%`：排序为 rating 降序、同分 RD 升序、再同 ID 升序；边界累计人数取 `ceil(0.1N)`、`ceil(0.3N)`、`ceil(0.6N)`，其余为 C。`--tiers off` 或 `--tier-cuts` 可调。

参赛身份默认规则：显式 `--blue-name/--red-name` 优先；子进程 bot 默认取可执行文件名去扩展名；内置基准 bot 默认 `档位-国家`。不同文件名的子进程 exe 即使来自同一份代码，也会默认视为两个参赛身份。

`internal/rating` Go API：
- `UpdatePeriod(players, games, cfg)` / `UpdateSequential(...)`：纯 Glicko-2 更新（不修改输入 map）；
- `BuildSeries(records)` / `Evaluate(records, prior, opts, cfg)`：R-1.5 小系列与完整一轮评估；
- `LoadMatchRecords(paths)` / `LoadStateFile(path)` / `SaveMatchRecord(path, rec)` / `SaveEvaluation(dir, ev)` / `RenderSVG` / `RenderHTML`。

无第三方 Go 依赖，Go ≥ 1.25 即可（离线构建可设 `GOTOOLCHAIN=local`）。

### 推演想定与赛前自选部署（M7）

20 张地图均带 `scenario` 想定（`contested` 争夺 / `attack_defense` 攻守 / `counterattack` 反击 / `breakthrough` 突破-阻截）、初始区域多边形 `initial_zones` 与固定战斗目标。非争夺剧本按 `win_condition` 判胜负并设初始归属（门控 V4 防止守方开局误触发城镇夺控）；争夺剧本沿用 R-7.2。

模型赛前可在初始区域内用 `deployment.json` 指定己方单位落位（key 用场景单位 ID 或去前缀 `orbat_id`，值为 `[col,row]`；未列出的单位在区域内确定性兜底摆位）。引擎校验多边形内、地形可通行、堆叠 ≤ 上限；回放 `Scenario` 已固化实际开局坐标，`replay --verify` 无需外部部署文件即可逐字节复核。

```bash
go run ./cmd/arena scenario --map d01-demerthin                                # 查询想定、多边形、单位 ID 与 deployment_schema
go run ./cmd/arena scenario --map d01-demerthin --deployment-blue deploy.json  # 离线校验部署文件
go run ./cmd/arena run --map d01-demerthin --deployment-blue deploy.json --turns 60 --record replay.json
# 也支持 --deployment（双方合并形或按地图 id 的字典）与 --deployment-red
```

## 目录

| 路径 | 内容 | 状态 |
|---|---|---|
| `cmd/arena/` | 命令行入口：`run` / `judge` / `preflight` / `replay` / `rate` / `scenario` / `check` / `list` / `data` | 已实现 |
| `internal/sim/` | 确定性模拟核心、ORBAT 场景装配、混编 `K`、`MatchInput.AfterTurn` 对局挂钩 | **已实现** |
| `internal/protocol/` | 引擎 ↔ bot 的 stdin/stdout JSON 协议与字段校验 | **已实现** |
| `internal/data/` | 装备目录（平台 / 班组 / 武器三层，逐条带置信度与出处） | **已实现** |
| `internal/bots/` | `SimpleBot` + M4 基准 medium/strong + 子进程 bot 适配器（带超时与帧对齐） | **已实现** |
| `internal/orbat/` | ORBAT 解析、编译、限额/编组/强制要素校验、混编乘数；65 组与 JS 对拍用例 | **已实现** |
| `internal/replay/` | 自包含回放录制/存取、防篡改哈希与 Orders 重算复核、单文件 HTML/SVG viewer | **已实现（不含视频导出）** |
| `internal/judge/` | 裁判托管子进程、协议逐条校验、超时/崩溃/违规判罚、用时统计、同种子复核归责与 JSON 报告 | **已实现** |
| `internal/rating/` | Glicko-2（官方算例对拍）、R-1.5 小系列、状态续算、天梯 JSON/SVG/单文件 HTML | **已实现** |
| `workspace/` | 选手包（规则链接、模板 bot、调试图、交卷目录、`本地对局.cmd`） | 模板 bot 与本地对局脚本可用 |
| `tournament/` | 赛程与配置 | 配置就绪 |

### sim 内部怎么分的

| 文件 | 职责 |
|---|---|
| `tuning.go` | **全部可调数字的唯一住处**，每个数标 RULES 条款与标定状态。调平衡只改这一个文件 |
| `rng.go` | mulberry32，与 JS 参考实现逐位一致（有对拍测试） |
| `map.go` | 地形 / 掩体 / 移动代价 / LOS / A* / 方位角与射界 |
| `combat.go` | 命中 CRT → 穿甲 → 毁伤 / 减员 / 压制（只算不判，不改状态） |
| `engine.go` | 回合骨架、C2 延迟、命令生命周期、事件流、混编乘数 `K` |
| `phases.go` / `phases_m3.go` | 四相位具体实现与 M3 电战/无人机/制空/拔雷达/胜负判定 |
| `sight.go` | 发现距离、三级可见性、滞后与过期 |
| `view.go` | 上帝视角 → 单方 State（按 R-1.4 裁迷雾；首帧全量地形行、其后 `changed_rows`） |
| `scenario.go` / `scenario_spec.go` | 内置 `RosterOrbat` 与自定义 ORBAT → 单位、想定初始区域与 `deployment` 摆位、四类剧本胜负判定 |
| `match.go` | 跑完整一局、计分与判定、`AfterTurn` 钩子、确定性复核快照 |

## 与 JS 参考实现的关系

`Dev/Exp_js` 是**可执行的规则说明书**：先在 JS 里把字段、边界情况、数值标定跑通，再搬到 Go。
防漂移措施：
- `internal/data/catalog_test.go` **逐字节比对**两份 `catalog.json`；
- `internal/sim/rng_test.go` 对齐 mulberry32 输出；
- `internal/orbat/orbat_test.go` 读取由 JS `validateOrbat` 生成的 65 组 `testdata/parity_cases.json` 对拍结果；
- `internal/replay` 测试验证录制不改 bot 视图、两次录制逐字节相同、篡改快照/命令均能被 `Verify` 抓出。

## 约定

- 地图不在这里手改：源文件在 [../Maps/](../Maps/)，正式副本由 `tools/atlas_index.py` 同步到 `Battle/Maps/`。自定义实验图可用 `--map-dir` 指定外部目录，回放文件会内嵌地图数据。
- 规则改动走 [../Docs/RULES.md](../Docs/RULES.md)，不在代码注释里另立一套。
- 本目录不进 `Battle/`，直到规则冻结。
