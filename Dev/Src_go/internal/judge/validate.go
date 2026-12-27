package judge

import (
	"fmt"
	"strings"

	"firefight/internal/protocol"
)

// sanitizeOrders 用与引擎相同的协议校验器逐条筛命令：
// 合法命令保留，非法命令逐条丢弃并各记一条违规（R-8.3「丢弃而非整局作废」）。
//
// 用「已保留命令 + 当前候选」做增量校验，这样命令 id 重复、同一单位两个主行动等
// 跨命令约束仍然按出现顺序生效，不会因为筛掉前面的坏命令而漏判后面的冲突。
func sanitizeOrders(payload *protocol.Orders, view *protocol.State, grid protocol.GridSize, turn int) (clean *protocol.Orders, frameViol *Violation, orderViols []Violation) {
	clean = &protocol.Orders{Orders: []protocol.Order{}}
	if payload == nil {
		return clean, &Violation{Turn: turn, Kind: ViolationInvalidFrame, Detail: "Orders 为空"}, nil
	}
	if payload.Version != nil && *payload.Version != protocol.ProtocolVersion {
		return clean, &Violation{
			Turn: turn, Kind: ViolationInvalidFrame,
			Detail: fmt.Sprintf("帧头 version=%d，应为 %d（R-9）", *payload.Version, protocol.ProtocolVersion),
			Errors: []protocol.ValidationError{{
				Code: protocol.ErrVersion, Path: "$.version",
				Message: fmt.Sprintf("协议版本必须是 %d", protocol.ProtocolVersion),
			}},
		}, nil
	}
	if payload.Orders == nil {
		return clean, &Violation{Turn: turn, Kind: ViolationInvalidFrame, Detail: "Orders 帧缺少 orders 数组（收到 null / 缺字段 / 非数组）"}, nil
	}

	for i := range payload.Orders {
		candidate := make([]protocol.Order, len(clean.Orders)+1)
		copy(candidate, clean.Orders)
		candidate[len(clean.Orders)] = payload.Orders[i]
		res := protocol.ValidateOrders(&protocol.Orders{Orders: candidate}, view, grid)
		if res.OK {
			clean.Orders = candidate
			continue
		}
		o := payload.Orders[i]
		detail := fmt.Sprintf("丢弃第 %d 条命令（unit=%q type=%q）：%s", i, o.Unit, o.Type, summarizeValidation(res.Errors))
		orderViols = append(orderViols, Violation{
			Turn: turn, Kind: ViolationInvalidOrder, Detail: detail, Errors: res.Errors,
		})
	}
	if payload.Version != nil {
		v := *payload.Version
		clean.Version = &v
	}
	return clean, nil, orderViols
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
