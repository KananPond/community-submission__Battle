// Package judge 负责运行 bot 进程、校验协议、限制用时并做确定性复核。
//
// 借鉴 war-of-desert：bot 以独立进程运行，stdin/stdout JSON 通信，
// 超时/崩溃按规则判罚（RULES §8），同种子对局应得到逐字节一致的结果。
//
// 判罚口径（与 Dev/Docs/RULES.md §8 对齐）：
//   - 单回合超时（R-8.3）：终止 bot 进程；本回合及后续回合命令作废，单位原地待机，对局照常结算。
//   - 进程崩溃 / 非零退出 / 对局中途提前退出（R-8.3）：判负。
//   - 输出非法 JSON / 越界命令 / 引用不存在的单位（R-8.3）：丢弃该条命令并记一次违规；
//     累计违规超过上限（R-8.3 / §10 待标定，这里给暂定默认值）判负。
//   - 非法命令逐条丢弃而保留同帧合法命令——不会因单个 bug 让整帧作废。
//   - 确定性复核（R-8.5）：固定种子用全新 bot 重跑一次；两次不一致则按首差异帧的
//     命令差异归责到具体一方（或双方），引擎自身重算不一致记为引擎问题并判 void。
//   - stderr 只收集尾部用于诊断，不参与任何判定（R-8.4）。
package judge

import (
	"time"

	"firefight/internal/protocol"
	"firefight/internal/replay"
)

// ReportVersion 是裁判报告 JSON 的格式版本。
const ReportVersion = 1

// 判罚码（SideStats.ForfeitCode / Penalty.Code）。
const (
	CodeStartup        = "STARTUP"        // 启动/交卷失败（R-8.2 类同判负）
	CodeCrash          = "CRASH"          // 进程崩溃、非零退出或提前退出（R-8.3）
	CodeViolations     = "VIOLATIONS"     // 累计违规超限（R-8.3）
	CodeNondeterminism = "NONDETERMINISM" // 两跑结果不一致（R-8.5）
)

// 最终判定码（FinalVerdict.Verdict）。
const (
	VerdictForfeit = "J-FORFEIT" // 单方判罚，对手胜
	VerdictNondet  = "J-NONDET"  // 单方非确定性，对手胜
	VerdictVoid    = "J-VOID"    // 双方判罚或引擎问题，由组织方裁定重赛
)

// SideVoid 是双方判罚/引擎异常时的胜者占位。
const SideVoid = "void"

// 违规类型（Violation.Kind）。
const (
	ViolationInvalidJSON  = "invalid_json"
	ViolationEmptyLine    = "empty_line"
	ViolationLineTooLong  = "line_too_long"
	ViolationInvalidFrame = "invalid_frame"
	ViolationInvalidOrder = "invalid_order"
	ViolationExtraOutput  = "extra_output"
	ViolationPlanError    = "plan_error"
)

// DefaultMaxViolations 是暂定默认违规上限；RULES §10 第 22 项标【待标定】，冻结前随标定复核。
const DefaultMaxViolations = 10

// DefaultTurnTimeout 是暂定默认单回合限时；RULES §10 第 22 项标【待标定】。
const DefaultTurnTimeout = 8 * time.Second

// Policy 是裁判策略（判罚参数）。
type Policy struct {
	TurnTimeout   time.Duration
	MaxLineBytes  int
	MaxViolations int
	Rerun         bool
}

// DefaultPolicy 返回缺省策略：8s 回合限时、协议行上限、10 次违规上限、开启复核。
func DefaultPolicy() Policy {
	return Policy{
		TurnTimeout:   DefaultTurnTimeout,
		MaxLineBytes:  protocol.MaxLineBytes,
		MaxViolations: DefaultMaxViolations,
		Rerun:         true,
	}
}

func (p Policy) normalized() Policy {
	d := DefaultPolicy()
	if p.TurnTimeout <= 0 {
		p.TurnTimeout = d.TurnTimeout
	}
	if p.MaxLineBytes <= 0 || p.MaxLineBytes > protocol.MaxLineBytes {
		p.MaxLineBytes = d.MaxLineBytes
	}
	if p.MaxViolations <= 0 {
		p.MaxViolations = d.MaxViolations
	}
	return p
}

// PolicyReport 是报告中固化的策略快照。
type PolicyReport struct {
	TurnTimeoutMS int64 `json:"turn_timeout_ms"`
	MaxLineBytes  int   `json:"max_line_bytes"`
	MaxViolations int   `json:"max_violations"`
	Rerun         bool  `json:"rerun"`
}

