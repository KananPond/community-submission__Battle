# Battle · 正式发布区

> **这里只放已冻结的产物。** 未定稿的规则、引擎、选手包一律在 [Dev/](../Dev/) 里迭代，冻结后才移进来。
> 开发入口：[Dev/Src_go/](../Dev/Src_go/)（Go 工程）、[Dev/Docs/RULES.md](../Dev/Docs/RULES.md)（规则草案）。

## 当前内容

| 路径 | 内容 | 来源 |
|---|---|---|
| `Maps/` | 20 张真实地形地图（json 地形数据 + 带初始区域/进攻轴线的 svg 预览 + 索引页），已写入四类冷战推演想定与战斗目标 | 由 [Dev/Maps/](../Dev/Maps/) 经 `tools/apply_scenarios.py` / `tools/atlas_index.py` 同步生成，**勿手改** |
| `bots/` `results/` `tools/` `docs/` | 发布期目录骨架，暂空 | — |

## 发布进度说明

M1–M7 的工程能力（协议 v2 与规则草案机制、`internal/judge` 判罚与确定性复核、ORBAT 与混编、两档基准 bot、回放与 HTML viewer、Glicko-2 天梯、上下半场赛制与自测积分平台、想定与 `deployment.json` 自选部署）已在开发线落地，代码位于 `Dev/Src_go/` 与仓库根的 `裁判台/`。

但按“**未定稿不进 `Battle/`**”的原则，迁入条件仍未满足：
1. 比赛规则仍为 **v0.12 草案**，未冻结为 v1.0；
2. ORBAT 预算、单回合限时与违规上限等数值仍待标定。

M8 正式选手包打包与首场试跑尚未执行。因此正式引擎、规则文件与选手包目前仍留在 `Dev/`，本目录现阶段只发布已同步的地图正式副本。

## 待填充（冻结后迁入）

| 项 | 当前所在 | 迁入条件 | 当前进度 |
|---|---|---|---|
| 比赛规则 `RULES.md` | [Dev/Docs/RULES.md](../Dev/Docs/RULES.md) | 规则冻结为 v1.0、数值标定完成 | v0.12 草案迭代中 |
| 引擎与 `arena` | [Dev/Src_go/](../Dev/Src_go/) | 规则冻结 v1.0、数值标定完成 | M3–M7 功能（含 `internal/judge`、`arena judge`、`arena preflight`，裁判台已统一接入 `arena judge`）已在开发线落地；规则仍为草案 |
| 选手包 `workspace/` | [Dev/Src_go/workspace/](../Dev/Src_go/workspace/) | 规则冻结 v1.0（协议 v2 已定型） | 模板 bot 可用，暂在 `Dev/Src_go/workspace/` |
| 赛程与裁判台工具 | [Dev/Src_go/tournament/](../Dev/Src_go/tournament/) 与 [裁判台/](../裁判台/) | 规则冻结 v1.0 后随正式包一并发布 | M7 上下半场、自测平台与三保险存储已跑通 |

## 地图

20 张图取自真实地理数据（德国黑森 / 弗兰肯 / 勃兰登堡、波兰西里西亚 / 大波兰、捷克波希米亚），
5 张调试图 `d01`–`d05` + 15 张比赛图 `c01`–`c15`。每张图带 `center` 与 `bbox`（WGS-84），可在地图服务上校验。
索引见 [Maps/index.html](Maps/index.html) 与 [Maps/CATALOG.md](Maps/CATALOG.md)。
