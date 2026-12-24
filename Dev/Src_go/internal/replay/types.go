package replay

import (
	"crypto/sha256"
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"

	"firefight/internal/protocol"
	"firefight/internal/sim"
)

const (
	FormatVersion = 1
	EngineName    = "firefight-go"
)

// File 是一份自包含回放：不启动 bot 即可按帧播放，也可用 Orders 重算复核。
type File struct {
	FormatVersion   int          `json:"format_version"`
	ProtocolVersion int          `json:"protocol_version"`
	Engine          string       `json:"engine"`
	Scenario        ScenarioMeta `json:"scenario"`
	Map             MapData      `json:"map"`
	Initial         Frame        `json:"initial"`
	Turns           []Frame      `json:"turns"`
	Outcome         Outcome      `json:"outcome"`
}

type ScenarioMeta struct {
	MapID       string         `json:"map_id"`
	MapName     string         `json:"map_name"`
	BlueCountry string         `json:"blue_country"`
	RedCountry  string         `json:"red_country"`
	Seed        uint32         `json:"seed"`
	AirControl  string         `json:"air_control"`
	Fighters    int            `json:"fighters"`
	Acm         int            `json:"acm"`
	Radars      int            `json:"radars"`
	BlueOrbat   map[string]any `json:"blue_orbat"`
	RedOrbat    map[string]any `json:"red_orbat"`
	MaxTurns    int            `json:"max_turns"`
	BlueBot     string         `json:"blue_bot,omitempty"`
	RedBot      string         `json:"red_bot,omitempty"`
	// BlueDeployment / RedDeployment 记录开局实际落位后的单位位置（engine unit ID → [col,row]），
	// 使赛前 deployment.json 或想定初始区域摆位在 --verify 重建时逐字节重现。
	BlueDeployment map[string][2]int `json:"blue_deployment,omitempty"`
	RedDeployment  map[string][2]int `json:"red_deployment,omitempty"`
}

// MapData 内嵌完整地图 JSON（供 ParseMap 精确重建）和紧凑地形行（供 HTML viewer 直接画底图）。
type MapData struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Tier    string         `json:"tier,omitempty"`
	Region  string         `json:"region,omitempty"`
	Theme   string         `json:"theme,omitempty"`
	Cols    int            `json:"cols"`
	Rows    int            `json:"rows"`
	HexM    int            `json:"hex_m"`
	Terrain []string       `json:"terrain"`
	Roads   []string       `json:"roads,omitempty"`
	Raw     map[string]any `json:"raw"`
}

type Pair struct {
	Blue float64 `json:"blue"`
	Red  float64 `json:"red"`
}

type IntPair struct {
	Blue int `json:"blue"`
	Red  int `json:"red"`
}

type Summary struct {
	Turn            int     `json:"turn"`
	Units           IntPair `json:"units"`
	Objectives      IntPair `json:"objectives"`
	Shots           int     `json:"shots"`
	Hits            int     `json:"hits"`
	Kills           int     `json:"kills"`
	CQB             int     `json:"cqb"`
	Casualties      int     `json:"casualties"`
	Splits          int     `json:"splits"`
	Routs           int     `json:"routs"`
	Impacts         int     `json:"impacts"`
	Rejects         int     `json:"rejects"`
	Rejected        int     `json:"rejected"`
	StructureErrors int     `json:"structure_errors"`
}

type Receipt struct {
	Accepted int                        `json:"accepted"`
	Rejected []protocol.Rejection       `json:"rejected"`
	Errors   []protocol.ValidationError `json:"errors"`
}

type PendingState struct {
	OrderID   string `json:"order_id"`
	Type      string `json:"type"`
	ReadyTurn int    `json:"ready_turn"`
	Delay     int    `json:"delay"`
}

