简体中文 | [English](README.en.md)

# 社区投稿__Battle · 火力战（firefight）

社区自建「AI 算法对抗大赛」的工程仓库：LLM 限时用 Go 研发 bot，bot 与 bot 在确定性营级战术兵棋中对战，赛后用 Glicko-2 出天梯图。

> 当前状态：**M3 规则草案机制与裁判链已落地**（Go 与 JS 双实现，规则仍为 v0.12 草案）；**M4 编制与基准 bot、M5 回放与 HTML 回放器、M6 Glicko-2 天梯图、M7 上下半场赛制与本地自测平台已完成**（M5 本轮不含视频导出）。
> 开发在 `Dev/`；`Battle/` 是正式发布区，只放已冻结的产物。

## 一句话说明

LLM 限时（建议 90~120 分钟）编写一个 Go 程序作为 bot，通过 stdin/stdout 逐行 JSON 与引擎通信，指挥一个现代营级战斗队在 15km×15km 六角战场上打 **WEGO 同时回合**的战术兵棋；bot 对 bot 交战，而不是让模型亲自下场。

## 仓库分区

**`Dev/` 是开发区，`Battle/` 是发布区。** 未定稿的东西不进 `Battle/`。

| 路径 | 内容 | 状态 |
|---|---|---|
| [`Dev/`](Dev/) | 开发区，当前开发主要在这里 | 活跃 |
| [`Dev/Src_go/`](Dev/Src_go/) | Go 工程：**四相位引擎 + 协议 + 装备数据 + 选手包** | 能对局 |
| [`Dev/Exp_js/`](Dev/Exp_js/) | JS 参考实现：协议 + 装备数据 + **可跑完一局的四相位引擎** | 能对局 |
| [`Dev/Docs/`](Dev/Docs/) | 设计、规则草案、装备口径、实施计划 | 迭代中 |
| [`Dev/Maps/`](Dev/Maps/) | 20 张真实地形地图源文件（可手改） | 已定 |
| [`Docs/`](Docs/) | 对外细则：外贸装备总表与校验、友伤机制 | 已定 |
| [`Battle/`](Battle/) | **正式发布区**：已冻结的产物 | 仅地图已发布，其余待 v1.0 冻结 |
| `Battle/Maps/` | 地图正式副本（含想定与初始区域，由 `Dev/Maps/` 同步，勿手改） | 已定 |
| `Battle/bots/` `results/` `tools/` `docs/` | 发布期目录骨架 | 空 |
| `Dev/Src_go/workspace/` | 选手包（模板 bot、5 张调试图、交卷目录） | 模板可用（暂在 Dev） |
| [`裁判台/`](裁判台/) | M7 裁判台 GUI/CLI、上下半场流程、自测积分平台、三保险存储 | 已跑通（M7） |
| `tools/` | 地图集构建与 20 图推演想定生成/叠加同步脚本（纯标准库可重放想定） | 可用 |

## 核心设定（已锁定）

| 项 | 定稿 |
|---|---|
| 规模 | 营级：3~4 机动连 + 火力支援连 + 营部 |
| 单位阶层 | 班/车/炮（基层）+ 排/连（可上图；行军/战斗两态） |
| 最低单位 | 步兵班 6 人（武器编成可选；重创解体为战斗小组） |
| 地图 | 六角 100m，150×150（15km×15km） |
| 结算 | WEGO 同时回合，bot 对所有单位下单，含命令延迟（C2） |
| 编制 | 全赛一套 `orbat.json`；预算 + 单类上限 + 强制要素 |
| 装备 | 真实装备数据（中美俄**均用各自外贸型号**），分级 + 置信度 + 出处 |
| 友伤 | 七类触发源 + 预警/授权 + 计入敌方歼敌分 |
| 国籍 | 允许混编，代价为全局战备乘数 |
| 空中 | 离场空袭 + 无人机；地面防空可拦截 |
| 评分 | Glicko-2 天梯图 |
| 技术栈 | Go |

## 快速开始

