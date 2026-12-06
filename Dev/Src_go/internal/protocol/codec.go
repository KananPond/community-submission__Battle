package protocol

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// 线格式编解码：stdin/stdout 逐行 JSON（R-8.4）。
//
// 约定：
//   - 一行为一条完整 JSON，UTF-8、无 BOM；
//   - 单行不超过 MaxLineBytes；
//   - 解码容忍行尾的 \n / \r\n，但不容忍行内换行。

// ErrTooLong 表示单行超过上限。
var ErrTooLong = errors.New("单行超过长度上限（R-8.4）")

// ErrEmptyLine 表示读到了空行。
var ErrEmptyLine = errors.New("空行不是合法消息")

// EncodeLine 序列化一条消息。不带换行——写 stdout 时由调用方补 `\n`。
func EncodeLine(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	// 关掉 HTML 转义，避免把 < > & 写成 \u003c 之类，减少与参考实现的差异。
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	out := bytes.TrimRight(buf.Bytes(), "\n")
	if len(out) > MaxLineBytes {
		return nil, fmt.Errorf("%w：%d 字节", ErrTooLong, len(out))
	}
	return out, nil
}

// DecodeLine 解析一行 JSON。返回结构化结果而不是 error 包装，
// 方便 judge 记录违规（nil data + 具体错误）。
func DecodeLine(line []byte) (json.RawMessage, error) {
	line = bytes.TrimPrefix(line, []byte{0xEF, 0xBB, 0xBF}) // BOM
	line = bytes.TrimRight(line, "\r\n")
	if len(bytes.TrimSpace(line)) == 0 {
		return nil, ErrEmptyLine
	}
	if len(line) > MaxLineBytes {
		return nil, ErrTooLong
	}
	if bytes.ContainsAny(line, "\n\r") {
		return nil, errors.New("一行的中间出现了换行，说明 JSON 被折断")
	}
	if !json.Valid(line) {
		var probe any
		if err := json.Unmarshal(line, &probe); err != nil {
			return nil, fmt.Errorf("JSON 解析失败：%w", err)
		}
	}
	out := make([]byte, len(line))
	copy(out, line)
	return json.RawMessage(out), nil
}

// LineReader 从流里逐行读消息，跳过空行，并强制单行上限。
type LineReader struct {
	sc  *bufio.Scanner
	err error
}

// NewLineReader 构造一个行读取器。缓冲区上限对齐 MaxLineBytes。
func NewLineReader(r io.Reader) *LineReader {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), MaxLineBytes)
	return &LineReader{sc: sc}
}

// Next 返回下一条非空行（已去掉行尾换行符）。读完或出错时返回 ok=false。
func (lr *LineReader) Next() ([]byte, bool) {
	for lr.sc.Scan() {
		line := lr.sc.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		out := make([]byte, len(line))
		copy(out, line)
		return out, true
	}
	lr.err = lr.sc.Err()
	return nil, false
}

// Err 返回读流过程中的错误（含超长行）。
func (lr *LineReader) Err() error {
	if errors.Is(lr.err, bufio.ErrTooLong) {
		return ErrTooLong
	}
	return lr.err
}

// EncodeState 是 State 的便捷序列化。
func EncodeState(s *State) ([]byte, error) { return EncodeLine(s) }

// DecodeState 是 State 的便捷反序列化。
func DecodeState(line []byte) (*State, error) {
	raw, err := DecodeLine(line)
	if err != nil {
		return nil, err
	}
	var s State
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("State 解析失败：%w", err)
	}
	return &s, nil
}

// DecodeOrders 是 Orders 的便捷反序列化。
func DecodeOrders(line []byte) (*Orders, error) {
	raw, err := DecodeLine(line)
	if err != nil {
		return nil, err
	}
	var o Orders
	if err := json.Unmarshal(raw, &o); err != nil {
		return nil, fmt.Errorf("Orders 解析失败：%w", err)
	}
	return &o, nil
}
