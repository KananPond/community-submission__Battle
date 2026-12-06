package sim

// 确定性随机数（R-3.6：固定步长 + 种子随机，同种子 + 同输入 → 逐字节一致）。
//
// 用 mulberry32：32 位状态、单文件可移植、跨平台结果一致。
// **不要**用 math/rand 的全局源——它不受种子控制，直接把复核机制打穿。

// RNG 是 mulberry32 生成器。零值不可用，请用 NewRNG。
type RNG struct {
	s uint32
}

// NewRNG 用种子构造。种子 0 会被换成 1（与参考实现一致，避免全零状态）。
func NewRNG(seed uint32) *RNG {
	if seed == 0 {
		seed = 1
	}
	return &RNG{s: seed}
}

// Next 返回 [0,1) 的均匀浮点。
//
// 这段与 JS 参考实现逐位等价：Math.imul 是 int32 乘法取低 32 位，
// 位运算全部按 int32 进行，再用 uint32 累加自然回绕。
func (r *RNG) Next() float64 {
	r.s += 0x6d2b79f5
	t := r.s
	t = uint32(int32(t^(t>>15)) * int32(t|1))
	t ^= t + uint32(int32(t^(t>>7))*int32(t|61))
	return float64(t^(t>>14)) / 4294967296.0
}

// Int 返回 [0,n) 的均匀整数。n<=0 返回 0。
func (r *RNG) Int(n int) int {
	if n <= 0 {
		return 0
	}
	v := int(r.Next() * float64(n))
	if v >= n {
		v = n - 1
	}
	return v
}

// Chance 做概率判定。p<=0 恒假、p>=1 恒真——
// 这两种情况**不消耗随机数**，保证边界情况不扰动后续序列。
func (r *RNG) Chance(p float64) bool {
	if p <= 0 {
		return false
	}
	if p >= 1 {
		return true
	}
	return r.Next() < p
}

// State 返回当前内部状态，调试与复现用。
func (r *RNG) State() uint32 { return r.s }

// SeedFrom 把字符串折成 32 位种子（FNV-1a），方便用地图 id + 对局号当种子。
func SeedFrom(text string) uint32 {
	h := uint32(2166136261)
	for i := 0; i < len(text); i++ {
		h ^= uint32(text[i])
		h *= 16777619
	}
	return h
}
