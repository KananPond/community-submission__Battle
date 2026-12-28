package sim

import "testing"

func TestLoadMapAcceptsUniquePrefixAndRejectsTraversal(t *testing.T) {
	dir := DefaultMapsDir()
	m, err := LoadMap(dir, "c05")
	if err != nil || m.ID != "c05-oberschwarzach" {
		t.Fatalf("唯一前缀 c05 应解析到 c05-oberschwarzach：m=%+v err=%v", m, err)
	}
	sc, err := CreateScenario(ScenarioConfig{MapID: "c05", Seed: 5})
	if err != nil || sc.Config.MapID != "c05-oberschwarzach" {
		t.Fatalf("CreateScenario 应固化真实 MapID：cfg=%+v err=%v", sc, err)
	}
	if _, err := LoadMap(dir, "../go"); err == nil {
		t.Fatal("路径穿越地图 id 应被拒绝")
	}
}