type UnitState struct {
	ID            string         `json:"id"`
	Side          string         `json:"side"`
	Kind          string         `json:"kind"`
	Class         string         `json:"class"`
	Role          string         `json:"role"`
	Country       string         `json:"country"`
	Co            string         `json:"co,omitempty"`
	Pos           protocol.Pos   `json:"pos"`
	Facing        int            `json:"facing"`
	Posture       string         `json:"posture"`
	Form          string         `json:"form,omitempty"`
	Parent        string         `json:"parent,omitempty"`
	Strength      int            `json:"strength,omitempty"`
	Concealed     bool           `json:"concealed"`
	Suppression   float64        `json:"suppression"`
	Cohesion      string         `json:"cohesion"`
	InNet         bool           `json:"in_net"`
	Ammo          map[string]int `json:"ammo,omitempty"`
	Supply        map[string]int `json:"supply,omitempty"`
	EWRole        string         `json:"ew_role,omitempty"`
	EWOn          *bool          `json:"ew_on,omitempty"`
	IsUav         bool           `json:"is_uav,omitempty"`
	EnduranceLeft *int           `json:"endurance_left,omitempty"`
	Operator      string         `json:"operator,omitempty"`
	Refit         int            `json:"refit,omitempty"`
	Pending       *PendingState  `json:"pending,omitempty"`
	ActiveType    string         `json:"active_type,omitempty"`
	ActiveSteps   int            `json:"active_steps,omitempty"`
	Damaged       bool           `json:"damaged"`
	Destroyed     bool           `json:"destroyed"`
	K             float64        `json:"k"`
}

type ObjectiveState struct {
	ID    string       `json:"id"`
	Pos   protocol.Pos `json:"pos"`
	Kind  string       `json:"kind"`
	Owner string       `json:"owner"`
}

// Contact 是一方在某帧看到的一个敌方接触（含 last_known  ghosts）。
type Contact struct {
	ID           string       `json:"id"`
	Class        string       `json:"cls"`
	Pos          protocol.Pos `json:"pos"`
	Confidence   string       `json:"confidence"`
	Stale        bool         `json:"stale"`
	LastSeenTurn int          `json:"last_seen_turn"`
	Kind         string       `json:"kind,omitempty"`
	Facing       *int         `json:"facing,omitempty"`
}

type IntelState struct {
	ID          string       `json:"id"`
	Level       string       `json:"level"`
	ApproxPos   protocol.Pos `json:"approx_pos"`
	ExpiresTurn int          `json:"expires_turn"`
	Source      string       `json:"source"`
	TargetID    string       `json:"target_id"`
}

type FighterState struct {
	ID           string `json:"id"`
	Status       string `json:"status"`
	CooldownLeft int    `json:"cooldown_left"`
}

type SideAir struct {
	Count    int            `json:"count"`
	ACM      float64        `json:"acm"`
	Used     bool           `json:"used"`
	Fighters []FighterState `json:"fighters"`
}

type RadarInfo struct {
	ID      string `json:"id"`
	Side    string `json:"side"`
	Status  string `json:"status"`
	Sorties int    `json:"sorties"`
}

// Frame 是一帧自包含快照。Turn=0 表示开局（第 1 回合下令前），Turn=N 表示第 N 回合结算后。
type Frame struct {
	Turn       int                     `json:"turn"`
	StateTurn  int                     `json:"state_turn"`
	Summary    Summary                 `json:"summary"`
	BlueOrders *protocol.Orders        `json:"blue_orders"`
	RedOrders  *protocol.Orders        `json:"red_orders"`
	BlueSubmit Receipt                 `json:"blue_submit"`
	RedSubmit  Receipt                 `json:"red_submit"`
	Events     []sim.Event             `json:"events"`
	Units      []UnitState             `json:"units"`
	Objectives []ObjectiveState        `json:"objectives"`
	Smoke      []protocol.Pos          `json:"smoke"`
	Sight      map[string][]Contact    `json:"sight"`
	Intel      map[string][]IntelState `json:"intel"`
	Air        map[string]SideAir      `json:"air"`
	Radars     []RadarInfo             `json:"radars"`
	Totals     Pair                    `json:"totals"`
	Digest     string                  `json:"digest"`
}

type SideScore struct {
	ObjectiveScore float64 `json:"objective_score"`
	SystemScore    float64 `json:"system_score"`
	PreserveScore  float64 `json:"preserve_score"`
	IntelScore     float64 `json:"intel_score"`
	PenaltyScore   float64 `json:"penalty_score"`
	Total          float64 `json:"total"`
}

type StageInfo struct {
	Stage      int     `json:"stage"`
	Turns      int     `json:"turns"`
	Objectives IntPair `json:"objectives"`
	Total      Pair    `json:"total"`
	Remaining  Pair    `json:"remaining"`
}

