#!/usr/bin/env python3
"""Build, test, package, and smoke-check Linux arm64/amd64 Burrow via Docker (e.g. Kiri on macOS)."""

import argparse
import hashlib
from pathlib import Path
import platform
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[2]
GO_VERSION = "1.27.4"
UV_VERSION = "0.13.6"

DOCKERFILE = f"""FROM ubuntu:24.04
ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \\
    build-essential ca-certificates curl file git mold perl pkg-config \\
    protobuf-compiler libprotobuf-dev python3 python3-venv \\
    libgtk-3-0 libayatana-appindicator3-1 libsecret-1-0 \\
    xvfb openbox x11-utils xdotool x11vnc dbus-x11 \\
    fonts-dejavu-core fonts-noto-cjk \\
    && rm -rf /var/lib/apt/lists/*
ARG TARGETARCH
RUN curl -fsSL "https://go.dev/dl/go{GO_VERSION}.linux-${{TARGETARCH}}.tar.gz" \\
    | tar -C /usr/local -xz
ENV PATH="/usr/local/go/bin:/root/.cargo/bin:/root/.local/bin:${{PATH}}"
RUN curl -fsSL https://sh.rustup.rs | sh -s -- -y --profile minimal --default-toolchain stable \\
    && curl -fsSL "https://astral.sh/uv/{UV_VERSION}/install.sh" | sh
WORKDIR /work
"""


def default_arch():
    return "arm64" if platform.machine().lower() in ("arm64", "aarch64") else "amd64"


def image_tag(arch):
    digest = hashlib.sha256(DOCKERFILE.encode()).hexdigest()[:10]
    return f"burrow-linux-builder:{arch}-{digest}"


