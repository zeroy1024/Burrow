# /// script
# requires-python = ">=3.10"
# dependencies = []
# ///

"""Build native platform artifacts without changing the project's toolchain."""

import argparse
import json
from pathlib import Path
import subprocess
import sys
import zipfile

project_root = Path(__file__).resolve().parents[2]
_check_dir = str(project_root / "tools/check")
if _check_dir not in sys.path:
    sys.path.insert(0, _check_dir)

from repo_rules import check_runtime_binaries
from mesh import mygo_env


def main():
    parser = argparse.ArgumentParser(description="Build Burrow for macOS, Windows, or Linux")
    parser.add_argument(
        "--platform",
        help="comma-separated targets, e.g. darwin/universal,windows/amd64,linux/amd64; defaults to the host",
    )
    args = parser.parse_args()
    host = json.loads(subprocess.check_output(["go", "env", "-json", "GOHOSTOS", "GOHOSTARCH"], text=True))
    requested = args.platform or f"{host['GOHOSTOS']}/{host['GOHOSTARCH']}"
    targets = requested.split(",")
    supported = {f"{system}/{arch}" for system in ("darwin", "windows", "linux") for arch in ("amd64", "arm64")} | {
        "darwin/universal",
    }
    for target in targets:
        if target not in supported:
            parser.error(f"unsupported platform: {target}")
        if target.startswith("darwin/") and host["GOHOSTOS"] != "darwin":
            parser.error("macOS APP/DMG/ZIP packaging requires a macOS host")

    desktop_dir = project_root / "desktop"
    config = json.loads((desktop_dir / "mygo.json").read_text(encoding="utf-8"))
    for target in targets:
        system, arch = target.split("/")
        if system == "darwin":
            # Keep the existing signed APP and custom DMG/ZIP delivery intact.
            subprocess.run(
                ["uv", "run", "--script", "tools/build/build-macos.py", "--arch", arch],
                cwd=project_root,
                check=True,
            )
            continue

        subprocess.run(
            ["go", "tool", "mygo", "build", "-platform", target],
            env=mygo_env(),
            cwd=desktop_dir,
            check=True,
        )
        output = (desktop_dir / config["out"]).resolve() / f"{system}-{arch}"
        if system != "windows":
            for metadata in ("rdp-dependencies.json", "rdp-licenses.txt"):
                if (output / metadata).exists():
                    raise RuntimeError(f"Build metadata bundled in Linux output: {output / metadata}")
            for resource in (
                output / config["slug"],
                output / "libghostty-vt.so",
                output / "libeasytier_core.so",
                output / "libzt.so",
                output / "burrow_rdp.so",
            ):
                if not resource.is_file():
                    raise FileNotFoundError(f"Linux runtime artifact missing: {resource}")
            formats = (config.get("linux") or {}).get("formats") or ("deb", "rpm", "pkgbuild")
            rpm_arch = {"amd64": "x86_64", "arm64": "aarch64"}[arch]
            expected_packages = [output / f"{config['slug']}-{config['version']}-linux-{arch}.tar.gz"]
            if "deb" in formats:
                expected_packages.append(output / f"{config['slug']}_{config['version']}_{arch}.deb")
            if "rpm" in formats:
                expected_packages.append(output / f"{config['slug']}-{config['version']}-1.{rpm_arch}.rpm")
            for package in expected_packages:
                if not package.is_file() or package.stat().st_size == 0:
                    raise FileNotFoundError(f"Linux package artifact missing: {package}")
            check_runtime_binaries([output / config["slug"], *output.rglob("*.so"), *output.rglob("*.so.*")])
            continue

        executable = output / f"{config['name']}.exe"
        for resource in (
            executable,
            output / "ghostty-vt.dll",
            output / "libeasytier_core.dll",
            output / "libzt.dll",
            output / "burrow_rdp.dll",
        ):
            if not resource.is_file():
                raise FileNotFoundError(f"Windows runtime artifact missing: {resource}")
        check_runtime_binaries([executable, *output.rglob("*.dll")])

        installer = output / f"{config['slug']}-setup-{config['version']}-{arch}.exe"
        portable = output / f"{config['slug']}-{config['version']}-windows-{arch}.zip"
        # MyGo replaces its output directory for every build. Archive this
        # build's executable and resources together, excluding the installer
        # and the signed update files MyGo writes next to them.
        update_files = ("*.tar.gz", "*.delta", "update-*.json", "install.ps1")
        contents = [
            entry for entry in output.iterdir()
            if entry != installer and entry != portable and not any(entry.match(pattern) for pattern in update_files)
        ]
        with zipfile.ZipFile(portable, "w", compression=zipfile.ZIP_DEFLATED) as archive:
            for entry in contents:
                files = entry.rglob("*") if entry.is_dir() else (entry,)
                for file in files:
                    if file.is_file():
                        archive.write(file, Path(config["name"]) / file.relative_to(output))
        print(f"Created {portable.relative_to(project_root)}", flush=True)
        if installer.is_file():
            print(f"Created {installer.relative_to(project_root)}", flush=True)
        else:
            print("Windows installer was not generated: NSIS (makensis) is required on this host.", flush=True)


if __name__ == "__main__":
    main()
