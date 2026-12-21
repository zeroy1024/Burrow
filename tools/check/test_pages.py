import json
from pathlib import Path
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

        with tempfile.TemporaryDirectory() as tmp:
            with self.assertRaises(SystemExit):
                pages.stage_site(ROOT, Path(tmp) / "site", make_release("v0.1.21", full[:-1]))


if __name__ == "__main__":
    unittest.main()
