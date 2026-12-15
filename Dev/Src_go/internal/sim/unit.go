package sim

import (
	"firefight/internal/data"
	"firefight/internal/protocol"
)

// Unit 是引擎内部的单位。与协议里的 UnitView 不同，这里带着**全部**上帝视角信息
// （真实位置、真实人数、型号参数），裁迷雾是 view 层的事。
type Unit struct {
	ID   string
	Side string
	Kind string

	Pos     protocol.Pos
	Facing  int
	Posture string

	// 步兵形态（R-2.3）。Form 为空表示不是步兵。
	Form     string
	Parent   string
	Strength int

	Concealed   bool
	Suppression float64
	Cohesion    string
	InNet       bool

	Ammo             map[string]int
	Supply           map[string]int
	SupplyMaxTargets int

	Weapons []Weapon

	// Co 是连编号；空表示营直属（R-3.5.1 的 C2 归属靠它）。
	Co string

	// 以下是从 catalog 摊平的参数，免得算子到处 nil 判断。
	Class      string
	Country    string
	Role       string
	Sensor     string
	SpeedKmh   int
	Amphibious bool
	Armor      *data.Armor
	Special    []string
	// Controls 是操作组能放飞的无人机型号 id（role: uav_operator 才有）。
	Controls string

	// 运行时状态
	MP            float64
	MoveQueue     []protocol.Pos
	Pending       *Pending
	Active        *protocol.Order
	Overwatch     *Overwatch
	OWUsed        bool
	MovedThisTurn bool
	FiredThisTurn bool
	Damaged       bool
	Destroyed     bool

	RoutTurns    int
	CohesionTurn int

	// —— M3（R-2.9 / R-3.4 / R-4.5）——

	// EW 是电战开关状态（仅干扰组 / 探测组有）。状态跨回合保持（R-2.9）。
	EW *EWState
	// EWToggledThisTurn / EWQueuedThisTurn：入口占位，防同帧两条切换命令
	EWToggledThisTurn bool
	EWQueuedThisTurn  bool
	EWOnSinceTurn     int
	// LastEmitTurn 是上一次「发射 / 开机」的回合，表 1 的弱信号判定要用
	LastEmitTurn int
	// LastAimKey 是同一炮组上一次射击的瞄准点，表 2 的「已校射」判定要用
	LastAimKey string

	// IsUav 无人机专有
	IsUav         bool
	EnduranceLeft *int
	Operator      string
	// 操作组专有
	LaunchedThisTurn     bool
	LaunchQueuedThisTurn bool
	Refit                int
	LaunchCount          int
	// Jammed / JamSeenTurn：本回合是否被干扰裁决过 / 上次被干扰的回合
	// JamPrevTurn 是「本回合开始前」的 JamSeenTurn，供移动相位的被迫外移判定使用（R-2.9）
	Jammed      bool
	JamSeenTurn int
	JamPrevTurn int
	// AdActive 本回合是否担任对空值班
	AdActive bool

	// K 是混编战备乘数（R-6.3），只作用于软因素。
	K float64
}

// EWState 是电战单位的开机状态。
type EWState struct {
	Role string
	On   bool
}

// Weapon 是解析后的武器实例（带件数）。
type Weapon struct {
	ID       string
	Model    string
	Kind     string
	Caliber  string
	Guidance string
	RangeM   int
	PenMM    *int
	Count    int
}

// Pending 是还没生效的命令（R-3.5.3）。
type Pending struct {
	Order     protocol.Order
	OrderID   string
	ReadyTurn int
	Delay     int
}

// Overwatch 是待机射击的射界（R-3.2）。
type Overwatch struct {
	Sector [2]float64
}

// HasForm 表示这是步兵（有形态）。
func (u *Unit) HasForm() bool { return u.Form != "" }

// IsAir 判断空中单位。
func (u *Unit) IsAir() bool { return domainOf(u) == "air" }

// NewUnitFromPlatform 由平台条目造单位。
func NewUnitFromPlatform(id, side, kind string, p *data.Platform, co string, weapons []Weapon) *Unit {
	u := &Unit{
		ID:         id,
		Side:       side,
		Kind:       kind,
		Co:         co,
		Weapons:    weapons,
		Ammo:       copyAmmo(p.AmmoBase),
		Class:      p.Class,
		Country:    p.Country,
		Role:       p.Role,
		Sensor:     p.Sensor,
		SpeedKmh:   p.Mobility.SpeedKmh,
		Amphibious: p.Mobility.Amphibious,
		Armor:      p.ArmorMM,
		Special:    append([]string(nil), p.Special...),
		Controls:   p.Controls,
		Posture:    "combat",
	}
	if p.Supply != nil {
		u.Supply = copyAmmo(p.Supply)
	}
	return u
}

// NewUnitFromSquad 由班组条目造单位。
func NewUnitFromSquad(id, side, kind string, s *data.Squad, co string, weapons []Weapon) *Unit {
	return &Unit{
		ID:       id,
		Side:     side,
		Kind:     kind,
		Co:       co,
		Weapons:  weapons,
		Ammo:     copyAmmo(s.AmmoBase),
		Form:     "squad",
		Strength: s.Strength,
		Class:    s.Class,
		Country:  s.Country,
		Role:     s.Role,
		Sensor:   s.Sensor,
		Posture:  "combat",
	}
}

func copyAmmo(m map[string]int) map[string]int {
	out := make(map[string]int, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// hydrate 补齐运行时字段，别让算子到处判零值。
func (u *Unit) hydrate() {
	if u.Weapons == nil {
		u.Weapons = []Weapon{}
	}
	if u.Ammo == nil {
		u.Ammo = map[string]int{}
	}
	if u.Posture == "" {
		u.Posture = "combat"
	}
	if u.Cohesion == "" {
		u.Cohesion = "formed"
	}
	if u.Facing == 0 {
		// 朝向按进场方向：蓝方朝北（0°）、红方朝南（180°）。
		if u.Side == "red" {
			u.Facing = 180
		}
	}
	if u.Supply != nil && u.SupplyMaxTargets == 0 {
		if hasSubstring(u.Kind, "battalion_hq") {
			u.SupplyMaxTargets = 1
		} else {
			u.SupplyMaxTargets = protocol.MaxSupplyTargets
		}
	}
	if u.EW == nil && (u.Role == protocol.EWRoleJammer || u.Role == protocol.EWRoleDetector) {
		u.EW = &EWState{Role: u.Role, On: false}
	}
	if u.JamSeenTurn == 0 {
		u.JamSeenTurn = -1
	}
	if u.JamPrevTurn == 0 {
		u.JamPrevTurn = -1
	}
	u.MoveQueue = []protocol.Pos{}
	u.InNet = true
	u.K = 1
}

// clone 复制一个单位（解体时用）。切片与 map 都要深拷。
func (u *Unit) clone() *Unit {
	c := *u
	c.Ammo = copyAmmo(u.Ammo)
	if u.Supply != nil {
		c.Supply = copyAmmo(u.Supply)
	}
	c.Weapons = append([]Weapon(nil), u.Weapons...)
	c.Special = append([]string(nil), u.Special...)
	c.MoveQueue = append([]protocol.Pos(nil), u.MoveQueue...)
	if u.EW != nil {
		ew := *u.EW
		c.EW = &ew
	}
	if u.EnduranceLeft != nil {
		v := *u.EnduranceLeft
		c.EnduranceLeft = &v
	}
	return &c
}

func hasSubstring(s, sub string) bool {
	if len(sub) > len(s) {
		return false
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
