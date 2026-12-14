package sim

import (
	"math"
	"regexp"
	"strconv"
	"strings"

	"firefight/internal/protocol"
)

// 战斗结算算子：命中 → 穿甲 → 毁伤 / 压制。
//
// 这一层**只算不判**——不决定相位顺序、不修改战场状态，只根据输入返回一个「结算结果」，
// 由 engine 决定什么时候应用。这样同一套算子能同时服务于直射、机会射击、同格混战、间瞄。
//
// 所有魔法数字在 tuning.go，这里只写公式。

// ---------------------------------------------------------------------------
// 单位分类与选弹
// ---------------------------------------------------------------------------

// tankGunHE 判定坦克炮打的是不是高爆弹：取名里带 heat、独立的 he 词或 _he。
// 与参考实现的 /heat|he\b|_he/i 逐字对齐（id 与 model 拼在一起再匹配）。
var tankGunHE = regexp.MustCompile(`(?i)heat|he\b|_he`)

// WeaponAmmo 把武器 kind 映射到 R-4.6 的五个弹种。
func WeaponAmmo(w Weapon) string {
	switch w.Kind {
	case "atgm", "rpg", "sam":
		return "atgm" // 防空导弹与 ATGM 同列（R-4.6）
	case "rifle", "lmg", "gpmg", "hmg", "anti_materiel":
		return "small_arms"
	case "agl", "gun_he", "howitzer", "mortar", "rocket":
		return "he"
	case "tank_gun":
		if tankGunHE.MatchString(w.ID + " " + w.Model) {
			return "he"
		}
		return "ap"
	case "autocannon":
		return "ap"
	default:
		return "he"
	}
}

// isGuided 判断是不是制导武器（影响命中修正）。
func isGuided(w Weapon) bool {
	if w.Kind == "atgm" || w.Kind == "sam" {
		return true
	}
	g := strings.ToLower(w.Guidance)
	return strings.Contains(g, "guided") || strings.Contains(g, "beam") ||
		strings.Contains(g, "fire_and_forget") || strings.Contains(g, "command_line")
}

// domainOf 判断单位域：inf / vehicle / air。
//
// 空中单位没有专门字段，用三条数据特征判：无装甲 + 无武器 + class=recon。
// 补给车也是无装甲无武器，所以必须排除 unarmored；Tor 这类「装甲数据缺失」
// 的单位有武器，也不会被误判成飞机。
func domainOf(u *Unit) string {
	if u.HasForm() {
		return "inf"
	}
	// 无装甲 = 三面装甲全缺。UAV 的 armor_mm 是 {front:null,...} 对象，
	// 解析后非 nil 但三面全 nil，必须按无装甲处理，否则会被误判成车辆。
	noArmor := u.Armor == nil || (u.Armor.Front == nil && u.Armor.Side == nil && u.Armor.Rear == nil)
	noWeapons := len(u.Weapons) == 0
	unarmored := containsStr(u.Special, "unarmored")
	if noArmor && noWeapons && !unarmored && u.Class == "recon" {
		return "air"
	}
	return "vehicle"
}

// EnemyClassOf 是协议里的 ENEMY_CLASS 粗类，与 domain 一一对应。
func EnemyClassOf(u *Unit) string { return domainOf(u) }

// SelectWeapon 按弹种挑一件最能打的：优先射程，其次穿深。
// 反坦克导弹和坦克炮都能打 AP 时选射得远的那个。
func SelectWeapon(u *Unit, ammoType string) *Weapon {
	list := make([]*Weapon, 0, len(u.Weapons))
	for i := range u.Weapons {
		w := &u.Weapons[i]
		if w.Count <= 0 {
			continue
		}
		list = append(list, w)
	}
	if len(list) == 0 {
		return nil
	}

	cand := make([]*Weapon, 0, len(list))
	for _, w := range list {
		if WeaponAmmo(*w) == ammoType {
			cand = append(cand, w)
		}
	}
	if len(cand) == 0 && ammoType == "he" {
		// 没有专用榴弹就用机炮/坦克炮的高爆弹凑，压制射击本来就不挑弹
		for _, w := range list {
			if w.Kind == "autocannon" || w.Kind == "tank_gun" {
				cand = append(cand, w)
			}
		}
	}
	if len(cand) == 0 {
		return nil
	}

	best := cand[0]
	for _, w := range cand[1:] {
		if betterWeapon(w, best) {
			best = w
		}
	}
	return best
}

