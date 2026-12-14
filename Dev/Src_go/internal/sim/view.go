package sim

import (
	"strconv"
	"strings"

	"firefight/internal/protocol"
)

// 把引擎的「上帝视角」裁成某一方在 planning 阶段能看到的 State（R-9.1，v2）。
//
// 裁剪规则全在 R-1.4：
//   - 只给 detected 及以上的敌人；identified 才有型号与朝向（R-1.4.3）
//   - 地形、目标点全知（R-1.4.6），但只在第一帧全量下发，之后只发变化行
//   - 自己的 pending 要给出来，bot 才知道命令还在路上（R-3.5.5）
//   - intel 里的偏差与方向**不下发**（R-1.4.7）：给出去等于直接报真值在哪一圈

// BuildView 生成某一方的 State。
//
// skipTerrain 供引擎内部（SubmitOrders）用：只要命令校验需要的单位表，不动地形基线。
func BuildView(e *Engine, side string, skipTerrain bool) *protocol.State {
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
		ev := protocol.EnemyView{
			ID:           id,
			Class:        EnemyClassOf(t),
			Pos:          rec.Pos,
			Confidence:   rec.Confidence,
			Stale:        &stale,
			LastSeenTurn: &lst,
		}
		// R-1.4.3：只有 identified 才给型号与朝向，detected 只够判断「步兵/车辆/空中」
		if rec.Confidence == protocol.ConfidenceIdentified {
			ev.Kind = t.Kind
			f := t.Facing
			ev.Facing = &f
		}
		visible = append(visible, ev)
	}
	sortEnemyViews(visible)

	foe := other(side)
	enemyCount := airCount(e.Air[foe])
	enemyAcm := float64(publishedAcm(e, foe))

	intel := make([]protocol.IntelView, 0, len(e.Intel[side]))
	for _, it := range e.Intel[side] {
		exp := it.ExpiresTurn
		intel = append(intel, protocol.IntelView{
			ID:          it.ID,
			Level:       it.Level,
			ApproxPos:   it.ApproxPos,
			ExpiresTurn: &exp,
			Source:      it.Source,
			TargetID:    it.TargetID,
		})
	}

	uavStock := make(map[string]int, len(e.UavStock[side]))
	for k, v := range e.UavStock[side] {
		uavStock[k] = v
	}

	radars := make([]protocol.RadarView, 0, len(e.Radars))
	for _, r := range e.Radars {
		sorties := r.Sorties
		radars = append(radars, protocol.RadarView{
			ID: r.ID, Side: r.Side, Status: r.Status, Sorties: &sorties,
		})
	}

	objectives := make([]protocol.ObjectiveView, 0, len(e.Objectives))
	for _, o := range e.Objectives {
		objectives = append(objectives, protocol.ObjectiveView{
			ID: o.ID, Pos: o.Pos, Kind: o.Kind, Owner: o.Owner,
		})
	}

	rejections := make([]protocol.Rejection, 0, len(e.FrameRejections[side]))
	rejections = append(rejections, e.FrameRejections[side]...)

	return &protocol.State{
		Version:        protocol.ProtocolVersion,
		Turn:           e.Turn,
		Phase:          protocol.PhasePlanning,
		Side:           side,
		Units:          units,
		VisibleEnemies: visible,
		Terrain:        buildTerrain(e, side, skipTerrain),
		Intel:          intel,
		UavStock:       uavStock,
		Air:            viewAir(e, side),
		EnemyAir:       &protocol.EnemyAirView{Count: &enemyCount, ACM: &enemyAcm},
		Radars:         radars,
		Objectives:     objectives,
		FFWarnings:     ffWarnings(e, side),
		Rejections:     rejections,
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

	// M3 字段：只有对应单位才有（R-9.1）
	if u.EW != nil {
		on := u.EW.On
		v.EW = &protocol.EWView{Role: u.EW.Role, On: &on}
	}
	if u.IsUav {
		if u.EnduranceLeft != nil {
			left := *u.EnduranceLeft
			v.EnduranceLeft = &left
		}
		op := u.Operator
		v.Operator = &op
	}
	if u.Controls != "" || u.LaunchCount > 0 || u.Refit > 0 {
		// 入口占位也算：同一帧里第二条放飞命令要靠这个标志看到冲突
		launched := u.LaunchedThisTurn || u.LaunchQueuedThisTurn
		refit := u.Refit
		v.LaunchedThisTurn = &launched
		v.Refit = &refit
	}

	if p := u.Pending; p != nil {
		v.Pending = &protocol.Pending{
			OrderID:   p.OrderID,
			ReadyTurn: p.ReadyTurn,
			Delay:     p.Delay,
		}
	}

	// R-3.5.3 惯性：上一条已生效的命令也下发，bot 不必靠记账猜单位还在不在走
	if u.Active != nil {
		v.Active = &protocol.ActiveView{
			OrderID:   u.Active.ID,
			Type:      u.Active.Type,
			StepsLeft: len(u.MoveQueue),
		}
	}

	return v
}

