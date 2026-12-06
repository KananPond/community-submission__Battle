# Battle · 正式发布区

> **这里只放已冻结的产物。** 未定稿的规则、引擎、选手包一律在 [Dev/](../Dev/) 里迭代，冻结后才移进来。
> 开发入口：[Dev/Src_go/](../Dev/Src_go/)（Go 工程）、[Dev/Docs/RULES.md](../Dev/Docs/RULES.md)（规则草案）。

## 当前内容

| 路径 | 内容 | 来源 |
|---|---|---|
| `Maps/` | 20 张真实地形地图（json 地形数据 + svg 预览 + 索引页） | 由 [Dev/Maps/](../Dev/Maps/) 同步生成，**勿手改** |
| `bots/` `results/` `tools/` `docs/` | 发布期目录骨架，暂空 | — |

> 引擎已能打完整一局（M2 验收通过），但仍在 `Dev/Src_go/` 迭代，等规则冻结、M3 裁判链打通后再迁入这里。

## 待填充（冻结后迁入）

| 项 | 当前所在 | 迁入条件 |
|---|---|---|
| 比赛规则 `RULES.md` | [Dev/Docs/RULES.md](../Dev/Docs/RULES.md) | 规则冻结为 v1.0、数值标定完成 |
| 引擎与 `arena` | [Dev/Src_go/](../Dev/Src_go/) | **M2 已通过**；待 M3（裁判与 bot 判罚）验收 |
| 选手包 `workspace/` | [Dev/Src_go/workspace/](../Dev/Src_go/workspace/) | 协议冻结（M1，已具备）+ 规则冻结 |
| 赛程配置 | [Dev/Src_go/tournament/](../Dev/Src_go/tournament/) | M7 赛事跑通 |

## 地图

20 张图取自真实地理数据（德国黑森 / 弗兰肯 / 勃兰登堡、波兰西里西亚 / 大波兰、捷克波希米亚），
5 张调试图 `d01`–`d05` + 15 张比赛图 `c01`–`c15`。每张图带 `center` 与 `bbox`（WGS-84），可在地图服务上校验。
索引见 [Maps/index.html](Maps/index.html) 与 [Maps/CATALOG.md](Maps/CATALOG.md)。
