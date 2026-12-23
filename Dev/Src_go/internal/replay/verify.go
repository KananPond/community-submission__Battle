package replay

import (
	"encoding/json"
	"fmt"
	"reflect"

	"firefight/internal/protocol"
	"firefight/internal/sim"
)

// VerifyResult 是确定性复核结果。
type VerifyResult struct {
	OK            bool   `json:"ok"`
	Turns         int    `json:"turns"`
	CheckedFrames int    `json:"checked_frames"`
	MismatchFrame int    `json:"mismatch_frame,omitempty"` // -1 表示初始帧，0..n-1 对应结算帧
	Reason        string `json:"reason,omitempty"`
}

// Verify 重放录制时的 Orders，逐帧比对全量快照、事件与回执哈希，并核对终局判定。
// 播放回放本身不需要调用它；Verify 用于复核仲裁与「引擎/规则是否改到结果」的检查。
func Verify(f *File) VerifyResult {
	if err := f.ValidateBasic(); err != nil {
		return VerifyResult{OK: false, Reason: err.Error(), MismatchFrame: -1}
	}
	if f.Initial.CoreDigest() != f.Initial.Digest {
		return VerifyResult{OK: false, MismatchFrame: -1, Reason: "初始帧内容与记录哈希不符（回放可能被修改）"}
	}
	for i := range f.Turns {
		if f.Turns[i].CoreDigest() != f.Turns[i].Digest {
			return VerifyResult{OK: false, MismatchFrame: i, Reason: fmt.Sprintf("第 %d 帧内容与记录哈希不符（回放可能被修改）", i+1)}
		}
	}

	m, err := mapFromReplay(f)
	if err != nil {
		return VerifyResult{OK: false, Reason: err.Error(), MismatchFrame: -1}
	}
	maxTurns := f.Scenario.MaxTurns
	if maxTurns <= 0 {
		if len(f.Turns) > 0 {
			maxTurns = len(f.Turns)
		} else {
			maxTurns = sim.Schedule.Stages * sim.Schedule.TurnsPerStage
		}
	}

	sc, err := sim.CreateScenario(sim.ScenarioConfig{
		MapID: f.Scenario.MapID, Map: m,
		BlueCountry: f.Scenario.BlueCountry, RedCountry: f.Scenario.RedCountry,
		Seed: f.Scenario.Seed, AirControl: f.Scenario.AirControl,
		Fighters: f.Scenario.Fighters, Acm: f.Scenario.Acm, Radars: f.Scenario.Radars,
		BlueOrbat: f.Scenario.BlueOrbat, RedOrbat: f.Scenario.RedOrbat,
		BlueDeployment: deploymentFromMeta(f.Scenario.BlueDeployment),
		RedDeployment:  deploymentFromMeta(f.Scenario.RedDeployment),
	})
	if err != nil {
		return VerifyResult{OK: false, Reason: "按回放参数重建场景失败：" + err.Error(), MismatchFrame: -1}
	}
	actualInitial := buildFrame(sc.Engine, nil)
	if actualInitial.CoreDigest() != f.Initial.CoreDigest() {
		return VerifyResult{OK: false, MismatchFrame: -1, Reason: "重算初始快照与原记录不一致（场景或地图口径已变化）"}
	}

	blueOrders := make([]*protocol.Orders, len(f.Turns))
	redOrders := make([]*protocol.Orders, len(f.Turns))
	for i := range f.Turns {
		blueOrders[i] = cloneOrders(f.Turns[i].BlueOrders)
		redOrders[i] = cloneOrders(f.Turns[i].RedOrders)
	}
	actualTurns := make([]Frame, 0, len(f.Turns))
	res, err := sim.RunMatch(sim.MatchInput{
		Engine:   sc.Engine,
		Blue:     &orderPlayer{name: "replay-blue", orders: blueOrders},
		Red:      &orderPlayer{name: "replay-red", orders: redOrders},
		MaxTurns: maxTurns,
		AfterTurn: func(e *sim.Engine, trace sim.TurnTrace) {
			tr := trace
			actualTurns = append(actualTurns, buildFrame(e, &tr))
		},
	})
	if err != nil {
		return VerifyResult{OK: false, Reason: "重算异常：" + err.Error()}
	}

	compared := 1
	limit := len(actualTurns)
	if len(f.Turns) < limit {
		limit = len(f.Turns)
	}
	for i := 0; i < limit; i++ {
		compared++
		if actualTurns[i].CoreDigest() != f.Turns[i].CoreDigest() {
			return VerifyResult{
				OK: false, MismatchFrame: i, CheckedFrames: compared,
				Reason: fmt.Sprintf("第 %d 回合重算快照不一致（%s vs %s）", i+1, actualTurns[i].Digest[:12], f.Turns[i].Digest[:12]),
			}
		}
	}
	if len(actualTurns) != len(f.Turns) {
		return VerifyResult{
			OK: false, CheckedFrames: compared, Reason: fmt.Sprintf("重算回合数 %d 与原记录 %d 不一致", len(actualTurns), len(f.Turns)),
		}
	}
	actualOutcome := outcomeFromResult(res)
	wantJSON, _ := json.Marshal(f.Outcome)
	gotJSON, _ := json.Marshal(actualOutcome)
	var wantNorm, gotNorm Outcome
	_ = json.Unmarshal(wantJSON, &wantNorm)
	_ = json.Unmarshal(gotJSON, &gotNorm)
	if !reflect.DeepEqual(wantNorm, gotNorm) {
		return VerifyResult{OK: false, CheckedFrames: compared, Reason: fmt.Sprintf("终局结果不一致：重算 %+v，原记录 %+v", actualOutcome, f.Outcome)}
	}
	return VerifyResult{OK: true, Turns: len(f.Turns), CheckedFrames: compared}
}

func deploymentFromMeta(m map[string][2]int) sim.Deployment {
	if len(m) == 0 {
		return nil
	}
	out := sim.Deployment{}
	for k, v := range m {
		out[k] = protocol.Pos{v[0], v[1]}
	}
	return out
}

func mapFromReplay(f *File) (*sim.Map, error) {
	buf, err := json.Marshal(f.Map.Raw)
	if err != nil {
		return nil, err
	}
	m, err := sim.ParseMap(buf)
	if err != nil {
		return nil, fmt.Errorf("内嵌地图解析失败：%w", err)
	}
	return m, nil
}

type orderPlayer struct {
	name   string
	orders []*protocol.Orders
	idx    int
}

func (p *orderPlayer) Name() string { return p.name }
func (p *orderPlayer) Close() error { return nil }
func (p *orderPlayer) Plan(_ *protocol.State) (*protocol.Orders, error) {
	if p.idx >= len(p.orders) {
		return &protocol.Orders{Orders: []protocol.Order{}}, nil
	}
	o := cloneOrders(p.orders[p.idx])
	p.idx++
	return o, nil
}
