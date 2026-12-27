package judge

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"firefight/internal/protocol"
	"firefight/internal/sim"
)

// ProcessBot 是裁判托管的子进程 bot（R-8.3 / R-8.4）。
//
// 与 internal/bots.ProcessBot 的区别：这里不吞错误——每回合的超时、崩溃、非法 JSON、
// 被丢弃的非法命令、额外输出都会落到 SideStats / Violation 上，供判罚与报告使用。
type ProcessBot struct {
	name          string
	executable    string
	cmd           *exec.Cmd
	stdin         io.WriteCloser
	stdout        io.ReadCloser
	stderr        io.ReadCloser
	policy        Policy
	timeout       time.Duration
	maxLineBytes  int
	maxViolations int

	lines    chan lineEvent
	waitDone chan struct{}
	stopCh   chan struct{}
	stopOnce sync.Once

	mu        sync.Mutex
	stats     SideStats
	stderrBuf []byte
	exitErr   error
	closed    bool
	timedOut  bool
	crashed   bool
	forfeited bool

	// jobHandle 是 Windows Job Object 句柄（其他平台恒 0），用于整树清理。
	jobHandle uintptr
}

// ProcessOptions 是裁判子进程 bot 的启动参数。
type ProcessOptions struct {
	Name    string
	Command string
	Args    []string
	Dir     string
	Env     []string // 追加到当前环境之后
	Policy  Policy
}

type lineEvent struct {
	line    []byte
	tooLong bool
}

var (
	errWriteTimeout = errors.New("写 stdin 超时")
	errWriteStopped = errors.New("bot 已停止")
)

const stderrTailLimit = 4096

// StartProcess 启动一个由裁判托管的子进程 bot。启动失败时返回 error（由调用方按 R-8.2 判负）。
func StartProcess(opts ProcessOptions) (*ProcessBot, error) {
	policy := opts.Policy.normalized()
	name := strings.TrimSpace(opts.Name)
	if name == "" {
		base := filepath.Base(opts.Command)
		if ext := filepath.Ext(base); ext != "" {
			base = strings.TrimSuffix(base, ext)
		}
		name = base
	}
	cmd := exec.Command(opts.Command, opts.Args...)
	cmd.Dir = opts.Dir
	if len(opts.Env) > 0 {
		cmd.Env = append(os.Environ(), opts.Env...)
	}
	configureProcess(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, fmt.Errorf("启动 bot %s 失败：%w", name, err)
	}

	stats := blankSideStats(name)
	stats.Executable = opts.Command
	p := &ProcessBot{
		name:          name,
		executable:    opts.Command,
		cmd:           cmd,
		stdin:         stdin,
		stdout:        stdout,
		stderr:        stderr,
		policy:        policy,
		timeout:       policy.TurnTimeout,
		maxLineBytes:  policy.MaxLineBytes,
		maxViolations: policy.MaxViolations,
		lines:         make(chan lineEvent, 8),
		waitDone:      make(chan struct{}),
		stopCh:        make(chan struct{}),
		stats:         stats,
		jobHandle:     attachJob(cmd.Process.Pid),
	}
	go p.readLoop()
	go p.stderrLoop()
	go p.waitLoop()
	return p, nil
}

// Name 返回 bot 名称。
func (p *ProcessBot) Name() string { return p.name }

// Stats 返回当前统计快照。
func (p *ProcessBot) Stats() SideStats {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.stats
	out.TimeoutTurns = append([]int{}, p.stats.TimeoutTurns...)
	out.PlanTimesMS = append([]float64{}, p.stats.PlanTimesMS...)
	out.ViolationLog = make([]Violation, len(p.stats.ViolationLog))
	for i, v := range p.stats.ViolationLog {
		out.ViolationLog[i] = v
		if v.Errors != nil {
			out.ViolationLog[i].Errors = append([]protocol.ValidationError(nil), v.Errors...)
		}
	}
	out.StderrTail = string(p.stderrBuf)
	return out
}

func (p *ProcessBot) stoppedLocked() bool {
	return p.closed || p.timedOut || p.crashed || p.forfeited
}

