import io, json, math, os, sys, time, urllib.request, urllib.parse

import numpy as np
from PIL import Image

CACHE = os.path.join(os.path.dirname(os.path.abspath(__file__)), ".cache")

N = 150
KM = 15.0
CELL = KM * 1000.0 / N

OSM_TILE_KM = 5.0
DEM_ZOOM = 12
EP = "https://maps.mail.ru/osm/tools/overpass/api/interpreter"
# overpass-api.de 已永久封禁本项目的查询（nginx 直接 406，无 UA 时返回 "permanently banned"），不再请求。
# kumi 与 private.coffee 的服务端数据库当前损坏（200 但正文是 OSM3S 的 HTML 报错页），只留作最后兜底。
EP_FALLBACKS = (
    "https://overpass.kumi.systems/api/interpreter",
    "https://overpass.private.coffee/api/interpreter",
)
PRIMARY_TRIES = 6
UA = "Mozilla/5.0 (compatible; wargame-atlas/1.0)"

# 缓存键必须带尺寸：旧版键只有 site id，改 N/KM 后会直接命中 30×30 的旧结果。
TAG = f"{N}x{N}_{KM:g}km"

LC_COLOR = {"O": "#44532F", "h": "#565A36", "H": "#6B5330", "F": "#1C3526", "W": "#163D5A"}
DEN_COLOR = {1: "#8C7B5C", 2: "#B9A47E", 3: "#E0CFA8"}

OSM_SELECTORS = (
    'way["building"]',
    'way["highway"~"^(trunk|primary|secondary|tertiary|unclassified|residential|service)$"]',
    'way["waterway"~"^(river|stream|canal|ditch)$"]',
    'way["natural"="water"]',
    'way["natural"="wood"]',
    'rel["natural"="wood"]',
    'way["landuse"="forest"]',
    'rel["landuse"="forest"]',
    'way["landuse"="military"]',
    'relation["landuse"="military"]',
)


def write_json(path, obj):
    """原子写 JSON：先写临时文件再 replace，避免中途被杀留下截断文件。"""
    tmp = path + ".tmp"
    with open(tmp, "w", encoding="utf-8") as f:
        json.dump(obj, f)
    os.replace(tmp, path)


def read_json(path):
    with open(path, encoding="utf-8") as f:
        return json.load(f)


def bbox(center, km):
    lat, lon = center
    dlat = (km / 2) / 111.32
    dlon = (km / 2) / (111.32 * math.cos(math.radians(lat)))
    return (lat - dlat, lon - dlon, lat + dlat, lon + dlon)


def overpass(q, tries=PRIMARY_TRIES + len(EP_FALLBACKS)):
    # mail.ru 在高负载时会整段 504，但等一等就能过——之前每次重试都换端点，
    # 等于把机会全押在坏镜像（坏库 / 封禁）上。现在主端点先耐心重试，连续失败才换。
    for i in range(tries):
        ep = EP if i < PRIMARY_TRIES else EP_FALLBACKS[i - PRIMARY_TRIES]
        try:
            data = urllib.parse.urlencode({"data": q}).encode()
            req = urllib.request.Request(ep, data=data, headers={"User-Agent": UA})
            with urllib.request.urlopen(req, timeout=300) as r:
                return json.loads(r.read().decode())
        except Exception as e:
            print(f"    retry {i+1} [{ep}]: {e}", file=sys.stderr)
            time.sleep(min(60, 10 * (i + 1)))
    raise RuntimeError("overpass failed")


def _tile_bboxes(B):
    lat0, lon0, lat1, lon1 = B
    k = max(1, round(KM / OSM_TILE_KM))
    dlat = (lat1 - lat0) / k
    dlon = (lon1 - lon0) / k
    out = []
    for i in range(k):
        for j in range(k):
            out.append((i, j, (lat0 + i * dlat, lon0 + j * dlon, lat0 + (i + 1) * dlat, lon0 + (j + 1) * dlon)))
    return out


