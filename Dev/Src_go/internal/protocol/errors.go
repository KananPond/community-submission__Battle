package protocol

// 校验错误码与收集器。
//
// 结构错误用这里的 codes；对局内的命令拒绝用 Reject* 系列（R-9.4）。
const (
	ErrSchema       = "SCHEMA"
	ErrMissing      = "MISSING"
	ErrType         = "TYPE"
	ErrRange        = "RANGE"
	ErrEnum         = "ENUM"
	ErrDuplicate    = "DUPLICATE"
	ErrUnknownRef   = "UNKNOWN_REF"
	ErrNotAdjacent  = "NOT_ADJACENT"
	ErrVersion      = "VERSION"
	ErrOversize     = "OVERSIZE"
	ErrInconsistent = "INCONSISTENT"
)

// ValidationError 是一条校验错误。
type ValidationError struct {
	Code    string `json:"code"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

// Errors 收集校验错误。不返回 error——校验结果始终是数据，方便引擎批量回执。
type Errors struct {
	List []ValidationError
}

// Add 追加一条错误。
func (e *Errors) Add(code, path, message string) *Errors {
	e.List = append(e.List, ValidationError{Code: code, Path: path, Message: message})
	return e
}

// OK 表示没有错误。
func (e *Errors) OK() bool { return len(e.List) == 0 }

// Count 返回错误条数。
func (e *Errors) Count() int { return len(e.List) }

// Result 是校验的返回值。
type Result struct {
	OK     bool              `json:"ok"`
	Errors []ValidationError `json:"errors"`
}

// Result 汇总当前错误。
func (e *Errors) Result() Result {
	if e.OK() {
		return Result{OK: true, Errors: []ValidationError{}}
	}
	out := make([]ValidationError, len(e.List))
	copy(out, e.List)
	return Result{OK: false, Errors: out}
}

// check 是断言帮助函数：把常见检查写成一行，减少 validator 的噪音。
func check(cond bool, errs *Errors, code, path, message string) bool {
	if !cond {
		errs.Add(code, path, message)
	}
	return cond
}