// Plan 下发一帧 State 并按 R-8.3 处理本回合结果：超时→终止进程并空命令继续；
// 崩溃/违规超限→记录判负并空命令继续；非法命令逐条丢弃，合法命令保留。
func (p *ProcessBot) Plan(view *protocol.State) (*protocol.Orders, error) {
	if view == nil {
		return emptyOrders(), nil
	}
	p.mu.Lock()
	stopped := p.stoppedLocked()
	p.mu.Unlock()
	if stopped {
		return emptyOrders(), nil
	}

	p.drainExtra(view.Turn)

	p.mu.Lock()
	stopped = p.stoppedLocked()
	p.mu.Unlock()
	if stopped {
		return emptyOrders(), nil
	}

	select {
	case <-p.waitDone:
		p.handleProcessGone("发送 State 前进程已退出")
		return emptyOrders(), nil
	default:
	}

	line, err := protocol.EncodeLine(view)
	if err != nil {
		if p.addViolation(view.Turn, Violation{Turn: view.Turn, Kind: ViolationPlanError, Detail: "编码 State 失败：" + err.Error()}) {
			return emptyOrders(), nil
		}
		return emptyOrders(), nil
	}

	start := time.Now()
	deadline := start.Add(p.timeout)
	sent := true
	defer func() {
		if sent {
			p.recordPlanTime(start)
		}
	}()

	if err := p.writeState(line, deadline); err != nil {
		switch {
		case errors.Is(err, errWriteTimeout):
			p.markTimeout(view.Turn)
		case errors.Is(err, errWriteStopped):
		default:
			p.handleProcessGone("写 stdin 失败：" + err.Error())
		}
		return emptyOrders(), nil
	}
	p.mu.Lock()
	p.stats.Turns++
	p.mu.Unlock()

	remaining := time.Until(deadline)
	if remaining <= 0 {
		p.markTimeout(view.Turn)
		return emptyOrders(), nil
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()

	grid := protocol.DefaultGrid
	if view.Terrain.Grid[0] > 0 && view.Terrain.Grid[1] > 0 {
		grid = protocol.GridSize{Cols: view.Terrain.Grid[0], Rows: view.Terrain.Grid[1]}
	}

	for {
		select {
		case <-p.stopCh:
			return emptyOrders(), nil
		case <-timer.C:
			p.markTimeout(view.Turn)
			return emptyOrders(), nil
		case ev, ok := <-p.lines:
			if !ok {
				p.mu.Lock()
				terminal := p.stoppedLocked()
				p.mu.Unlock()
				if terminal {
					return emptyOrders(), nil
				}
				p.handleProcessGone("stdout 提前关闭")
				return emptyOrders(), nil
			}
			if ev.tooLong {
				if p.addViolation(view.Turn, Violation{
					Turn: view.Turn, Kind: ViolationLineTooLong,
					Detail: fmt.Sprintf("单行超过长度上限 %d 字节（R-8.4）", p.maxLineBytes),
				}) {
					return emptyOrders(), nil
				}
				continue
			}
			raw, err := protocol.DecodeLine(ev.line)
			if err != nil {
				kind := ViolationInvalidJSON
				switch {
				case errors.Is(err, protocol.ErrEmptyLine):
					kind = ViolationEmptyLine
				case errors.Is(err, protocol.ErrTooLong):
					kind = ViolationLineTooLong
				}
				if p.addViolation(view.Turn, Violation{Turn: view.Turn, Kind: kind, Detail: err.Error()}) {
					return emptyOrders(), nil
				}
				continue
			}
			if len(raw) > p.maxLineBytes {
				if p.addViolation(view.Turn, Violation{
					Turn: view.Turn, Kind: ViolationLineTooLong,
					Detail: fmt.Sprintf("单行 %d 字节，超过上限 %d 字节（R-8.4）", len(raw), p.maxLineBytes),
				}) {
					return emptyOrders(), nil
				}
				continue
			}
			var payload protocol.Orders
			if err := json.Unmarshal(raw, &payload); err != nil {
				if p.addViolation(view.Turn, Violation{
					Turn: view.Turn, Kind: ViolationInvalidFrame,
					Detail: "Orders 结构解析失败：" + err.Error(),
				}) {
					return emptyOrders(), nil
				}
				continue
			}
			clean, frameViol, orderViols := sanitizeOrders(&payload, view, grid, view.Turn)
			if frameViol != nil {
				if p.addViolation(view.Turn, *frameViol) {
					return emptyOrders(), nil
				}
				continue
			}
			p.mu.Lock()
			p.stats.Responses++
			p.mu.Unlock()
			if len(orderViols) > 0 && p.addViolations(orderViols) {
				return clean, nil
			}
			return clean, nil
		}
	}
}

// drainExtra 把发送下一帧 State 之前已经到达的未请求输出记为 extra_output 违规。
func (p *ProcessBot) drainExtra(turn int) {
	for {
		select {
		case ev, ok := <-p.lines:
			if !ok {
				return
			}
			detail := "收到未请求的多余输出行（每帧 State 只应回复一行 Orders）"
			if ev.tooLong {
				detail = fmt.Sprintf("收到未请求的超长输出行（> %d 字节）", p.maxLineBytes)
			} else {
				preview := strings.TrimSpace(string(ev.line))
				if len(preview) > 120 {
					preview = preview[:120] + "…"
				}
				detail += "：" + preview
			}
			if p.addViolation(turn, Violation{Turn: turn, Kind: ViolationExtraOutput, Detail: detail}) {
				return
			}
		default:
			return
		}
	}
}

func (p *ProcessBot) writeState(line []byte, deadline time.Time) error {
	if time.Until(deadline) <= 0 {
		return errWriteTimeout
	}
	data := make([]byte, 0, len(line)+1)
	data = append(data, line...)
	data = append(data, '\n')
	ch := make(chan error, 1)
	go func() {
		_, err := p.stdin.Write(data)
		ch <- err
	}()
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case err := <-ch:
		return err
	case <-timer.C:
		return errWriteTimeout
	case <-p.stopCh:
		return errWriteStopped
	}
}