def _osm_query(bb):
    body = "".join(f"  {sel}({bb});\n" for sel in OSM_SELECTORS)
    return f"[out:json][timeout:300];\n(\n{body});\nout geom;"


def _fetch_osm_tile(d, key, b, depth):
    p = os.path.join(d, f"t{OSM_TILE_KM:g}km_{key}.json")
    if os.path.exists(p):
        return read_json(p)["elements"]
    bb = f"{b[0]:.5f},{b[1]:.5f},{b[2]:.5f},{b[3]:.5f}"
    try:
        els = overpass(_osm_query(bb))["elements"]
    except RuntimeError:
        if depth >= 2:
            raise
        # 镜像对大 bbox 会整块 504，四分后每块小到能过；代价是重跑时这一块要再抓一次
        print(f"    split tile {key}", file=sys.stderr)
        lat0, lon0, lat1, lon1 = b
        mlat, mlon = (lat0 + lat1) / 2, (lon0 + lon1) / 2
        quads = [(f"{key}_0", (lat0, lon0, mlat, mlon)), (f"{key}_1", (lat0, mlon, mlat, lon1)),
                 (f"{key}_2", (mlat, lon0, lat1, mlon)), (f"{key}_3", (mlat, mlon, lat1, lon1))]
        out = []
        for k2, q in quads:
            out.extend(_fetch_osm_tile(d, k2, q, depth + 1))
        return out
    write_json(p, {"elements": els})
    time.sleep(2)
    return els


def fetch_osm(site):
    """按 OSM_TILE_KM 分块抓取再合并去重。

    15km 见方一次性 `out geom` 会让镜像 504；分块后每块失败只影响自己，重跑也能续。
    """
    d = os.path.join(CACHE, "osm", f"{site['id']}_{TAG}")
    os.makedirs(d, exist_ok=True)
    B = bbox((site["lat"], site["lon"]), KM)
    merged = {}
    for i, j, b in _tile_bboxes(B):
        for e in _fetch_osm_tile(d, f"{i}_{j}", b, 0):
            k = f"{e['type']}/{e['id']}"
            prev = merged.get(k)
            # 跨块的大要素（森林 relation）各块返回的成员几何可能不全，取更完整的那份
            if prev is None or len(json.dumps(e)) > len(json.dumps(prev)):
                merged[k] = e
    return {"elements": list(merged.values())}


def _lonlat_to_px(lat, lon, z):
    n = 256.0 * (2 ** z)
    x = (lon + 180.0) / 360.0 * n
    y = (1.0 - math.asinh(math.tan(math.radians(lat))) / math.pi) / 2.0 * n
    return x, y


def _decode_terrarium(png):
    a = np.asarray(Image.open(io.BytesIO(png)).convert("RGB"), dtype=np.float64)
    return a[:, :, 0] * 256.0 + a[:, :, 1] + a[:, :, 2] / 256.0 - 32768.0


def _fetch_tile(url, path):
    if os.path.exists(path):
        with open(path, "rb") as f:
            return f.read()
    for k in range(8):
        try:
            req = urllib.request.Request(url, headers={"User-Agent": UA})
            with urllib.request.urlopen(req, timeout=90) as r:
                png = r.read()
            if len(png) < 100:
                raise RuntimeError(f"瓦片过小：{len(png)} 字节")
            with open(path + ".tmp", "wb") as f:
                f.write(png)
            os.replace(path + ".tmp", path)
            time.sleep(1)
            return png
        except Exception as e:
            print(f"    dem tile retry {k+1}: {e}", file=sys.stderr)
            time.sleep(5 + 5 * k)
    raise RuntimeError(f"高程瓦片下载失败：{url}")


