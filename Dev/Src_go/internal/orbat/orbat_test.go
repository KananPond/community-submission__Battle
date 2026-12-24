package orbat_test

import (
	"encoding/json"
	"math"
	"os"
	"sort"
	"strings"
	"testing"

	"firefight/internal/orbat"
	"firefight/internal/protocol"
)

type parityCase struct {
	Name string          `json:"name"`
	Doc  json.RawMessage `json:"doc"`
	Opts *struct {
		Limits *orbat.Limits `json:"limits"`
	} `json:"opts"`
	Expected struct {
		OK      bool                       `json:"ok"`
		Errors  []protocol.ValidationError `json:"errors"`
		Summary *orbat.Summary             `json:"summary"`
	} `json:"expected"`
}

func TestORBATJSParity65Cases(t *testing.T) {
	raw, err := os.ReadFile("testdata/parity_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []parityCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 60 {
		t.Fatalf("对拍用例数量异常：%d", len(cases))
	}

	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			var opts orbat.Options
			if tc.Opts != nil {
				opts.Limits = tc.Opts.Limits
			}
			got := orbat.Validate(tc.Doc, opts)
			if got.OK != tc.Expected.OK {
				t.Fatalf("OK=%v，期望 %v；错误：%+v", got.OK, tc.Expected.OK, got.Errors)
			}
			if len(got.Errors) != len(tc.Expected.Errors) {
				t.Fatalf("错误条数 %d != %d：%+v", len(got.Errors), len(tc.Expected.Errors), got.Errors)
			}
			gotKeys, wantKeys := make([]string, len(got.Errors)), make([]string, len(tc.Expected.Errors))
			for i, e := range got.Errors {
				gotKeys[i] = e.Code + "@" + e.Path
			}
			for i, e := range tc.Expected.Errors {
				wantKeys[i] = e.Code + "@" + e.Path
			}
			sort.Strings(gotKeys)
			sort.Strings(wantKeys)
			for i := range gotKeys {
				if gotKeys[i] != wantKeys[i] {
					t.Fatalf("错误码/路径不一致：\n got=%v\nwant=%v", gotKeys, wantKeys)
				}
			}

			if (got.Summary == nil) != (tc.Expected.Summary == nil) {
				t.Fatalf("Summary 存在性不一致：got=%v want=%v", got.Summary != nil, tc.Expected.Summary != nil)
			}
			if got.Summary != nil {
				g, w := got.Summary, tc.Expected.Summary
				if g.UnitCount != w.UnitCount || g.CostUSD != w.CostUSD || g.UavCostUSD != w.UavCostUSD ||
					math.Abs(g.InfantryRatio-w.InfantryRatio) > 1e-12 ||
					math.Abs(g.Mixed.K-w.Mixed.K) > 1e-12 || math.Abs(g.Mixed.M-w.Mixed.M) > 1e-12 ||
					g.Companies != w.Companies || g.InfantryCount != w.InfantryCount {
					t.Fatalf("摘要数值不一致：got=%+v want=%+v", *g, *w)
				}
				gCountries, _ := json.Marshal(g.Countries)
				wCountries, _ := json.Marshal(w.Countries)
				if string(gCountries) != string(wCountries) {
					t.Fatalf("来源国不一致：%s != %s", gCountries, wCountries)
				}
			}

			compiled, err := orbat.Compile(tc.Doc, opts)
			if tc.Expected.OK {
				if err != nil {
					t.Fatalf("合法 ORBAT Compile 失败：%v", err)
				}
				if len(compiled.Units) != tc.Expected.Summary.UnitCount {
					t.Fatalf("编译单位数 %d != %d", len(compiled.Units), tc.Expected.Summary.UnitCount)
				}
			} else {
				var ce *orbat.CompileError
				if err == nil {
					t.Fatal("非法 ORBAT Compile 未返回错误")
				}
				if !asCompileError(err, &ce) || len(ce.Errors) != len(tc.Expected.Errors) {
					t.Fatalf("CompileError 明细不符：%T %v", err, err)
				}
			}
		})
	}
}

func asCompileError(err error, out **orbat.CompileError) bool {
	for err != nil {
		if ce, ok := err.(*orbat.CompileError); ok {
			*out = ce
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func TestComputeMixedFormulaAndLimitsCopy(t *testing.T) {
	cases := []struct {
		f, r, m, k float64
	}{
		{1, 0, 0, 1}, {1, 0.5, 0, 1}, {2, 0, 1, 0.92},
		{2, 0.5, 2, 0.84}, {3, 0.5, 4, 0.68}, {3, 1, 6, 0.6},
	}
	for _, tc := range cases {
		got := orbat.ComputeMixed(tc.f, tc.r)
		if math.Abs(got.M-tc.m) > 1e-12 || math.Abs(got.K-tc.k) > 1e-12 {
			t.Errorf("ComputeMixed(%v,%v)=%+v，期望 M=%v K=%v", tc.f, tc.r, got, tc.m, tc.k)
		}
	}
	l1 := orbat.DefaultLimits()
	l1.ClassCaps["recon"] = orbat.ClassCap{Count: 1}
	l2 := orbat.DefaultLimits()
	if l2.ClassCaps["recon"].Count != 20 || l1.BudgetUSD != 120_000_000 {
		t.Fatal("DefaultLimits 未返回独立副本")
	}
	if !strings.Contains((&orbat.CompileError{}).Error(), "ORBAT 校验失败") {
		t.Fatal("CompileError 文案异常")
	}

	// LimitsExact 允许显式把 minInfantryRatio 设为 0 关闭下限
	raw := []byte(`{"version":1,"units":[],"companies":[]}`)
	exact := orbat.DefaultLimits()
	exact.MinInfantryRatio = 0
	r := orbat.Validate(raw, orbat.Options{Limits: &exact, LimitsExact: true})
	for _, e := range r.Errors {
		if e.Path == "$.units" && e.Message != "" && strings.Contains(e.Message, "步兵比例") {
			t.Fatalf("LimitsExact 未允许 minInfantryRatio=0：%v", e)
		}
	}
}
