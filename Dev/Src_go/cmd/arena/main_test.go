package main

import (
	"os"
	"path/filepath"
	"testing"

	"firefight/internal/protocol"
)

func TestMakeCommanderLevelsAndLoadOrbatFlag(t *testing.T) {
	med, err := makeCommander(protocol.SideBlue, "", "medium")
	if err != nil || med.Name() != "benchmark-medium-blue" {
		t.Fatalf("medium commander 异常：%v %v", med, err)
	}
	strong, err := makeCommander(protocol.SideRed, "", "strong")
	if err != nil || strong.Name() != "benchmark-strong-red" {
		t.Fatalf("strong commander 异常：%v %v", strong, err)
	}
	if _, err := makeCommander(protocol.SideBlue, "", "hard"); err == nil {
		t.Fatal("未知档位未拒绝")
	}
	if doc, err := loadOrbatFlag(""); err != nil || doc != nil {
		t.Fatalf("空 ORBAT 参数应返回 nil：%v %v", doc, err)
	}

	dir := t.TempDir()
	p := filepath.Join(dir, "orbat.json")
	if err := os.WriteFile(p, []byte(`{"version":1,"units":[],"companies":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := loadOrbatFlag(p)
	if err != nil || doc == nil {
		t.Fatalf("合法 JSON ORBAT 文件读取失败：%v", err)
	}
	if _, err := loadOrbatFlag(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("不存在 ORBAT 文件未报错")
	}
	if got := defaultHTMLPath(filepath.Join(dir, "a.json")); got != filepath.Join(dir, "a.html") {
		t.Fatalf("defaultHTMLPath=%s", got)
	}
}
