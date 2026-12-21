#!/usr/bin/env python3
"""Verify built Linux Burrow packages: ELF arch, shared libraries, and Xvfb GUI startup."""

import argparse
import os
from pathlib import Path
import platform
import re
import shutil
import signal
import subprocess
import sys
import tarfile
import tempfile
import time

ROOT = Path(__file__).resolve().parents[2]
_BUILD_DIR = str(ROOT / "tools/build")
if _BUILD_DIR not in sys.path:
    sys.path.insert(0, _BUILD_DIR)

import rdp

LINUX_SYMBOLS = {
    "burrow_rdp.so": ("burrow_rdp_abi", "burrow_rdp_create", "burrow_rdp_call", "burrow_rdp_free", "burrow_rdp_tls"),
    "libeasytier_core.so": ("burrow_et_open", "burrow_et_status", "burrow_et_connect", "burrow_et_close"),
    "libzt.so": ("zts_id_new", "zts_node_start", "zts_node_stop", "burrow_zt_stopped", "burrow_zt_connect"),
    "libghostty-vt.so": ("ghostty_terminal_new", "ghostty_terminal_free", "ghostty_terminal_vt_write"),
}

WINDOW_LINE = re.compile(r'"Burrow"[^0-9]*(\d+)x(\d+)')


def normalize_arch(value=None):
    raw = (value or platform.machine()).lower()
    mapping = {"amd64": "amd64", "x86_64": "amd64", "arm64": "arm64", "aarch64": "arm64"}
    if raw not in mapping:
        raise RuntimeError(f"Unsupported Linux architecture: {raw}")
    return mapping[raw]


def parse_ldd_missing(output):
    return [line.strip() for line in output.splitlines() if "not found" in line]


def check_deb_depends(depends_text):
    lower = depends_text.lower()
    if "webkit" in lower:
        raise RuntimeError(f"Linux package unexpectedly depends on WebKitGTK: {depends_text.strip()}")
    if "libgtk-3" not in lower:
        raise RuntimeError(f"Linux package is missing GTK 3 dependency: {depends_text.strip()}")


def has_mapped_burrow_window(xwininfo_tree):
    for match in WINDOW_LINE.finditer(xwininfo_tree):
        width, height = int(match.group(1)), int(match.group(2))
        if width >= 100 and height >= 100:
            return True
    return False


def verify_directory_layout(app_dir, arch):
    executable = app_dir / "burrow"
    if not executable.is_file():
        raise FileNotFoundError(f"Missing Linux executable: {executable}")
    rdp.check_arch(executable, "linux", arch, executable=True)
    for metadata in ("rdp-dependencies.json", "rdp-licenses.txt"):
        if (app_dir / metadata).exists():
            raise RuntimeError(f"Build metadata bundled in Linux package: {app_dir / metadata}")
    for lib_name in LINUX_SYMBOLS:
        lib_path = app_dir / lib_name
        if not lib_path.is_file():
            raise FileNotFoundError(f"Missing Linux shared library: {lib_path}")
        rdp.check_arch(lib_path, "linux", arch)


def verify_dynamic_links_and_symbols(app_dir):
    targets = [app_dir / "burrow", *(app_dir / lib for lib in LINUX_SYMBOLS)]
    if shutil.which("ldd"):
        for binary in targets:
            out = subprocess.check_output(["ldd", str(binary)], text=True, stderr=subprocess.STDOUT)
            missing = parse_ldd_missing(out)
            if missing:
                raise RuntimeError(f"Missing dynamic library dependencies for {binary.name}: {missing}")
    env = {k: v for k, v in os.environ.items() if k != "MYGO_UPDATER_PRIVATE_KEY"}
    script = """
import ctypes, json, sys
abi = int(sys.argv[1])
specs = json.loads(sys.argv[2])
for path, symbols in specs:
    lib = ctypes.CDLL(path)
    for name in symbols:
        getattr(lib, name)
    if path.endswith("burrow_rdp.so"):
        got = lib.burrow_rdp_abi()
        if got != abi:
            raise RuntimeError(f"Unexpected burrow_rdp_abi: {got} != {abi}")
"""
    specs = [[str((app_dir / name).resolve()), list(symbols)] for name, symbols in LINUX_SYMBOLS.items()]
    import json

    subprocess.run([sys.executable, "-I", "-B", "-c", script, str(rdp.ABI), json.dumps(specs)], check=True, env=env)