def _terrarium_mosaic(site, B):
    """把覆盖 bbox 的 Terrarium 瓦片拼成一张高程栅格，返回 (mosaic, x0, y0)。"""
    z = DEM_ZOOM
    d = os.path.join(CACHE, "dem", f"{site['id']}_{TAG}")
    os.makedirs(d, exist_ok=True)
    xs, ys = [], []
    for lat in (B[0], B[2]):
        for lon in (B[1], B[3]):
            x, y = _lonlat_to_px(lat, lon, z)
            xs.append(x)
            ys.append(y)
    tx0, tx1 = int(min(xs) // 256), int(max(xs) // 256)
    ty0, ty1 = int(min(ys) // 256), int(max(ys) // 256)
    mosaic = np.full(((ty1 - ty0 + 1) * 256, (tx1 - tx0 + 1) * 256), np.nan)
    for tx in range(tx0, tx1 + 1):
        for ty in range(ty0, ty1 + 1):
            url = f"https://elevation-tiles-prod.s3.amazonaws.com/terrarium/{z}/{tx}/{ty}.png"
            png = _fetch_tile(url, os.path.join(d, f"z{z}_{tx}_{ty}.png"))
            tile = _decode_terrarium(png)
            oy, ox = (ty - ty0) * 256, (tx - tx0) * 256
            mosaic[oy:oy + 256, ox:ox + 256] = tile
    return mosaic, tx0 * 256, ty0 * 256


def fetch_dem(site, B, points):
    """按给定采样点取高程（Terrarium 瓦片，本地栅格采样）。

    采样点必须由调用方用 hex_m 生成（六角格心）。这里刻意不提供「方格网」默认值——
    以前那个默认分支和 classify 传入的六角点是两套坐标，谁不传 points 就会写出一份方格网
    DEM，而缓存键只有 site id，错一次就永久缓存。
    """
    if points is None:
        raise ValueError("fetch_dem 需要显式传入六角格心采样点（用 atlas_build.hex_m 生成）")
    p = os.path.join(CACHE, f"{site['id']}_{TAG}.dem.json")
    if os.path.exists(p):
        return read_json(p)["grid"]

    mosaic, px0, py0 = _terrarium_mosaic(site, B)
    H, W = mosaic.shape
    z = DEM_ZOOM
    lat_c = (B[0] + B[2]) / 2
    mpp = 156543.03392 * math.cos(math.radians(lat_c)) / (2 ** z)
    rad = max(1, round((CELL / 2) / mpp))

    gx = np.array([_lonlat_to_px(a, b, z)[0] - px0 for a, b in points])
    gy = np.array([_lonlat_to_px(a, b, z)[1] - py0 for a, b in points])
    ix = np.clip(np.floor(gx).astype(int), 0, W - 1)
    iy = np.clip(np.floor(gy).astype(int), 0, H - 1)

    # 格内均值而不是单点：100m 的格子在 11.8m/px 的栅格上覆盖约 8×8 像素，单点会跳。
    acc = np.zeros(len(points))
    cnt = np.zeros(len(points))
    for dy in range(-rad, rad + 1):
        for dx in range(-rad, rad + 1):
            v = mosaic[np.clip(iy + dy, 0, H - 1), np.clip(ix + dx, 0, W - 1)]
            ok = ~np.isnan(v)
            acc[ok] += v[ok]
            cnt[ok] += 1
    if (cnt == 0).all():
        raise RuntimeError(f"DEM 全为空：{site['id']}")
    vals = np.where(cnt > 0, acc / np.maximum(cnt, 1), np.nan)
    med = float(np.nanmedian(vals))
    vals = np.where(np.isnan(vals), med, vals)
    if len(vals) != N * N:
        raise RuntimeError(f"DEM 点数不符：{site['id']} 收到 {len(vals)}，应为 {N * N}")
    grid = [[round(float(v), 2) for v in vals[r * N:(r + 1) * N]] for r in range(N)]
    write_json(p, {"grid": grid})
    return grid
