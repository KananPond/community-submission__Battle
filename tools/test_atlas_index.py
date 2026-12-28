# -*- coding: utf-8 -*-
"""atlas_index 全量校验、失败零写入与副本同步测试。"""

from __future__ import annotations

import importlib.util
import json
import tempfile
import unittest
from pathlib import Path

MOD_PATH = Path(__file__).resolve().parent / "atlas_index.py"
_spec = importlib.util.spec_from_file_location("atlas_index_under_test", MOD_PATH)
atlas_index = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(atlas_index)


def _map_doc(mid: str, tier: str) -> dict:
    return {
        "id": mid, "name": mid.upper(), "tier": tier, "region": "测试区", "theme": "测试",
        "center": {"lat": 50.0, "lon": 10.0},
        "bbox": {"south": 49.9, "west": 9.9, "north": 50.1, "east": 10.1},
        "grid": {"cols": 150, "rows": 150, "hex_m": 100, "size_m": 15000},
        "objectives": [{"id": "OBJ1", "hex": [50, 50], "kind": "core"}],
        "composition": {"O": 100},
    }


class AtlasIndexTests(unittest.TestCase):
    def _fixture(self, root: Path) -> None:
        (root / "tools").mkdir(parents=True)
        (root / "tools" / "atlas_sites.json").write_text(json.dumps([
            {"id": "d01-test"}, {"id": "c01-test"},
        ]), encoding="utf-8")
        md = root / "Dev" / "Maps"
        md.mkdir(parents=True)
        for mid, tier in (("d01-test", "debug"), ("c01-test", "competition")):
            (md / f"{mid}.json").write_text(json.dumps(_map_doc(mid, tier)), encoding="utf-8")
            (md / f"{mid}.svg").write_text("<svg/>", encoding="utf-8")
        (root / "Battle").mkdir()

    def test_syncs_html_everywhere_and_preserves_readme(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            self._fixture(root)
            breadme = root / "Battle" / "Maps"
            breadme.mkdir()
            (breadme / "README.md").write_text("发布区手写说明", encoding="utf-8")
            r = atlas_index.build_index(root)
            self.assertEqual((r["total"], r["debug"], r["competition"]), (2, 1, 1))
            src_html = (root / "Dev" / "Maps" / "index.html").read_text(encoding="utf-8")
            self.assertEqual(src_html, (root / "Dev" / "Src_go" / "Maps" / "index.html").read_text(encoding="utf-8"))
            self.assertEqual(src_html, (breadme / "index.html").read_text(encoding="utf-8"))
            self.assertEqual((breadme / "README.md").read_text(encoding="utf-8"), "发布区手写说明")

    def test_bad_map_aborts_before_any_index_write(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            self._fixture(root)
            atlas_index.build_index(root)
            idx_path = root / "Dev" / "Maps" / "index.json"
            before = idx_path.read_bytes()
            (root / "Dev" / "Maps" / "c01-test.json").write_text("{broken", encoding="utf-8")
            with self.assertRaises(RuntimeError):
                atlas_index.build_index(root)
            self.assertEqual(idx_path.read_bytes(), before, "坏图时索引文件不得被改写")

    def test_main_returns_nonzero_on_incomplete_site_set(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            self._fixture(root)
            (root / "Dev" / "Maps" / "c01-test.svg").unlink()
            orig_root = atlas_index.ROOT
            try:
                atlas_index.ROOT = root
                self.assertEqual(atlas_index.main(), 1)
            finally:
                atlas_index.ROOT = orig_root


if __name__ == "__main__":
    unittest.main(verbosity=2)
