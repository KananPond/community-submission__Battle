package judge

import (
	"fmt"
	"sync"
	"time"

	"firefight/internal/protocol"
	"firefight/internal/sim"
)

// InProc 把进程内 bot（如 M4 基准 bot）包装成可统计、可判违规的 commander。
//
// 进程内 bot 由组织方提供、不会超时被杀；这里仍统一做协议校验与用时统计，
// 使内建参考 bot 与子进程 bot 走同一套裁判口径。
type InProc struct {
	inner         sim.Commander
	name          string
	maxViolations int

	mu        sync.Mutex
	stats     SideStats
	forfeited bool
}

// NewInProc 包装一个进程内 commander。
func NewInProc(inner sim.Commander) *InProc {
	name := ""
	if inner != nil {
		name = inner.Name()
	}
	stats := blankSideStats(name)
	return &InProc{
		inner:         inner,
		name:          name,
		maxViolations: DefaultMaxViolations,
		stats:         stats,
	}
}

// NewInProcNamed 同 NewInProc，但覆盖报告/回放里显示的参赛身份名。
func NewInProcNamed(inner sim.Commander, name string) *InProc {
	p := NewInProc(inner)
	if name != "" {
		p.name = name
		p.stats.Name = name
	}
	return p
}

// NewInProcWithPolicy 用给定策略的上限（违规次数）包装进程内 commander。
func NewInProcWithPolicy(inner sim.Commander, policy Policy) *InProc {
	p := NewInProc(inner)
	p.maxViolations = policy.normalized().MaxViolations
	return p
}

// NewInProcNamedWithPolicy 同 NewInProcWithPolicy，但覆盖报告/回放里显示的参赛身份名。
func NewInProcNamedWithPolicy(inner sim.Commander, name string, policy Policy) *InProc {
	p := NewInProcWithPolicy(inner, policy)
	if name != "" {
		p.name = name
		p.stats.Name = name
	}
	return p
}

func (p *InProc) Name() string { return p.name }

func (p *InProc) Stats() SideStats {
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
	return out
}

// Plan 调用进程内 bot，并按与子进程相同的规则筛命令、记违规、统计用时。
func (p *InProc) Plan(view *protocol.State) (*protocol.Orders, error) {
	if p.inner == nil || view == nil {
		return emptyOrders(), nil
	}
	p.mu.Lock()
	forfeited := p.forfeited
	p.mu.Unlock()
	if forfeited {
		return emptyOrders(), nil
	}

	start := time.Now()
	out, err := p.inner.Plan(view)
	ms := round3(float64(time.Since(start).Microseconds()) / 1000.0)
	p.mu.Lock()
	p.stats.Turns++
	p.stats.PlanTimesMS = append(p.stats.PlanTimesMS, ms)
	p.stats.TotalMS = round3(p.stats.TotalMS + ms)
	if ms > p.stats.MaxMS {
		p.stats.MaxMS = ms
	}
	if n := len(p.stats.PlanTimesMS); n > 0 {
		p.stats.AvgMS = round3(p.stats.TotalMS / float64(n))
	}
	p.mu.Unlock()

	if err != nil {
		if p.addViolation(Violation{Turn: view.Turn, Kind: ViolationPlanError, Detail: "Plan 返回错误：" + err.Error()}) {
			return emptyOrders(), nil
		}
		return emptyOrders(), nil
	}
	if out == nil {
		if p.addViolation(Violation{Turn: view.Turn, Kind: ViolationInvalidFrame, Detail: "Plan 返回 nil Orders"}) {
			return emptyOrders(), nil
		}
		return emptyOrders(), nil
	}

	grid := protocol.DefaultGrid
	if view.Terrain.Grid[0] > 0 && view.Terrain.Grid[1] > 0 {
		grid = protocol.GridSize{Cols: view.Terrain.Grid[0], Rows: view.Terrain.Grid[1]}
	}
	clean, frameViol, orderViols := sanitizeOrders(out, view, grid, view.Turn)
	if frameViol != nil {
		if p.addViolation(*frameViol) {
			return emptyOrders(), nil
		}
		if p.isForfeited() {
			return emptyOrders(), nil
		}
		return emptyOrders(), nil
	}
	p.mu.Lock()
	p.stats.Responses++
	p.mu.Unlock()
	if len(orderViols) > 0 && p.addViolations(orderViols) {
		return clean, nil
	}
	return clean, nil
}

func (p *InProc) addViolation(v Violation) bool {
	return p.addViolations([]Violation{v})
}

func (p *InProc) addViolations(list []Violation) bool {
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
			p.stats.ForfeitDetail = violationLimitDetail(p.stats.Violations, p.maxViolations)
			p.forfeited = true
		}
	}
	forfeited := p.stats.Forfeited
	p.mu.Unlock()
	return forfeited
}

func (p *InProc) isForfeited() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.forfeited
}

func (p *InProc) Close() error {
	if p.inner == nil {
		return nil
	}
	return p.inner.Close()
}

func violationLimitDetail(n, limit int) string {
	return fmt.Sprintf("累计违规 %d 次，超过上限 %d（R-8.3）", n, limit)
}

var _ sim.Commander = (*InProc)(nil)
var _ trackedCommander = (*InProc)(nil)