```bash
cd Dev/Src_go
go build ./...

go run ./cmd/arena check                  # 自检：装备目录 + 20 张地图 + 协议往返 + 跑三回合
go run ./cmd/arena run --turns 60         # 打满 3 阶段（3×20）
go run ./cmd/arena judge --turns 20 --report judge-report.json --record replay.json --result-json result.json
go run ./cmd/arena preflight --bot ./mybot --map-pool d01 --out admission.json  # 交卷准入预检（0=通过 / 3=不合格 / 2=环境异常）
go test ./...                             # 全量测试（Go 1.25+，含 Linux 进程组与回放重算）

# 自定义编制、基准档位与回放（离线单文件 HTML viewer）
go run ./cmd/arena run --orbat-blue my-blue.json --blue-level strong --turns 40 --record replay.json
go run ./cmd/arena replay --in replay.json --html replay.html --verify

# M6：输出单局结果并汇总 Glicko-2 天梯图（默认 R-1.5 小系列 + S/A/B/C 分位）
go run ./cmd/arena run --blue-name botA --red-name botB --turns 40 --result-json results/r1.json
go run ./cmd/arena rate --in results --out-dir ladder-out
```

M7 上下半场赛事（以下命令在**仓库根目录**执行）：

- **Linux / macOS 入口**：有图形界面可用 `./裁判台/裁判台.sh`（或 ASCII 别名 `./裁判台/referee-desk.sh`）；无显示器服务器无需 tkinter，直接走下面的无头 CLI。Linux GUI 需 `python3-tk`（Ubuntu/Debian：`sudo apt install python3-tk`）；无显示器的自动化 GUI 检查可用 `xvfb-run -a ./裁判台.sh --selftest`。
- **Windows 入口**：双击 `裁判台/裁判台.bat`，或 `py -3 -X utf8 裁判台/referee_desk.py ...`。

```bash
# Linux / macOS 用 ./裁判台/裁判台.sh 或 python3 -X utf8 裁判台/referee_desk.py（下面以脚本为例）
./裁判台/裁判台.sh --help
./裁判台/裁判台.sh --init <比赛根>
./裁判台/裁判台.sh --selfcheck <选手工作区>
./裁判台/裁判台.sh --run-half <比赛根> 1 --models firefight@modelA
./裁判台/裁判台.sh --issue-half2 <比赛根>
./裁判台/裁判台.sh --verify <比赛根>
python3 -m unittest discover -s 裁判台 -p 'test*.py'
python3 -m unittest tools/test_atlas_index.py
python3 -X utf8 裁判台/test_m7_e2e.py   # 含 .sh 直接执行、preflight 与崩溃判罚的真实端到端验收
```

**选手包内的 Linux 脚本**：发卷时除了 Windows 的 `.cmd`，还会生成带可执行权限（`0755`）和 LF 行尾的 `本地对局.sh` 与下半场的 `对战平台.sh`，可直接 `./本地对局.sh`、`./对战平台.sh status` 执行，也支持 `bash 脚本.sh`。仓库 [.gitattributes](.gitattributes) 固定 `.sh` 为 LF、`.cmd`/`.bat` 为 CRLF，避免跨平台 clone 后 Bash 语法损坏。

> M7 赛制要点：两个半场都必须**所有已登记选手收卷封存后才能开赛**，但收齐后裁判台可**只勾选某一个模型只比其上半场或下半场切片**（自动复用已冻结对局，与一次全员跑完全等价）；下半场模型拿到上半场排名和按排名分配的自测积分，在本地对战平台自选对手（其他模型的上半场封存 bot）与轮次（单局回合数）自测（纯 CLI 或 `--debug` 本地 WebUI），自测返回全程结果与选手包回放器可读的回放 JSON。总分 = `w1·S下 + w2·(S下−S上)`（默认 0.8 / 0.2）。成绩采用 **SQLite + 原始 JSON + SHA-256** 三保险。详见 [Dev/PLAN.md](Dev/PLAN.md) 的 M7 章节。
>
> **推演想定与自选部署**：全部 20 张地图（15 比赛图 + 5 调试图）都配了参考真实冷战计划与真实地理位置制定的**推演想定**，分**争夺、攻守、反击、突破-阻截**四类；每份想定规定画在地图 SVG 上的蓝/红**初始区域多边形**和**战斗目标**（含攻守初始归属与想定胜负条件）。模型赛前通过交 **`deployment.json`** 在己方初始区域内自选每个单位的初始落位（可用 `arena scenario` 查多边形、单位 ID 并预校验；不交或部分未填由引擎在区域内自动摆位）。规则口径见 [Dev/Docs/RULES.md](Dev/Docs/RULES.md) R-1.3 / R-1.5 / R-7.2。

