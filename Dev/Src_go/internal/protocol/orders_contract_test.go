package protocol

import "testing"

func TestOrdersRequireArrayAcrossJSONForms(t *testing.T) {
	for _, raw := range []string{`{}`, `{"orders":null}`, `{"orders":"move"}`} {
		o, err := DecodeOrders([]byte(raw))
		if err != nil {
			continue // 非数组字段在 JSON 类型层被拒绝同样合法
		}
		if res := ValidateOrders(o, nil, DefaultGrid); res.OK {
			t.Fatalf("ValidateOrders 应拒绝非数组 orders：%s", raw)
		}
	}
	o, err := DecodeOrders([]byte(`{"version":2,"orders":[]}`))
	if err != nil || !ValidateOrders(o, nil, DefaultGrid).OK {
		t.Fatalf("空数组是合法空命令：err=%v o=%+v", err, o)
	}
}
