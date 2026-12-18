"""Build the remote preview with an isolated registry and signed development plugins."""
import argparse
import json
import os
from pathlib import Path
import plistlib
import shutil
import struct
import subprocess
import sys
import tempfile


ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "tools/build"))
from plugins import IDS, build_plugins, check_core

CACHE = ROOT / ".cache" / "remote-p0"
NAME = "Burrow Remote P0"
IDENTIFIER = "dev.burrow.remote-p0"


def replace_once(source, old, new):
    if source.count(old) != 1:
        raise RuntimeError("P0 isolation hook changed: " + old)
    return source.replace(old, new)


def stage(folder, targets, with_plugins, catalog_only):
    # Only stage the application sources and their build inputs. Do not copy
    # any signing material, app state or developer configuration.
    src = folder / "source"
    src.mkdir()
    for file in ("main.go", "go.mod", "go.sum", "LICENSE", "THIRD_PARTY_NOTICES.md"):
        shutil.copy2(ROOT / file, src / file)
    for name in ("internal", "assets"):
        shutil.copytree(ROOT / name, src / name,
                        ignore=shutil.ignore_patterns("*_test.go", "signing", ".DS_Store"))
    windows = targets[0].startswith("windows/")
    if with_plugins:
        # This staged application owns the test-only trust path. Normal builds
        # never consult the preview data directory or accept its key.
        dev = src / "internal/service/plugins/development.go"
        args = 'os.Getenv("BURROW_DEV_PLUGIN_DIR"), os.Getenv("BURROW_DEV_PLUGIN_CATALOG_ONLY") != "1"'
        preview = 'filepath.Join(filepath.Dir(m.root), "preview-plugins"), ' + ("false" if catalog_only else "true")
        dev.write_text(replace_once(dev.read_text(), args, preview))
    config = json.loads((ROOT / "mygo.json").read_text(encoding="utf-8"))
    config.update(name=NAME, identifier=IDENTIFIER, slug=NAME.lower().replace(" ", "-"), version="0.0.0")
    config.pop("updates", None)
    config["macos"]["signingIdentity"] = "-"
    (src / "mygo.json").write_text(json.dumps(config, indent=2) + "\n", encoding="utf-8")
    paths = src / "internal/desktop/host/paths.go"
    content = paths.read_text(encoding="utf-8")
    content = replace_once(content, "mygo.App.SetName(name)", 'name = "' + NAME + '"\n\tmygo.App.SetName(name)')
    if windows:
        data = ('_ = base\n\texecutable, err := os.Executable()\n'
                '\tif err != nil { return "", err }\n'
                '\tdirectory := filepath.Join(filepath.Dir(executable), "preview-data")')
    else:
        data = ("_ = base\n\tdirectory := " + json.dumps(str(folder / "data")) +
                '\n\tmygo.App.SetPath(mygo.PathCache, filepath.Join(directory, "cache"))' +
                '\n\tmygo.App.SetPath(mygo.PathLogs, filepath.Join(directory, "logs"))')
    content = replace_once(content, "directory := filepath.Join(base, name)", data)
    content = replace_once(content, 'service := "dev.burrow.app"', 'service := "' + IDENTIFIER + '"')
    paths.write_text(content, encoding="utf-8")
    return src


def verify_windows(folder, arch, plugins):
    output = folder / "app" / ("windows-" + arch)
    expected = {"amd64": 0x8664, "arm64": 0xAA64}[arch]
    exe = output / (NAME + ".exe")
    check_core(output)
    if not (output / "ghostty-vt.dll").is_file():
        raise RuntimeError("unexpected Windows preview components")
    if plugins:
        build_plugins("windows", arch, plugins, output / "preview-data/preview-plugins", dev=True)
    for binary in (exe, *output.rglob("*.dll")):
        with binary.open("rb") as stream:
            if stream.read(2) != b"MZ":
                raise RuntimeError(f"invalid executable: {binary.name}")
            stream.seek(60)
            stream.seek(struct.unpack("<I", stream.read(4))[0])
            if stream.read(6) != b"PE\0\0" + struct.pack("<H", expected):
                raise RuntimeError(f"wrong architecture: {binary.name}")
    print("Preview:", exe)


