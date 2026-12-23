package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"firefight/internal/sim"
)

// loadDeploymentFlags 读取 --deployment / --deployment-blue / --deployment-red（按 mapID 与方提取）。
func loadDeploymentFlags(mapID, both, bluePath, redPath string) (sim.Deployment, sim.Deployment, error) {
	if both != "" {
		if bluePath != "" || redPath != "" {
			return nil, nil, fmt.Errorf("--deployment 不能与 --deployment-blue/--deployment-red 同时指定")
		}
		bluePath, redPath = both, both
	}
	var bd, rd sim.Deployment
	var err error
	if bluePath != "" {
		bd, err = sim.LoadDeploymentFile(bluePath, mapID, "blue")
		if err != nil {
			return nil, nil, fmt.Errorf("蓝方部署文件无效：%w", err)
		}
	}
	if redPath != "" {
		rd, err = sim.LoadDeploymentFile(redPath, mapID, "red")
		if err != nil {
			return nil, nil, fmt.Errorf("红方部署文件无效：%w", err)
		}
	}
	return bd, rd, nil
}

func cmdScenario(args []string) {
	fs := flag.NewFlagSet("scenario", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	mapID := fs.String("map", "c01-burghaun", "地图 id")
	mapDir := fs.String("map-dir", "", "自定义地图目录（缺省用内置 Maps）")
	blue := fs.String("blue", "CN", "蓝方默认编成来源国（未给 --orbat-blue 时用）")
	red := fs.String("red", "RU", "红方默认编成来源国（未给 --orbat-red 时用）")
	orbatBluePath := fs.String("orbat-blue", "", "蓝方 orbat.json 路径")
	orbatRedPath := fs.String("orbat-red", "", "红方 orbat.json 路径")
	depBoth := fs.String("deployment", "", "要校验的双方合并 deployment.json")
	depBlue := fs.String("deployment-blue", "", "要校验的蓝方 deployment.json")
	depRed := fs.String("deployment-red", "", "要校验的红方 deployment.json")
	if err := fs.Parse(args); err != nil {
		os.Exit(2)
	}

	outJSON := func(v any) {
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			fmt.Fprintln(os.Stderr, "序列化失败:", err)
			os.Exit(1)
		}
		fmt.Println(string(b))
	}
	fail := func(msg string) {
		outJSON(map[string]any{"ok": false, "error": msg})
		os.Exit(1)
	}

	blueDoc, err := loadOrbatFlag(*orbatBluePath)
	if err != nil {
		fail(fmt.Sprintf("读取蓝方 ORBAT 失败：%v", err))
	}
	redDoc, err := loadOrbatFlag(*orbatRedPath)
	if err != nil {
		fail(fmt.Sprintf("读取红方 ORBAT 失败：%v", err))
	}

	// 先解析地图拿到真实 map_id（支持给 c01 前缀？arena run 需完整 ID，这里若只给 c01 尝试在目录匹配）
	resolvedMapID := *mapID
	mdir := *mapDir
	if mdir == "" {
		mdir = sim.DefaultMapsDir()
	}
	if _, err := sim.LoadMap(mdir, resolvedMapID); err != nil {
		// 尝试前缀匹配
		if list, lerr := sim.ListMaps(mdir); lerr == nil {
			hits := []string{}
			for _, m := range list {
				if strings.HasPrefix(m.ID, resolvedMapID+"-") || m.ID == resolvedMapID {
					hits = append(hits, m.ID)
				}
			}
			if len(hits) == 1 {
				resolvedMapID = hits[0]
			} else {
				fail(fmt.Sprintf("找不到地图 %s", *mapID))
			}
		} else {
			fail(fmt.Sprintf("读地图失败：%v", err))
		}
	}

	bd, rd, err := loadDeploymentFlags(resolvedMapID, *depBoth, *depBlue, *depRed)
	if err != nil {
		fail(err.Error())
	}

	sc, err := sim.CreateScenario(sim.ScenarioConfig{
		MapID: resolvedMapID, MapDir: *mapDir,
		BlueCountry: strings.ToUpper(*blue), RedCountry: strings.ToUpper(*red),
		BlueOrbat: blueDoc, RedOrbat: redDoc, Seed: 1,
		BlueDeployment: bd, RedDeployment: rd,
	})
	if err != nil {
		fail(fmt.Sprintf("场景或部署校验失败：%v", err))
	}
	e := sc.Engine
	spec := sc.Map.Scenario

	type unitRow struct {
		ID      string `json:"id"`       // 场景单位 ID（deployment.json 可直接用）
		OrbatID string `json:"orbat_id"` // 去前缀 ORBAT ID（deployment.json 也可用）
		Kind    string `json:"kind"`
		Role    string `json:"role"`
		Pos     [2]int `json:"pos"` // 当前落位（传了 deployment 时即校验/应用后的落位）
	}
	blueUnits := []unitRow{}
	redUnits := []unitRow{}
	for _, u := range e.Units {
		r := unitRow{ID: u.ID, Kind: u.Kind, Role: u.Role, Pos: [2]int{u.Pos[0], u.Pos[1]}}
		if u.Side == "blue" {
			r.OrbatID = strings.TrimPrefix(u.ID, "b-")
			blueUnits = append(blueUnits, r)
		} else {
			r.OrbatID = strings.TrimPrefix(u.ID, "r-")
			redUnits = append(redUnits, r)
		}
	}

	type objRow struct {
		ID           string `json:"id"`
		Hex          [2]int `json:"hex"`
		Kind         string `json:"kind"`
		InitialOwner string `json:"initial_owner"`
	}
	objs := []objRow{}
	for _, o := range e.Objectives {
		objs = append(objs, objRow{ID: o.ID, Hex: [2]int{o.Pos[0], o.Pos[1]}, Kind: o.Kind, InitialOwner: o.Owner})
	}

	resp := map[string]any{
		"ok":         true,
		"map_id":     sc.Map.ID,
		"map_name":   sc.Map.Name,
		"theme":      sc.Map.Theme,
		"objectives": objs,
		"units":      map[string]any{"blue": blueUnits, "red": redUnits},
		"deployment_schema": map[string]any{
			"description": "赛前交 deployment.json：把每个要指定位置的己方单位映射到本方初始区域多边形内的 [col,row]。key 可用 units.blue[].id 或 orbat_id。未列出的单位由引擎在区域内自动兜底摆位。引擎校验：在区域内、地形可通行、同格每方堆叠 ≤ 3。",
			"form_single_side": map[string]any{
				"version":     1,
				"map_id":      sc.Map.ID,
				"side":        "blue",
				"deployments": map[string]any{"<单位id>": []int{10, 10}},
			},
			"form_combined": map[string]any{
				"version": 1,
				"map_id":  sc.Map.ID,
				"blue":    map[string]any{"<蓝单位id>": []int{10, 10}},
				"red":     map[string]any{"<红单位id>": []int{120, 140}},
			},
			"form_multi_map": map[string]any{
				"version": 1,
				"maps": map[string]any{
					sc.Map.ID: map[string]any{"blue": map[string]any{"<蓝单位id>": []int{10, 10}}},
				},
			},
		},
	}
	if spec != nil {
		zones := map[string]any{}
		for _, side := range []string{"blue", "red"} {
			poly := spec.InitialZones[side].Polygon
			cells := 0
			if len(poly) >= 3 {
				for c := 0; c < sc.Map.Grid.Cols; c++ {
					for r := 0; r < sc.Map.Grid.Rows; r++ {
						if sim.PointInZone(c, r, poly) {
							cells++
						}
					}
				}
			}
			zones[side] = map[string]any{
				"label":      spec.InitialZones[side].Label,
				"bearing_deg": spec.InitialZones[side].BearingDeg,
				"polygon":    poly,
				"hex_cells":  cells,
			}
		}
		resp["scenario"] = spec
		resp["initial_zones"] = zones
	} else {
		resp["scenario"] = nil
	}
	outJSON(resp)
}
