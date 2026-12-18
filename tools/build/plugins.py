"""Build independent official workers, sign each package, and publish one target catalog."""
import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import zipfile
import tarfile
import sys

from mesh import build_mesh
from rdp import EXT, artifacts, build_rdp, check_arch, check_rdp

ROOT = Path(__file__).resolve().parents[2]
IDS = ("wireguard", "easytier", "zerotier", "tailscale", "jumpserver", "rdp", "vnc")
sys.path.insert(0, str(ROOT / "tools/check"))
from repo_rules import check_runtime_binaries

RUNTIMES = {"easytier": "libeasytier_core", "zerotier": "libzt"}


def check_core(path):
    """Reject stale resources and workers in the standard installation and updates."""
    if path.is_dir():
        names = [p.name for p in path.rglob("*") if p.is_file()]
    elif path.suffix == ".zip":
        with zipfile.ZipFile(path) as z:
            names = [Path(item).name for item in z.namelist()]
    else:
        with tarfile.open(path, "r:gz") as tar:
            names = [Path(item.name).name for item in tar]
    blocked = {"rdp-dependencies.json", "rdp-licenses.txt"}
    blocked.update("burrow-" + name + ext for name in IDS for ext in ("", ".exe"))
    for name in names:
        if name in blocked or name.startswith(("libeasytier_core.", "libzt.", "burrow_rdp.", "burrow-plugin-")):
            raise RuntimeError(f"Optional plugin runtime in core artifact {path}: {name}")


def run(args, env):
    subprocess.run(args, env=env, cwd=ROOT, check=True)


def sign_macos(path, identity, env):
    mode = ["--options", "runtime", "--timestamp"] if identity.startswith("Developer ID Application:") else ["--timestamp=none"]
    run(["codesign", "--force", "--sign", identity, *mode, path], env)
    run(["codesign", "--verify", "--strict", path], env)


def verify_packages(stage, out, target, version, ids):
    """Verify the final ZIPs carry the staged (and already signed) bytes."""
    envelope = json.loads((out / f"plugins-{target}.json").read_bytes())
    index = json.loads(base64.b64decode(envelope["payload"], validate=True))
    entries = {entry["id"]: entry for entry in index["artifacts"]}
    if set(entries) != set(ids) or len(index["artifacts"]) != len(ids) or index["target"] != target:
        raise RuntimeError("Plugin catalog differs from requested plugins")
    for name, entry in entries.items():
        archive = entry["archive"]
        file = out / f"burrow-plugin-{name}-{version}-{target}.zip"
        if (file.name != archive["name"] or file.stat().st_size != archive["size"]
                or hashlib.sha256(file.read_bytes()).hexdigest() != archive["sha256"]):
            raise RuntimeError(f"Plugin archive differs from its catalog: {file.name}")
        files = list((stage / name).iterdir())
        with zipfile.ZipFile(file) as z:
            expected = ["plugin.json", *(f.name for f in files)]
            if sorted(z.namelist()) != sorted(expected):
                raise RuntimeError(f"Unexpected contents in {file.name}")
            for source in files:
                if z.read(source.name) != source.read_bytes():
                    raise RuntimeError(f"Packaged file differs from build: {source.name}")


