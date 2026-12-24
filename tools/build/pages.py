#!/usr/bin/env python3
"""Stage the static site for GitHub Pages using a published release from stdin."""

import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys


def stage_site(root, site, release):
    if not release or release["draft"] or not re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+", release["tag_name"]):
        raise SystemExit("Expected a published Burrow release tagged vMAJOR.MINOR.PATCH")

    tag = release["tag_name"]
    version = tag[1:]
    core_installers = {
        f"burrow-{version}-arm64.dmg",
        f"burrow-setup-{version}-amd64.exe",
        f"burrow-setup-{version}-arm64.exe",
    }
    extended_installers = {
        f"burrow-{version}-amd64.dmg",
        f"burrow-{version}-universal.dmg",
        f"burrow_{version}_amd64.deb",
        f"burrow-{version}-1.x86_64.rpm",
        f"burrow_{version}_arm64.deb",
        f"burrow-{version}-1.aarch64.rpm",
    }
    uploaded = {asset["name"] for asset in release["assets"] if asset["state"] == "uploaded"}
    if missing := core_installers - uploaded:
        raise SystemExit(f"Missing installers for {tag}: {', '.join(sorted(missing))}")
    if uploaded & extended_installers:
        if missing_ext := extended_installers - uploaded:
            raise SystemExit(f"Incomplete multi-platform installers for {tag}: {', '.join(sorted(missing_ext))}")

    available = sorted(uploaded & (core_installers | extended_installers))

    # The source opens directly under website/. On Pages, index.html is at the site root.
    site.mkdir(parents=True)
    html = (root / "website/index.html").read_text(encoding="utf-8")
    # Leave historical versions in the feature descriptions alone.
    html = re.sub(r'/releases/tag/v\d+\.\d+\.\d+"', f'/releases/tag/{tag}"', html)
    html = re.sub(r">v\d+\.\d+\.\d+<", f">{tag}<", html)
    (site / "index.html").write_text(html.replace("../desktop/assets/", "./assets/"), encoding="utf-8")
    app = (root / "website/app.js").read_text(encoding="utf-8")
    app = app.replace("../docs/screenshots/readme/", "./screenshots/")
    app = app.replace("const previewRoot = shotRoot;", "const previewRoot = './previews/';")
    app = app.replace("../desktop/internal/views/gateway/logos/", "./assets/")
    app = app.replace("../desktop/internal/views/catalog/", "./assets/")
    marker = "const releasedAssets = null;"
    if marker not in app:
        raise SystemExit("website/app.js is missing the releasedAssets placeholder")
    app = app.replace(marker, f"const releasedAssets = {json.dumps(available)};", 1)
    (site / "app.js").write_text(app, encoding="utf-8")
    for name in ("landscape.js", "style.css", "tokens.css", "workspace.js", "remote-desktop.js", "remote-desktop.css"):
        shutil.copyfile(root / "website" / name, site / name)

    (site / "assets").mkdir(parents=True)
    shutil.copyfile(root / "desktop/assets/icon.png", site / "assets/icon.png")

    views = root / "desktop/internal/views"
    for name in ("easytier.png", "tailscale.svg", "tailscale-dark.svg", "wireguard.png", "zerotier.svg"):
        shutil.copyfile(views / "gateway/logos" / name, site / "assets" / name)
    shutil.copyfile(views / "catalog/jumpserver.svg", site / "assets/jumpserver.svg")

    screenshots = (
        "mixed-light", "mixed-dark",
        "extensions", "extensions-dark", "approval", "approval-light",
        "ssh-dark", "ssh-light", "files", "files-dark", "forward", "forward-light",
        "gateway", "gateway-dark", "mcp", "mcp-light", "themes", "themes-dark",
    )
    originals = site / "screenshots"
    files = []
    for locale in ("", "en"):
        folder = originals / locale
        folder.mkdir(exist_ok=True)
        for name in screenshots:
            shutil.copyfile(root / "docs/screenshots/readme" / locale / f"{name}.png", folder / f"{name}.png")
            files.append(Path(locale) / f"{name}.png")
    subprocess.run(
        ["go", "run", (root / "tools/build/pages-previews.go").resolve(), "../previews", *files],
        cwd=originals, env={**os.environ, "GOWORK": "off", "GOTOOLCHAIN": "local"}, check=True,
    )
    print(f"Staged Burrow {tag} in {site}")


def main():
    root = Path(__file__).resolve().parents[2]
    site = Path(sys.argv[1])
    release = json.load(sys.stdin)
    stage_site(root, site, release)


if __name__ == "__main__":
    main()