func (p Policy) snapshot() PolicyReport {
	return PolicyReport{
		TurnTimeoutMS: p.TurnTimeout.Milliseconds(),
		MaxLineBytes:  p.MaxLineBytes,
		MaxViolations: p.MaxViolations,
		Rerun:         p.Rerun,
	}
}

// Violation 是一条记录在案的违规。
type Violation struct {
	Turn   int                        `json:"turn"`
	Kind   string                     `json:"kind"`
	Detail string                     `json:"detail"`
	Errors []protocol.ValidationError `json:"errors,omitempty"`
}

// SideStats 是一方 bot 的运行统计。用时统计按回合记录（毫秒）。
type SideStats struct {
	Name          string      `json:"name"`
	Executable    string      `json:"executable,omitempty"`
	Turns         int         `json:"turns"`     // 实际写出过 State 的回合数
	Responses     int         `json:"responses"` // 收到的合法 Orders 帧数（含被丢弃个别命令的帧）
	Timeouts      int         `json:"timeouts"`  // 单回合超时次数
	TimeoutTurns  []int       `json:"timeout_turns,omitempty"`
	Crashed       bool        `json:"crashed"`
	ExitCode      *int        `json:"exit_code,omitempty"`
	ExitDetail    string      `json:"exit_detail,omitempty"`
	Forfeited     bool        `json:"forfeited"`
	ForfeitCode   string      `json:"forfeit_code,omitempty"`
	ForfeitDetail string      `json:"forfeit_detail,omitempty"`
	Violations    int         `json:"violations"`
	InvalidOrders int         `json:"invalid_orders"` // 被逐条丢弃的命令数
	ViolationLog  []Violation `json:"violation_log"`
	PlanTimesMS   []float64   `json:"plan_times_ms"`
	TotalMS       float64     `json:"total_ms"`
	MaxMS         float64     `json:"max_ms"`
	AvgMS         float64     `json:"avg_ms"`
	StderrTail    string      `json:"stderr_tail,omitempty"` // 仅诊断；R-8.4 不影响判定
}

func blankSideStats(name string) SideStats {
	return SideStats{
		Name:         name,
		TimeoutTurns: []int{},
		ViolationLog: []Violation{},
		PlanTimesMS:  []float64{},
	}
}

// Penalty 是一条判罚记录。Run=1 为第一跑，Run=2 为确定性复核重跑。
type Penalty struct {
	Side   string `json:"side"`
	Code   string `json:"code"`
	Run    int    `json:"run"`
	Detail string `json:"detail"`
}

// FinalVerdict 是裁判最终裁定。
type FinalVerdict struct {
	Winner  string `json:"winner"`  // blue / red / draw / void
	Verdict string `json:"verdict"` // 引擎判定码或 J-FORFEIT / J-NONDET / J-VOID
	Source  string `json:"source"`  // engine / penalty / void
	Reason  string `json:"reason,omitempty"`
}

// RerunReport 是确定性复核结果（R-8.5）。
type RerunReport struct {
	Checked           bool                 `json:"checked"`
	Identical         bool                 `json:"identical"`
	FirstMismatchTurn int                  `json:"first_mismatch_turn,omitempty"` // 0=初始帧，1..N=结算帧，-1=仅终局不一致
	Reason            string               `json:"reason,omitempty"`
	Attribution       string               `json:"attribution,omitempty"` // blue / red / both / engine
	EngineIssue       bool                 `json:"engine_issue"`
	Blue              *SideStats           `json:"blue,omitempty"`
	Red               *SideStats           `json:"red,omitempty"`
	Outcome           *replay.Outcome      `json:"outcome,omitempty"`
	Verify            *replay.VerifyResult `json:"verify,omitempty"`
}

// Report 是一次完整裁判（含复核与仲裁）的机器可读产物。
type Report struct {
	Version      int                  `json:"version"`
	MapID        string               `json:"map_id"`
	MapName      string               `json:"map_name"`
	Seed         uint32               `json:"seed"`
	MaxTurns     int                  `json:"max_turns"`
	Policy       PolicyReport         `json:"policy"`
	Blue         SideStats            `json:"blue"`
	Red          SideStats            `json:"red"`
	Engine       *replay.Outcome      `json:"engine,omitempty"`
	ReplayVerify *replay.VerifyResult `json:"replay_verify,omitempty"`
	Rerun        *RerunReport         `json:"rerun,omitempty"`
	Penalties    []Penalty            `json:"penalties"`
	Final        FinalVerdict         `json:"final"`
}

func emptyOrders() *protocol.Orders {
	return &protocol.Orders{Orders: []protocol.Order{}}
}
