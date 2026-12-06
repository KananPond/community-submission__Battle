package protocol

import (
	"fmt"
	"testing"
)

// 这些期望值直接来自 Dev/Exp_js 的参考实现（同一组坐标跑出来的），
// 两边的六角几何必须逐位一致——否则路径校验与 LOS 会各判一套。
func TestNeighborsMatchReference(t *testing.T) {
	cases := []struct {
		pos  Pos
		want string
	}{
		{Pos{5, 3}, "5/4 5/2 6/4 6/3 4/4 4/3"}, // 奇数列
		{Pos{4, 3}, "4/4 4/2 5/3 5/2 3/3 3/2"}, // 偶数列
	}
	for _, c := range cases {
		got := ""
		for i, n := range Neighbors(c.pos) {
			if i > 0 {
				got += " "
			}
			got += fmt.Sprintf("%d/%d", n[0], n[1])
		}
		if got != c.want {
			t.Errorf("Neighbors(%v) = %q, want %q", c.pos, got, c.want)
		}
	}
}

func TestDistanceMatchReference(t *testing.T) {
	pts := []Pos{{0, 0}, {1, 0}, {1, 1}, {12, 19}, {24, 22}, {29, 29}, {5, 3}, {18, 7}}
	want := []int{
		0, 1, 2, 25, 34, 44, 6, 18,
		1, 0, 1, 24, 33, 43, 5, 17,
		2, 1, 0, 23, 32, 42, 4, 17,
		25, 24, 23, 0, 12, 19, 19, 15,
		34, 33, 32, 12, 0, 10, 28, 18,
		44, 43, 42, 19, 10, 0, 38, 28,
		6, 5, 4, 19, 28, 38, 0, 13,
		18, 17, 17, 15, 18, 28, 13, 0,
	}
	k := 0
	for _, a := range pts {
		for _, b := range pts {
			if got := Distance(a, b); got != want[k] {
				t.Errorf("Distance(%v,%v) = %d, want %d", a, b, got, want[k])
			}
			k++
		}
	}
}

func TestDistanceSymmetric(t *testing.T) {
	pts := []Pos{{0, 0}, {3, 7}, {29, 0}, {0, 29}, {15, 15}, {28, 2}}
	for _, a := range pts {
		for _, b := range pts {
			if Distance(a, b) != Distance(b, a) {
				t.Fatalf("距离不对称：%v %v", a, b)
			}
			if a == b && Distance(a, b) != 0 {
				t.Fatalf("同格距离应为 0：%v", a)
			}
		}
	}
}

func TestAdjacentIsSymmetric(t *testing.T) {
	for c := 0; c < GridCols; c++ {
		for r := 0; r < GridRows; r++ {
			p := Pos{c, r}
			for _, n := range Neighbors(p) {
				if !IsAdjacent(n, p) {
					t.Fatalf("%v 与 %v 的邻接关系不对称", p, n)
				}
				if Distance(p, n) != 1 {
					t.Fatalf("%v 与 %v 相邻但距离为 %d", p, n, Distance(p, n))
				}
			}
		}
	}
}

func TestContiguousPath(t *testing.T) {
	ok, idx := IsContiguousPath([]Pos{{3, 3}, {3, 4}, {4, 4}})
	if !ok || idx != -1 {
		t.Fatalf("连续路径被判为不连续：ok=%v idx=%d", ok, idx)
	}
	ok, idx = IsContiguousPath([]Pos{{3, 3}, {6, 6}})
	if ok || idx != 1 {
		t.Fatalf("跳跃路径应报断点 1，实际 ok=%v idx=%d", ok, idx)
	}
}

func TestHexLineEndpoints(t *testing.T) {
	a, b := Pos{3, 3}, Pos{9, 7}
	line := HexLine(a, b)
	if len(line) == 0 || !line[0].Equal(a) || !line[len(line)-1].Equal(b) {
		t.Fatalf("连线端点不对：%v", line)
	}
	for i := 1; i < len(line); i++ {
		if !IsAdjacent(line[i-1], line[i]) {
			t.Fatalf("连线出现跳格：%v -> %v", line[i-1], line[i])
		}
	}
}

func TestFloorDiv2Negative(t *testing.T) {
	// Go 的整除对负数向零截断，必须显式向下取整，否则负列的距离会错。
	cases := map[int]int{-5: -3, -4: -2, -3: -2, -2: -1, -1: -1, 0: 0, 1: 0, 2: 1, 3: 1, 4: 2}
	for in, want := range cases {
		if got := floorDiv2(in); got != want {
			t.Errorf("floorDiv2(%d) = %d, want %d", in, got, want)
		}
	}
}
