package sim

import (
	"firefight/internal/protocol"
)

// 把引擎的「上帝视角」裁成某一方在 planning 阶段能看到的 State（R-9.1）。
//
// 裁剪规则全在 R-1.4：
//   - 只给 detected 及以上的敌人；identified 才有型号与朝向（R-1.4.3）
//   - 地形、目标点全知（R-1.4.6），但只在第一帧全量下发，之后只发变化格
//   - 自己的 pending 要给出来，bot 才知道命令还在路上（R-3.5.5）

// BuildView 生成某一方的 State。
func BuildView(e *Engine, side string, fullTerrain bool) *protocol.State {
	units := make([]protocol.UnitView, 0, len(e.Units))
	for _, u := range e.Units {
		if u.Side != side || u.Destroyed {
			continue
		}
		units = append(units, viewUnit(u))
	}
	sortUnitViews(units)

	visible := make([]protocol.EnemyView, 0, len(e.Sight[side]))
	for id, rec := range e.Sight[side] {
		t, ok := e.ByID[id]
		if !ok || t.Destroyed {
			continue
		}
		stale := rec.Confidence == protocol.ConfidenceLastKnown
		lst := rec.LastSeenTurn
		e := protocol.EnemyView{
			ID:           id,
			Class:        EnemyClassOf(t),
			Pos:          rec.Pos,
			Confidence:   rec.Confidence,
			Stale:        &stale,
			LastSeenTurn: &lst,
		}
		// R-1.4.3：只有 identified 才给型号与朝向，detected 只够判断「步兵/车辆/空中」
		if rec.Confidence == protocol.ConfidenceIdentified {
			e.Kind = t.Kind
			f := t.Facing
			e.Facing = &f
		}
		visible = append(visible, e)
	}
	sortEnemyViews(visible)

	var cells []protocol.TerrainCell
	if fullTerrain {
		cells = make([]protocol.TerrainCell, 0, e.Map.Grid.Cols*e.Map.Grid.Rows)
		for r := 0; r < e.Map.Grid.Rows; r++ {
			for c := 0; c < e.Map.Grid.Cols; c++ {
				p := protocol.Pos{c, r}
				cells = append(cells, protocol.TerrainCell{Pos: p, T: e.Map.Code(p)})
			}
		}
	}

	objectives := make([]protocol.ObjectiveView, 0, len(e.Objectives))
	for _, o := range e.Objectives {
		objectives = append(objectives, protocol.ObjectiveView{ID: o.ID, Pos: o.Pos, Owner: o.Owner})
	}

	return &protocol.State{
		Version:        protocol.ProtocolVersion,
		Turn:           e.Turn,
		Phase:          protocol.PhasePlanning,
		Side:           side,
		Units:          units,
		VisibleEnemies: visible,
		Terrain: protocol.TerrainView{
			Grid:  [2]int{e.Map.Grid.Cols, e.Map.Grid.Rows},
			Cells: cells,
		},
		Objectives: objectives,
		FFWarnings: ffWarnings(e, side),
		Rejections: []protocol.Rejection{},
	}
}

func viewUnit(u *Unit) protocol.UnitView {
	facing := u.Facing
	concealed := u.Concealed
	inNet := u.InNet
	v := protocol.UnitView{
		ID:          u.ID,
		Kind:        u.Kind,
		Pos:         u.Pos,
		Facing:      &facing,
		Posture:     u.Posture,
		Concealed:   &concealed,
		Suppression: round2(u.Suppression),
		Cohesion:    u.Cohesion,
		InNet:       &inNet,
	}

	if u.HasForm() {
		form := u.Form
		str := u.Strength
		v.Form = &form
		v.Strength = &str
		if u.Parent != "" {
			parent := u.Parent
			v.Parent = &parent
		}
	}

	if len(u.Ammo) > 0 {
		v.Ammo = copyAmmo(u.Ammo)
	}
	if u.Supply != nil {
		v.Supply = copyAmmo(u.Supply)
		cap := u.SupplyMaxTargets
		if cap == 0 {
			cap = protocol.MaxSupplyTargets
		}
		v.SupplyMaxTargets = &cap
	}

	if p := u.Pending; p != nil {
		v.Pending = &protocol.Pending{
			OrderID:   p.OrderID,
			ReadyTurn: p.ReadyTurn,
			Delay:     p.Delay,
		}
	}

	return v
}

// ffWarnings 是友伤预警（R-5.2）：把自己队伍里排队的间瞄任务算一遍「半径内有几个友军」。
func ffWarnings(e *Engine, side string) []protocol.FFWarning {
	out := []protocol.FFWarning{}
	for _, m := range e.Missions {
		if m.Side != side {
			continue
		}
		n := 0
		for _, u := range e.Units {
			if u.Destroyed || u.Side != side {
				continue
			}
			if protocol.Distance(u.Pos, m.Target) <= 1 {
				n++
			}
		}
		if n > 0 {
			cause := protocol.FFIndirect
			if m.Kind == "air" {
				cause = protocol.FFAir
			}
			p := 0.18 * float64(n)
			if p > 0.95 {
				p = 0.95
			}
			out = append(out, protocol.FFWarning{
				OrderID:            m.OrderID,
				Cause:              cause,
				FriendliesInRadius: n,
				EstimatedPFF:       round2(p),
			})
		}
	}
	return out
}

func sortUnitViews(list []protocol.UnitView) {
	for i := 1; i < len(list); i++ {
		for j := i; j > 0 && list[j].ID < list[j-1].ID; j-- {
			list[j], list[j-1] = list[j-1], list[j]
		}
	}
}

func sortEnemyViews(list []protocol.EnemyView) {
	for i := 1; i < len(list); i++ {
		for j := i; j > 0 && list[j].ID < list[j-1].ID; j-- {
			list[j], list[j-1] = list[j-1], list[j]
		}
	}
}
