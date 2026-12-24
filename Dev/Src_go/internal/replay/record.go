// Package replay 记录并重放对局：自包含快照可直接播放，记录的 Orders 可用于确定性复核。
package replay

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"firefight/internal/protocol"
	"firefight/internal/sim"
)

// RunAndRecord 跑一整局并同步记录，不启动第二次引擎，也不额外推进 ViewFor 的地形基线。
func RunAndRecord(sc *sim.Scenario, in sim.MatchInput) (*File, *sim.MatchResult, error) {
	if sc == nil || sc.Engine == nil || sc.Map == nil {
		return nil, nil, fmt.Errorf("replay: 场景或引擎为空")
	}
	in.Engine = sc.Engine
	mapData, err := buildMapData(sc.Map)
	if err != nil {
		return nil, nil, fmt.Errorf("replay: 地图序列化失败：%w", err)
	}
	maxTurns := in.MaxTurns
	if maxTurns <= 0 {
		maxTurns = sim.Schedule.Stages * sim.Schedule.TurnsPerStage
	}
	meta := ScenarioMeta{
		MapID: sc.Map.ID, MapName: sc.Map.Name,
		BlueCountry: sc.Config.BlueCountry, RedCountry: sc.Config.RedCountry,
		Seed: sc.Config.Seed, AirControl: sc.EngineConfig.AirControl,
		Fighters: sc.EngineConfig.AirBlue.Fighters, Acm: sc.EngineConfig.AirBlue.Acm, Radars: sc.Config.Radars,
		BlueOrbat: toStringMap(sc.Config.BlueOrbat), RedOrbat: toStringMap(sc.Config.RedOrbat),
		MaxTurns: maxTurns,
	}
	if in.Blue != nil {
		meta.BlueBot = in.Blue.Name()
	}
	if in.Red != nil {
		meta.RedBot = in.Red.Name()
	}
	// 记录了想定场景时，把开局落位固化进回放元数据（单位 ID → 坐标），供 Verify 精确重放
	if sc.Map != nil && sc.Map.Scenario != nil {
		meta.BlueDeployment = map[string][2]int{}
		meta.RedDeployment = map[string][2]int{}
		for _, u := range sc.Engine.Units {
			if u.Side == protocol.SideBlue {
				meta.BlueDeployment[u.ID] = [2]int{u.Pos[0], u.Pos[1]}
			} else {
				meta.RedDeployment[u.ID] = [2]int{u.Pos[0], u.Pos[1]}
			}
		}
	}

	f := &File{
		FormatVersion: FormatVersion, ProtocolVersion: protocol.ProtocolVersion,
		Engine: EngineName, Scenario: meta, Map: mapData,
		Initial: buildFrame(sc.Engine, nil), Turns: []Frame{},
	}
	callerAfter := in.AfterTurn
	in.AfterTurn = func(e *sim.Engine, trace sim.TurnTrace) {
		tr := trace
		f.Turns = append(f.Turns, buildFrame(e, &tr))
		if callerAfter != nil {
			callerAfter(e, trace)
		}
	}

	res, err := sim.RunMatch(in)
	if err != nil {
		return nil, nil, err
	}
	f.Outcome = outcomeFromResult(res)
	return f, res, nil
}

func outcomeFromResult(res *sim.MatchResult) Outcome {
	blue := simSideScore(res.Blue)
	red := simSideScore(res.Red)
	stages := make([]StageInfo, 0, len(res.Stages))
	for _, s := range res.Stages {
		stages = append(stages, StageInfo{
			Stage: s.Stage, Turns: s.Turns,
			Objectives: IntPair{Blue: s.Objectives.Blue, Red: s.Objectives.Red},
			Total:      Pair{Blue: s.Total.Blue, Red: s.Total.Red},
			Remaining:  Pair{Blue: s.Remaining.Blue, Red: s.Remaining.Red},
		})
	}
	return Outcome{
		Turns: res.Turns, Finished: res.Finished, Winner: res.Winner, Verdict: res.Verdict,
		GradeCode: res.Grade.Code, GradeLabel: res.Grade.Label,
		Totals:    Pair{Blue: res.Totals.Blue, Red: res.Totals.Red},
		Remaining: Pair{Blue: res.Remaining.Blue, Red: res.Remaining.Red},
		Blue:      blue, Red: red, Stages: stages,
	}
}

func simSideScore(s *sim.SideScore) SideScore {
	if s == nil {
		return SideScore{}
	}
	return SideScore{
		ObjectiveScore: s.ObjectiveScore, SystemScore: s.SystemScore, PreserveScore: s.PreserveScore,
		IntelScore: s.IntelScore, PenaltyScore: s.PenaltyScore, Total: s.Total,
	}
}

func toStringMap(v any) map[string]any {
	if v == nil {
		return map[string]any{}
	}
	b, _ := json.Marshal(v)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil || m == nil {
		return map[string]any{}
	}
	return m
}

// SaveFile 原子写入回放 JSON（重复录制同一确定性对局会得到逐字节相同的文件）。
func SaveFile(path string, f *File) error {
	if f == nil {
		return fmt.Errorf("replay: 回放为空")
	}
	buf, err := json.Marshal(f)
	if err != nil {
		return err
	}
	buf = append(buf, '\n')
	return writeAtomic(path, buf, ".replay-*.tmp")
}

func writeAtomic(path string, data []byte, pattern string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// LoadFile 读取并做结构校验。
func LoadFile(path string) (*File, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(raw)
}

// Parse 解析回放 JSON。文件被篡改时仍可加载，由 Verify 给出具体差异。
func Parse(raw []byte) (*File, error) {
	var f File
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("回放 JSON 解析失败：%w", err)
	}
	if err := f.ValidateBasic(); err != nil {
		return nil, err
	}
	return &f, nil
}

// ValidateBasic 做不跑引擎的结构检查。
func (f *File) ValidateBasic() error {
	if f == nil {
		return fmt.Errorf("回放为空")
	}
	if f.FormatVersion != FormatVersion {
		return fmt.Errorf("不支持的回放 format_version=%d（当前支持 %d）", f.FormatVersion, FormatVersion)
	}
	if f.ProtocolVersion != protocol.ProtocolVersion {
		return fmt.Errorf("回放协议版本 %d 与当前引擎协议版本 %d 不同", f.ProtocolVersion, protocol.ProtocolVersion)
	}
	if f.Map.Raw == nil || f.Map.Cols <= 0 || f.Map.Rows <= 0 {
		return fmt.Errorf("回放缺少有效地图数据")
	}
	buf, err := json.Marshal(f.Map.Raw)
	if err != nil {
		return err
	}
	m, err := sim.ParseMap(buf)
	if err != nil {
		return fmt.Errorf("回放内嵌地图无法解析：%w", err)
	}
	if m.Grid.Cols != f.Map.Cols || m.Grid.Rows != f.Map.Rows {
		return fmt.Errorf("回放地图网格尺寸不一致")
	}
	if f.Turns == nil {
		f.Turns = []Frame{}
	}
	return nil
}

// FrameAt 返回帧下标 idx（0 为 Initial，1..len(Turns) 为各回合后快照）。
func (f *File) FrameAt(idx int) (*Frame, error) {
	if idx == 0 {
		return &f.Initial, nil
	}
	if idx < 1 || idx > len(f.Turns) {
		return nil, fmt.Errorf("帧下标 %d 越界（共 %d 帧）", idx, len(f.Turns)+1)
	}
	return &f.Turns[idx-1], nil
}