赛前自选部署（`deployment.json`）可在 `Dev/Src_go` 下用 `arena scenario` 查询与离线预校验，再交给 `arena run` 或对局/自测流程使用：

```bash
cd Dev/Src_go
go run ./cmd/arena scenario --map d01-demerthin                                # 查询想定、初始区域多边形、单位 ID 与 deployment schema
go run ./cmd/arena scenario --map d01-demerthin --deployment-blue deploy.json  # 离线校验蓝方部署文件（合法输出 ok:true）
go run ./cmd/arena run --map d01-demerthin --deployment-blue deploy.json --turns 60 --record replay.json
go run ./cmd/arena replay --in replay.json --verify --html replay.html         # 回放已固化开局坐标，无需外部部署文件即可复核
```

### 当前完成度与已知边界

- **已实现（Go 与 JS 双端对齐）**：协议 v2 与 M3 规则草案机制（目标指示、电战、无人机、战机池与制空、多路径胜负，同种子逐字节可复现）；M3 裁判链 `internal/judge` 与 `arena judge`（独立子进程监督、逐条协议校验、超时/崩溃/违规判罚、同种子双跑复核与归责、机器可读报告）并通过测试；M4 ORBAT 校验/编译与混编惩罚、两档基准 bot；M5 自包含回放、SHA-256 防篡改复核与单文件 HTML viewer（按决议不含视频导出）；M6 Glicko-2 天梯（`arena rate`、小系列、S/A/B/C 分档与跨轮续算）；M7 想定胜负与初始区域、`deployment.json` 自选部署及裁判台上下半场与自测平台。
- **尚未完成 / 未冻结**：比赛规则仍为 **v0.12 草案**（未冻结 v1.0），超时/违规上限与 ORBAT 预算等部分数值暂用 TBD 默认值；M7 裁判台正式局与自测局已统一走 `arena judge`（`J-VOID` 不计分、自测退分），自检接入 `arena preflight`；正式规则与选手包尚未迁入 `Battle/`，M8 发布打包与首场试跑尚未执行（发布区现状见 [Battle/README.md](Battle/README.md)）。详见 [Dev/Src_go/README.md](Dev/Src_go/README.md) 与 [Dev/PLAN.md](Dev/PLAN.md)。

## 文档入口

| 文档 | 内容 |
|---|---|
| [Dev/Docs/RULES.md](Dev/Docs/RULES.md) | 比赛规则（**v0.12 草案**，未冻结） |
| [Dev/Docs/DESIGN.md](Dev/Docs/DESIGN.md) | 总设计：为什么这么定 |
| [Dev/PLAN.md](Dev/PLAN.md) | M0~M8 里程碑与当前进度 |
| [Dev/Docs/EQUIPMENT.md](Dev/Docs/EQUIPMENT.md) | 装备体系与外贸口径 |
| [Docs/EQUIPMENT.md](Docs/EQUIPMENT.md) | 中美俄外贸装备总表 |
| [Docs/FRIENDLY_FIRE.md](Docs/FRIENDLY_FIRE.md) | 友伤机制完整规则 |

## 参与方式

本仓库面向社区投稿。规则冻结（v1.0）后，选手包会发布到 `Battle/workspace/`，参赛者按包内规则与模板实现自己的 bot，提交至 `Battle/bots/`。**在此之前请勿据此备赛**，规则仍在 `Dev/Docs/RULES.md` 迭代。

## 开源协议

本项目采用 [MIT License](LICENSE)。
