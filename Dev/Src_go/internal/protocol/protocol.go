// Package protocol 定义引擎与 bot 之间的 stdin/stdout JSON 协议。
//
// 约定：每行一条 JSON。
//   - 引擎 -> bot：回合状态 State
//   - bot -> 引擎：本回合命令 Orders
//
// 提供 State / Orders / 单位视图 / 命令类型等结构体、JSON 编解码、逐条校验与行长上限。
package protocol
