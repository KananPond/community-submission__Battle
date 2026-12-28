#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""由 Dev/Maps 生成 index.json / index.html / CATALOG.md 并同步引擎、选手包与发布副本。

先全量校验再写盘：任何地图缺失、JSON 损坏、字段缺失或 grid 不一致都会非零退出，
绝不发布部分地图索引。纯标准库，不依赖 numpy。
"""

from __future__ import annotations

import json
import os
import shutil
import sys
from pathlib import Path

OBJ_KIND = {"core": "城镇核心区", "edge": "城镇边缘区", "hub": "交通枢纽", "height": "高地/观测哨"}
LAB = {"O": "开阔地", "h": "缓丘", "H": "高地", "F": "树林",
       "U": "建筑群", "u": "零散建筑", "W": "河流"}
REQUIRED = ("id", "name", "tier", "region", "theme", "center", "bbox", "grid", "objectives")
ROOT = Path(__file__).resolve().parent.parent


def _atomic_text(path: Path, text: str) -> None:
    tmp = path.with_name(path.name + f".{os.getpid()}.tmp")
    try:
        tmp.write_text(text, encoding="utf-8")
        os.replace(tmp, path)
    finally:
        if tmp.exists():
            tmp.unlink()


def _render_html(maps: list[dict], grid: dict, debug_count: int, comp_count: int) -> str:
    rows = []
    for m in maps:
        c = m["center"]
        o = ", ".join(f"{x['id']}({x['hex'][0]},{x['hex'][1]}) {OBJ_KIND.get(x.get('kind'), '?')}" for x in m["objectives"])
        rows.append(f"""<a class="card" href="{m['id']}.svg" target="_blank">
<img src="{m['id']}.svg" loading="lazy" alt="{m['name']}">
<div class="meta">
<div class="nm">{m['name']}<span class="tag {'dbg' if m['tier']=='debug' else 'cmp'}">{'调试' if m['tier']=='debug' else '比赛'}</span></div>
<div class="th">{m['theme']}</div>
<div class="co">{m['id']} · {c['lat']:.5f}N {c['lon']:.5f}E</div>
<div class="co">目标 {o}</div>
</div></a>""")
    return f"""<!DOCTYPE html><html lang="zh-CN"><head><meta charset="utf-8">
