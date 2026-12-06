package sim

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"firefight/internal/protocol"
)

// TestMapsInSyncWithSource 守住 Dev/Src_go/Maps 与 Dev/Maps 的一致性。
//
// 地图有两份但只能有一个真源：`Dev/Maps` 是设计资产（可手改），
// `Dev/Src_go/Maps` 是运行时副本（由 tools/atlas_index.py 同步，不该手改）。
// 两份并存是为了让 Go 侧能独立打包，代价就是要防漂移。
//
// 这里逐字节比对全部 json。改了源忘了同步，或者手改了副本，都会在这里当场失败——
// 而不是等到两边打出来的对局不一样才发现。
func TestMapsInSyncWithSource(t *testing.T) {
	local := DefaultMapsDir()                         // 从 internal/sim 找到 Dev/Src_go/Maps
	source := filepath.Join("..", "..", "..", "Maps") // Dev/Maps

	entries, err := os.ReadDir(local)
	if err != nil {
		t.Skipf("找不到本地地图目录（%s）：%v", local, err)
	}

	checked := 0
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		mine, err := os.ReadFile(filepath.Join(local, e.Name()))
		if err != nil {
			t.Fatalf("读 %s 失败：%v", e.Name(), err)
		}
		theirs, err := os.ReadFile(filepath.Join(source, e.Name()))
		if err != nil {
			t.Errorf("%s 在源目录 %s 里不存在——副本不能比源多文件", e.Name(), source)
			continue
		}
		if !bytes.Equal(mine, theirs) {
			t.Errorf("%s 与源文件不一致：改图请改 %s，然后跑 tools 管线重新同步", e.Name(), source)
		}
		checked++
	}

	if checked == 0 {
		t.Fatal("一张地图都没比对到，路径可能不对")
	}
	t.Logf("已比对 %d 个地图文件", checked)
}

// TestMapFilesParse 保证每份地图都能解析、地形尺寸自洽。
func TestMapFilesParse(t *testing.T) {
	dir := DefaultMapsDir()
	maps, err := ListMaps(dir)
	if err != nil {
		t.Fatalf("读地图索引失败：%v", err)
	}
	if len(maps) == 0 {
		t.Fatal("地图索引为空")
	}
	for _, m := range maps {
		mp, err := LoadMap(dir, m.ID)
		if err != nil {
			t.Errorf("%s 解析失败：%v", m.ID, err)
			continue
		}
		if len(mp.Terrain) != mp.Grid.Rows {
			t.Errorf("%s 地形行数 %d ≠ %d", m.ID, len(mp.Terrain), mp.Grid.Rows)
		}
		for r, row := range mp.Terrain {
			if len(row) != mp.Grid.Cols {
				t.Errorf("%s 第 %d 行列数 %d ≠ %d", m.ID, r, len(row), mp.Grid.Cols)
				break
			}
		}
		if len(mp.Objectives) == 0 {
			t.Errorf("%s 没有目标点", m.ID)
		}
	}
}

// TestObjectiveSpacing 校验目标点符合 R-1.3：避开边缘 3 格、彼此间隔 ≥7（六角距离）。
func TestObjectiveSpacing(t *testing.T) {
	dir := DefaultMapsDir()
	maps, err := ListMaps(dir)
	if err != nil {
		t.Fatalf("读地图索引失败：%v", err)
	}
	for _, m := range maps {
		mp, err := LoadMap(dir, m.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range mp.Objectives {
			if o.Pos[0] < 3 || o.Pos[0] > mp.Grid.Cols-4 || o.Pos[1] < 3 || o.Pos[1] > mp.Grid.Rows-4 {
				t.Errorf("%s %s 太靠边：%s（要求落在 [3,%d] 内）", m.ID, o.ID, o.Pos, mp.Grid.Cols-4)
			}
		}
		for i := 0; i < len(mp.Objectives); i++ {
			for j := i + 1; j < len(mp.Objectives); j++ {
				d := protocol.Distance(mp.Objectives[i].Pos, mp.Objectives[j].Pos)
				if d < 7 {
					t.Errorf("%s 目标点 %s 与 %s 间隔 %d < 7",
						m.ID, mp.Objectives[i].ID, mp.Objectives[j].ID, d)
				}
			}
		}
	}
}
