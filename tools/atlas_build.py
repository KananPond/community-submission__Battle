import json, math, os, sys, traceback
from collections import defaultdict

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from atlas_core import (N, KM, CELL, LC_COLOR, DEN_COLOR,
                        bbox, fetch_osm, fetch_dem, write_json)

RX, RY, SCALE = 48.0, 36.0, 0.72
MAPW = KM * 1000.0 * SCALE
MAPH = MAPW
# 格宽固定 72 单位，地图越大画布越宽；标题/刻度/图例/目标点标记若保持绝对尺寸，
# 放大地图后会缩成看不见的小字，所以按画布宽度等比放大（3km 图时 U=1，即旧观感）。
U = MAPW / 2160.0
OX, OY = 120.0 * U, 228.0 * U
BOT = OY + MAPH
VBW, VBH = int(2 * OX + MAPW), int(BOT + 312 * U)
BASE = dict(LC_COLOR)
BASE["U"] = "#2E2B24"
BASE["u"] = "#302E27"

OBJ_KIND = {"core": "城镇核心区", "edge": "城镇边缘区", "hub": "交通枢纽", "height": "高地/观测哨"}
OBJ_COLOR = {"core": "#E2574C", "edge": "#E09A4C", "hub": "#E0D14C", "height": "#9C7BE0"}
OBJ_QUOTA = (("core", 1), ("hub", 2), ("height", 2), ("edge", 2))
OBJ_TOTAL = 7
MIN_OBJ_GAP = 15
EDGE_MARGIN = 5
MAJOR_ROADS = ("trunk", "primary", "secondary", "tertiary")
BUCKET = 500.0


def hex_m(c, r):
    return ((c + 0.5) * CELL, (r + 0.5) * CELL + (c % 2) * CELL / 2)


def px(xm):
    return OX + xm * SCALE


def py(ym):
    return OY + (KM * 1000.0 - ym) * SCALE


def hexpts(c, r):
    xm, ym = hex_m(c, r)
    cx, cy = px(xm), py(ym)
    return [(cx - RX / 2, cy - RY), (cx + RX / 2, cy - RY), (cx + RX, cy),
            (cx + RX / 2, cy + RY), (cx - RX / 2, cy + RY), (cx - RX, cy)]


def hex_neighbors(c, r):
    """六个邻格，与 Dev/Exp_js/src/protocol/hex.js 的 neighbors() 逐条一致。

    奇数列向北偏半格，所以奇偶两套偏移不同：奇数列的东北/东南邻在 r+1/r，
    偶数列在 r/r-1。用 3×3 方格窗口代替会把跨列的非邻格算进来。
    """
    if c % 2 == 1:
        return [(c, r + 1), (c, r - 1), (c + 1, r + 1), (c + 1, r), (c - 1, r + 1), (c - 1, r)]
    return [(c, r + 1), (c, r - 1), (c + 1, r), (c + 1, r - 1), (c - 1, r), (c - 1, r - 1)]


def hex_ring(c, r):
    """自身 + 六个邻格，格式 (col, row)，按边界裁掉越界项。"""
    return [(cc, rr) for cc, rr in [(c, r)] + hex_neighbors(c, r) if 0 <= cc < N and 0 <= rr < N]


def pts_attr(p):
    return " ".join(f"{x:.1f},{y:.1f}" for x, y in p)


def path_of(p):
    return "M" + " L".join(f"{x:.1f} {y:.1f}" for x, y in p) + " Z"


def poly_area(p):
    s = 0.0
    for i in range(len(p) - 1):
        s += p[i][0] * p[i + 1][1] - p[i + 1][0] * p[i][1]
    return abs(s) / 2.0


def inside(pt, poly):
    x, y = pt
    c = False
    n = len(poly)
    for i in range(n):
        x1, y1 = poly[i]
        x2, y2 = poly[(i + 1) % n]
        if ((y1 > y) != (y2 > y)) and (x < (x2 - x1) * (y - y1) / (y2 - y1 + 1e-12) + x1):
            c = not c
    return c


def dist_seg(p, a, b):
    px_, py_ = p
    ax, ay = a
    bx, by = b
    dx, dy = bx - ax, by - ay
    if dx == 0 and dy == 0:
        return math.hypot(px_ - ax, py_ - ay)
    t = max(0, min(1, ((px_ - ax) * dx + (py_ - ay) * dy) / (dx * dx + dy * dy)))
    return math.hypot(px_ - (ax + t * dx), py_ - (ay + t * dy))