type Outcome struct {
	Turns      int         `json:"turns"`
	Finished   bool        `json:"finished"`
	Winner     string      `json:"winner"`
	Verdict    string      `json:"verdict"`
	GradeCode  string      `json:"grade_code"`
	GradeLabel string      `json:"grade_label"`
	Totals     Pair        `json:"totals"`
	Remaining  Pair        `json:"remaining"`
	Blue       SideScore   `json:"blue"`
	Red        SideScore   `json:"red"`
	Stages     []StageInfo `json:"stages"`
}

func toSummary(s sim.TurnSummary) Summary {
	return Summary{
		Turn: s.Turn, Units: IntPair{s.Units.Blue, s.Units.Red},
		Objectives: IntPair{s.Objectives.Blue, s.Objectives.Red},
		Shots:      s.Shots, Hits: s.Hits, Kills: s.Kills, CQB: s.CQB,
		Casualties: s.Casualties, Splits: s.Splits, Routs: s.Routs, Impacts: s.Impacts,
		Rejects: s.Rejects, Rejected: s.Rejected, StructureErrors: s.StructureErrors,
	}
}

func toReceipt(r sim.SubmitResult) Receipt {
	rej := r.Rejected
	if rej == nil {
		rej = []protocol.Rejection{}
	}
	errs := r.Errors
	if errs == nil {
		errs = []protocol.ValidationError{}
	}
	return Receipt{Accepted: r.Accepted, Rejected: rej, Errors: errs}
}

func cloneOrders(o *protocol.Orders) *protocol.Orders {
	if o == nil {
		return &protocol.Orders{Orders: []protocol.Order{}}
	}
	b, _ := json.Marshal(o)
	var out protocol.Orders
	if err := json.Unmarshal(b, &out); err != nil || out.Orders == nil {
		return &protocol.Orders{Orders: []protocol.Order{}}
	}
	return &out
}

func cloneEvents(events []sim.Event) []sim.Event {
	if events == nil {
		return []sim.Event{}
	}
	b, _ := json.Marshal(events)
	var out []sim.Event
	if err := json.Unmarshal(b, &out); err != nil || out == nil {
		return []sim.Event{}
	}
	return out
}

func buildMapData(m *sim.Map) (MapData, error) {
	rows := make([]string, m.Grid.Rows)
	roads := make([]string, m.Grid.Rows)
	for r := 0; r < m.Grid.Rows; r++ {
		rows[r] = strings.Join(m.Terrain[r], "")
		buf := []byte(strings.Repeat("0", m.Grid.Cols))
		if r < len(m.Roads) && len(m.Roads[r]) == m.Grid.Cols {
			for c, v := range m.Roads[r] {
				if v != 0 {
					buf[c] = '1'
				}
			}
		}
		roads[r] = string(buf)
	}
	var raw map[string]any
	if m.Raw != nil {
		b, _ := json.Marshal(m.Raw)
		if err := json.Unmarshal(b, &raw); err != nil {
			return MapData{}, err
		}
	} else {
		terrain := make([][]string, len(m.Terrain))
		for i := range m.Terrain {
			terrain[i] = append([]string(nil), m.Terrain[i]...)
		}
		objs := make([]map[string]any, 0, len(m.Objectives))
		for _, o := range m.Objectives {
			objs = append(objs, map[string]any{"id": o.ID, "hex": [2]int{o.Pos[0], o.Pos[1]}, "kind": o.Kind})
		}
		raw = map[string]any{
			"id": m.ID, "name": m.Name, "tier": m.Tier,
			"grid":    map[string]any{"cols": m.Grid.Cols, "rows": m.Grid.Rows, "hex_m": m.HexM},
			"terrain": terrain, "objectives": objs,
		}
	}
	return MapData{
		ID: m.ID, Name: m.Name, Tier: m.Tier, Region: m.Region, Theme: m.Theme,
		Cols: m.Grid.Cols, Rows: m.Grid.Rows, HexM: m.HexM,
		Terrain: rows, Roads: roads, Raw: raw,
	}, nil
}

