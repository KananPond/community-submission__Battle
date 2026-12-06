# /Docs —— 装备总表与友伤机制

本目录是「火力战（firefight）」的**权威数据与机制细则**目录，源头设计仍见 [Dev/Docs](../Dev/Docs/)。

| 文档 | 内容 |
|---|---|
| [EQUIPMENT.md](EQUIPMENT.md) | 中美俄**外贸型号**装备总表：平台层 / 班组层 / 武器层，含分级数值、置信度、出处 |
| [EQUIPMENT-VALIDATION.md](EQUIPMENT-VALIDATION.md) | 数据校验方法、交叉核对记录、差异与取舍、游戏/兵棋二手数据使用说明 |
| [SOURCES.md](SOURCES.md) | 装备与机制来源清单（官方、防务媒体、游戏/兵棋文档） |
| [FRIENDLY_FIRE.md](FRIENDLY_FIRE.md) | 友伤机制：七类触发源、公式、协议扩展、计分惩罚、算例、待标定 |

## 口径约定

1. **三方统一外贸**：中、美、俄一律取各自**外贸/对外军售型号**，不用本国自用最新型，力求同档。
2. **分级不伪精确**：数值按 `高 / 中 / 低` 置信度分级，穿深/防护用区间或取整，不假装精确到 mm。
3. **可校验**：每项至少一条来源；难以查证的用 War Thunder / World of Tanks / 《断剑》官方文档 /
   邓尼根《火力战》公开资料作为**二级依据**，并明确标注「游戏/兵棋推算」。
4. **已落库并可持续对账**：字段按 [Dev/Docs/EQUIPMENT.md](../Dev/Docs/EQUIPMENT.md) §1 的三层模型设计，
   已落到 [catalog.json](../Dev/Src_go/internal/data/catalog.json)（35 平台 / 9 班组 / 46 武器）。
   改动后跑 `node Dev/Exp_js/scripts/audit_catalog.mjs` 对账本目录的 EQUIPMENT.md——
   硬冲突必须为 0；`go test ./internal/data/` 会逐字节比对两份 catalog 副本，防止各自漂移。

> 数值用于兵棋平衡，不构成任何现实装备性能结论。