def build_plugins(system, arch, ids, out, *, dev=False, integration=False, offline=False, signing_env=None, dev_seed=None):
    cfg = json.loads((ROOT / "mygo.json").read_bytes())
    target = f"{system}-{arch}"
    resources = ROOT / "resources" / target
    version = cfg["version"]
    env = {k: v for k, v in os.environ.items() if k != "MYGO_UPDATER_PRIVATE_KEY"}
    if not dev and not signing_env:
        raise RuntimeError("Release plugin packages require MYGO_UPDATER_PRIVATE_KEY")
    if dev_seed is not None and (not dev or integration or out.resolve() in dev_seed.resolve().parents):
        raise ValueError("Workspace signing keys must stay outside packages and integration builds")
    if integration and not dev:
        raise RuntimeError("Integration trust is restricted to isolated development packages")
    if not ids or not set(ids).issubset(IDS) or len(set(ids)) != len(ids):
        raise ValueError("Invalid or duplicate plugin ID")
    native = [name for name in ids if name in RUNTIMES]
    if native:
        build_mesh(system, arch, native)
    if "rdp" in ids:
        build_rdp(system, arch)
        check_rdp(resources, system, arch, prebuilt=True)
    cache = ROOT / ".cache" / "plugins"
    cache.mkdir(exist_ok=True, parents=True)
    out = out.resolve()
    out.mkdir(exist_ok=True, parents=True)
    with tempfile.TemporaryDirectory(dir=cache) as tmp:
        stage = Path(tmp)
        for name in ids:
            directory = stage / name
            directory.mkdir()
            exe = directory / ("burrow-" + name + (".exe" if system == "windows" else ""))
            tags = "ts_omit_logtail"
            if name == "jumpserver" and integration:
                tags += ",jumpserverintegration"
            run(["go", "build", "-mod=readonly", "-trimpath", "-tags=" + tags, "-ldflags=-s -w",
                 "-o", exe, "./cmd/plugin-" + name],
                dict(env, GOOS=system, GOARCH=arch, CGO_ENABLED="0"))
            files = []
            if name in RUNTIMES:
                files = [RUNTIMES[name] + "." + EXT[system]]
            elif name == "rdp":
                files = list(artifacts(system))
            for file in files:
                shutil.copyfile(resources / file, directory / file)
            for path in [exe, *[directory / f for f in files if f.endswith("." + EXT[system])]]:
                check_arch(path, system, arch, executable=path == exe)
                check_runtime_binaries([path])
                if system == "darwin":
                    sign_macos(path, "-" if dev else cfg["macos"]["signingIdentity"], env)
            for notice in ("LICENSE", "THIRD_PARTY_NOTICES.md"):
                shutil.copyfile(ROOT / notice, directory / notice)
        # Build the signer without a release key in the compiler environment.
        signer = stage / ("pluginpack.exe" if os.name == "nt" else "pluginpack")
        run(["go", "build", "-mod=readonly", "-o", signer, "./cmd/pluginpack"], env)
        run([signer, "-src", stage, "-out", out, "-version", version, "-ids", ",".join(ids),
             "-target", target, *(["-dev"] if dev else []),
             *(["-dev-seed", dev_seed] if dev_seed else [])], env if dev else {**env, **signing_env})
        verify_packages(stage, out, target, version, ids)
    if offline:
        bundle = out / f"burrow-offline-plugins-{version}-{target}.zip"
        with zipfile.ZipFile(bundle, "w", compression=zipfile.ZIP_STORED) as z:
            for name in ids:
                file = f"burrow-plugin-{name}-{version}-{target}.zip"
                z.write(out / file, file)
            z.write(out / f"plugins-{target}.json", f"plugins-{target}.json")
        print(f"Created {bundle}", flush=True)


def main():
    # Isolate the release key before invoking any toolchain or native build.
    field = "MYGO_UPDATER_PRIVATE_KEY"
    secret = os.environ.pop(field, None)
    host = json.loads(subprocess.check_output(["go", "env", "-json", "GOHOSTOS", "GOHOSTARCH"]))
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--platform", choices=tuple(EXT), default=host["GOHOSTOS"])
    parser.add_argument("--arch", choices=("amd64", "arm64"), default=host["GOHOSTARCH"])
    parser.add_argument("--only", nargs="+", choices=IDS, default=IDS)
    parser.add_argument("--out", type=Path)
    parser.add_argument("--dev", action="store_true", help="sign for local development")
    parser.add_argument("--integration", action="store_true", help="trust only the test HTTPS proxy in the JMS worker")
    parser.add_argument("--offline", action="store_true", help="also bundle the individually signed packages")
    args = parser.parse_args()
    target = f"{args.platform}-{args.arch}"
    out = args.out or (ROOT / ".cache/plugins/dev" if args.dev else ROOT / "build/plugins" / target)
    build_plugins(args.platform, args.arch, args.only, out, dev=args.dev, integration=args.integration,
                  offline=args.offline,
                  dev_seed=ROOT / ".cache/plugins/signing/workspace.seed" if args.dev and not args.integration else None,
                  signing_env={field: secret} if secret and not args.dev else None)


if __name__ == "__main__":
    main()
