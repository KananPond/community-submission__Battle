# Dev/Src_go · 火力战引擎

Go 工程，`Battle/` 冻结版的全部代码来源。

**M3 规则草案机制已落地**：`go run ./cmd/arena run --turns 60` 能打满一局（3 阶段 × 20），
20 张地图 × 3 组对阵全部零失败。移植基准是 `Dev/Exp_js`（同种子下的
60 局统计几乎重合：平均射击 95 vs 92、击毁 13 vs 13、胜负 31:29 vs 29:31）。

> 规则见 [../Docs/RULES.md](../Docs/RULES.md)（v0.12 草案）· 设计见 [../Docs/DESIGN.md](../Docs/DESIGN.md) · 计划见 [../PLAN.md](../PLAN.md)

## 跑起来

```bash
cd Dev/Src_go
go build ./...

go run ./cmd/arena check                 # 自检：装备目录 + 20 张地图 + 协议往返 + 跑三回合
go run ./cmd/arena run                   # 打一局（c01，CN vs RU，12 回合）
go run ./cmd/arena run --turns 60 --verbose   # 打满 3 阶段并逐条打印交火
go run ./cmd/arena run --map c11-litol --blue US --red CN --seed 7
go test ./...                            # 62 项测试
```

接自己的 bot（子进程，stdin/stdout 逐行 JSON）：

```bash
go build -o mybot.exe ./workspace/bot
go run ./cmd/arena run --bot-blue ./mybot.exe --turns 60
```

无第三方依赖，Go ≥ 1.21 即可。

## 目录

| 路径 | 内容 | 状态 |
|---|---|---|
| `cmd/arena/` | 命令行入口：`run` / `check` / `list` / `data` | 已实现 |
| `internal/sim/` | 确定性模拟核心：六角地图、四相位、战斗、压制、LOS、侦察、C2、场景装配、对局与计分 | **已实现** |
| `internal/protocol/` | 引擎 ↔ bot 的 stdin/stdout JSON 协议与字段校验 | **已实现** |
| `internal/data/` | 装备目录（35 平台 / 9 班组 / 46 武器，逐条带置信度与出处） | **已实现** |
| `internal/bots/` | 进程内参考 bot + 子进程 bot 适配器（带超时与帧对齐） | **已实现** |
| `internal/judge/` | 跑 bot 进程、协议校验、超时、确定性复核 | 待接（复用 `bots` 与 `sim`） |
| `internal/orbat/` | 编制解析与校验（预算、上限、强制要素、混编惩罚） | 桩（当前用 `sim` 内置的同档编成） |
| `internal/rating/` | Glicko-2 天梯评分 | 桩 |
| `internal/replay/` | 回放记录与重放 | 桩（事件流已就绪，可直接落盘） |
| `workspace/` | 选手包（规则链接、模板 bot、5 张调试图、交卷目录） | 模板 bot 可用 |
| `tournament/` | 赛程与配置 | 配置就绪 |

### sim 内部怎么分的

| 文件 | 职责 |
|---|---|
| `tuning.go` | **全部可调数字的唯一住处**，每个数标 RULES 条款与标定状态。调平衡只改这一个文件 |
| `rng.go` | mulberry32，与 JS 参考实现逐位一致（有对拍测试） |
| `map.go` | 地形 / 掩体 / 移动代价 / LOS / A* / 方位角与射界 |
| `combat.go` | 命中 CRT → 穿甲 → 毁伤 / 减员 / 压制（只算不判，不改状态） |
| `engine.go` | 回合骨架、C2 延迟、命令生命周期、事件流 |
| `phases.go` | 四相位具体实现（直射 / 移动+机会射击 / 压制混战 / 间瞄） |
| `sight.go` | 发现距离、三级可见性、滞后与过期 |
| `view.go` | 上帝视角 → 单方 State（按 R-1.4 裁迷雾） |
| `scenario.go` | 地图 + 编成 → 单位，进场区确定性摆位 |
| `match.go` | 跑完整一局、阶段计分（R-7.2）、逐帧快照 |

## 与 JS 参考实现的关系

`Dev/Exp_js` 是**可执行的规则说明书**：先在那里把字段、边界情况、数值标定跑通，
再按验证过的逻辑搬到这里。两条约束保证两边不会走散：

- `internal/data/catalog_test.go` 做**逐字节比对**，`catalog.json` 与 JS 那份不一致就直接失败；
- `internal/sim/rng_test.go` 对齐 mulberry32 的前 8 个输出，保证同种子的随机序列一致。

移植时踩过的坑：`Math.imul(t ^ (t >>> 7), t | 61)` 里的 `t ^` 漏掉，RNG 就完全走偏——
所以这两个对拍测试不是形式，是当初真出过的事。

## 约定

- 地图不在这里手改：源文件在 [../Maps/](../Maps/)，正式副本由 `tools/atlas_index.py` 同步到 `Battle/Maps/`。
- 规则改动走 [../Docs/RULES.md](../Docs/RULES.md)，不在代码注释里另立一套。
- 本目录不进 `Battle/`，直到规则冻结。
