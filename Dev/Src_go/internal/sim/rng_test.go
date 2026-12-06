package sim

import (
	"math"
	"testing"
)

// 期望值来自 Dev/Exp_js 的 mulberry32（同种子 20261204 的前 8 个输出）。
// 两边必须逐位一致——否则同种子的对局在 Go 与 JS 里会走出两条曲线。
func TestMulberry32MatchesReference(t *testing.T) {
	want := []float64{
		0.482953197090, 0.637467611115, 0.348041459220, 0.121359342244,
		0.443455469795, 0.535605629906, 0.960953056579, 0.129107114626,
	}
	r := NewRNG(20261204)
	for i, w := range want {
		got := r.Next()
		if math.Abs(got-w) > 1e-12 {
			t.Fatalf("第 %d 个随机数 = %.12f，期望 %.12f", i+1, got, w)
		}
	}
}

func TestSeedFromMatchesReference(t *testing.T) {
	if got := SeedFrom("c01-burghaun"); got != 3026563818 {
		t.Errorf("SeedFrom(c01-burghaun) = %d, want 3026563818", got)
	}
	if got := SeedFrom(""); got != 2166136261 {
		t.Errorf("SeedFrom(\"\") = %d, want 2166136261", got)
	}
}

func TestRNGDeterministic(t *testing.T) {
	a := NewRNG(7)
	b := NewRNG(7)
	for i := 0; i < 100; i++ {
		if a.Next() != b.Next() {
			t.Fatalf("同种子第 %d 个输出不同", i)
		}
	}
	c := NewRNG(8)
	if a.State() == c.State() {
		t.Fatal("不同种子应产生不同状态")
	}
}

// Chance 在 p<=0 / p>=1 时不消耗随机数——这条保证了边界情况不扰动序列，
// 是「同种子逐字节一致」能被复核的前提。
func TestChanceBoundariesDoNotConsume(t *testing.T) {
	a := NewRNG(11)
	if a.Chance(0) {
		t.Fatal("p=0 应恒假")
	}
	if !a.Chance(1) {
		t.Fatal("p=1 应恒真")
	}
	b := NewRNG(11)
	if a.State() != b.State() {
		t.Fatal("边界判定不应消耗随机数")
	}
	if a.Next() != b.Next() {
		t.Fatal("边界判定后序列发生了偏移")
	}
}

func TestChanceRoughlyMatchesP(t *testing.T) {
	r := NewRNG(99)
	const n = 20000
	hits := 0
	for i := 0; i < n; i++ {
		if r.Chance(0.3) {
			hits++
		}
	}
	frac := float64(hits) / n
	if math.Abs(frac-0.3) > 0.02 {
		t.Fatalf("p=0.3 实测 %.3f，偏差过大", frac)
	}
}

func TestStochasticRound(t *testing.T) {
	r := NewRNG(5)
	sum := 0
	const n = 10000
	for i := 0; i < n; i++ {
		sum += stochasticRound(2.5, r)
	}
	avg := float64(sum) / n
	if math.Abs(avg-2.5) > 0.05 {
		t.Fatalf("stochasticRound(2.5) 均值 %.3f，期望 2.5", avg)
	}
	if stochasticRound(0, r) != 0 || stochasticRound(-1, r) != 0 {
		t.Fatal("非正值应返回 0")
	}
	if stochasticRound(3.0, r) != 3 {
		t.Fatal("整数应原样返回")
	}
}