def _bucket_polys(polys):
    g = defaultdict(list)
    for i, p in enumerate(polys):
        xs = [q[0] for q in p]
        ys = [q[1] for q in p]
        for bx in range(int(min(xs) // BUCKET), int(max(xs) // BUCKET) + 1):
            for by in range(int(min(ys) // BUCKET), int(max(ys) // BUCKET) + 1):
                g[(bx, by)].append(i)
    return g


def _bucket_segments(segs):
    g = defaultdict(list)
    for i, (a, b) in enumerate(segs):
        for bx in range(int(min(a[0], b[0]) // BUCKET), int(max(a[0], b[0]) // BUCKET) + 1):
            for by in range(int(min(a[1], b[1]) // BUCKET), int(max(a[1], b[1]) // BUCKET) + 1):
                g[(bx, by)].append(i)
    return g


def _near(buckets, xm, ym):
    """点位附近的候选要素：多边形按包含关系登记，线段要向外多看一圈（判定带 40m）。"""
    bx, by = int(xm // BUCKET), int(ym // BUCKET)
    out = set()
    for dx in (-1, 0, 1):
        for dy in (-1, 0, 1):
            out.update(buckets.get((bx + dx, by + dy), ()))
    return out


def classify(site, els, B):
    lat0 = (B[0] + B[2]) / 2
    KY = 111320.0
    KX = KY * math.cos(math.radians(lat0))

    def to_m(lat, lon):
        return ((lon - B[1]) * KX, (lat - B[0]) * KY)

    bld, forest, water, roads, streams = [], [], [], [], []
    mil = False

    for e in els:
        tags = e.get("tags", {})
        if tags.get("landuse") == "military":
            mil = True
        if e["type"] == "relation":
            if tags.get("natural") == "wood" or tags.get("landuse") == "forest":
                for m in e.get("members", []):
                    g = m.get("geometry")
                    if g and len(g) >= 3 and m.get("role") in ("outer", ""):
                        forest.append([to_m(p["lat"], p["lon"]) for p in g if "lat" in p])
            continue
        g = e.get("geometry") or []
        if len(g) < 2:
            continue
        p = [to_m(q["lat"], q["lon"]) for q in g]
        if "building" in tags:
            if len(p) >= 3:
                bld.append(p)
        elif "highway" in tags:
            roads.append({"cls": tags["highway"], "p": p})
        elif "waterway" in tags:
            streams.append({"kind": tags["waterway"], "p": p})
        elif tags.get("natural") == "water":
            if len(p) >= 3:
                water.append(p)
        elif tags.get("natural") == "wood" or tags.get("landuse") == "forest":
            if len(p) >= 3:
                forest.append(p)

    pts = []
    for r in range(N):
        for c in range(N):
            xm, ym = hex_m(c, r)
            pts.append((B[0] + ym / KY, B[1] + xm / KX))
    elev = fetch_dem(site, B, pts)
    vals = sorted(v for row in elev for v in row)
    lo, hi = vals[0], vals[-1]
    relief = hi - lo
    if relief < 25:
        TH_H = TH_h = hi + 1
    else:
        TH_H = vals[int(len(vals) * 0.90)]
        TH_h = vals[int(len(vals) * 0.70)]

    bcent = [((sum(q[0] for q in p) / len(p), sum(q[1] for q in p) / len(p)), poly_area(p)) for p in bld]
    bgrid = defaultdict(list)
    for i, ((bx, by), _) in enumerate(bcent):
        bgrid[(int(bx // CELL), int(by // CELL))].append(i)

    wbucket = _bucket_polys(water)
    fbucket = _bucket_polys(forest)
    segs, seg_lim = [], []
    for s in streams:
        lim = 40 if s["kind"] in ("river", "canal") else 22
        for a, b in zip(s["p"], s["p"][1:]):
            segs.append((a, b))
            seg_lim.append(lim)
    sbucket = _bucket_segments(segs)

    rsegs, rroad = [], []
    for ri, rd in enumerate(roads):
        if rd["cls"] not in MAJOR_ROADS:
            continue
        for a, b in zip(rd["p"], rd["p"][1:]):
            rsegs.append((a, b))
            rroad.append(ri)
    rbucket = _bucket_segments(rsegs)

    land, den, area_sum, cnt, roadn = [], [], [], [], []
    for r in range(N):
        lr, dr, ar, cr, rr_ = [], [], [], [], []
        for c in range(N):
            xm, ym = hex_m(c, r)
            pt = (xm, ym)
            h = elev[r][c]
            in_w = any(inside(pt, water[i]) for i in _near(wbucket, xm, ym))
            riv = False
            for i in _near(sbucket, xm, ym):
                if dist_seg(pt, segs[i][0], segs[i][1]) < seg_lim[i]:
                    riv = True
                    break
            in_f = any(inside(pt, forest[i]) for i in _near(fbucket, xm, ym))
            if in_w or riv:
                lc = "W"
            elif in_f:
                lc = "F"
            elif h >= TH_H:
                lc = "H"
            elif h >= TH_h:
                lc = "h"
            else:
                lc = "O"
            lr.append(lc)

            s_area, s_cnt = 0.0, 0
            for bx in range(int((xm - 50) // CELL), int((xm + 50) // CELL) + 1):
                for by in range(int((ym - 50) // CELL), int((ym + 50) // CELL) + 1):
                    for i in bgrid.get((bx, by), ()):
                        (cx, cy), a = bcent[i]
                        if abs(cx - xm) <= 50 and abs(cy - ym) <= 50:
                            s_area += a
                            s_cnt += 1
            ratio = s_area / (CELL * CELL)
            d = 0 if s_cnt == 0 else (1 if ratio < 0.10 else (2 if ratio < 0.26 else 3))
            dr.append(d)
            ar.append(round(ratio, 4))
            cr.append(s_cnt)

            hits = set()
            for i in _near(rbucket, xm, ym):
                if dist_seg(pt, rsegs[i][0], rsegs[i][1]) < CELL * 0.5:
                    hits.add(rroad[i])
            rr_.append(len(hits))
        land.append(lr)
        den.append(dr)
        area_sum.append(ar)
        cnt.append(cr)
        roadn.append(rr_)

    land = smooth_land(land)

    terr = []
    for r in range(N):
        row = []
        for c in range(N):
            if land[r][c] == "W":
                row.append("W")
            elif den[r][c] >= 2:
                row.append("U")
            elif den[r][c] == 1:
                row.append("u")
            else:
                row.append(land[r][c])
        terr.append(row)

    return dict(bld=bld, bcent=bcent, forest=forest, water=water, roads=roads,
                streams=streams, elev=elev, land=land, ter=terr, den=den,
                area=area_sum, bcount=cnt, roadn=roadn, military=mil,
                proj=(KX, KY), bbox=B)


def hex_distance(a, b):
    """六角格距离，与 hex.js 的 distance() 同式（odd-q offset → cube）。

    注意不能用 abs(dr)+abs(dc)：offset 坐标下的曼哈顿距离 7，对应的真实格距可能只有 5~6，
    会造成「看起来间隔 7 格、实际只隔 5 格」的目标点。
    """
    q1, r1 = a
    q2, r2 = b
    rr1 = r1 - q1 // 2
    rr2 = r2 - q2 // 2
    s1 = -q1 - rr1
    s2 = -q2 - rr2
    return max(abs(q1 - q2), abs(rr1 - rr2), abs(s1 - s2))


def _clusters(cells):
    seen, out = set(), []
    for start in cells:
        if start in seen:
            continue
        stack, cl = [start], []
        seen.add(start)
        while stack:
            c, r = stack.pop()
            cl.append((c, r))
            for n in hex_neighbors(c, r):
                if n in cells and n not in seen:
                    seen.add(n)
                    stack.append(n)
        out.append(cl)
    return out


def pick_objectives(M):
    """挑 7 个目标点并分成 6.1 的四类（核心区 / 边缘区 / 交通枢纽 / 高地观测哨）。

    每类有自己的打分函数与名额，先满足约束最紧的类别；间距不够时逐格放宽，
    但绝不低于 MIN_OBJ_GAP 的一半——宁可报错也不出非法图。
    """
    T, D, E, R = M["ter"], M["den"], M["elev"], M["roadn"]
    ev = sorted(v for row in E for v in row)
    lo, hi = ev[0], ev[-1]
    p90 = ev[int(len(ev) * 0.90)]

    def ok(c, r):
        return (EDGE_MARGIN <= c < N - EDGE_MARGIN and EDGE_MARGIN <= r < N - EDGE_MARGIN
                and T[r][c] != "W")

    dense = {(c, r) for r in range(N) for c in range(N) if D[r][c] == 3}
    # 簇按「规模降序 + 最小格坐标」定序：dense 是集合，等规模簇的先后否则不确定
    clusters = sorted(_clusters(dense),
                      key=lambda cl: (-len(cl), min(p[1] for p in cl), min(p[0] for p in cl)))
    core_rep = {}
    for cl in clusters:
        mx = sum(c for c, _ in cl) / len(cl)
        my = sum(r for _, r in cl) / len(cl)
        rep = min(cl, key=lambda p: ((p[0] - mx) ** 2 + (p[1] - my) ** 2, p[1], p[0]))
        if not ok(*rep):
            # 簇心落在边缘带 / 水面：退到簇内离簇心最近的合法格；整簇都不合法才换下一簇
            valid = [p for p in cl if ok(*p)]
            if not valid:
                continue
            rep = min(valid, key=lambda p: ((p[0] - mx) ** 2 + (p[1] - my) ** 2, p[1], p[0]))
        core_rep = {rep: len(cl)}
        break

    def score_core(c, r):
        return core_rep.get((c, r))

    def score_hub(c, r):
        return R[r][c] if R[r][c] >= 2 else None

    def score_height(c, r):
        if D[r][c] > 1 or E[r][c] < p90:
            return None
        return (E[r][c] - lo) / max(1.0, hi - lo) * 10

    def score_edge(c, r):
        if D[r][c] < 1:
            return None
        adj = sum(1 for n in hex_neighbors(c, r) if n in dense)
        return adj * 2 + D[r][c]

    scorers = {"core": score_core, "hub": score_hub, "height": score_height, "edge": score_edge}
    chosen = []

    def take(scorer, kind, limit):
        got = 0
        cands = []
        for r in range(N):
            for c in range(N):
                if not ok(c, r):
                    continue
                s = scorer(c, r)
                if s is None:
                    continue
                cands.append((s, r, c))
        cands.sort(key=lambda x: (-x[0], x[1], x[2]))
        for gap in range(MIN_OBJ_GAP, MIN_OBJ_GAP // 2 - 1, -1):
            for _, r, c in cands:
                if got >= limit:
                    break
                if any((c, r) == (cc, rr) or hex_distance((c, r), (cc, rr)) < gap for cc, rr, _ in chosen):
                    continue
                chosen.append((c, r, kind))
                got += 1
            if got >= limit:
                break
        return got

    for kind, quota in OBJ_QUOTA:
        take(scorers[kind], kind, quota)

    if len(chosen) < OBJ_TOTAL:
        def score_any(c, r):
            return D[r][c] * 6 + (E[r][c] - lo) / max(1.0, hi - lo) * 10

        def kind_of(c, r):
            if R[r][c] >= 2:
                return "hub"
            if E[r][c] >= p90 and D[r][c] <= 1:
                return "height"
            return "edge"

        got = 0
        cands = []
        for r in range(N):
            for c in range(N):
                if ok(c, r):
                    cands.append((score_any(c, r), r, c))
        cands.sort(key=lambda x: (-x[0], x[1], x[2]))
        for gap in range(MIN_OBJ_GAP, MIN_OBJ_GAP // 2 - 1, -1):
            for _, r, c in cands:
                if len(chosen) >= OBJ_TOTAL:
                    break
                if any((c, r) == (cc, rr) or hex_distance((c, r), (cc, rr)) < gap for cc, rr, _ in chosen):
                    continue
                chosen.append((c, r, kind_of(c, r)))
                got += 1
            if len(chosen) >= OBJ_TOTAL:
                break

    if len(chosen) < OBJ_TOTAL:
        raise RuntimeError(f"目标点不足：{len(chosen)}/{OBJ_TOTAL}（间距下限 {MIN_OBJ_GAP // 2}）")
    return [{"id": f"O{i + 1}", "hex": [c, r], "kind": k} for i, (c, r, k) in enumerate(chosen)]


def smooth_land(L):
    NAT = {"O", "h", "H"}
    out = [row[:] for row in L]
    for r in range(N):
        for c in range(N):
            if L[r][c] not in NAT:
                continue
            cnt = {}
            for cc, rr in hex_ring(c, r):
                if L[rr][cc] in NAT:
                    cnt[L[rr][cc]] = cnt.get(L[rr][cc], 0) + 1
            if not cnt:
                continue
            out[r][c] = max(cnt.items(), key=lambda x: x[1])[0]
    return out


def shade(E):
    raw = []
    for r in range(N):
        row = []
        for c in range(N):
            hx = E[r][min(N - 1, c + 1)] - E[r][max(0, c - 1)]
            hy = E[min(N - 1, r + 1)][c] - E[max(0, r - 1)][c]
            row.append(max(-1.0, min(1.0, (-hx * 0.7 - hy * 0.7) / 40.0)))
        raw.append(row)
    out = []
    for r in range(N):
        row = []
        for c in range(N):
            s, n = 0.0, 0
            for cc, rr in hex_ring(c, r):
                s += raw[rr][cc]
                n += 1
            row.append(s / n)
        out.append(row)
    return out


def render(site, M):
    T, D, E, L = M["ter"], M["den"], M["elev"], M["land"]
    B = M["bbox"]

    def mp(x, y):
        return px(x), py(y)

    s = []
    a = s.append
    a(f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {VBW} {VBH}" width="100%" '
      f'font-family="Noto Sans SC, Source Han Sans SC, system-ui, sans-serif">')
    a(f'<rect width="{VBW}" height="{VBH}" fill="#0B1016"/>')
    a('<defs>')
    a('<pattern id="wood" width="10" height="10" patternUnits="userSpaceOnUse">'
      '<circle cx="2.5" cy="2.5" r="1.4" fill="#2E6040"/><circle cx="7.5" cy="6.5" r="1.4" fill="#2E6040"/>'
      '</pattern>')
    a('<pattern id="den2" width="7" height="7" patternUnits="userSpaceOnUse">'
      '<path d="M0 7L7 0" stroke="#B9A47E" stroke-width="1.1" opacity="0.85"/></pattern>')
    a(f'<clipPath id="mapclip"><rect x="{OX-10*U:.0f}" y="{OY-10*U:.0f}" width="{MAPW+30*U:.0f}" '
      f'height="{MAPH+30*U:.0f}"/></clipPath>')

    # 底色按颜色合并成一条 path，再用 <use> 复用同一份几何画网格线，省掉一整套重复坐标
    by_color = defaultdict(list)
    for r in range(N):
        for c in range(N):
            by_color[L[r][c]].append(path_of(hexpts(c, r)))
    for i, (k, d) in enumerate(sorted(by_color.items())):
        a(f'<path id="land{i}" d="{" ".join(d)}"/>')
    a('</defs>')

    a(f'<text x="{OX:.0f}" y="{66*U:.0f}" fill="#EDE8DC" font-size="{42*U:.0f}" font-weight="500">'
      f'{site["name"]} · {site["theme"]}</text>')
    a(f'<text x="{OX:.0f}" y="{106*U:.0f}" fill="#93A0AD" font-size="{22*U:.0f}">'
      f'{site["id"]}　|　{site["region"]}　|　中心 {site["lat"]:.5f}N, {site["lon"]:.5f}E　|　'
      f'{KM:g}km × {KM:g}km · {N} × {N} 六角格</text>')
    a(f'<text x="{OX:.0f}" y="{140*U:.0f}" fill="#6E7C8A" font-size="{19*U:.0f}">'
      f'校验范围　S {B[0]:.5f}　W {B[1]:.5f}　N {B[2]:.5f}　E {B[3]:.5f}</text>')

    for i, (k, _) in enumerate(sorted(by_color.items())):
        a(f'<use href="#land{i}" fill="{BASE[k]}"/>')

    sh = shade(E)
    shade_groups = defaultdict(list)
    for r in range(N):
        for c in range(N):
            v = sh[r][c]
            if abs(v) < 0.06:
                continue
            shade_groups[("#FFFFFF" if v > 0 else "#000000", round(abs(v) * 0.26, 2))].append(
                path_of(hexpts(c, r)))
    for (col, op), d in sorted(shade_groups.items()):
        a(f'<path d="{" ".join(d)}" fill="{col}" opacity="{op}"/>')

    a('<g clip-path="url(#mapclip)">')

    fp = [path_of([mp(x, y) for x, y in f]) for f in M["forest"]]
    if fp:
        a(f'<path d="{" ".join(fp)}" fill="url(#wood)" fill-rule="evenodd" opacity="0.95"/>')

    tiers = {1: [], 2: [], 3: []}
    for p in M["bld"]:
        cx = sum(q[0] for q in p) / len(p)
        cy = sum(q[1] for q in p) / len(p)
        c = min(N - 1, max(0, int(cx / CELL)))
        r = min(N - 1, max(0, int((cy - (c % 2) * CELL / 2) / CELL)))
        d = D[r][c]
        if d == 0:
            continue
        tiers[d].append(path_of([mp(x, y) for x, y in p]))

    for d in (1, 2, 3):
        if not tiers[d]:
            continue
        a(f'<path d="{" ".join(tiers[d])}" fill="{DEN_COLOR[d]}" fill-rule="evenodd" '
          f'stroke="#0B1016" stroke-width="{0.5 if d==1 else 0.9}"/>')

    for st in M["streams"]:
        if st["kind"] == "ditch":
            continue
        p = [mp(x, y) for x, y in st["p"]]
        d = "M" + " L".join(f"{x:.1f} {y:.1f}" for x, y in p)
        w = 7 if st["kind"] in ("river", "canal") else 3
        a(f'<path d="{d}" fill="none" stroke="#0E2F49" stroke-width="{w+3}" stroke-linecap="round"/>')
        a(f'<path d="{d}" fill="none" stroke="#4FA8D8" stroke-width="{w}" stroke-linecap="round"/>')

    for rd in M["roads"]:
        p = [mp(x, y) for x, y in rd["p"]]
        d = "M" + " L".join(f"{x:.1f} {y:.1f}" for x, y in p)
        w = {"trunk": 9, "primary": 7.5, "secondary": 6, "tertiary": 5,
             "unclassified": 3.4, "residential": 3.2, "service": 2}.get(rd["cls"], 2)
        a(f'<path d="{d}" fill="none" stroke="#1A1712" stroke-width="{w+2.4}" stroke-linecap="round"/>')
        a(f'<path d="{d}" fill="none" stroke="#D9C58C" stroke-width="{w}" stroke-linecap="round"/>')

    a('</g>')

    a(f'<g fill="none" stroke="#0B1016" stroke-width="{1.3*U**0.5:.1f}" opacity="0.55">')
    for i in range(len(by_color)):
        a(f'<use href="#land{i}"/>')
    a('</g>')

    for o in M["obj"]:
        c, r = o["hex"]
        xm, ym = hex_m(c, r)
        cx, cy = px(xm), py(ym)
        col = OBJ_COLOR[o["kind"]]
        a(f'<circle cx="{cx:.0f}" cy="{cy:.0f}" r="{26*U:.0f}" fill="#0B1016" opacity="0.75"/>')
        a(f'<circle cx="{cx:.0f}" cy="{cy:.0f}" r="{21*U:.0f}" fill="none" stroke="{col}" '
          f'stroke-width="{5*U:.0f}"/>')
        a(f'<text x="{cx:.0f}" y="{cy+8*U:.0f}" fill="#F3EDE0" font-size="{22*U:.0f}" font-weight="500" '
          f'text-anchor="middle">{o["id"]}</text>')

    for c in range(0, N, 10):
        xm, _ = hex_m(c, 0)
        a(f'<text x="{px(xm):.0f}" y="{BOT+86*U:.0f}" fill="#5F6B78" font-size="{18*U:.0f}" '
          f'text-anchor="middle">{c}</text>')
    for r in range(0, N, 10):
        xm, ym = hex_m(0, r)
        a(f'<text x="{OX-58*U:.0f}" y="{py(ym)+7*U:.0f}" fill="#5F6B78" font-size="{18*U:.0f}" '
          f'text-anchor="end">{r}</text>')

    for i in range(5):
        la = B[0] + (B[2] - B[0]) * i / 4
        y = py((la - B[0]) * 111320.0)
        a(f'<line x1="{OX-30*U:.0f}" y1="{y:.0f}" x2="{OX-18*U:.0f}" y2="{y:.0f}" stroke="#4A5561" '
          f'stroke-width="{2*U:.0f}"/>')
        a(f'<text x="{OX-38*U:.0f}" y="{y+6*U:.0f}" fill="#7C8894" font-size="{16*U:.0f}" '
          f'text-anchor="end">{la:.4f}</text>')
    for i in range(5):
        lo = B[1] + (B[3] - B[1]) * i / 4
        x = px((lo - B[1]) * M["proj"][0])
        a(f'<line x1="{x:.0f}" y1="{BOT+36*U:.0f}" x2="{x:.0f}" y2="{BOT+48*U:.0f}" '
          f'stroke="#4A5561" stroke-width="{2*U:.0f}"/>')
        a(f'<text x="{x:.0f}" y="{BOT+118*U:.0f}" fill="#7C8894" font-size="{16*U:.0f}" '
          f'text-anchor="middle">{lo:.4f}</text>')

    sx = OX
    sy = BOT + 160 * U
    a(f'<line x1="{sx}" y1="{sy}" x2="{sx+1000*SCALE:.0f}" y2="{sy}" stroke="#C9D2DA" '
      f'stroke-width="{4*U:.0f}"/>')
    for i in (0, 1):
        xx = sx + i * 1000 * SCALE
        a(f'<line x1="{xx:.0f}" y1="{sy-9*U:.0f}" x2="{xx:.0f}" y2="{sy+9*U:.0f}" stroke="#C9D2DA" '
          f'stroke-width="{4*U:.0f}"/>')
    a(f'<text x="{sx+1000*SCALE+16*U:.0f}" y="{sy+8*U:.0f}" fill="#C9D2DA" '
      f'font-size="{21*U:.0f}">1 km</text>')

    a(f'<g transform="translate({VBW-150*U:.0f},{OY-40*U:.0f})">'
      f'<path d="M0 {40*U:.0f}L0 {-6*U:.0f}M0 {-6*U:.0f}L{-9*U:.0f} {8*U:.0f}M0 {-6*U:.0f}L{9*U:.0f} {8*U:.0f}" '
      f'stroke="#93A0AD" stroke-width="{3.4*U:.1f}" fill="none"/>'
      f'<text x="0" y="{-16*U:.0f}" fill="#93A0AD" font-size="{20*U:.0f}" text-anchor="middle">N</text></g>')

    ly = BOT + 216 * U
    a(f'<text x="{OX:.0f}" y="{ly:.0f}" fill="#93A0AD" font-size="{20*U:.0f}">地形</text>')
    items = [("开阔地", "O"), ("缓丘", "h"), ("高地", "H"), ("树林", "F"), ("河流", "W")]
    for i, (lab, k) in enumerate(items):
        x = 200 * U + i * 150 * U
        a(f'<rect x="{x:.0f}" y="{ly-15*U:.0f}" width="{26*U:.0f}" height="{18*U:.0f}" rx="{3*U:.0f}" '
          f'fill="{BASE[k]}" stroke="#3A4550"/>')
        a(f'<text x="{x+34*U:.0f}" y="{ly:.0f}" fill="#A9B4BF" font-size="{19*U:.0f}">{lab}</text>')

    a(f'<text x="{980*U:.0f}" y="{ly:.0f}" fill="#93A0AD" font-size="{20*U:.0f}">建筑密度</text>')
    for i, (lab, d) in enumerate([("零散", 1), ("村落", 2), ("密集街区", 3)]):
        x = 1090 * U + i * 150 * U
        a(f'<rect x="{x:.0f}" y="{ly-15*U:.0f}" width="{26*U:.0f}" height="{18*U:.0f}" rx="{3*U:.0f}" '
          f'fill="{DEN_COLOR[d]}" stroke="#3A4550"/>')
        a(f'<text x="{x+34*U:.0f}" y="{ly:.0f}" fill="#A9B4BF" font-size="{19*U:.0f}">{lab}</text>')

    a(f'<text x="{1580*U:.0f}" y="{ly:.0f}" fill="#93A0AD" font-size="{20*U:.0f}">目标点</text>')
    for i, (k, lab) in enumerate(OBJ_KIND.items()):
        x = 1670 * U + i * 190 * U
        a(f'<circle cx="{x:.0f}" cy="{ly-6*U:.0f}" r="{11*U:.0f}" fill="none" stroke="{OBJ_COLOR[k]}" '
          f'stroke-width="{4*U:.0f}"/>')
        a(f'<text x="{x+18*U:.0f}" y="{ly:.0f}" fill="#A9B4BF" font-size="{18*U:.0f}">{lab}</text>')

    a(f'<text x="{OX:.0f}" y="{ly+44*U:.0f}" fill="#55616D" font-size="{17*U:.0f}">'
      f'数据：OpenStreetMap contributors (ODbL) + Mapzen Terrain Tiles（AWS Open Data）　|　'
      f'自绘六角格，未使用境外地图瓦片　|　坐标为推演范围，不作导航用途</text>')
    a("</svg>")
    return "\n".join(s)


def build(site, outdir):
    print(f"[{site['id']}] fetch osm", file=sys.stderr)
    els = fetch_osm(site)["elements"]
    B = bbox((site["lat"], site["lon"]), KM)
    print(f"[{site['id']}] classify ({len(els)} el)", file=sys.stderr)
    M = classify(site, els, B)
    M["obj"] = pick_objectives(M)

    svg = render(site, M)
    svg_path = os.path.join(outdir, site["id"] + ".svg")
    tmp_svg = svg_path + ".tmp"
    with open(tmp_svg, "w", encoding="utf-8") as f:
        f.write(svg)
    os.replace(tmp_svg, svg_path)

    stats = {}
    for r in range(N):
        for c in range(N):
            stats[M["ter"][r][c]] = stats.get(M["ter"][r][c], 0) + 1

    cfg = {
        "id": site["id"], "name": site["name"], "tier": site["tier"],
        "region": site["region"], "theme": site["theme"],
        "center": {"lat": site["lat"], "lon": site["lon"]},
        "bbox": {"south": round(B[0], 6), "west": round(B[1], 6),
                 "north": round(B[2], 6), "east": round(B[3], 6)},
        "grid": {"cols": N, "rows": N, "hex_m": int(CELL), "size_m": int(KM * 1000)},
        "military_in_bbox": M["military"],
        "composition": stats,
        "objectives": M["obj"],
        "terrain": M["ter"],
        "landcover": M["land"],
        "building_density": M["den"],
        "elevation_m": [[round(v, 1) for v in row] for row in M["elev"]],
        "sources": ["OpenStreetMap contributors (ODbL)",
                    "Mapzen Terrain Tiles (AWS Open Data, elevation-tiles-prod)"],
        "note": ("坐标供校验；地形由真实地理数据推算，六角格为推演抽象，不作导航用途。"
                 "terrain / landcover / building_density / elevation_m 均为 [row][col]，"
                 "row 0 = 最南一行、col 0 = 最西一列（R-1.1：左下为 [0,0]，row 增大向北）。"
                 "objectives[].kind 取 core / edge / hub / height，对应 6.1 的四类控点。"),
    }
    write_json(os.path.join(outdir, site["id"] + ".json"), cfg)
    print(f"[{site['id']}] ok  {stats}  obj={[(o['id'], o['hex'], o['kind']) for o in M['obj']]}",
          file=sys.stderr)
    return cfg


if __name__ == "__main__":
    root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
    sites = json.load(open(os.path.join(root, "tools", "atlas_sites.json"), encoding="utf-8"))
    which = sys.argv[1] if len(sys.argv) > 1 else None
    outdir = os.environ.get("ATLAS_OUTDIR") or os.path.join(root, "Dev", "Maps")
    os.makedirs(outdir, exist_ok=True)
    fails = []
    for s in sites:
        if which and s["id"] != which:
            continue
        try:
            build(s, outdir)
        except Exception:
            print(f"[{s['id']}] FAILED", file=sys.stderr)
            traceback.print_exc()
            fails.append(s["id"])
    if fails:
        print(f"FAILED {len(fails)}: {fails}", file=sys.stderr)
        sys.exit(1)
    if which:
        print(f"built {which}", file=sys.stderr)