<title>火力战 · 战场地图集（{len(maps)} 张）</title>
<style>
body{{margin:0;background:#0B1016;color:#E7E2D6;font-family:"Noto Sans SC",system-ui,sans-serif;padding:36px 40px 60px}}
h1{{font-size:24px;font-weight:500;margin:0 0 6px}}
.sub{{color:#8D99A6;font-size:13px;margin-bottom:26px;line-height:1.7}}
.grid{{display:grid;grid-template-columns:repeat(auto-fill,minmax(300px,1fr));gap:18px}}
.card{{background:#121922;border:1px solid #1E2833;border-radius:10px;overflow:hidden;text-decoration:none;color:inherit;display:block}}
.card img{{width:100%;display:block;background:#0B1016}}
.meta{{padding:10px 12px 12px}}
.nm{{font-size:14px;font-weight:500;display:flex;align-items:center;gap:8px}}
.tag{{font-size:10px;padding:1px 6px;border-radius:4px;font-weight:400}}
.dbg{{background:#1D3A2C;color:#7FC79E}}
.cmp{{background:#3A241F;color:#E0907F}}
.th{{font-size:12px;color:#93A0AD;margin-top:3px}}
.co{{font-size:11px;color:#6E7C8A;margin-top:3px;font-variant-numeric:tabular-nums}}
</style></head><body>
<h1>火力战 · 战场地图集</h1>
<div class="sub">{len(maps)} 张真实地形图（{debug_count} 调试 + {comp_count} 比赛）· {grid['size_m'] / 1000:g}km×{grid['size_m'] / 1000:g}km · {grid['cols']}×{grid['rows']} 六角格 · 格宽 {grid['hex_m']}m<br>
数据：OpenStreetMap 地物 + Mapzen Terrain Tiles 高程　|　坐标为 WGS-84，用于校验，不作导航用途</div>
<div class="grid">{''.join(rows)}</div>
</body></html>"""


def _render_md(maps: list[dict], debug_count: int, comp_count: int) -> str:
    md = ["# 地图清单", "",
          f"共 {len(maps)} 张：调试图 {debug_count} 张（随选手包下发）、比赛图 {comp_count} 张。",
          "坐标均为 WGS-84 十进制度，可直接在地图服务中定位核对。", "",
          "| # | ID | 名称 | 图别 | 区域 | 中心坐标 | 校验范围 S/W/N/E | 目标点 | 地形构成 |",
          "|---|---|---|---|---|---|---|---|---|"]
    for i, m in enumerate(maps, 1):
        c, b = m["center"], m["bbox"]
        comps = "　".join(f"{k}{v}%" for k, v in list(m["composition"].items())[:5])
        obj = " ".join(f"{x['id']}({x['hex'][0]},{x['hex'][1]}){OBJ_KIND.get(x.get('kind'), '?')}" for x in m["objectives"])
        md.append(f"| {i} | `{m['id']}` | {m['name']} | {'调试' if m['tier']=='debug' else '比赛'} | {m['region']} | "
                  f"{c['lat']:.5f}, {c['lon']:.5f} | {b['south']:.4f} / {b['west']:.4f} / {b['north']:.4f} / {b['east']:.4f} | "
                  f"{obj} | {comps} |")
    return "\n".join(md) + "\n"


def build_index(root: Path = ROOT) -> dict:
    root = Path(root)
    maps_dir = root / "Dev" / "Maps"
    sites = json.loads((root / "tools" / "atlas_sites.json").read_text(encoding="utf-8"))

    maps, errors = [], []
    grid = None
    for s in sites:
        sid = s["id"]
        jp = maps_dir / f"{sid}.json"
        sp = maps_dir / f"{sid}.svg"
        if not (jp.is_file() and sp.is_file()):
            errors.append(f"缺地图或 SVG：{sid}")
            continue
        try:
            d = json.loads(jp.read_text(encoding="utf-8"))
        except Exception as e:  # noqa: BLE001
            errors.append(f"BAD JSON {sid}: {e}")
            continue
        lack = [k for k in REQUIRED if k not in d]
        if lack:
            errors.append(f"BAD SCHEMA {sid}: 缺 {lack}")
            continue
        if grid is None:
            grid = d["grid"]
        if d["grid"] != grid:
            errors.append(f"GRID MISMATCH {sid}: {d['grid']} != {grid}")
            continue
        comp = d.get("composition", {})
        total = sum(comp.values()) or 1
        maps.append({
            "id": d["id"], "name": d["name"], "tier": d["tier"],
            "region": d["region"], "theme": d["theme"],
            "center": d["center"], "bbox": d["bbox"], "grid": d["grid"],
            "objectives": d["objectives"],
            "scenario_mode": (d.get("scenario") or {}).get("mode"),
            "scenario_name": (d.get("scenario") or {}).get("name"),
            "military_in_bbox": d.get("military_in_bbox", False),
            "composition": {LAB.get(k, k): round(v / total * 100, 1) for k, v in sorted(comp.items(), key=lambda x: -x[1])},
            "files": {"json": f"{d['id']}.json", "svg": f"{d['id']}.svg"},
            "size_bytes": {"json": jp.stat().st_size, "svg": sp.stat().st_size},
        })

    if errors or not maps:
        raise RuntimeError("地图索引全量校验失败，未写入任何索引：\n  " + "\n  ".join(errors or ["no maps built yet"]))

    maps.sort(key=lambda m: (m["tier"] != "debug", m["id"]))
    debug = [m["id"] for m in maps if m["tier"] == "debug"]
    comp_ids = [m["id"] for m in maps if m["tier"] == "competition"]
    idx = {
        "version": 1, "generated_from": "tools/atlas_sites.json", "grid": grid,
        "total": len(maps), "debug_count": len(debug), "competition_count": len(comp_ids),
        "coordinate_note": "每张图的 center / bbox 为 WGS-84 十进制度，可直接在任意地图服务中定位校验；"
                           f"bbox 为 {grid['size_m'] / 1000:g}km×{grid['size_m'] / 1000:g}km 方框的西南角与东北角。",
        "sources": ["OpenStreetMap contributors (ODbL)",
                    "Mapzen Terrain Tiles (AWS Open Data, elevation-tiles-prod)"],
        "maps": maps,
    }

    index_json = json.dumps(idx, ensure_ascii=False, indent=1)
    index_html = _render_html(maps, grid, len(debug), len(comp_ids))
    catalog_md = _render_md(maps, len(debug), len(comp_ids))

    # 校验全部通过后才写索引与同步副本（含 index.html）
    _atomic_text(maps_dir / "index.json", index_json)
    _atomic_text(maps_dir / "index.html", index_html)
    _atomic_text(maps_dir / "CATALOG.md", catalog_md)

    ws = root / "Dev" / "Src_go" / "workspace" / "maps"
    ws.mkdir(parents=True, exist_ok=True)
    for m in maps:
        if m["tier"] == "debug":
            for ext in ("json", "svg"):
                shutil.copy2(maps_dir / f"{m['id']}.{ext}", ws / f"{m['id']}.{ext}")

    sgm = root / "Dev" / "Src_go" / "Maps"
    sgm.mkdir(parents=True, exist_ok=True)
    for f in maps_dir.iterdir():
        if f.is_file() and (f.suffix in (".json", ".svg", ".html") or f.name == "CATALOG.md"):
            shutil.copy2(f, sgm / f.name)

    rt = root / "Battle" / "Maps"
    if rt.parent.is_dir():
        rt.mkdir(parents=True, exist_ok=True)
        mirror_skip = {"README.md"}
        wanted = set()
        for f in maps_dir.iterdir():
            if not f.is_file() or f.name in mirror_skip or f.suffix not in (".json", ".svg", ".html", ".md"):
                continue
            wanted.add(f.name)
            shutil.copy2(f, rt / f.name)
        for f in rt.iterdir():
            if f.is_file() and f.suffix in (".json", ".svg") and f.name not in wanted:
                f.unlink()

    return {"total": len(maps), "debug": len(debug), "competition": len(comp_ids)}


def main() -> int:
    try:
        r = build_index(ROOT)
    except Exception as e:  # noqa: BLE001
        print(f"ERROR: {e}", file=sys.stderr)
        return 1
    print(f"index: {r['total']} maps (debug {r['debug']}, competition {r['competition']})")
    return 0


if __name__ == "__main__":
    sys.exit(main())