def main():
    global NAME, IDENTIFIER
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--plugin-catalog", action="store_true",
                      help="offer all signed development plugins, with none preinstalled")
    mode.add_argument("--check-windows", action="store_true",
                      help="build and verify both Windows architectures without a native RDP library")
    args = parser.parse_args()
    plugins = () if args.check_windows else ("rdp", "vnc", "jumpserver")
    if args.plugin_catalog:
        NAME, IDENTIFIER = "Burrow Plugins Preview", "dev.burrow.plugins-preview"
        plugins = IDS
    if not args.check_windows and sys.platform not in ("darwin", "win32"):
        sys.exit("The native P0 preview requires a macOS or Windows host")
    CACHE.mkdir(parents=True, exist_ok=True)
    folder = Path(tempfile.mkdtemp(prefix="preview-", dir=CACHE))
    (folder / "tmp").mkdir()
    env = dict(os.environ, GOCACHE=str(CACHE / "go"), TMPDIR=str(folder / "tmp"), GOWORK="off",
               GOFLAGS="-mod=readonly -tags=ts_omit_logtail -buildvcs=false")
    env.pop("MYGO_UPDATER_PRIVATE_KEY", None)
    host = json.loads(subprocess.check_output(["go", "env", "-json", "GOHOSTOS", "GOHOSTARCH", "GOROOT",
                                              "GOMODCACHE", "GOPATH"], cwd=ROOT, env=env))
    arch = host["GOHOSTARCH"]
    if args.check_windows:
        targets = ["windows/amd64", "windows/arm64"]
        print("Cross-build check only. Direct RDP and VNC are intentionally unavailable.")
    else:
        targets = [host["GOHOSTOS"] + "/" + arch]
    windows = targets[0].startswith("windows/")
    if not windows and "DEVELOPER_DIR" not in env:
        if subprocess.run(["xcrun", "--find", "actool"], capture_output=True).returncode:
            env["DEVELOPER_DIR"] = "/Applications/Xcode.app/Contents/Developer"
    if windows:
        # Keep the pinned MyGo native asset cache private to this preview.
        home = CACHE / "build-home"
        home.mkdir(exist_ok=True)
        env.update({k: host[k] for k in ("GOPATH", "GOMODCACHE", "GOROOT")})
        env.update(HOME=str(home), LOCALAPPDATA=str(home), XDG_CACHE_HOME=str(home),
                   TEMP=str(folder / "tmp"), TMP=str(folder / "tmp"))
        env["PATH"] = str(Path(host["GOROOT"]) / "bin") + os.pathsep + env["PATH"]
    if not args.check_windows:
        env["GOFLAGS"] = env["GOFLAGS"].replace("tags=ts_omit_logtail", "tags=ts_omit_logtail,burrow_dev_plugins")
    src = stage(folder, targets, bool(plugins), args.plugin_catalog)
    subprocess.run(["go", "tool", "mygo", "build", "-platform", ",".join(targets),
                    "-sign", "-", "-skip-dmg", "-skip-notarize", "-skip-installer",
                    "-o", str(folder / "app")], cwd=src, env=env, check=True)
    if windows:
        for target in targets:
            verify_windows(folder, target.split("/")[1], plugins)
        return
    bundle = folder / "app" / ("darwin-" + arch) / (NAME + ".app")
    info = plistlib.loads((bundle / "Contents/Info.plist").read_bytes())
    check_core(bundle)
    if args.plugin_catalog and (info.get("CFBundleIconName") != "AppIcon" or
                                not (bundle / "Contents/Resources/AppIcon.icns").is_file()):
        raise RuntimeError("Plugin preview requires layered and legacy macOS icons")
    if info["CFBundleIdentifier"] != IDENTIFIER:
        raise RuntimeError("P0 app identity missing")
    build_plugins("darwin", arch, plugins, folder / "data/preview-plugins", dev=True)
    machine = {"arm64": "arm64", "amd64": "x86_64"}[arch]
    for native in (bundle / "Contents/Resources").glob("*.dylib"):
        subprocess.run(["lipo", "-verify_arch", machine, str(native)], check=True)
    subprocess.run(["codesign", "--verify", "--strict", "--deep", str(bundle)], check=True)
    print("Data:", folder / "data")
    print("Preview:", bundle)


if __name__ == "__main__":
    main()
