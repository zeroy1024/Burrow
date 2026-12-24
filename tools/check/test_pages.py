import json
from pathlib import Path
import re
import struct
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "tools/build"))
import pages


def make_release(tag, names):
    return {
        "draft": False,
        "tag_name": tag,
        "assets": [{"name": name, "state": "uploaded"} for name in names],
    }


class PagesStagingTests(unittest.TestCase):
    def test_demo_uses_generated_metrics(self):
        generated = (ROOT / "website/tokens.css").read_text(encoding="utf-8")
        styles = (ROOT / "website/style.css").read_text(encoding="utf-8")
        # The standalone gateway illustration above the demo has its own palette.
        styles = styles[styles.index(".burrow-win {"):]
        names = set(re.findall(r"--([\w-]+):", generated))
        metrics = set(re.findall(
            r"var\(--((?:space|size|radius|duration|font|line-height|blur|bw-shadow)-[\w-]+"
            r"|terminal-(?:split-)?inset|divider-keyboard-step)", styles
        ))
        for source in ("app.js", "workspace.js"):
            script = (ROOT / "website" / source).read_text(encoding="utf-8")
            metrics.update(re.findall(r"\bmetric\('([\w-]+)'\)", script))
        self.assertIn("space-xs", metrics)
        self.assertFalse(metrics - names, f"Missing desktop tokens: {sorted(metrics - names)}")
        self.assertFalse(names.intersection(re.findall(r"--([\w-]+)\s*:", styles)), "Overridden desktop metrics")

    def test_stages_legacy_three_asset_release_without_broken_links(self):
        release = make_release("v0.1.20", [
            "burrow-0.1.20-arm64.dmg",
            "burrow-setup-0.1.20-amd64.exe",
            "burrow-setup-0.1.20-arm64.exe",
        ])
        with tempfile.TemporaryDirectory() as tmp:
            site = Path(tmp) / "site"
            pages.stage_site(ROOT, site, release)
            app_js = (site / "app.js").read_text(encoding="utf-8")
            self.assertIn(
                'const releasedAssets = ["burrow-0.1.20-arm64.dmg", "burrow-setup-0.1.20-amd64.exe", "burrow-setup-0.1.20-arm64.exe"];',
                app_js,
            )

    def test_stages_full_seven_target_release_and_rejects_partial_extended_set(self):
        full = [
            "burrow-0.1.21-arm64.dmg",
            "burrow-0.1.21-amd64.dmg",
            "burrow-0.1.21-universal.dmg",
            "burrow-setup-0.1.21-amd64.exe",
            "burrow-setup-0.1.21-arm64.exe",
            "burrow_0.1.21_amd64.deb",
            "burrow-0.1.21-1.x86_64.rpm",
            "burrow_0.1.21_arm64.deb",
            "burrow-0.1.21-1.aarch64.rpm",
        ]
        with tempfile.TemporaryDirectory() as tmp:
            site = Path(tmp) / "site"
            pages.stage_site(ROOT, site, make_release("v0.1.21", full))
            app_js = (site / "app.js").read_text(encoding="utf-8")
            self.assertIn(f"const releasedAssets = {json.dumps(sorted(full))};", app_js)
            html = (site / "index.html").read_text(encoding="utf-8")
            for name in re.findall(r'(?:src|href)="([^"]+\.(?:js|css))"', html):
                self.assertTrue((site / name).is_file(), name)
            self.assertNotIn("../desktop/", app_js)
            self.assertIn("const previewRoot = './previews/';", app_js)
            for source in (site / "screenshots").rglob("*.png"):
                preview = site / "previews" / source.relative_to(site / "screenshots")
                with source.open("rb") as src, preview.open("rb") as thumb:
                    width, height = struct.unpack(">II", src.read(24)[16:24])
                    self.assertEqual(struct.unpack(">II", thumb.read(24)[16:24]), (width // 2, height // 2), str(preview))
                self.assertLess(preview.stat().st_size, source.stat().st_size)
            for logo in ("easytier.png", "tailscale.svg", "tailscale-dark.svg", "wireguard.png", "zerotier.svg", "jumpserver.svg"):
                self.assertTrue((site / "assets" / logo).is_file(), logo)

        with tempfile.TemporaryDirectory() as tmp:
            with self.assertRaises(SystemExit):
                pages.stage_site(ROOT, Path(tmp) / "site", make_release("v0.1.21", full[:-1]))


if __name__ == "__main__":
    unittest.main()
