#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""把冷战推演想定写入 20 张地图 JSON，并在地图 SVG 上画出初始区域与战斗目标。

幂等：重复运行会先移除上一次生成的 SVG 覆盖层，并沿用已保存的 original_objectives。
运行：python tools/apply_scenarios.py
"""

from __future__ import annotations

import json
import math
import os
import re
import subprocess
import sys
from collections import deque

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from coldwar_scenarios import PLANS, MODE_NAMES  # noqa: E402

# 与 tools/atlas_build.py 完全一致的投影常数与公式（自包含纯 Python，避免引入 numpy 依赖）
SCALE = 0.72
KM = 15
CELL = 100.0
KM_M = KM * 1000.0
MAPW = KM_M * SCALE
U = MAPW / 2160.0
OX, OY = 120.0 * U, 228.0 * U
BOT = OY + MAPW
OBJ_COLOR = {"core": "#E2574C", "edge": "#E09A4C", "hub": "#E0D14C", "height": "#9C7BE0"}


def hex_m(c, r):
    return ((c + 0.5) * CELL, (r + 0.5) * CELL + (c % 2) * CELL / 2.0)


def px(xm):
    return OX + xm * SCALE


def py(ym):
    return OY + (KM_M - ym) * SCALE


ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
MAPS_DIR = os.path.join(ROOT, "Dev", "Maps")

OVERLAY_RE = re.compile(r"<!-- M7-SCENARIO-OVERLAY-START -->.*?<!-- M7-SCENARIO-OVERLAY-END -->", re.S)


# ---------------------------------------------------------------- 几何工具
def point_in_poly(c: float, r: float, poly) -> bool:
    inside = False
    n = len(poly)
    for i in range(n):
        x1, y1 = poly[i]
        x2, y2 = poly[(i + 1) % n]
        if (y1 > r) != (y2 > r) and c < (x2 - x1) * (r - y1) / (y2 - y1) + x1:
            inside = not inside
    return inside


def poly_cells(poly, cols, rows):
    out = set()
    for c in range(cols):
        for r in range(rows):
            if point_in_poly(c, r, poly):
                out.add((c, r))
    return out


def hex_dist(a, b) -> int:
    q1, r1 = a[0], a[1] - (a[0] // 2)
    q2, r2 = b[0], b[1] - (b[0] // 2)
    return max(abs(q1 - q2), abs(r1 - r2), abs(q1 + r1 - q2 - r2))


def min_hex_gap_between(cells_a, cells_b, max_rows=150, max_cols=150) -> int:
    bset = set(cells_b)
    dist = {}
    q = deque()
    for p in cells_a:
        dist[p] = 0
        q.append(p)
    while q:
        cur = q.popleft()
        if cur in bset:
            return dist[cur]
        c, r = cur
        if c % 2 == 1:
            nbrs = ((c, r + 1), (c, r - 1), (c + 1, r + 1), (c + 1, r), (c - 1, r + 1), (c - 1, r))
        else:
            nbrs = ((c, r + 1), (c, r - 1), (c + 1, r), (c + 1, r - 1), (c - 1, r), (c - 1, r - 1))
        for nb in nbrs:
            if 0 <= nb[0] < max_cols and 0 <= nb[1] < max_rows and nb not in dist:
                dist[nb] = dist[cur] + 1
                q.append(nb)
    return 999


def make_rounded_box_poly(cx: float, cy: float, w: float, h: float, ux: float, uy: float):
    vx, vy = -uy, ux
    cut_h = max(2.0, h * 0.32)
    cut_w = max(3.0, w * 0.25)
    local = [
        (-h, -(w - cut_w)), (-(h - cut_h), -w), ((h - cut_h), -w), (h, -(w - cut_w)),
        (h, (w - cut_w)), ((h - cut_h), w), (-(h - cut_h), w), (-h, (w - cut_w)),
    ]
    return [[round(cx + a * ux + b * vx, 2), round(cy + a * uy + b * vy, 2)] for a, b in local]


def poly_centroid_cells(cells):
    return (sum(p[0] for p in cells) / len(cells), sum(p[1] for p in cells) / len(cells))


def cell_to_latlon(d, c, r):
    b = d["bbox"]
    span_m = float(d["grid"].get("size_m", 15000))
    x_m = (c + 0.5) * CELL
    y_m = (r + 0.5) * CELL
    lon = b["west"] + (x_m / span_m) * (b["east"] - b["west"])
    lat = b["south"] + (y_m / span_m) * (b["north"] - b["south"])
    return round(lat, 5), round(lon, 5)


# ---------------------------------------------------------------- 初始区域求解
def solve_all_zones(d, plan):
    axis_deg = float(plan["axis_deg"])
    rad = math.radians(axis_deg)
    ux, uy = math.sin(rad), math.cos(rad)  # col 东为正、row 北为正
    cols, rows = d["grid"]["cols"], d["grid"]["rows"]
    cx0, cy0 = (cols - 1) / 2.0, (rows - 1) / 2.0

    def try_pos(sign, t_pref, w, h):
        best = None
        for dt in range(-14, 15):
            t = t_pref + dt
            cx, cy = cx0 + sign * t * ux, cy0 + sign * t * uy
            poly = make_rounded_box_poly(cx, cy, w, h, ux, uy)
            xs = [p[0] for p in poly]
            ys = [p[1] for p in poly]
            if min(xs) < 8 or max(xs) > cols - 9 or min(ys) < 8 or max(ys) > rows - 9:
                continue
            cells = poly_cells(poly, cols, rows)
            if len(cells) < 450:
                continue
            water = sum(1 for c, r in cells if d["terrain"][r][c] == "W") / len(cells)
            score = water * 100.0 + abs(dt) * 0.1
            if best is None or score < best[0]:
                best = (score, poly, cells, water)
        if best is None:
            raise RuntimeError(f"地图 {d['id']} 无法放置初始区域")
        return {"poly": best[1], "cells": best[2], "water": best[3], "t": t_pref}

    tb, tr = float(plan["t_blue"]), float(plan["t_red"])
    zb = zr = None
    for push in range(15):
        zb = try_pos(-1, tb + push * 2, float(plan["w_blue"]), float(plan["h_blue"]))
        zr = try_pos(+1, tr + push * 2, float(plan["w_red"]), float(plan["h_red"]))
        inter = zb["cells"] & zr["cells"]
        gap = -1 if inter else min_hex_gap_between(zb["cells"], zr["cells"], rows, cols)
        if not inter and gap >= 18:
            break
    inter = zb["cells"] & zr["cells"]
    gap = min_hex_gap_between(zb["cells"], zr["cells"], rows, cols)
    assert not inter and gap >= 18, f"{d['id']} 初始区域间距不足：gap={gap}"
    zb["gap"] = zr["gap"] = gap
    zb["water_frac"] = zb.pop("water")
    zr["water_frac"] = zr.pop("water")
    return zb, zr


# ---------------------------------------------------------------- 目标点选取
def pick_objectives(d, plan, zb, zr, orig_objectives):
    cols, rows = d["grid"]["cols"], d["grid"]["rows"]
    terrain = d["terrain"]
    dens = d["building_density"]
    elev = d["elevation_m"]
    mode = plan["mode"]
    wc = plan["win_condition"]

    forbidden = set()
    if mode == "contested":
        forbidden |= zb["cells"]
        forbidden |= zr["cells"]
    else:
        off_side = wc.get("offensive_side", "red")
        forbidden |= (zb["cells"] if off_side == "blue" else zr["cells"])

    elevs = sorted(v for row in elev for v in row)
    emin, emax = elevs[0], elevs[-1]
    espan = max(1e-6, emax - emin)

    blue_cent = poly_centroid_cells(zb["cells"])
    red_cent = poly_centroid_cells(zr["cells"])
    if mode == "contested":
        orig_core = next((o["hex"] for o in orig_objectives if o.get("kind") == "core"), None)
        core_anchor = ((0.5 * (cols / 2) + 0.5 * orig_core[0]) if orig_core else cols / 2,
                       (0.5 * (rows / 2) + 0.5 * orig_core[1]) if orig_core else rows / 2)
    else:
        off_side = wc.get("offensive_side", "red")
        # 核心镇区选在守方防区前沿（守方中心朝攻方中心方向 15 格处），落在攻方初始区之外
        def_cent, atk_cent = (red_cent, blue_cent) if off_side == "blue" else (blue_cent, red_cent)
        dcx, dcy = atk_cent[0] - def_cent[0], atk_cent[1] - def_cent[1]
        dn = math.hypot(dcx, dcy) or 1.0
        core_anchor = (def_cent[0] + (dcx / dn) * 15.0, def_cent[1] + (dcy / dn) * 15.0)

    orig_hubs = [tuple(o["hex"]) for o in orig_objectives if o.get("kind") == "hub"]

    chosen: list[dict] = []
    chosen_pos: list[tuple[int, int]] = []

    def ok_base(c, r):
        return 3 <= c <= cols - 4 and 3 <= r <= rows - 4 and terrain[r][c] != "W" and (c, r) not in forbidden

    def far_enough(c, r, gap):
        return all(hex_dist((c, r), p) >= gap for p in chosen_pos)

    def greedy_take(kind, score_fn):
        for gap in (15, 12, 10, 8):
            best = None
            for r in range(3, rows - 3):
                for c in range(3, cols - 3):
                    if not ok_base(c, r) or not far_enough(c, r, gap):
                        continue
                    sc = score_fn(c, r)
                    if sc is None:
                        continue
                    if best is None or sc > best[0]:
                        best = (sc, c, r)
            if best is not None:
                _, bc, br = best
                chosen.append({"id": f"O{len(chosen) + 1}", "hex": [bc, br], "kind": kind})
                chosen_pos.append((bc, br))
                return
        raise RuntimeError(f"{d['id']} 选不到 {kind} 目标点")

    def urban_support(c, r):
        return sum(1 for dc in range(-4, 5) for dr in range(-4, 5)
                   if 0 <= c + dc < cols and 0 <= r + dr < rows and dens[r + dr][c + dc] >= 1)

    greedy_take("core", lambda c, r: (
        dens[r][c] * 25.0 - hex_dist((c, r), (round(core_anchor[0]), round(core_anchor[1]))) * 2.0
        + (6.0 if terrain[r][c] == "U" else 0.0)
    ) if dens[r][c] >= 2 else None)

    h_anchors = orig_hubs if len(orig_hubs) >= 2 else [
        (int(cols * 0.35), int(rows * 0.45)), (int(cols * 0.65), int(rows * 0.55))]
    for anchor_hub in h_anchors[:2]:
        greedy_take("hub", lambda c, r, ah=anchor_hub: (
            -hex_dist((c, r), ah) * 2.0 + dens[r][c] * 5.0
        ) if dens[r][c] >= 1 else None)

    def elev_score(c, r):
        en = (elev[r][c] - emin) / espan
        if terrain[r][c] not in ("H", "h") and en < 0.5:
            return None
        spread = sum(-0.4 * max(0, 50 - hex_dist((c, r), tuple(it["hex"])))
                     for it in chosen if it["kind"] == "height")
        return en * 35.0 + (6.0 if terrain[r][c] == "H" else 0.0) + spread

    greedy_take("height", elev_score)
    greedy_take("height", elev_score)

    def edge_score(c, r):
        if dens[r][c] < 1 or terrain[r][c] == "U":
            return None
        d_core = hex_dist((c, r), tuple(chosen[0]["hex"]))
        spread = sum(-0.4 * max(0, 50 - hex_dist((c, r), tuple(it["hex"])))
                     for it in chosen if it["kind"] == "edge")
        return dens[r][c] * 10.0 - abs(d_core - 20) * 1.2 + spread

    greedy_take("edge", edge_score)
    greedy_take("edge", edge_score)

    # 配额与底线断言（满足 R-1.3 配额与 map_test 的间距/边距断言）
    quotas = {"core": 1, "hub": 2, "height": 2, "edge": 2}
    got = {k: sum(1 for o in chosen if o["kind"] == k) for k in quotas}
    assert got == quotas, f"{d['id']} 目标配额错误 {got}"
    for i in range(len(chosen)):
        for j in range(i + 1, len(chosen)):
            dd = hex_dist(chosen[i]["hex"], chosen[j]["hex"])
            assert dd >= 7, f"{d['id']} 目标点间距不足：{dd}"
    if mode != "contested":
        core_p = tuple(chosen[0]["hex"])
        atk_cells = zb["cells"] if wc["offensive_side"] == "blue" else zr["cells"]
        assert core_p not in atk_cells, f"{d['id']} 核心目标不应位于攻方初始区内"
    return chosen


# ---------------------------------------------------------------- 组装想定对象
def build_scenario(d, plan, zb, zr, objectives, orig_objectives):
    mode = plan["mode"]
    wc = dict(plan["win_condition"])
    owners = {}
    if mode == "contested":
        for o in objectives:
            o["initial_owner"] = "neutral"
            owners[o["id"]] = "neutral"
    else:
        off = wc["offensive_side"]
        dfn = "red" if off == "blue" else "blue"
        seen_h = 0
        for o in objectives:
            k = o["kind"]
            if k in ("core", "hub"):
                own = dfn
            elif k == "height" and seen_h == 0:
                own = dfn
                seen_h += 1
            else:
                own = "neutral"
                if k == "height":
                    seen_h += 1
            o["initial_owner"] = own
            owners[o["id"]] = own

    cols, rows = d["grid"]["cols"], d["grid"]["rows"]
    zones = {}
    for side, z, bearing in (("blue", zb, float(plan["axis_deg"])),
                             ("red", zr, (float(plan["axis_deg"]) + 180.0) % 360)):
        poly = z["poly"]
        latlons = [cell_to_latlon(d, c, r) for c, r in poly]
        clat, clon = cell_to_latlon(d, *poly_centroid_cells(z["cells"]))
        zones[side] = {
            "label": "蓝方初始区域（供模型在 deployment.json 自选落点）" if side == "blue" else "红方初始区域（供模型在 deployment.json 自选落点）",
            "polygon": poly,
            "bearing_deg": round(bearing, 1),
            "centroid": [round(v, 1) for v in poly_centroid_cells(z["cells"])],
            "centroid_latlon": {"lat": clat, "lon": clon},
            "bbox_latlon": {
                "south": min(p[0] for p in latlons), "west": min(p[1] for p in latlons),
                "north": max(p[0] for p in latlons), "east": max(p[1] for p in latlons),
            },
            "hex_cells": len(z["cells"]),
        }

    scen = {
        "scenario_id": f"{d['id']}-m7",
        "version": 1,
        "mode": mode,
        "mode_name": MODE_NAMES[mode],
        "name": plan["name"],
        "cold_war_ref": plan["cold_war_ref"],
        "reference_note": "本想定为冷战历史计划与真实地理启发的兵棋推演剧本，非现实作战命令或军事部署建议。",
        "geography_note": (
            f"{d['name']}（{d['region']}），中心 {d['center']['lat']:.4f}°N, {d['center']['lon']:.4f}°E，"
            f"范围 S{d['bbox']['south']:.4f}/W{d['bbox']['west']:.4f}/N{d['bbox']['north']:.4f}/E{d['bbox']['east']:.4f}，"
            f"地貌：{d['theme']}。{plan['axis_desc']}。"
        ),
        "axis_deg": plan["axis_deg"],
        "axis_desc": plan["axis_desc"],
        "roles": plan["roles"],
        "forces": plan["forces"],
        "task_brief": {"blue": plan["task_blue"], "red": plan["task_red"]},
        "initial_zones": zones,
        "initial_owners": owners,
        "win_condition": wc,
        "original_objectives": orig_objectives,  # 存档原自动选点，便于审计与幂等重跑
    }
    return scen


# ---------------------------------------------------------------- SVG 叠加绘制
def v_px(xm):
    return px(xm)


def v_py(ym):
    return py(ym)


def hex_svg(cx_m, cy_m):
    return px(cx_m), py(cy_m)


def poly_svg_points(poly):
    pts = []
    for vx, vy in poly:
        xm = (vx + 0.5) * CELL
        ym = (vy + 0.5) * CELL
        sx, sy = px(xm), py(ym)
        pts.append(f"{sx:.1f},{sy:.1f}")
    return " ".join(pts)


def build_overlay_svg(d, scen, objectives):
    sw = []
    u = U
    # 区域多边形与标签
    colors = {"blue": "#4FA8FF", "red": "#FF5F5F"}
    label_cn = {"blue": "蓝方初始区域", "red": "红方初始区域"}
    for side in ("blue", "red"):
        z = scen["initial_zones"][side]
        poly_pts = poly_svg_points(z["polygon"])
        col = colors[side]
        sw.append(f'<polygon points="{poly_pts}" fill="{col}" fill-opacity="0.15" stroke="{col}" stroke-width="{6*u:.1f}" stroke-linejoin="round"/>')
        sw.append(f'<polygon points="{poly_pts}" fill="none" stroke="#F3EDE0" stroke-opacity="0.55" stroke-width="{1.8*u:.1f}" stroke-dasharray="{16*u:.0f},{12*u:.0f}"/>')
        cc, rr = z["centroid"]
        xm, ym = hex_m(round(cc), round(rr))
        lx, ly = px(xm), py(ym)
        sw.append(
            f'<text x="{lx:.0f}" y="{ly:.0f}" fill="{col}" font-size="{34*u:.0f}" font-weight="700" '
            f'text-anchor="middle" paint-order="stroke" stroke="#0B1016" stroke-width="{7*u:.0f}">'
            f'{label_cn[side]}（可自选部署）</text>'
        )
        # 画多边形重心
        sw.append(f'<circle cx="{lx:.0f}" cy="{ly + 14*u:.0f}" r="{5*u:.0f}" fill="{col}"/>')

    # 进攻方向箭头：非争夺画攻方→守方箭头，争夺画双向箭头
    sw.append(
        f'<defs><marker id="m7arrow" viewBox="0 0 10 10" refX="8" refY="5" '
        f'markerWidth="{18*u:.0f}" markerHeight="{18*u:.0f}" markerUnits="userSpaceOnUse" '
        f'orient="auto-start-reverse"><path d="M0,0 L10,5 L0,10 z" fill="#FFD166"/></marker></defs>'
    )

    def cent_svg(side):
        c, r = scen["initial_zones"][side]["centroid"]
        xm, ym = hex_m(round(c), round(r))
        return px(xm), py(ym)

    bx, by = cent_svg("blue")
    rx, ry = cent_svg("red")
    wc = scen["win_condition"]
    if scen["mode"] == "contested":
        mx, my = (bx + rx) / 2.0, (by + ry) / 2.0
        for tx, ty in ((bx, by), (rx, ry)):
            ex, ey = mx + (tx - mx) * 0.72, my + (ty - my) * 0.72
            sw.append(f'<line x1="{mx:.0f}" y1="{my:.0f}" x2="{ex:.0f}" y2="{ey:.0f}" stroke="#FFD166" '
                      f'stroke-width="{5*u:.0f}" stroke-dasharray="{14*u:.0f},{9*u:.0f}" marker-end="url(#m7arrow)" opacity="0.9"/>')
    else:
        off = wc.get("offensive_side", "red")
        dfn = "blue" if off == "red" else "red"
        ox, oy = cent_svg(off)
        tx, ty = cent_svg(dfn)
        ex, ey = ox + (tx - ox) * 0.62, oy + (ty - oy) * 0.62
        sx, sy = ox + (tx - ox) * 0.22, oy + (ty - oy) * 0.22
        sw.append(f'<line x1="{sx:.0f}" y1="{sy:.0f}" x2="{ex:.0f}" y2="{ey:.0f}" stroke="#FFD166" '
                  f'stroke-width="{6*u:.0f}" stroke-dasharray="{18*u:.0f},{10*u:.0f}" marker-end="url(#m7arrow)" opacity="0.92"/>')

    # 新战斗目标点标记（画在覆盖层最上方，保证清晰可见）
    for o in objectives:
        c, r = o["hex"]
        xm, ym = hex_m(c, r)
        cx, cy = px(xm), py(ym)
        col = OBJ_COLOR[o["kind"]]
        sw.append(f'<circle cx="{cx:.0f}" cy="{cy:.0f}" r="{28*u:.0f}" fill="#0B1016" opacity="0.85"/>')
        sw.append(f'<circle cx="{cx:.0f}" cy="{cy:.0f}" r="{22*u:.0f}" fill="none" stroke="{col}" stroke-width="{5.5*u:.0f}"/>')
        sw.append(f'<text x="{cx:.0f}" y="{cy + 8*u:.0f}" fill="#F3EDE0" font-size="{23*u:.0f}" font-weight="600" text-anchor="middle">{o["id"]}</text>')

    # 底部独立想定信息条（在原图例下方，需同步扩展 viewBox 高度避免裁切）
    y0 = 13190.0
    bar_h = 300.0
    info = f"推演想定：{scen['name']}   ｜   {scen['mode_name']}"
    if scen["mode"] == "contested":
        rule = "胜负：沿用 R-7.2 争夺规则"
    else:
        side_cn = "蓝方" if wc.get("offensive_side") == "blue" else "红方"
        rule = f"胜负：{side_cn}终局控 ≥{wc.get('min_controlled')} 目标" + ("（含核心区）" if wc.get("require_core") else "（走廊控制）")
    sw.append(f'<rect x="{OX:.0f}" y="{y0:.0f}" width="{MAPW:.0f}" height="{bar_h:.0f}" rx="{10*u:.0f}" fill="#121922" opacity="0.92" stroke="#2A3644" stroke-width="{1.5*u:.0f}"/>')
    sw.append(f'<text x="{OX + 22*u:.0f}" y="{y0 + 205:.0f}" fill="#F3EDE0" font-size="{150:.0f}" font-weight="500">{info}　—　{rule}</text>')
    # 左上角图例小牌
    leg_x, leg_y = OX + 18 * u, OY + 22 * u
    sw.append(f'<rect x="{leg_x:.0f}" y="{leg_y:.0f}" width="{620*u:.0f}" height="{128*u:.0f}" rx="{8*u:.0f}" fill="#0B1016" opacity="0.72"/>')
    sw.append(f'<rect x="{leg_x + 16*u:.0f}" y="{leg_y + 22*u:.0f}" width="{34*u:.0f}" height="{20*u:.0f}" fill="#4FA8FF" fill-opacity="0.5" stroke="#4FA8FF" stroke-width="{3*u:.0f}"/>')
    sw.append(f'<text x="{leg_x + 64*u:.0f}" y="{leg_y + 40*u:.0f}" fill="#BFDFFF" font-size="{24*u:.0f}">蓝方初始区域（deployment.json 自选）</text>')
    sw.append(f'<rect x="{leg_x + 16*u:.0f}" y="{leg_y + 74*u:.0f}" width="{34*u:.0f}" height="{20*u:.0f}" fill="#FF5F5F" fill-opacity="0.5" stroke="#FF5F5F" stroke-width="{3*u:.0f}"/>')
    sw.append(f'<text x="{leg_x + 64*u:.0f}" y="{leg_y + 92*u:.0f}" fill="#FFC4C4" font-size="{24*u:.0f}">红方初始区域（deployment.json 自选）</text>')

    return "\n".join([
        OVERLAY_RE_STRING_START,
        '<g id="m7-scenario-overlay">',
        *sw,
        '</g>',
        OVERLAY_RE_STRING_END,
    ])


OVERLAY_RE_STRING_START = "<!-- M7-SCENARIO-OVERLAY-START -->"
OVERLAY_RE_STRING_END = "<!-- M7-SCENARIO-OVERLAY-END -->"


def remove_old_objective_markers(svg: str, old_objectives) -> str:
    for o in old_objectives:
        c, r = o["hex"]
        xm, ym = hex_m(c, r)
        cx, cy = px(xm), py(ym)
        pattern = (
            rf'<circle cx="{cx:.0f}" cy="{cy:.0f}" r="{26*U:.0f}" fill="#0B1016" opacity="0\.75"/>\s*'
            rf'<circle cx="{cx:.0f}" cy="{cy:.0f}" r="{21*U:.0f}" fill="none" stroke="[^"]+" stroke-width="{5*U:.0f}"/>\s*'
            rf'<text x="{cx:.0f}" y="{cy + 8*U:.0f}"[^>]*>{re.escape(str(o["id"]))}</text>'
        )
        svg, n = re.subn(pattern, "", svg, count=1)
        if n > 1:
            raise RuntimeError(f"旧目标点标记异常重复 {o['id']} @ {o['hex']}（匹配 {n} 次）")
    return svg


def apply_all() -> None:
    summary = []
    for map_id, plan in PLANS.items():
        jp = os.path.join(MAPS_DIR, f"{map_id}.json")
        sp = os.path.join(MAPS_DIR, f"{map_id}.svg")
        with open(jp, encoding="utf-8") as f:
            d = json.load(f)
        svg = open(sp, encoding="utf-8").read()

        prev_scen = d.get("scenario") or {}
        orig_objectives = prev_scen.get("original_objectives") or d["objectives"]

        # 幂等清理旧覆盖层 + 移除旧自动目标点标记
        svg = OVERLAY_RE.sub("", svg)
        if "m7-scenario-overlay" in svg:
            raise RuntimeError(f"{map_id} 覆盖层残留标签未清理干净")
        svg = remove_old_objective_markers(svg, orig_objectives)

        zb, zr = solve_all_zones(d, plan)
        objectives = pick_objectives(d, plan, zb, zr, orig_objectives)
        scen = build_scenario(d, plan, zb, zr, objectives, orig_objectives)

        d["scenario"] = scen
        d["objectives"] = objectives
        base_note = str(d.get("note", ""))
        idx_mark = base_note.find(" 已绑定推演想定")
        if idx_mark >= 0:
            base_note = base_note[:idx_mark]
        d["note"] = base_note + f" 已绑定推演想定（{scen['mode_name']}：{scen['name']}），objectives 由想定指定，初始区域见 scenario.initial_zones。"
        with open(jp, "w", encoding="utf-8") as f:
            json.dump(d, f)

        overlay = build_overlay_svg(d, scen, objectives)
        if "</svg>" not in svg:
            raise RuntimeError(f"{map_id} SVG 缺少 </svg>")
        # 扩展 viewBox 底部高度容纳想定信息条（原始高度 13500 → 13600，信息条 y=13190 高 300 至 13490）
        svg = re.sub(r'(<svg[^>]*viewBox="0 0 \d+) 13500', r'\g<1> 13600', svg, count=1)
        svg = re.sub(r'(<svg[^>]*height=")13500(")', r'\g<1>13600\2', svg, count=1)
        svg = svg.replace("</svg>", overlay + "\n</svg>", 1)
        with open(sp, "w", encoding="utf-8") as f:
            f.write(svg)

        min_gap = min(hex_dist(objectives[i]["hex"], objectives[j]["hex"])
                      for i in range(len(objectives)) for j in range(i + 1, len(objectives)))
        summary.append((map_id, scen["mode_name"], scen["name"], zb["hex_cells"] if "hex_cells" in zb else len(zb["cells"]),
                        min_gap, scen["win_condition"]))
        print(f"OK {map_id:20s} {scen['mode_name']:8s} 蓝格={len(zb['cells'])} 红格={len(zr['cells'])} "
              f"区间距={zb['gap']} 目标最小间距={min_gap} 水域率蓝{zb['water_frac']:.1%}/红{zr['water_frac']:.1%}")

    # 调用现有索引生成脚本，自动同步 workspace 调试地图、Dev/Src_go/Maps 与 Battle/Maps
    subprocess.run([sys.executable, os.path.join(ROOT, "tools", "atlas_index.py")], check=True)
    print(f"\n已应用 {len(summary)} 张地图想定并同步全部地图副本。")


if __name__ == "__main__":
    apply_all()