def pick_display():
    for num in range(55, 100):
        if not Path(f"/tmp/.X{num}-lock").exists() and not Path(f"/tmp/.X11-unix/X{num}").exists():
            return f":{num}"
    raise RuntimeError("No free Xvfb display slot between :55 and :99")


def run_gui_smoke(app_dir, *, timeout=20.0, screenshot=None):
    if sys.platform != "linux":
        raise RuntimeError("Linux GUI smoke test must run on Linux")
    if not shutil.which("Xvfb"):
        raise RuntimeError("Xvfb is required for Linux headless GUI smoke tests")
    if not shutil.which("xwininfo"):
        raise RuntimeError("xwininfo (x11-utils) is required to verify mapped Linux windows")

    display = pick_display()
    xvfb = None
    wm = None
    app = None
    with tempfile.TemporaryDirectory(prefix="burrow-linux-smoke-") as tmp_str:
        tmp = Path(tmp_str)
        runtime_dir = tmp / "runtime"
        runtime_dir.mkdir(mode=0o700)
        home_dir = tmp / "home"
        home_dir.mkdir()
        log_path = tmp / "burrow.log"

        env = {
            "PATH": os.environ.get("PATH", "/usr/bin:/bin"),
            "LANG": os.environ.get("LANG", "C.UTF-8"),
            "DISPLAY": display,
            "HOME": str(home_dir),
            "XDG_CONFIG_HOME": str(tmp / "config"),
            "XDG_DATA_HOME": str(tmp / "data"),
            "XDG_CACHE_HOME": str(tmp / "cache"),
            "XDG_RUNTIME_DIR": str(runtime_dir),
            "GDK_BACKEND": "x11",
            "MYGO_GPU": "0",
        }
        try:
            xvfb = subprocess.Popen(
                ["Xvfb", display, "-screen", "0", "1280x800x24", "-nolisten", "tcp"],
                stdout=subprocess.DEVNULL,
                stderr=subprocess.PIPE,
                text=True,
            )
            sock = Path(f"/tmp/.X11-unix/X{display.lstrip(':')}")
            deadline = time.monotonic() + 8.0
            while not sock.exists():
                if xvfb.poll() is not None:
                    raise RuntimeError(f"Xvfb failed to start: {xvfb.stderr.read().strip()}")
                if time.monotonic() > deadline:
                    raise RuntimeError("Timed out waiting for Xvfb socket")
                time.sleep(0.05)

            if shutil.which("openbox"):
                wm = subprocess.Popen(
                    ["openbox"],
                    env=env,
                    stdout=subprocess.DEVNULL,
                    stderr=subprocess.DEVNULL,
                )
                time.sleep(0.3)

            with log_path.open("w+", encoding="utf-8") as log_file:
                app = subprocess.Popen(
                    [str(app_dir / "burrow")],
                    cwd=app_dir,
                    env=env,
                    stdout=log_file,
                    stderr=subprocess.STDOUT,
                )
                deadline = time.monotonic() + timeout
                mapped = False
                while time.monotonic() < deadline:
                    if app.poll() is not None:
                        log_file.flush()
                        log_file.seek(0)
                        raise RuntimeError(
                            f"Burrow exited prematurely ({app.returncode}) before mapping a window:\n{log_file.read()}"
                        )
                    tree = subprocess.run(
                        ["xwininfo", "-root", "-tree"],
                        env=env,
                        stdout=subprocess.PIPE,
                        stderr=subprocess.DEVNULL,
                        text=True,
                    ).stdout
                    if has_mapped_burrow_window(tree):
                        mapped = True
                        break
                    time.sleep(0.2)

                if not mapped:
                    log_file.flush()
                    log_file.seek(0)
                    raise RuntimeError(f"Timed out waiting for Burrow X11 window:\n{log_file.read()}")

                # Let initial paint frames run before sending graceful shutdown.
                time.sleep(1.0)
                if app.poll() is not None:
                    log_file.flush()
                    log_file.seek(0)
                    raise RuntimeError(f"Burrow crashed after mapping window ({app.returncode}):\n{log_file.read()}")

                if screenshot and shutil.which("import"):
                    Path(screenshot).parent.mkdir(parents=True, exist_ok=True)
                    subprocess.run(["import", "-window", "root", str(screenshot)], env=env, check=False)

                app.send_signal(signal.SIGTERM)
                try:
                    rc = app.wait(timeout=10.0)
                except subprocess.TimeoutExpired:
                    app.kill()
                    app.wait()
                    log_file.flush()
                    log_file.seek(0)
                    raise RuntimeError(f"Burrow hung on SIGTERM shutdown:\n{log_file.read()}") from None
                if rc != 0:
                    log_file.flush()
                    log_file.seek(0)
                    raise RuntimeError(f"Burrow did not exit cleanly on SIGTERM (code {rc}):\n{log_file.read()}")
        finally:
            for proc in (app, wm, xvfb):
                if proc is not None and proc.poll() is None:
                    proc.terminate()
                    try:
                        proc.wait(timeout=3.0)
                    except subprocess.TimeoutExpired:
                        proc.kill()
                        proc.wait()


