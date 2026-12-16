# /// script
# requires-python = ">=3.10"
# dependencies = ["dmgbuild==1.6.7"]
# ///

import argparse
import json
from pathlib import Path
import subprocess
import sys

project_root = Path(__file__).resolve().parents[2]
_check_dir = str(project_root / "tools/check")
if _check_dir not in sys.path:
    sys.path.insert(0, _check_dir)

from repo_rules import check_runtime_binaries
from mesh import build_mesh, mygo_env
config = json.loads((project_root / "mygo.json").read_text(encoding="utf-8"))
parser = argparse.ArgumentParser(description="Build the macOS APP, DMG, and ZIP")
parser.add_argument("--arch", choices=("amd64", "arm64"))
mode = parser.add_mutually_exclusive_group()
mode.add_argument("--build-only", action="store_true", help="Only build and sign the .app and update archive")
mode.add_argument("--dmg-only", action="store_true", help="Only package the DMG and ZIP from an existing .app")
args = parser.parse_args()
arch = args.arch or subprocess.check_output(["go", "env", "GOARCH"], text=True).strip()

output_dir = project_root / config["out"] / f"darwin-{arch}"
app_path = output_dir / f"{config['name']}.app"

if not args.dmg_only:
    build_mesh("darwin", arch)
    subprocess.run(
        [sys.executable, str(project_root / "tools/build/setup-macos-signing.py"), "--check"],
        cwd=project_root,
        check=True,
    )

    subprocess.run(
        ["go", "tool", "mygo", "build", "-skip-dmg", "-platform", f"darwin/{arch}"],
        env=mygo_env(),
        cwd=project_root,
        check=True,
    )

if not app_path.is_dir():
    raise FileNotFoundError(f"macOS app bundle missing: {app_path}")
for library in ("libeasytier_core.dylib", "libzt.dylib"):
    if not (app_path / "Contents/Resources" / library).is_file():
        raise FileNotFoundError(f"macOS runtime artifact missing: {library}")
check_runtime_binaries([app_path / "Contents" / "MacOS" / config["name"], *app_path.rglob("*.dylib")])

if not args.build_only:
    import dmgbuild

    artifact_name = f"{config['slug']}-{config['version']}-{arch}"
    dmg_path = output_dir / f"{artifact_name}.dmg"
    dmgbuild.build_dmg(
        str(dmg_path),
        config["name"],
        settings={
            "format": "ULMO",
            "files": [str(app_path)],
            "symlinks": {"Applications": "/Applications"},
            "icon": str(project_root / config["macos"]["icon"]),
            # The TIFF contains both 1x and 2x images; Finder coordinates use points.
            "background": str(project_root / "assets/dmg/background.tiff"),
            "window_rect": ((200, 400), (660, 400)),
            "icon_size": 128,
            "text_size": 13,
            "icon_locations": {app_path.name: (170, 180), "Applications": (490, 180)},
        },
    )
    print(f"Created {dmg_path.relative_to(project_root)}", flush=True)

    zip_path = output_dir / f"{artifact_name}.zip"
    subprocess.run(
        ["ditto", "-c", "-k", "--sequesterRsrc", "--keepParent", str(app_path), str(zip_path)],
        check=True,
    )
    print(f"Created {zip_path.relative_to(project_root)}")
