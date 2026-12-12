#!/usr/bin/env python3
"""Stage the static site for GitHub Pages using a published release from stdin."""

import json
from pathlib import Path
import re
import shutil
import sys


root = Path(__file__).resolve().parents[2]
site = Path(sys.argv[1])
release = json.load(sys.stdin)
if not release or release["draft"] or not re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+", release["tag_name"]):
    sys.exit("Expected a published Burrow release tagged vMAJOR.MINOR.PATCH")

tag = release["tag_name"]
version = tag[1:]
installers = {
    f"burrow-{version}-arm64.dmg",
    f"burrow-setup-{version}-amd64.exe",
    f"burrow-setup-{version}-arm64.exe",
}
uploaded = {asset["name"] for asset in release["assets"] if asset["state"] == "uploaded"}
if missing := installers - uploaded:
    sys.exit(f"Missing installers for {tag}: {', '.join(sorted(missing))}")

# The source opens directly under website/. On Pages, index.html is at the site root.
site.mkdir(parents=True)
html = (root / "website/index.html").read_text(encoding="utf-8")
# Leave historical versions in the feature descriptions alone.
html = re.sub(r'/releases/tag/v\d+\.\d+\.\d+"', f'/releases/tag/{tag}"', html)
html = re.sub(r">v\d+\.\d+\.\d+<", f">{tag}<", html)
if not release["prerelease"]:
    html = html.replace('data-en="Preview">预览版', 'data-en="Stable">正式版')
    html = html.replace('data-en="Developer preview">开发预览版', 'data-en="Stable release">正式版')
(site / "index.html").write_text(html.replace("../assets/", "./assets/"), encoding="utf-8")
app = (root / "website/app.js").read_text(encoding="utf-8")
app = app.replace("../assets/", "./assets/").replace("../docs/screenshots/readme/", "./screenshots/")
(site / "app.js").write_text(app, encoding="utf-8")
for name in ("landscape.js", "style.css"):
    shutil.copyfile(root / "website" / name, site / name)

(site / "assets/splash").mkdir(parents=True)
shutil.copyfile(root / "assets/icon.png", site / "assets/icon.png")
for part in ("left-ear", "right-ear", "head", "prompt", "cursor"):
    name = f"assets/splash/{part}.svg"
    shutil.copyfile(root / name, site / name)

screenshots = (
    "ssh-dark", "ssh-light", "files", "files-dark", "forward", "forward-light",
    "gateway", "gateway-dark", "mcp", "mcp-light", "themes", "themes-dark",
)
for locale in ("", "en"):
    folder = site / "screenshots" / locale
    folder.mkdir()
    for name in screenshots:
        shutil.copyfile(root / "docs/screenshots/readme" / locale / f"{name}.png", folder / f"{name}.png")
print(f"Staged Burrow {tag} in {site}")