def ensure_image(arch, *, rebuild=False):
    tag = image_tag(arch)
    if not rebuild:
        probe = subprocess.run(["docker", "image", "inspect", tag], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        if probe.returncode == 0:
            return tag
    with tempfile.TemporaryDirectory(prefix="burrow-linux-img-") as tmp:
        dockerfile = Path(tmp) / "Dockerfile"
        dockerfile.write_text(DOCKERFILE, encoding="utf-8")
        subprocess.run(
            [
                "docker", "build",
                "--platform", f"linux/{arch}",
                "-t", tag,
                "-f", str(dockerfile),
                tmp,
            ],
            check=True,
        )
    return tag


def run_in_container(arch, tag, script, *, ports=(), interactive=False):
    cache_vol = f"burrow-linux-cache-{arch}"
    cmd = [
        "docker", "run", "--rm",
        "--platform", f"linux/{arch}",
        "-v", f"{ROOT}:/work",
        "-v", f"{cache_vol}:/cache",
        "-e", "CARGO_HOME=/cache/cargo",
        "-e", "GOPATH=/cache/go",
        "-e", "GOCACHE=/cache/go-build",
        "-e", "UV_CACHE_DIR=/cache/uv",
        "-e", "BURROW_MESH_CACHE=/cache/mesh",
        "-e", "BURROW_RDP_CACHE=/cache/rdp",
        "-e", "GOTOOLCHAIN=local",
        "-e", "GOFLAGS=-mod=readonly",
    ]
    for mapping in ports:
        cmd.extend(["-p", mapping])
    if interactive:
        cmd.append("-it")
    cmd.extend([tag, "bash", "-euo", "pipefail", "-c", script])
    subprocess.run(cmd, cwd=ROOT, check=True)


def build_pipeline_script(arch, *, native, test, race, package, smoke):
    steps = [
        'export PATH="/usr/local/go/bin:/root/.cargo/bin:/root/.local/bin:$PATH"',
        'echo "=== Linux container $(uname -m) (target: ' + arch + ') ==="',
    ]
    if native:
        steps.append(f"python3 -B tools/build/native.py --platform linux --arch {arch}")
    if test:
        steps.append(
            f'BURROW_RDP_LIB="/work/desktop/resources/linux-{arch}/burrow_rdp.so" '
            '(cd core && GOWORK=off go test -tags rdptls -count=1 -run "^TestOpenSSL" ./internal/infra/rdp)'
        )
        race_flag = "-race " if race else ""
        steps.append(f"(cd core && GOWORK=off go test {race_flag}-timeout=10m ./internal/infra/rdp ./internal/service/conn)")
        steps.append(f"(cd desktop && GOWORK=off go test {race_flag}-timeout=10m ./internal/updater ./internal/vt)")
        if race:
            steps.append("(cd core && GOWORK=off go test -race -timeout=10m ./...)")
            steps.append("(cd desktop && GOWORK=off go test -race -timeout=10m ./...)")
    if package:
        steps.append(f"uv run --script tools/build/build.py --platform linux/{arch}")
    if smoke:
        steps.append(
            f'python3 -B -c \'import json; from pathlib import Path; '
            f'cfg = json.loads(Path("desktop/mygo.json").read_text()); '
            f'v = cfg["version"]; slug = cfg["slug"]; '
            f'print(f"build/linux-{arch}/{{slug}}_{{v}}_{arch}.deb"); '
            f'print(f"build/linux-{arch}/{{slug}}-{{v}}-linux-{arch}.tar.gz")\' '
            f'| {{ read -r deb; read -r tar; '
            f'python3 -B tools/check/linux_smoke.py --arch {arch} --deb "$deb"; '
            f'python3 -B tools/check/linux_smoke.py --arch {arch} --tar "$tar" --no-gui; }}'
        )
    return "\n".join(steps)


def run_vnc(arch, tag, port):
    script = f"""
export PATH="/usr/local/go/bin:/root/.cargo/bin:/root/.local/bin:$PATH"
APP_DIR="/work/build/linux-{arch}"
if [ ! -x "$APP_DIR/burrow" ]; then
    python3 -B tools/build/native.py --platform linux --arch {arch}
    uv run --script tools/build/build.py --platform linux/{arch}
fi
TMP_HOME="$(mktemp -d /tmp/burrow-vnc-XXXXXX)"
mkdir -p "$TMP_HOME/runtime" && chmod 700 "$TMP_HOME/runtime"
export DISPLAY=:99
export HOME="$TMP_HOME"
export XDG_CONFIG_HOME="$TMP_HOME/config"
export XDG_DATA_HOME="$TMP_HOME/data"
export XDG_CACHE_HOME="$TMP_HOME/cache"
export XDG_RUNTIME_DIR="$TMP_HOME/runtime"
export GDK_BACKEND=x11
export MYGO_GPU=0
Xvfb :99 -screen 0 1440x900x24 -nolisten tcp &
sleep 0.5
openbox &
sleep 0.3
x11vnc -display :99 -rfbport 5900 -forever -shared -nopw -quiet &
echo "VNC ready at vnc://127.0.0.1:{port} (press Ctrl+C to stop)"
cd "$APP_DIR"
exec ./burrow
"""
    run_in_container(arch, tag, script, ports=[f"127.0.0.1:{port}:5900"])


def run_mesh_e2e(arch, tag):
    resources = ROOT / "desktop/resources" / f"linux-{arch}"
    if not (resources / "libeasytier_core.so").is_file() or not (resources / "libzt.so").is_file():
        raise FileNotFoundError(f"Linux {arch} mesh libraries missing in {resources}; run native build first")
    subprocess.run(
        [sys.executable, "-B", str(ROOT / "test/e2e/mesh/run.py"), "--docker", tag, "--resources", str(resources)],
        cwd=ROOT,
        check=True,
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--arch", choices=("arm64", "amd64", "all"), default=default_arch(),
                        help="Target Linux architecture(s) (default: host arch)")
    parser.add_argument("--rebuild-image", action="store_true", help="Force rebuilding the cached Docker builder image")
    parser.add_argument("--native-only", action="store_true", help="Only build desktop/resources/linux-<arch> native .so libraries")
    parser.add_argument("--test-only", action="store_true", help="Run native OpenSSL and Go tests without packaging")
    parser.add_argument("--package-only", action="store_true", help="Only package and run Xvfb smoke check (assumes .so exist)")
    parser.add_argument("--full-race", action="store_true", help="Run the full Go -race test suite inside the container")
    parser.add_argument("--mesh", action="store_true", help="Also run test/e2e/mesh/run.py --docker Linux mesh E2E")
    parser.add_argument("--vnc", nargs="?", const=5909, type=int, metavar="PORT",
                        help="Launch packaged Linux Burrow inside Xvfb+x11vnc on 127.0.0.1:PORT (default 5909)")
    args = parser.parse_args()

    arches = ("arm64", "amd64") if args.arch == "all" else (args.arch,)
    if args.vnc is not None:
        if len(arches) != 1:
            parser.error("--vnc requires a single --arch (arm64 or amd64)")
        tag = ensure_image(arches[0], rebuild=args.rebuild_image)
        run_vnc(arches[0], tag, args.vnc)
        return

    for arch in arches:
        tag = ensure_image(arch, rebuild=args.rebuild_image)
        if args.native_only:
            script = build_pipeline_script(arch, native=True, test=False, race=False, package=False, smoke=False)
        elif args.test_only:
            script = build_pipeline_script(arch, native=False, test=True, race=args.full_race, package=False, smoke=False)
        elif args.package_only:
            script = build_pipeline_script(arch, native=False, test=False, race=False, package=True, smoke=True)
        else:
            script = build_pipeline_script(arch, native=True, test=True, race=args.full_race, package=True, smoke=True)
        run_in_container(arch, tag, script)
        if args.mesh:
            run_mesh_e2e(arch, tag)


if __name__ == "__main__":
    main()
