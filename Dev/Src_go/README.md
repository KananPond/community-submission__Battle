# Dev/Src_go · 火力战引擎

Go 工程，`Battle/` 冻结版的代码来源。

**当前进度**：M2 模拟核心、M3 v0.12 规则草案机制、**M4 Go ORBAT 与两档基准 bot**、**M5 回放记录/确定性复核/单文件 HTML 可视化**已落地。
规则仍为 v0.12 草案；`internal/judge` 判罚链与 `rate` 天梯入口未接，ORBAT 中预算/单类上限等 TBD 值待 M7 标定。M5 按本轮决议**不含视频导出**。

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
go test ./...                                  # 全量测试（含 65 组 ORBAT 与 JS 对拍、回放重算）
```

接自己的 bot（子进程，stdin/stdout 逐行 JSON）：

```bash
go build -o mybot.exe ./workspace/bot
go run ./cmd/arena run --bot-blue ./mybot.exe --turns 60
```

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

无第三方 Go 依赖，Go ≥ 1.21 即可。

## 目录

| 路径 | 内容 | 状态 |
|---|---|---|
| `cmd/arena/` | 命令行入口：`run` / `replay` / `check` / `list` / `data` | 已实现 |
| `internal/sim/` | 确定性模拟核心、ORBAT 场景装配、混编 `K`、`MatchInput.AfterTurn` 对局挂钩 | **已实现** |
| `internal/protocol/` | 引擎 ↔ bot 的 stdin/stdout JSON 协议与字段校验 | **已实现** |
| `internal/data/` | 装备目录（平台 / 班组 / 武器三层，逐条带置信度与出处） | **已实现** |
| `internal/bots/` | `SimpleBot` + M4 基准 medium/strong + 子进程 bot 适配器（带超时与帧对齐） | **已实现** |
| `internal/orbat/` | ORBAT 解析、编译、限额/编组/强制要素校验、混编乘数；65 组与 JS 对拍用例 | **已实现** |
| `internal/replay/` | 自包含回放录制/存取、防篡改哈希与 Orders 重算复核、单文件 HTML/SVG viewer | **已实现（不含视频导出）** |
| `internal/judge/` | 跑 bot 进程判罚、超时/崩溃裁决、用时统计与仲裁 | 待接（进程适配器在 `bots`，重算复核可复用 `replay.Verify`） |
| `internal/rating/` | Glicko-2 天梯评分（包实现与 `rate` CLI 均未做） | 桩 |
| `workspace/` | 选手包（规则链接、模板 bot、调试图、交卷目录） | 模板 bot 可用 |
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
| `scenario.go` | 内置 `RosterOrbat` 与自定义 ORBAT → 单位，进场区确定性摆位 |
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