func buildFrame(e *sim.Engine, trace *sim.TurnTrace) Frame {
	units := make([]UnitState, 0, len(e.Units))
	for _, u := range e.Units {
		us := UnitState{
			ID: u.ID, Side: u.Side, Kind: u.Kind, Class: u.Class, Role: u.Role,
			Country: u.Country, Co: u.Co, Pos: u.Pos, Facing: u.Facing, Posture: u.Posture,
			Form: u.Form, Parent: u.Parent, Concealed: u.Concealed, Suppression: round2(u.Suppression),
			Cohesion: u.Cohesion, InNet: u.InNet, Ammo: copyMap(u.Ammo), Supply: copyMap(u.Supply),
			EnduranceLeft: u.EnduranceLeft, Refit: u.Refit, Damaged: u.Damaged, Destroyed: u.Destroyed, K: u.K,
		}
		if u.HasForm() {
			us.Strength = u.Strength
		}
		if u.EW != nil {
			us.EWRole = u.EW.Role
			on := u.EW.On
			us.EWOn = &on
		}
		if u.IsUav {
			us.IsUav = true
		}
		if u.Operator != "" {
			us.Operator = u.Operator
		}
		if u.Pending != nil {
			us.Pending = &PendingState{
				OrderID: u.Pending.OrderID, Type: u.Pending.Order.Type,
				ReadyTurn: u.Pending.ReadyTurn, Delay: u.Pending.Delay,
			}
		}
		if u.Active != nil {
			us.ActiveType = u.Active.Type
			us.ActiveSteps = len(u.MoveQueue)
		}
		units = append(units, us)
	}
	sort.Slice(units, func(i, j int) bool { return units[i].ID < units[j].ID })

	objectives := make([]ObjectiveState, 0, len(e.Objectives))
	for _, o := range e.Objectives {
		objectives = append(objectives, ObjectiveState{ID: o.ID, Pos: o.Pos, Kind: o.Kind, Owner: o.Owner})
	}
	sort.Slice(objectives, func(i, j int) bool { return objectives[i].ID < objectives[j].ID })

	smoke := make([]protocol.Pos, 0, len(e.Smoke))
	for k := range e.Smoke {
		parts := strings.Split(k, ",")
		if len(parts) != 2 {
			continue
		}
		c, _ := strconv.Atoi(parts[0])
		r, _ := strconv.Atoi(parts[1])
		smoke = append(smoke, protocol.Pos{c, r})
	}
	sort.Slice(smoke, func(i, j int) bool {
		if smoke[i][0] != smoke[j][0] {
			return smoke[i][0] < smoke[j][0]
		}
		return smoke[i][1] < smoke[j][1]
	})

	sight := map[string][]Contact{protocol.SideBlue: {}, protocol.SideRed: {}}
	for _, side := range []string{protocol.SideBlue, protocol.SideRed} {
		ids := make([]string, 0, len(e.Sight[side]))
		for id := range e.Sight[side] {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			rec := e.Sight[side][id]
			t, ok := e.ByID[id]
			if !ok || t.Destroyed || rec == nil {
				continue
			}
			cls := "vehicle"
			if t.IsAir() {
				cls = "air"
			} else if t.HasForm() {
				cls = "inf"
			}
			stale := rec.Confidence == protocol.ConfidenceLastKnown
			ct := Contact{
				ID: id, Class: cls, Pos: rec.Pos, Confidence: rec.Confidence,
				Stale: stale, LastSeenTurn: rec.LastSeenTurn,
			}
			if rec.Confidence == protocol.ConfidenceIdentified {
				ct.Kind = t.Kind
				f := t.Facing
				ct.Facing = &f
			}
			sight[side] = append(sight[side], ct)
		}
	}

	intel := map[string][]IntelState{protocol.SideBlue: {}, protocol.SideRed: {}}
	for _, side := range []string{protocol.SideBlue, protocol.SideRed} {
		for _, it := range e.Intel[side] {
			intel[side] = append(intel[side], IntelState{
				ID: it.ID, Level: it.Level, ApproxPos: it.ApproxPos,
				ExpiresTurn: it.ExpiresTurn, Source: it.Source, TargetID: it.TargetID,
			})
		}
		sort.Slice(intel[side], func(i, j int) bool { return intel[side][i].ID < intel[side][j].ID })
	}

	air := map[string]SideAir{}
	for _, side := range []string{protocol.SideBlue, protocol.SideRed} {
		as := e.Air[side]
		sa := SideAir{ACM: float64(as.Acm), Used: as.UsedThisTurn, Fighters: []FighterState{}}
		for _, f := range as.Fighters {
			if f.Status != protocol.FighterLost {
				sa.Count++
			}
			sa.Fighters = append(sa.Fighters, FighterState{ID: f.ID, Status: f.Status, CooldownLeft: f.CooldownLeft})
		}
		sort.Slice(sa.Fighters, func(i, j int) bool { return sa.Fighters[i].ID < sa.Fighters[j].ID })
		air[side] = sa
	}
	radars := make([]RadarInfo, 0, len(e.Radars))
	for _, r := range e.Radars {
		radars = append(radars, RadarInfo{ID: r.ID, Side: r.Side, Status: r.Status, Sorties: r.Sorties})
	}
	sort.Slice(radars, func(i, j int) bool { return radars[i].ID < radars[j].ID })

	blueScore := sim.ScoreSide(e, protocol.SideBlue).Total
	redScore := sim.ScoreSide(e, protocol.SideRed).Total
	baseSummary := Summary{Turn: e.Resolved}
	for _, u := range e.Units {
		if u.Destroyed {
			continue
		}
		if u.Side == protocol.SideBlue {
			baseSummary.Units.Blue++
		} else if u.Side == protocol.SideRed {
			baseSummary.Units.Red++
		}
	}
	for _, o := range e.Objectives {
		if o.Owner == protocol.OwnerBlue {
			baseSummary.Objectives.Blue++
		} else if o.Owner == protocol.OwnerRed {
			baseSummary.Objectives.Red++
		}
	}
	fr := Frame{
		Turn: e.Resolved, StateTurn: e.Turn, Summary: baseSummary, Units: units, Objectives: objectives, Smoke: smoke,
		Sight: sight, Intel: intel, Air: air, Radars: radars,
		Totals: Pair{Blue: blueScore, Red: redScore},
		Events: []sim.Event{}, BlueOrders: &protocol.Orders{Orders: []protocol.Order{}}, RedOrders: &protocol.Orders{Orders: []protocol.Order{}},
		BlueSubmit: Receipt{Rejected: []protocol.Rejection{}, Errors: []protocol.ValidationError{}},
		RedSubmit:  Receipt{Rejected: []protocol.Rejection{}, Errors: []protocol.ValidationError{}},
	}
	if trace != nil {
		fr.Summary = toSummary(trace.Summary)
		fr.BlueOrders = cloneOrders(trace.BlueOrders)
		fr.RedOrders = cloneOrders(trace.RedOrders)
		fr.BlueSubmit = toReceipt(trace.BlueSubmit)
		fr.RedSubmit = toReceipt(trace.RedSubmit)
		fr.Events = cloneEvents(trace.Events)
	}
	fr.Digest = fr.CoreDigest()
	return fr
}