func viewAir(e *Engine, side string) *protocol.AirView {
	air := e.Air[side]
	fighters := make([]protocol.FighterView, 0, len(air.Fighters))
	for _, f := range air.Fighters {
		left := f.CooldownLeft
		if f.Status == protocol.FighterLost {
			left = 0
		}
		fighters = append(fighters, protocol.FighterView{
			ID: f.ID, Status: f.Status, CooldownLeft: &left,
		})
	}
	acm := float64(publishedAcm(e, side))
	used := air.UsedThisTurn
	return &protocol.AirView{Fighters: fighters, ACM: &acm, UsedThisTurn: &used}
}

// ---------------------------------------------------------------------------
// 地形（R-9.1 v2：行字符串）
// ---------------------------------------------------------------------------

func buildTerrain(e *Engine, side string, skip bool) protocol.TerrainView {
	cols := e.Map.Grid.Cols
	rows := e.Map.Grid.Rows
	tv := protocol.TerrainView{
		Grid:        [2]int{cols, rows},
		ChangedRows: map[string]string{},
	}
	if skip {
		return tv
	}

	lines := terrainLines(e)
	// engine.go 预置了 nil 值的键，所以「发过没有」要看值而不是看键是否存在
	prev := e.terrainSent[side]
	if prev == nil {
		tv.Rows = lines
		tv.RoadRows = roadLines(e)
		e.terrainSent[side] = lines
		return tv
	}

	changed := map[string]string{}
	for r := 0; r < rows; r++ {
		if prev[r] != lines[r] {
			changed[strconv.Itoa(r)] = lines[r]
		}
	}
	tv.ChangedRows = changed
	e.terrainSent[side] = lines
	return tv
}

// terrainLines 每行一个字符串，长度 = grid.cols。
// 烟幕叠在静态地形上，RULES 没给它的字符编码，这里用 `S`。
func terrainLines(e *Engine) []string {
	rows := e.Map.Grid.Rows
	lines := make([]string, rows)
	for r := 0; r < rows; r++ {
		lines[r] = strings.Join(e.Map.Terrain[r], "")
	}
	if len(e.Smoke) == 0 {
		return lines
	}

	byRow := map[int][]int{}
	for k := range e.Smoke {
		sep := strings.IndexByte(k, ',')
		if sep < 0 {
			continue
		}
		c, err1 := strconv.Atoi(k[:sep])
		r, err2 := strconv.Atoi(k[sep+1:])
		if err1 != nil || err2 != nil {
			continue
		}
		byRow[r] = append(byRow[r], c)
	}
	for r, cols := range byRow {
		if r < 0 || r >= rows {
			continue
		}
		buf := []byte(lines[r])
		for _, c := range cols {
			if c >= 0 && c < len(buf) {
				buf[c] = 'S'
			}
		}
		lines[r] = string(buf)
	}
	return lines
}

// roadLines 是道路叠加层。地图 json 里没有道路数据时整层为 `0`。
func roadLines(e *Engine) []string {
	cols := e.Map.Grid.Cols
	rows := e.Map.Grid.Rows
	zero := strings.Repeat("0", cols)
	out := make([]string, rows)
	for r := 0; r < rows; r++ {
		out[r] = zero
		if r >= len(e.Map.Roads) || len(e.Map.Roads[r]) != cols {
			continue
		}
		buf := make([]byte, cols)
		for c, v := range e.Map.Roads[r] {
			if v != 0 {
				buf[c] = '1'
			} else {
				buf[c] = '0'
			}
		}
		out[r] = string(buf)
	}
	return out
}

// ffWarnings 是友伤预警（R-5.2）：把自己队伍里排队的间瞄 / 空袭任务算一遍「半径内有几个友军」。
func ffWarnings(e *Engine, side string) []protocol.FFWarning {
	out := []protocol.FFWarning{}
	for _, m := range e.Missions {
		if m.Side != side || m.Kind == "radar" {
			continue
		}
		n := 0
		for _, u := range e.Units {
			if u.Destroyed || u.Side != side {
				continue
			}
			if protocol.Distance(u.Pos, m.Aim) <= Indirect.FFWarningRadius {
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