func (p *ProcessBot) readLoop() {
	defer close(p.lines)
	r := bufio.NewReaderSize(p.stdout, 64*1024)
	var buf []byte
	tooLong := false
	limit := p.maxLineBytes + 2 // 容纳行尾 \r\n
	for {
		frag, err := r.ReadSlice('\n')
		if len(frag) > 0 && !tooLong {
			if len(buf)+len(frag) > limit {
				tooLong = true
				buf = nil
			} else {
				buf = append(buf, frag...)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			if err == io.EOF && (len(buf) > 0 || tooLong) {
				ev := lineEvent{tooLong: tooLong}
				if !tooLong {
					ev.line = buf
				}
				p.deliverLine(ev)
			}
			return
		}
		ev := lineEvent{tooLong: tooLong}
		if !tooLong {
			ev.line = buf
		}
		buf = nil
		tooLong = false
		if !p.deliverLine(ev) {
			return
		}
	}
}

func (p *ProcessBot) deliverLine(ev lineEvent) bool {
	select {
	case p.lines <- ev:
		return true
	case <-p.stopCh:
		return false
	}
}

func (p *ProcessBot) stderrLoop() {
	buf := make([]byte, 4096)
	for {
		n, err := p.stderr.Read(buf)
		if n > 0 {
			p.mu.Lock()
			p.stderrBuf = append(p.stderrBuf, buf[:n]...)
			if len(p.stderrBuf) > stderrTailLimit {
				p.stderrBuf = p.stderrBuf[len(p.stderrBuf)-stderrTailLimit:]
			}
			p.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (p *ProcessBot) waitLoop() {
	err := p.cmd.Wait()
	p.exitErr = err
	close(p.waitDone)
}

func (p *ProcessBot) waitExit(d time.Duration) (error, bool) {
	if d <= 0 {
		select {
		case <-p.waitDone:
			return p.exitErr, true
		default:
			return nil, false
		}
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-p.waitDone:
		return p.exitErr, true
	case <-timer.C:
		return nil, false
	}
}

func describeExit(err error, exited bool) (string, *int) {
	if !exited {
		return "进程仍未退出（stdout 已关闭或写管道失败）", nil
	}
	if err == nil {
		zero := 0
		return "进程提前退出（退出码 0）", &zero
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if code := ee.ExitCode(); code >= 0 {
			return fmt.Sprintf("进程异常退出（退出码 %d）", code), &code
		}
		return "进程被信号终止：" + ee.String(), nil
	}
	return "进程异常退出：" + err.Error(), nil
}

func (p *ProcessBot) handleProcessGone(context string) {
	p.mu.Lock()
	if p.stoppedLocked() {
		p.mu.Unlock()
		return
	}
	p.crashed = true
	p.mu.Unlock()

	err, exited := p.waitExit(300 * time.Millisecond)
	if !exited {
		p.terminate()
	}
	detail, code := describeExit(err, exited)
	if context != "" {
		detail = context + "；" + detail
	}
	p.mu.Lock()
	p.stats.Crashed = true
	p.stats.Forfeited = true
	p.stats.ForfeitCode = CodeCrash
	p.stats.ForfeitDetail = detail
	p.stats.ExitDetail = detail
	p.stats.ExitCode = code
	p.mu.Unlock()
	p.terminate()
}

func (p *ProcessBot) markTimeout(turn int) {
	p.mu.Lock()
	if p.closed || p.crashed || p.timedOut {
		p.mu.Unlock()
		return
	}
	p.timedOut = true
	p.stats.Timeouts++
	p.stats.TimeoutTurns = append(p.stats.TimeoutTurns, turn)
	p.mu.Unlock()
	p.terminate()
}

func (p *ProcessBot) addViolation(turn int, v Violation) bool {
	return p.addViolations([]Violation{v})
}

// addViolations 追加违规并返回当前是否已判负（含本次触发）。
func (p *ProcessBot) addViolations(list []Violation) bool {
	newForfeit := false
	p.mu.Lock()
	for _, v := range list {
		p.stats.ViolationLog = append(p.stats.ViolationLog, v)
		p.stats.Violations++
		if v.Kind == ViolationInvalidOrder {
			p.stats.InvalidOrders++
		}
		if p.maxViolations > 0 && p.stats.Violations > p.maxViolations && !p.stats.Forfeited {
			p.stats.Forfeited = true
			p.stats.ForfeitCode = CodeViolations
			p.stats.ForfeitDetail = fmt.Sprintf("累计违规 %d 次，超过上限 %d（R-8.3）", p.stats.Violations, p.maxViolations)
			p.forfeited = true
			newForfeit = true
		}
	}
	forfeited := p.stats.Forfeited
	p.mu.Unlock()
	if newForfeit {
		p.terminate()
	}
	return forfeited
}

func (p *ProcessBot) recordPlanTime(start time.Time) {
	ms := float64(time.Since(start).Microseconds()) / 1000.0
	ms = round3(ms)
	p.mu.Lock()
	p.stats.PlanTimesMS = append(p.stats.PlanTimesMS, ms)
	p.stats.TotalMS = round3(p.stats.TotalMS + ms)
	if ms > p.stats.MaxMS {
		p.stats.MaxMS = ms
	}
	if n := len(p.stats.PlanTimesMS); n > 0 {
		p.stats.AvgMS = round3(p.stats.TotalMS / float64(n))
	}
	p.mu.Unlock()
}

func round3(v float64) float64 {
	return math.Round(v*1000) / 1000
}

// terminate 停止读循环并清理整个进程树；幂等。
func (p *ProcessBot) terminate() {
	p.stopOnce.Do(func() {
		close(p.stopCh)
		if p.stdin != nil {
			_ = p.stdin.Close()
		}
		terminateTree(p.cmd, p.jobHandle)
	})
}

// Close 结束进程树（对局正常结束后调用；不会把主动清理记成崩溃）。
func (p *ProcessBot) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.mu.Unlock()

	if err, exited := p.waitExit(50 * time.Millisecond); exited {
		p.mu.Lock()
		stopped := p.stoppedLocked()
		p.mu.Unlock()
		if !stopped && err != nil {
			p.handleProcessGone("对局结束时进程异常退出")
		}
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	p.mu.Unlock()
	p.terminate()
	_, _ = p.waitExit(2 * time.Second)
	return nil
}

// 确保 ProcessBot 满足 sim.Commander。
var _ sim.Commander = (*ProcessBot)(nil)
