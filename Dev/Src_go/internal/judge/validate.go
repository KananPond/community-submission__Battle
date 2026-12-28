package judge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"firefight/internal/protocol"
)

// sanitizeOrders 用与引擎相同的协议校验器逐条筛命令：
// 合法命令保留，非法命令逐条丢弃并各记一条违规（R-8.3「丢弃而非整局作废」）。
func sanitizeOrders(payload *protocol.Orders, view *protocol.State, grid protocol.GridSize, turn int) (clean *protocol.Orders, frameViol *Violation, orderViols []Violation) {
	clean = &protocol.Orders{Orders: []protocol.Order{}}
	if payload == nil {
		return clean, frameViolation(turn, "Orders 为空"), nil
	}
	if v := payload.Version; v != nil && *v != protocol.ProtocolVersion {
		return clean, versionViolation(turn, *v), nil
	}
	if payload.Orders == nil {
		return clean, frameViolation(turn, "Orders 帧的 orders 必须是数组（收到 null / 缺字段 / 非数组）"), nil
	}
	for i, o := range payload.Orders {
		var ov *Violation
		clean, ov = appendCleanOrder(clean, o, i, view, grid, turn)
		if ov != nil {
			orderViols = append(orderViols, *ov)
		}
	}
	if payload.Version != nil {
		v := *payload.Version
		clean.Version = &v
	}
	return clean, nil, orderViols
}

// sanitizeRawOrders 按 RawMessage 保留逐条命令边界：一条命令字段类型错误只丢这一条，
// 不吞掉同帧其它合法命令。每帧只消费一条 stdout 行，坏帧在本回合返回空命令，下一行不会错位。
func sanitizeRawOrders(raw []byte, view *protocol.State, grid protocol.GridSize, turn int) (clean *protocol.Orders, frameViol *Violation, orderViols []Violation) {
	clean = &protocol.Orders{Orders: []protocol.Order{}}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return clean, frameViolation(turn, "Orders 帧必须是 JSON 对象"), nil
	}
	var version *int
	if vr, ok := obj["version"]; ok {
		tv := bytes.TrimSpace(vr)
		if len(tv) > 0 && !bytes.Equal(tv, []byte("null")) {
			var v int
			if err := json.Unmarshal(tv, &v); err != nil {
				return clean, frameViolation(turn, "Orders 帧头 version 必须是整数"), nil
			}
			version = &v
			if v != protocol.ProtocolVersion {
				return clean, versionViolation(turn, v), nil
			}
		}
	}
	or, ok := obj["orders"]
	trimmed := bytes.TrimSpace(or)
	if !ok || len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return clean, frameViolation(turn, "Orders 帧缺少 orders 数组（收到 null / 缺字段 / 非数组）"), nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil || items == nil {
		return clean, frameViolation(turn, "Orders 帧的 orders 必须是数组"), nil
	}

	for i, item := range items {
		var o protocol.Order
		if err := json.Unmarshal(item, &o); err != nil {
			p := fmt.Sprintf("$.orders[%d]", i)
			orderViols = append(orderViols, Violation{
				Turn: turn, Kind: ViolationInvalidOrder,
				Detail: fmt.Sprintf("丢弃第 %d 条命令（结构解析失败）：%s", i, err.Error()),
				Errors: []protocol.ValidationError{{Code: protocol.ErrType, Path: p, Message: err.Error()}},
			})
			continue
		}
		var ov *Violation
		clean, ov = appendCleanOrder(clean, o, i, view, grid, turn)
		if ov != nil {
			orderViols = append(orderViols, *ov)
		}
	}
	if version != nil {
		v := *version
		clean.Version = &v
	}
	return clean, nil, orderViols
}

func appendCleanOrder(clean *protocol.Orders, o protocol.Order, idx int, view *protocol.State, grid protocol.GridSize, turn int) (*protocol.Orders, *Violation) {
	candidate := make([]protocol.Order, len(clean.Orders)+1)
	copy(candidate, clean.Orders)
	candidate[len(clean.Orders)] = o
	res := protocol.ValidateOrders(&protocol.Orders{Orders: candidate}, view, grid)
	if res.OK {
		return &protocol.Orders{Version: clean.Version, Orders: candidate}, nil
	}
	return clean, &Violation{
		Turn: turn, Kind: ViolationInvalidOrder,
		Detail: fmt.Sprintf("丢弃第 %d 条命令（unit=%q type=%q）：%s", idx, o.Unit, o.Type, summarizeValidation(res.Errors)),
		Errors: res.Errors,
	}
}

func frameViolation(turn int, detail string) *Violation {
	return &Violation{Turn: turn, Kind: ViolationInvalidFrame, Detail: detail}
}

func versionViolation(turn int, got int) *Violation {
	v := frameViolation(turn, fmt.Sprintf("帧头 version=%d，应为 %d（R-9）", got, protocol.ProtocolVersion))
	v.Errors = []protocol.ValidationError{{
		Code: protocol.ErrVersion, Path: "$.version",
		Message: fmt.Sprintf("协议版本必须是 %d", protocol.ProtocolVersion),
	}}
	return v
}

func summarizeValidation(errs []protocol.ValidationError) string {
	if len(errs) == 0 {
		return "结构校验不通过"
	}
	limit := len(errs)
	if limit > 3 {
		limit = 3
	}
	parts := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		msg := errs[i].Message
		if errs[i].Path != "" {
			msg = errs[i].Path + "：" + msg
		}
		parts = append(parts, msg)
	}
	out := strings.Join(parts, "；")
	if len(errs) > limit {
		out += fmt.Sprintf(" 等共 %d 条错误", len(errs))
	}
	return out
}
