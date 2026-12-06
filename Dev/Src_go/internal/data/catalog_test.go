package data

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestLoad(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	if len(c.Platforms) == 0 || len(c.Squads) == 0 || len(c.Weapons) == 0 {
		t.Fatalf("目录为空：%s", c.Summary())
	}
	t.Logf("装备目录：%s", c.Summary())
}

func TestValidate(t *testing.T) {
	c := MustLoad()
	if err := c.Validate(); err != nil {
		t.Fatalf("校验失败：%v", err)
	}
}

func TestKnownEntries(t *testing.T) {
	c := MustLoad()

	if _, ok := c.Platform("cn_vt4"); !ok {
		t.Error("缺少 cn_vt4")
	}
	if _, ok := c.Squad("cn_rifle_squad"); !ok {
		t.Error("缺少 cn_rifle_squad")
	}
	w, ok := c.Weapon("cn_qbz97")
	if !ok {
		t.Fatal("缺少 cn_qbz97")
	}
	if w.RangeM != 400 {
		t.Errorf("cn_qbz97 射程 = %d，期望 400", w.RangeM)
	}
}

// TestSquadWeaponCountMatchesStrength 守住「武器件数 = 人数」这条硬规则。
// 早先 Docs/EQUIPMENT.md 的俄支援班写成 3+1+1=5，是靠这条挡住的。
func TestSquadWeaponCountMatchesStrength(t *testing.T) {
	c := MustLoad()
	for _, s := range c.Squads {
		total := 0
		for _, m := range s.Weapons {
			total += m.Count
		}
		if total != s.Strength {
			t.Errorf("%s：武器 %d 件，人数 %d", s.ID, total, s.Strength)
		}
	}
}

// TestCatalogInSyncWithJS 防止内嵌副本与 JS 侧那份漂移。
//
// 装备数据只该有一个真源。这里做逐字节比对——两份不一致就立刻失败，
// 而不是等到两边打出来的对局结果不同才发现。
func TestCatalogInSyncWithJS(t *testing.T) {
	mine, err := os.ReadFile("catalog.json")
	if err != nil {
		t.Fatalf("读内嵌副本失败：%v", err)
	}
	other := filepath.Join("..", "..", "..", "Exp_js", "src", "data", "catalog.json")
	theirs, err := os.ReadFile(other)
	if err != nil {
		t.Skipf("找不到 JS 侧副本（%s），跳过同步检查：%v", other, err)
	}
	if !bytes.Equal(mine, theirs) {
		t.Fatalf("catalog.json 与 %s 不一致——两份必须逐字节相同，否则两边的数值会各走一套", other)
	}
}