def verify_deb(deb_path, arch, *, gui=True, screenshot=None):
    depends = subprocess.check_output(["dpkg-deb", "-f", str(deb_path), "Depends"], text=True)
    check_deb_depends(depends)
    with tempfile.TemporaryDirectory(prefix="burrow-deb-smoke-") as tmp_str:
        tmp = Path(tmp_str)
        subprocess.run(["dpkg-deb", "-x", str(deb_path), str(tmp)], check=True)
        desktop = tmp / "usr/share/applications/burrow.desktop"
        if not desktop.is_file():
            raise FileNotFoundError(f"Missing desktop entry in .deb: {desktop}")
        link = tmp / "usr/bin/burrow"
        if not link.is_symlink():
            raise FileNotFoundError(f"Missing /usr/bin/burrow symlink in .deb: {link}")
        app_dir = tmp / "opt/burrow"
        verify_directory_layout(app_dir, arch)
        verify_dynamic_links_and_symbols(app_dir)
        if gui:
            run_gui_smoke(app_dir, screenshot=screenshot)


def verify_tar(tar_path, arch, *, gui=True, screenshot=None):
    with tempfile.TemporaryDirectory(prefix="burrow-tar-smoke-") as tmp_str:
        tmp = Path(tmp_str)
        with tarfile.open(tar_path, "r:gz") as archive:
            archive.extractall(tmp, filter="data")
        app_dir = tmp if (tmp / "burrow").is_file() else next((p.parent for p in tmp.rglob("burrow") if p.is_file()), None)
        if app_dir is None:
            raise FileNotFoundError(f"burrow executable not found inside {tar_path}")
        verify_directory_layout(app_dir, arch)
        verify_dynamic_links_and_symbols(app_dir)
        if gui:
            run_gui_smoke(app_dir, screenshot=screenshot)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    source = parser.add_mutually_exclusive_group(required=True)
    source.add_argument("--dir", type=Path, help="Staged Linux build directory (e.g. build/linux-amd64)")
    source.add_argument("--deb", type=Path, help="Debian package (.deb) to unpack and verify")
    source.add_argument("--tar", type=Path, help="Linux archive (.tar.gz) to unpack and verify")
    parser.add_argument("--arch", choices=("amd64", "arm64"), help="Expected Linux architecture (default: host)")
    parser.add_argument("--no-gui", action="store_true", help="Skip Xvfb GUI startup and SIGTERM exit check")
    parser.add_argument("--screenshot", type=Path, help="Optional PNG screenshot path when ImageMagick import is installed")
    args = parser.parse_args()

    arch = normalize_arch(args.arch)
    gui = not args.no_gui
    if args.deb:
        verify_deb(args.deb, arch, gui=gui, screenshot=args.screenshot)
    elif args.tar:
        verify_tar(args.tar, arch, gui=gui, screenshot=args.screenshot)
    else:
        verify_directory_layout(args.dir, arch)
        verify_dynamic_links_and_symbols(args.dir)
        if gui:
            run_gui_smoke(args.dir, screenshot=args.screenshot)
    print(f"PASS Linux smoke ({arch}, gui={'on' if gui else 'off'})", flush=True)


if __name__ == "__main__":
    main()
