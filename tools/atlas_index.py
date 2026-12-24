import json, os, shutil, sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
# 内联字典常量，避免仅为取文案而 import atlas_build 触发 numpy 依赖
OBJ_KIND = {"core": "城镇核心区", "edge": "城镇边缘区", "hub": "交通枢纽", "height": "高地/观测哨"}

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
MAPS = os.path.join(ROOT, "Dev", "Maps")

sites = json.load(open(os.path.join(ROOT, "tools", "atlas_sites.json"), encoding="utf-8"))
LAB = {"O": "开阔地", "h": "缓丘", "H": "高地", "F": "树林",
       "U": "建筑群", "u": "零散建筑", "W": "河流"}

maps, missing = [], []
GRID = None
REQUIRED = ("id", "name", "tier", "region", "theme", "center", "bbox", "grid", "objectives")
for s in sites:
    jp = os.path.join(MAPS, s["id"] + ".json")
    sp = os.path.join(MAPS, s["id"] + ".svg")
    if not (os.path.exists(jp) and os.path.exists(sp)):
        missing.append(s["id"])
        continue
    try:
        d = json.load(open(jp, encoding="utf-8"))
    except json.JSONDecodeError as e:
        # 半截 JSON 是最容易出现的坏产物（生成时被杀），单独报出来而不是崩在 KeyError
        print(f"BAD JSON {s['id']}: {e}", file=sys.stderr)
        missing.append(s["id"])
        continue
    lack = [k for k in REQUIRED if k not in d]
    if lack:
        print(f"BAD SCHEMA {s['id']}: 缺 {lack}", file=sys.stderr)
        missing.append(s["id"])
        continue
    comp = d.get("composition", {})
    total = sum(comp.values()) or 1
    GRID = GRID or d["grid"]
    if d["grid"] != GRID:
        print(f"GRID MISMATCH {s['id']}: {d['grid']} != {GRID}", file=sys.stderr)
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
        "size_bytes": {"json": os.path.getsize(jp), "svg": os.path.getsize(sp)},
    })

if not maps:
    print("no maps built yet", file=sys.stderr)
    sys.exit(1)

maps.sort(key=lambda m: (m["tier"] != "debug", m["id"]))
debug = [m["id"] for m in maps if m["tier"] == "debug"]
comp = [m["id"] for m in maps if m["tier"] == "competition"]

idx = {
    "version": 1,
    "generated_from": "tools/atlas_sites.json",
    "grid": GRID,
    "total": len(maps),
    "debug_count": len(debug),
    "competition_count": len(comp),
    "coordinate_note": "每张图的 center / bbox 为 WGS-84 十进制度，可直接在任意地图服务中定位校验；"
                       f"bbox 为 {GRID['size_m'] / 1000:g}km×{GRID['size_m'] / 1000:g}km 方框的西南角与东北角。",
    "sources": ["OpenStreetMap contributors (ODbL)",
                "Mapzen Terrain Tiles (AWS Open Data, elevation-tiles-prod)"],
    "maps": maps,
}
json.dump(idx, open(os.path.join(MAPS, "index.json"), "w", encoding="utf-8"),
          ensure_ascii=False, indent=1)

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

html = f"""<!DOCTYPE html><html lang="zh-CN"><head><meta charset="utf-8">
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
<div class="sub">{len(maps)} 张真实地形图（{len(debug)} 调试 + {len(comp)} 比赛）· {GRID['size_m'] / 1000:g}km×{GRID['size_m'] / 1000:g}km · {GRID['cols']}×{GRID['rows']} 六角格 · 格宽 {GRID['hex_m']}m<br>
数据：OpenStreetMap 地物 + Mapzen Terrain Tiles 高程　|　坐标为 WGS-84，用于校验，不作导航用途</div>
<div class="grid">{''.join(rows)}</div>
</body></html>"""
open(os.path.join(MAPS, "index.html"), "w", encoding="utf-8").write(html)

md = ["# 地图清单", "",
      f"共 {len(maps)} 张：调试图 {len(debug)} 张（随选手包下发）、比赛图 {len(comp)} 张。",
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
open(os.path.join(MAPS, "CATALOG.md"), "w", encoding="utf-8").write("\n".join(md) + "\n")

WS = os.path.join(ROOT, "Dev", "Src_go", "workspace", "maps")
os.makedirs(WS, exist_ok=True)
dn = 0
for m in maps:
    if m["tier"] != "debug":
        continue
    for ext in ("json", "svg"):
        shutil.copy2(os.path.join(MAPS, f"{m['id']}.{ext}"), os.path.join(WS, f"{m['id']}.{ext}"))
        dn += 1
print(f"debug maps into player package: {dn} files -> Dev/Src_go/workspace/maps")

SGM = os.path.join(ROOT, "Dev", "Src_go", "Maps")
os.makedirs(SGM, exist_ok=True)
sn = 0
for f in os.listdir(MAPS):
    if f.endswith((".json", ".svg", "CATALOG.md")) and os.path.isfile(os.path.join(MAPS, f)):
        shutil.copy2(os.path.join(MAPS, f), os.path.join(SGM, f))
        sn += 1
print(f"engine runtime maps synced: {sn} files -> Dev/Src_go/Maps")

RT = os.path.join(ROOT, "Battle", "Maps")
# 只同步「生成物」，绝不同步 README 之类手写文档：
# Battle/Maps/README.md 是给发布副本写的说明，与 Dev/Maps/README.md 内容本就不同，
# 全量覆盖会把它冲成「本目录是源」这种自相矛盾的话。
MIRROR_SUFFIXES = (".json", ".svg", ".html", ".md")
MIRROR_SKIP = {"README.md"}
if os.path.isdir(os.path.dirname(RT)):
    os.makedirs(RT, exist_ok=True)
    wanted = set()
    n = 0
    for f in os.listdir(MAPS):
        if f in MIRROR_SKIP or not f.endswith(MIRROR_SUFFIXES):
            continue
        src = os.path.join(MAPS, f)
        if not os.path.isfile(src):
            continue
        wanted.add(f)
        shutil.copy2(src, os.path.join(RT, f))
        n += 1
    # 只增不删会留下已改名/已下线的旧图，这里清掉不在本次产物里的 .json/.svg
    for f in os.listdir(RT):
        if f.endswith((".json", ".svg")) and f not in wanted:
            os.remove(os.path.join(RT, f))
            print(f"  stale removed: Battle/Maps/{f}")
    print(f"runtime mirror synced: {n} files -> Battle/Maps")
else:
    print(f"skip mirror: {os.path.dirname(RT)} 不存在")

print(f"index: {len(maps)} maps (debug {len(debug)}, competition {len(comp)})")
if missing:
    print("MISSING:", missing)