func betterWeapon(a, b *Weapon) bool {
	if a.RangeM != b.RangeM {
		return a.RangeM > b.RangeM
	}
	pa, pb := penOf(a), penOf(b)
	if pa != pb {
		return pa > pb
	}
	return a.ID < b.ID
}

func penOf(w *Weapon) float64 {
	if w.PenMM == nil {
		return 0
	}
	return float64(*w.PenMM)
}

// HasIndirectCapability 判断单位有没有间瞄能力（R-4.5）。
func HasIndirectCapability(u *Unit) bool {
	for _, w := range u.Weapons {
		if w.Kind == "howitzer" || w.Kind == "mortar" || w.Kind == "rocket" {
			return true
		}
	}
	return false
}

// HasAntiArmor 判断单位有没有反装甲手段（同格混战里决定对车辆的威胁）。
func HasAntiArmor(u *Unit) bool {
	for _, w := range u.Weapons {
		if (w.Kind == "atgm" || w.Kind == "rpg") && penOf(&w) >= 300 {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// 装甲
// ---------------------------------------------------------------------------

// ArmorFace 判断命中面（R-4.2）：以目标朝向为基准，
// 看「目标 → 射手」的方位与朝向差多少度。
func ArmorFace(target *Unit, fromPos protocol.Pos) string {
	back := Bearing(target.Pos, fromPos)
	off := AngleBetween(float64(target.Facing), back)
	if off <= Pen.FrontArc {
		return "front"
	}
	if off <= Pen.SideArc {
		return "side"
	}
	return "rear"
}

// ArmorValue 取某面的装甲值（mm），区间取中值——本作不玩区间运算。
func ArmorValue(u *Unit, face string) float64 {
	if containsStr(u.Special, "unarmored") {
		return 0
	}
	a := u.Armor
	if a == nil {
		return Pen.UnknownArmor
	}
	var v *[2]int
	switch face {
	case "side":
		v = a.Side
	case "rear":
		v = a.Rear
	default:
		v = a.Front
	}
	if v == nil {
		v = a.Front
	}
	if v == nil {
		return Pen.UnknownArmor
	}
	return (float64(v[0]) + float64(v[1])) / 2
}

// ---------------------------------------------------------------------------
// 命中
// ---------------------------------------------------------------------------

// RangeBand 返回射程落在第几段（0..3）。超出射程返回 -1。
func RangeBand(rangeHex, maxRangeHex int) int {
	return rangeBandOf(rangeHex, float64(maxRangeHex))
}

// rangeBandOf 按**可能带小数**的射程格数算档。
//
// 1 格 = 100m（R-1.1），而 range_m 未必是 100 的整数倍（1750m = 17.5 格），
// 整除会把档位往上推一档，与参考实现分叉。
func rangeBandOf(rangeHex int, maxRangeHex float64) int {
	if maxRangeHex <= 0 || float64(rangeHex) > maxRangeHex {
		return -1
	}
	f := float64(rangeHex) / maxRangeHex
	for i, b := range Hit.Bands {
		if f <= b {
			return i
		}
	}
	return len(Hit.Bands) - 1
}

// HitInput 是一次命中的输入。
type HitInput struct {
	Shooter    *Unit
	Target     *Unit
	Weapon     *Weapon
	RangeHex   int
	CoverRank  int
	Visibility string // detected / identified / last_known
	Hasty      bool
}

// HitChance 计算命中率（R-4.1），返回 0~1。
func HitChance(in HitInput) float64 {
	maxRangeHex := float64(in.Weapon.RangeM) / 100 // 1 格 = 100m（R-1.1）
	band := rangeBandOf(in.RangeHex, maxRangeHex)
	if band < 0 {
		return 0
	}

	cls := domainOf(in.Target)
	table, ok := Hit.CRT[cls]
	if !ok {
		table = Hit.CRT["inf"]
	}
	p := table[band]

	if in.Target.Posture == "march" {
		p *= Hit.Mod.MarchTarget
	}
	if in.Visibility == "detected" {
		p *= Hit.Mod.DetectedOnly
	}
	if in.Visibility == "last_known" {
		p *= Hit.Mod.LastKnown
	}

	// 射手压制：满压制按 mod 折减
	supp := clamp01(in.Shooter.Suppression)
	p *= 1 - (1-Hit.Mod.ShooterSuppressed)*supp

	// 掩体：穿甲弹打装甲车辆不靠掩体保护（装甲本身才是保护），其余照乘
	ammo := WeaponAmmo(*in.Weapon)
	coverHelps := !(cls == "vehicle" && (ammo == "ap" || ammo == "atgm"))
	if coverHelps && in.CoverRank >= 0 && in.CoverRank < len(Hit.Mod.Cover) {
		p *= Hit.Mod.Cover[in.CoverRank]
	}

	if in.Target.Concealed {
		p *= Hit.Mod.Concealed
	}
	if in.Hasty {
		p *= Hit.Mod.Hasty
	}
	if isGuided(*in.Weapon) {
		p *= Hit.Mod.Guided
	}

	// 混编战备乘数 K（R-6.3）：只作用于软因素，不碰装甲与穿深
	k := in.Shooter.K
	if k == 0 {
		k = 1 // 没算过混编乘数的单位按满战备算
	}
	p *= clamp(k, 0, 1)

	return clamp(p, Hit.Clamp[0], Hit.Clamp[1])
}

// ---------------------------------------------------------------------------
// 穿甲
// ---------------------------------------------------------------------------

// PenetrationChance 计算穿透概率（R-4.2）。pen / armor 单位都是 mm。
//
//	p = clamp(lo, hi, 0.5 + slope × log2(pen / armor)) + 命中面加成
func PenetrationChance(pen, armor float64, face string) float64 {
	if armor <= 0 {
		return Pen.Unarmored
	}
	if pen <= 0 {
		return 0
	}
	base := 0.5 + Pen.Slope*math.Log2(pen/armor)
	p := base + Pen.FaceBonus[face]
	return clamp(p, Pen.Clamp[0], Pen.Clamp[1])
}

// ---------------------------------------------------------------------------
// 毁伤
// ---------------------------------------------------------------------------

// CasualtyExpectation 返回一次命中的减员期望（只对步兵有意义）。
func CasualtyExpectation(w *Weapon, coverRank int, target *Unit) float64 {
	ammo := WeaponAmmo(*w)
	leth := Damage.InfLethality[ammo]
	if ammo == "he" {
		cal := parseCaliber(w.Caliber)
		leth *= clamp(cal/Damage.HeCaliberDivisor, Damage.HeCaliberMin, Damage.HeCaliberMax)
		if target.Concealed {
			leth *= Damage.HeVsConcealed
		}
	}
	if coverRank >= 0 && coverRank < len(Damage.CoverFactor) {
		leth *= Damage.CoverFactor[coverRank]
	}
	form := target.Form
	if form == "" {
		form = "squad"
	}
	if f, ok := Damage.FormFactor[form]; ok {
		leth *= f
	}
	return math.Max(0, leth)
}

// parseCaliber 从 "125mm" / "5.56x45" 里抠出毫米数，抠不到返回 0。
func parseCaliber(s string) float64 {
	var b strings.Builder
	for _, r := range s {
		if (r >= '0' && r <= '9') || r == '.' {
			b.WriteRune(r)
		} else {
			break
		}
	}
	if b.Len() == 0 {
		return 0
	}
	v, err := strconv.ParseFloat(b.String(), 64)
	if err != nil {
		return 0
	}
	return v
}

// ---------------------------------------------------------------------------
// 综合：一次直射
// ---------------------------------------------------------------------------

// ShotsOf 返回一次「直射」实际打几发。
//
// 规则里 am 是一次主行动，但一个 6 人班扣扳机的不是一个兵：轻武器按编成件数打，
// 机炮按点射算。否则一个班每回合只有一次 30% 的判定，打十回合都打不掉对方一个人。
// 弹药仍按「1 次直射 = 1 发」扣（R-4.6 是抽象发数，不是子弹）。
func ShotsOf(u *Unit, w *Weapon) int {
	switch w.Kind {
	case "rifle", "lmg", "gpmg", "hmg", "anti_materiel":
		n := 0
		for _, x := range u.Weapons {
			if WeaponAmmo(x) == "small_arms" {
				n += x.Count
			}
		}
		if n < 1 {
			return 1
		}
		if n > 6 {
			return 6
		}
		return n
	case "autocannon":
		return 3
	case "agl":
		return 2
	default:
		return 1
	}
}

// ShotResult 是一次直射的结算结果。
type ShotResult struct {
	Fired       bool
	Shots       int
	Hits        int
	Hit         bool
	Pen         bool
	Killed      bool
	Damaged     bool
	Casualties  int
	Suppression float64
	Face        string
	P           float64
}

// DirectShotInput 是一次直射的输入。
type DirectShotInput struct {
	Shooter    *Unit
	Target     *Unit
	Weapon     *Weapon
	Ammo       string
	RangeHex   int
	CoverRank  int
	Visibility string
	Hasty      bool
	RNG        *RNG
}

// ResolveDirectShot 结算一次直射射击，返回「要发生什么」，不改任何状态。
func ResolveDirectShot(in DirectShotInput) ShotResult {
	p := HitChance(HitInput{
		Shooter: in.Shooter, Target: in.Target, Weapon: in.Weapon,
		RangeHex: in.RangeHex, CoverRank: in.CoverRank,
		Visibility: in.Visibility, Hasty: in.Hasty,
	})
	shots := ShotsOf(in.Shooter, in.Weapon)
	out := ShotResult{
		Fired:       true,
		Shots:       shots,
		Suppression: Suppression.PerShot * float64(shots),
		Face:        "front",
		P:           p,
	}

	if p <= 0 {
		out.Fired = false
		out.Suppression = 0
		return out
	}

	cls := domainOf(in.Target)

	for i := 0; i < shots; i++ {
		if !in.RNG.Chance(p) {
			continue
		}
		out.Hits++
		out.Suppression += Suppression.PerHit

		// R-1.4.5：last_known 只能做压制射击——命中只累积压制，不造成任何毁伤
		if in.Visibility == "last_known" {
			continue
		}

		if cls == "inf" {
			// 隐蔽步兵挨穿甲弹没有意义（R-2.7）
			if in.Target.Concealed && in.Ammo == "ap" {
				continue
			}
			expect := CasualtyExpectation(in.Weapon, in.CoverRank, in.Target)
			cas := stochasticRound(expect, in.RNG)
			out.Casualties += cas
			out.Suppression += float64(cas) * Suppression.PerCasualty
			continue
		}

		// 车辆 / 空中：走穿甲
		// 只到 detected 时按面积目标结算，不可瞄弱点（R-4.1）→ 一律按正面算
		face := "front"
		if in.Visibility == "identified" {
			face = ArmorFace(in.Target, in.Shooter.Pos)
		}
		armor := ArmorValue(in.Target, face)
		penChance := PenetrationChance(penOf(in.Weapon), armor, face)
		if !in.RNG.Chance(penChance) {
			continue
		}

		out.Pen = true
		out.Face = face
		kill := Damage.KillOnPen[in.Ammo]
		if in.RNG.Chance(kill) {
			out.Killed = true
			out.Suppression += Suppression.PerHit
			break // 打爆了就不用继续
		}
		if Damage.DamagedOnPen {
			out.Damaged = true
		}
	}

	out.Hit = out.Hits > 0
	if out.Casualties > 0 && in.Target.HasForm() && out.Casualties > in.Target.Strength {
		out.Casualties = in.Target.Strength
	}
	return out
}

// ---------------------------------------------------------------------------
// 同格混战
// ---------------------------------------------------------------------------

// CQBResult 是同格混战里一个单位的结果。
type CQBResult struct {
	Unit        *Unit
	Casualties  int
	Killed      bool
	Suppression float64
}

// CQBOutcome 是一次同格混战的完整结果。
type CQBOutcome struct {
	Blue  []CQBResult
	Red   []CQBResult
	Power struct{ Blue, Red, Total float64 }
}

// ResolveCQB 结算同格混战（R-4.4）。
//
// 「近距离火力 × 人数 × 掩体」。步兵在近距离对装甲有反制手段，
// 装甲对步兵有面杀伤但受建筑限制。返回每一方的结算结果，由 engine 应用。
func ResolveCQB(blue, red []*Unit, coverRank int, rng *RNG) CQBOutcome {
	power := func(list []*Unit) float64 {
		var acc float64
		for _, u := range list {
			if domainOf(u) == "inf" {
				at := 1.0
				if HasAntiArmor(u) {
					at = 1.6
				}
				s := u.Strength
				if s == 0 {
					s = 1
				}
				acc += float64(s) * 0.35 * at * (1 + float64(coverRank)*0.1)
				continue
			}
			factor := 1.0
			hasAC := false
			for _, w := range u.Weapons {
				if w.Kind == "autocannon" {
					hasAC = true
					break
				}
			}
			if HasAntiArmor(u) || hasAC {
				factor = 1.5
			}
			// 车辆进不了建筑群，所以掩体只对步兵加权
			acc += 1.2 * factor
		}
		return acc
	}

	pb := power(blue)
	pr := power(red)
	total := pb + pr
	if total == 0 {
		total = 1
	}

	one := func(attackers, defenders []*Unit, atkPower, defPower float64) []CQBResult {
		denom := atkPower + defPower
		if denom == 0 {
			denom = 1
		}
		risk := atkPower / denom // 我方造成伤害的能力占比
		out := make([]CQBResult, 0, len(attackers))
		for _, u := range attackers {
			r := clamp01(1 - risk) // 被打的程度
			if domainOf(u) == "inf" {
				form := u.Form
				if form == "" {
					form = "squad"
				}
				f := 1.0
				if v, ok := Damage.FormFactor[form]; ok {
					f = v
				}
				expect := 1.8 * r * f
				out = append(out, CQBResult{
					Unit:        u,
					Casualties:  stochasticRound(expect, rng),
					Suppression: Suppression.CQB,
				})
				continue
			}
			atgmThreat := false
			for _, d := range defenders {
				if domainOf(d) == "inf" && HasAntiArmor(d) {
					atgmThreat = true
					break
				}
			}
			armor := ArmorValue(u, "side")
			t := 0.35
			if atgmThreat {
				t = 1
			}
			a := 1.0
			if armor < 30 {
				a = 1.6
			}
			p := clamp(0.04+0.6*r*t*a, 0, 0.85)
			out = append(out, CQBResult{
				Unit:        u,
				Killed:      rng.Chance(p),
				Suppression: Suppression.CQB,
			})
		}
		return out
	}

	res := CQBOutcome{
		Blue: one(blue, red, pb, pr),
		Red:  one(red, blue, pr, pb),
	}
	res.Power.Blue = pb
	res.Power.Red = pr
	res.Power.Total = total
	return res
}

// ---------------------------------------------------------------------------
// 间瞄
// ---------------------------------------------------------------------------

// IndirectInput 是一次间瞄落点对某个单位的结算输入。
type IndirectInput struct {
	Target       *Unit
	Weapon       *Weapon
	Rounds       int
	Pk           float64
	SplashFactor float64
	CoverRank    int
	RNG          *RNG
}

// IndirectResult 是间瞄对单个单位的结果。
type IndirectResult struct {
	Hit         bool
	Casualties  int
	Killed      bool
	Damaged     bool
	Suppression float64
	P           float64
}

// ResolveIndirectHit 结算间瞄齐射对一格的毁伤（R-4.5：齐射按 1-(1-p)^n 合成）。
func ResolveIndirectHit(in IndirectInput) IndirectResult {
	n := in.Rounds
	if n < 1 {
		n = 1
	}
	pAtLeastOne := 1 - math.Pow(1-in.Pk*in.SplashFactor, float64(n))
	out := IndirectResult{
		Suppression: Suppression.Splash * in.SplashFactor,
		P:           pAtLeastOne,
	}
	if !in.RNG.Chance(pAtLeastOne) {
		return out
	}
	out.Hit = true

	cls := domainOf(in.Target)
	if cls == "inf" {
		expect := CasualtyExpectation(in.Weapon, in.CoverRank, in.Target) * in.SplashFactor
		if in.Target.Concealed {
			expect *= Damage.ConcealedVsIndirectDamage
		}
		out.Casualties = stochasticRound(expect, in.RNG)
		if in.Target.HasForm() && out.Casualties > in.Target.Strength {
			out.Casualties = in.Target.Strength
		}
		out.Suppression += float64(out.Casualties) * Suppression.PerCasualty
		if in.Target.Concealed {
			out.Suppression *= Damage.ConcealedVsIndirectSuppression
		}
		return out
	}

	// 车辆：间瞄靠顶甲与近失，穿深按武器（没有就给一个 HE 等效值）
	pen := 45.0
	if in.Weapon.PenMM != nil {
		pen = float64(*in.Weapon.PenMM)
	}
	topArmor := math.Max(8, ArmorValue(in.Target, "front")*0.4)
	pPen := PenetrationChance(pen, topArmor, "front") * in.SplashFactor
	if in.RNG.Chance(pPen) {
		if in.RNG.Chance(Damage.KillOnPen["he"]) {
			out.Killed = true
		} else {
			out.Damaged = true
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// 工具
// ---------------------------------------------------------------------------

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clamp01(v float64) float64 { return clamp(v, 0, 1) }

// stochasticRound 按期望值取整：小数部分按概率进位，保持确定性。
func stochasticRound(x float64, rng *RNG) int {
	if math.IsNaN(x) || math.IsInf(x, 0) || x <= 0 {
		return 0
	}
	base := math.Floor(x)
	if rng.Chance(x - base) {
		return int(base) + 1
	}
	return int(base)
}

func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
