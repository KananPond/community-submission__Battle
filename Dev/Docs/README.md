# 设计文档索引

本目录汇总「火力战（firefight）」的已锁定设计与调研出处，作为后续规则编写与引擎实现的依据。

| 文档 | 内容 |
|---|---|
| [RULES.md](RULES.md) | **比赛规则草案 v0.12**（未冻结，冻结后以 v1.0 移入 `Battle/`） |
| [DESIGN.md](DESIGN.md) | 总设计：定位、参考、锁定参数、回合流程、战斗、编制、评分、技术栈、待标定 |
| [EQUIPMENT.md](EQUIPMENT.md) | 装备体系：三层数据模型与三方外贸口径（型号总表见 [`/Docs/EQUIPMENT.md`](../../Docs/EQUIPMENT.md)） |
| [SOURCES.md](SOURCES.md) | 规则 / 编制 / 工程来源汇总（装备与机制来源见 [`/Docs/SOURCES.md`](../../Docs/SOURCES.md)） |
| [DRAFT-CONFLICTS.md](DRAFT-CONFLICTS.md) | 规则草案（现代战争 DLC）↔ RULES / 引擎现状的冲突清单：决议见 §0.5 / §0.6，落地状态见 §0.7 |

> 装备总表（中美俄外贸型号）与友伤机制细则已迁至仓库根目录 [`/Docs`](../../Docs/)：
> [EQUIPMENT.md](../../Docs/EQUIPMENT.md)、[EQUIPMENT-VALIDATION.md](../../Docs/EQUIPMENT-VALIDATION.md)、
> [FRIENDLY_FIRE.md](../../Docs/FRIENDLY_FIRE.md)。

## 规则落到哪了

| 实现 | 位置 | 用途 |
|---|---|---|
| JS 参考实现 | [../Exp_js/](../Exp_js/) | **可执行的规则说明书**：改一行就见效，用来试错、标定、验证语义自洽 |
| Go 交付实现 | [../Src_go/](../Src_go/) | 按 JS 验证过的逻辑重写，`go run ./cmd/arena run --turns 60` 能打满一局 |

两边在同一份 `catalog.json`、同一套六角几何、同一个 mulberry32 种子上对齐；
`go test ./internal/data/` 与 `go test ./internal/sim/` 里有专门的防漂移对拍。

> 状态：规则与数值仍在标定。**引擎能跑不等于数值平衡**——`tuning.js` / `tuning.go` 里标 `TBD` 的那些数还会变。
