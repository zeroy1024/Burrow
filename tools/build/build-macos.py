# /// script
# requires-python = ">=3.10"
# dependencies = ["dmgbuild==1.6.7"]
# ///

import argparse
import json
from pathlib import Path
import plistlib
import subprocess
import sys

project_root = Path(__file__).resolve().parents[2]
_check_dir = str(project_root / "tools/check")
if _check_dir not in sys.path:
    sys.path.insert(0, _check_dir)

from repo_rules import check_runtime_binaries
from mesh import mygo_env
config = json.loads((project_root / "mygo.json").read_text(encoding="utf-8"))
parser = argparse.ArgumentParser(description="Build the macOS APP, DMG, and ZIP")
parser.add_argument("--arch", choices=("amd64", "arm64", "universal"))
parser.add_argument("--out", type=Path, default=Path(config["out"]), help="MyGo output root")
parser.add_argument("--sign", help="Override macOS signing identity (e.g. '-' for ad-hoc local verification; defaults to pinned identity)")
mode = parser.add_mutually_exclusive_group()
mode.add_argument("--build-only", action="store_true", help="Only build and sign the .app and update archive")
mode.add_argument("--dmg-only", action="store_true", help="Only package the DMG and ZIP from an existing .app")
args = parser.parse_args()
arch = args.arch or subprocess.check_output(["go", "env", "GOARCH"], text=True).strip()

output_dir = project_root / args.out / f"darwin-{arch}"
app_path = output_dir / f"{config['name']}.app"

REQUIRED_NATIVE_LIBS = ("libeasytier_core.dylib", "libzt.dylib", "burrow_rdp.dylib")
EXPECTED_MACHO_ARCHS = {
    "arm64": {"arm64"},
    "amd64": {"x86_64"},
    "universal": {"arm64", "x86_64"},
}

if not args.dmg_only:
    source_arches = ("arm64", "amd64") if arch == "universal" else (arch,)
    for src_arch in source_arches:
        src_dir = project_root / "resources" / f"darwin-{src_arch}"
        for library in REQUIRED_NATIVE_LIBS:
            if not (src_dir / library).is_file():
                raise FileNotFoundError(
                    f"macOS {src_arch} native library missing: {src_dir / library}. "
                    f"Run: python3 -B tools/build/native.py --platform darwin --arch {src_arch}"
                )

    if args.sign is None:
        subprocess.run(
            [sys.executable, str(project_root / "tools/build/setup-macos-signing.py"), "--check"],
            cwd=project_root,
            check=True,
        )

    # actool requires full Xcode 26+ to compile AppIcon.icon. Prefer an installed
    # Xcode 26+ bundle when DEVELOPER_DIR is unset without altering global defaults.
    env = mygo_env()
    if "DEVELOPER_DIR" not in env:
        for candidate in sorted(Path("/Applications").glob("Xcode*.app"), reverse=True):
            dev_dir = candidate / "Contents/Developer"
            if not (dev_dir / "usr/bin/actool").is_file():
                continue
            ver = subprocess.run(
                ["xcodebuild", "-version"],
                env={**env, "DEVELOPER_DIR": str(dev_dir)},
                capture_output=True,
                text=True,
            )
            first = ver.stdout.splitlines()[0] if ver.stdout else ""
            if first.startswith("Xcode "):
                try:
                    major = int(first.split()[1].split(".")[0])
                except ValueError:
                    major = 0
                if major >= 26:
                    env["DEVELOPER_DIR"] = str(dev_dir)
                    print(f"Using {first} ({dev_dir})", flush=True)
                    break
    if "DEVELOPER_DIR" not in env and subprocess.run(
        ["xcrun", "--find", "actool"], capture_output=True
    ).returncode:
        env["DEVELOPER_DIR"] = "/Applications/Xcode.app/Contents/Developer"
    if subprocess.run(["xcrun", "--find", "actool"], env=env, capture_output=True).returncode:
        raise RuntimeError("AppIcon.icon requires Xcode 26 or later. Set DEVELOPER_DIR to its Contents/Developer.")
    cmd = ["go", "tool", "mygo", "build", "-skip-dmg", "-platform", f"darwin/{arch}", "-o", str(args.out)]
    if args.sign is not None:
        cmd.extend(["-sign", args.sign])
    subprocess.run(cmd, env=env, cwd=project_root, check=True)

if not app_path.is_dir():
    raise FileNotFoundError(f"macOS app bundle missing: {app_path}")
resources = app_path / "Contents/Resources"
# MyGo only warns if actool fails. Never ship a silent fallback to a flat icon.
info = plistlib.loads((app_path / "Contents/Info.plist").read_bytes())
if info.get("CFBundleIconName") != "AppIcon" or info.get("CFBundleIconFile") != "AppIcon.icns":
    raise RuntimeError("Missing layered or legacy macOS app icon. Check the Xcode 26+ actool output.")
for filename, magic in (("Assets.car", b"BOMStore"), ("AppIcon.icns", b"icns")):
    with (resources / filename).open("rb") as icon:
        if icon.read(len(magic)) != magic:
            raise RuntimeError(f"Invalid macOS icon resource: {filename}")
for filename in ("rdp-dependencies.json", "rdp-licenses.txt"):
    if (resources / filename).exists():
        raise RuntimeError(f"Build metadata bundled in macOS app: {resources / filename}")
for library in ("libghostty-vt.dylib", *REQUIRED_NATIVE_LIBS):
    if not (resources / library).is_file():
        raise FileNotFoundError(f"macOS runtime artifact missing: {resources / library}")
machos = [app_path / "Contents" / "MacOS" / config["name"], *app_path.rglob("*.dylib")]
check_runtime_binaries(machos)
expected_archs = EXPECTED_MACHO_ARCHS[arch]
for macho in machos:
    got_archs = set(subprocess.check_output(["lipo", "-archs", str(macho)], text=True).split())
    if got_archs != expected_archs:
        raise RuntimeError(
            f"Unexpected Mach-O architectures for {macho.name}: got {sorted(got_archs)}, want {sorted(expected_archs)}"
        )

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
            # dmgbuild needs a standalone ICNS, not an Icon Composer document.
            "icon": str(project_root / "assets/AppIcon.icns"),
            # The TIFF contains both 1x and 2x images; Finder coordinates use points.
            "background": str(project_root / "assets/dmg/background.tiff"),
            "window_rect": ((200, 400), (660, 400)),
            "icon_size": 128,
            "text_size": 13,
            "icon_locations": {app_path.name: (170, 180), "Applications": (490, 180)},
        },
    )
    print(f"Created {dmg_path}", flush=True)

    zip_path = output_dir / f"{artifact_name}.zip"
    subprocess.run(
        ["ditto", "-c", "-k", "--sequesterRsrc", "--keepParent", str(app_path), str(zip_path)],
        check=True,
    )
    print(f"Created {zip_path}")