// CoreDigest 对会影响播放与复核的字段做稳定哈希（不含 Digest 字段本身）。
func (f Frame) CoreDigest() string {
	core := struct {
		Turn       int                     `json:"turn"`
		Summary    Summary                 `json:"summary"`
		BlueOrders *protocol.Orders        `json:"blue_orders"`
		RedOrders  *protocol.Orders        `json:"red_orders"`
		BlueSubmit Receipt                 `json:"blue_submit"`
		RedSubmit  Receipt                 `json:"red_submit"`
		Events     []sim.Event             `json:"events"`
		Units      []UnitState             `json:"units"`
		Objectives []ObjectiveState        `json:"objectives"`
		Smoke      []protocol.Pos          `json:"smoke"`
		Sight      map[string][]Contact    `json:"sight"`
		Intel      map[string][]IntelState `json:"intel"`
		Air        map[string]SideAir      `json:"air"`
		Radars     []RadarInfo             `json:"radars"`
		Totals     Pair                    `json:"totals"`
	}{
		f.Turn, f.Summary, f.BlueOrders, f.RedOrders, f.BlueSubmit, f.RedSubmit, f.Events,
		f.Units, f.Objectives, f.Smoke, f.Sight, f.Intel, f.Air, f.Radars, f.Totals,
	}
	b, _ := json.Marshal(core)
	sum := sha256.Sum256(b)
	return hexEncode(sum[:])
}

func copyMap(m map[string]int) map[string]int {
	if m == nil {
		return nil
	}
	out := make(map[string]int, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

func hexEncode(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2] = digits[v>>4]
		out[i*2+1] = digits[v&0xf]
	}
	return string(out)
}
