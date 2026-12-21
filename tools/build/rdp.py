"""Build Burrow's pinned IronRDP cdylib and its target-specific notices."""
import hashlib
import json
import os
from pathlib import Path
import platform
import shutil
import struct
import subprocess
import sys
import tarfile
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parents[2]
SOURCE = ROOT / "native/rdp"
CACHE = Path(os.environ["BURROW_RDP_CACHE"]) if os.environ.get("BURROW_RDP_CACHE") else ROOT / ".cache/rdp"
EXT = {"darwin": "dylib", "linux": "so", "windows": "dll"}
TRIPLES = {"darwin": "apple-darwin", "linux": "unknown-linux-gnu", "windows": "pc-windows-msvc"}
CPUS = {"arm64": "aarch64", "amd64": "x86_64"}
INVENTORY = "rdp-dependencies.json"
NOTICES = "rdp-licenses.txt"
ABI = 3


def triple(system, arch):
    return CPUS[arch] + "-" + TRIPLES[system]


def artifacts(system):
    return ("burrow_rdp." + EXT[system], INVENTORY, NOTICES)


def source_hash():
    # Also identifies stale prebuilt DLLs when Linux packages Windows builds.
    digest = hashlib.sha256()
    for path in [SOURCE / "Cargo.toml", SOURCE / "Cargo.lock", SOURCE / "build.rs", SOURCE / "openssl.py",
                 *sorted(p for p in (SOURCE / "src").rglob("*") if p.suffix in {".rs", ".c"})]:
        digest.update(path.relative_to(SOURCE).as_posix().encode())
        digest.update(path.read_bytes().replace(b"\r\n", b"\n"))
    digest.update((ROOT / "internal/desktop/licenses/openssl.txt").read_bytes().replace(b"\r\n", b"\n"))
    return digest.hexdigest()


def build_stamp(directory, target, sources, files):
    # Cache only a previously checked build with byte-identical outputs.
    digest = hashlib.sha256(Path(__file__).read_bytes())
    digest.update(target.encode())
    digest.update(sources.encode())
    for filename in files:
        digest.update(hashlib.sha256((directory / filename).read_bytes()).digest())
    return digest.hexdigest().encode()


def metadata(target, env):
    raw = subprocess.check_output([
        "cargo", "metadata", "--format-version", "1", "--locked", "--filter-platform", target,
    ], cwd=SOURCE, env=env)
    packages = sorted((p for p in json.loads(raw)["packages"] if p["source"]), key=lambda p: (p["name"], p["version"]))
    # Some crates in a workspace only ship license files in sibling crates.
    texts, by_repo, entries = {}, {}, []
    for p in packages:
        base = Path(p["manifest_path"]).parent
        files = [f for f in sorted(base.iterdir()) if f.is_file() and
                 f.name.upper().startswith(("LICENSE", "LICENCE", "NOTICE", "COPYING", "COPYRIGHT"))]
        ids = []
        for path in files:
            text = path.read_text(encoding="utf-8-sig").strip()
            if text:
                ids.append(texts.setdefault(text, len(texts) + 1))
        if ids and p["repository"]:
            by_repo.setdefault(p["repository"], ids)
        entries.append(({key: p[key] for key in ("name", "version", "license", "repository")}, ids))
    lines = ["Burrow RDP — Rust package license notices", "Numbers refer to the license texts below.", ""]
    for pkg, ids in entries:
        ids = ids or by_repo.get(pkg["repository"])
        if not ids or not pkg["license"]:
            raise RuntimeError(f"Missing RDP license information for {pkg['name']} {pkg['version']}")
        lines.append(f"{pkg['name']} {pkg['version']} ({pkg['license']}) {ids}")
    license_path = ROOT / "internal/desktop/licenses/openssl.txt"
    body = license_path.read_text(encoding="utf-8").strip()
    version = body.splitlines()[0].split()[1]
    entries.append((dict(name="OpenSSL", version=version, license="Apache-2.0",
                         repository="https://github.com/openssl/openssl"), []))
    lines.append(f"OpenSSL {version} (Apache-2.0) [{texts.setdefault(body, len(texts) + 1)}]")
    for body, number in texts.items():
        lines.extend(["", f"===== [{number}] =====", "", body])
    notices = ("\n".join(lines) + "\n").encode()
    info = {"target": target, "abi": ABI, "sourceSHA256": source_hash(),
            "licensesSHA256": hashlib.sha256(notices).hexdigest(), "packages": [p for p, _ in entries]}
    return info, notices


def check_arch(path, system, arch, *, executable=False):
    with path.open("rb") as f:
        data = f.read(64)
        if system == "windows" and data[:2] == b"MZ" and len(data) >= 64:
            f.seek(struct.unpack_from("<I", data, 60)[0])
            machine = {"amd64": 0x8664, "arm64": 0xaa64}[arch]
            if f.read(6) == b"PE\0\0" + struct.pack("<H", machine):
                return
        if system == "linux" and data[:6] == b"\x7fELF\x02\x01":
            if data[16:20] == struct.pack("<HH", 2 if executable else 3, {"amd64": 62, "arm64": 183}[arch]):
                return
        if system == "darwin" and data[:4] == b"\xcf\xfa\xed\xfe":
            if data[4:8] == struct.pack("<I", {"amd64": 0x1000007, "arm64": 0x100000c}[arch]):
                return
    kind = "RDP library" if path.name.startswith("burrow_rdp.") else "native binary"
    raise RuntimeError(f"Invalid {kind} for {system}/{arch}: {path}")


def check_archive(path, system, directory, prefix=""):
    """Compare the actual distributed bytes, including any platform signatures."""
    expected = {(Path(prefix) / name).as_posix(): (directory / name).read_bytes() for name in artifacts(system)}
    if path.suffix == ".zip":
        with zipfile.ZipFile(path) as archive:
            for name, data in expected.items():
                if archive.read(name) != data:
                    raise RuntimeError(f"RDP resource differs in {path}: {name}")
    else:
        with tarfile.open(path, "r:gz") as archive:
            for name, data in expected.items():
                entry = archive.getmember(name)
                if not entry.isfile() or entry.size != len(data) or archive.extractfile(entry).read() != data:
                    raise RuntimeError(f"RDP resource differs in {path}: {name}")


def check_rdp(directory, system, arch, *, prebuilt=False):
    binary, inventory, notices = (directory / name for name in artifacts(system))
    check_arch(binary, system, arch)
    info = json.loads(inventory.read_bytes())
    if (info.get("target") != triple(system, arch) or info.get("abi") != ABI or
            info.get("sourceSHA256") != source_hash() or not info.get("packages") or
            info.get("licensesSHA256") != hashlib.sha256(notices.read_bytes()).hexdigest()):
        raise RuntimeError(f"Stale or incomplete RDP resources: {directory}")
    if prebuilt and info.get("buildSHA256") != hashlib.sha256(binary.read_bytes()).hexdigest():
        raise RuntimeError(f"RDP binary does not match the native build: {binary}")
    # A separate process releases the DLL before replacement on Windows.
    if system == platform.system().lower() and platform.machine().lower() in (arch, CPUS[arch]):
        env = {k: v for k, v in os.environ.items() if k != "MYGO_UPDATER_PRIVATE_KEY"}
        subprocess.run([sys.executable, "-I", "-B", "-c", """
import ctypes, sys
library = ctypes.CDLL(sys.argv[1])
if library.burrow_rdp_abi() != int(sys.argv[2]) or hasattr(library, "probe_new"):
    raise RuntimeError("Unexpected RDP ABI or test exports")
for symbol in ("burrow_rdp_create", "burrow_rdp_call", "burrow_rdp_free", "burrow_rdp_tls"):
    getattr(library, symbol)
""", binary.resolve(), str(ABI)], check=True, env=env)


def build_rdp(system, arch, dest=None):
    target = triple(system, arch)
    dest = dest or ROOT / "resources" / f"{system}-{arch}"
    files = artifacts(system)
    name = files[0]
    host = json.loads(subprocess.check_output(["go", "env", "-json", "GOHOSTOS", "GOHOSTARCH"]))
    if system != host["GOHOSTOS"] or system == "linux" and arch != host["GOHOSTARCH"]:
        # Windows builds are produced on Windows and packaged on Linux.
        check_rdp(dest, system, arch, prebuilt=True)
        return
    stamp = CACHE / f"{system}-{arch}.stamp"
    sources = source_hash()
    if (stamp.is_file() and all((dest / f).is_file() for f in files)
            and stamp.read_bytes() == build_stamp(dest, target, sources, files)):
        return
    env = dict(os.environ, CARGO_HOME=str(CACHE / "cargo"), CARGO_TARGET_DIR=str(CACHE / "target"))
    env.pop("MYGO_UPDATER_PRIVATE_KEY", None)
    env.setdefault("RUSTUP_TOOLCHAIN", "stable")
    if system == "darwin":
        env["MACOSX_DEPLOYMENT_TARGET"] = "13.0"
    dead_strip = {
        "darwin": "-C link-arg=-Wl,-dead_strip",
        "linux": "-C link-arg=-Wl,--gc-sections",
        "windows": "-C link-arg=/OPT:REF -C link-arg=/OPT:ICF",
    }[system]
    env["RUSTFLAGS"] = (env.get("RUSTFLAGS", "") + " " + dead_strip).strip()
    subprocess.run(["cargo", "build", "--locked", "--release", "--lib", "--target", target],
                   check=True, cwd=SOURCE, env=env)
    compiled = CACHE / "target" / target / "release" / (("" if system == "windows" else "lib") + name)
    info, notices = metadata(target, env)
    if info["sourceSHA256"] != sources:
        raise RuntimeError("RDP sources changed during compilation. Run the build again.")
    dest.mkdir(parents=True, exist_ok=True)
    # Only publish checked outputs. Avoid touching unchanged resources while
    # MyGo is watching them, or replacing an in-use DLL on Windows.
    with tempfile.TemporaryDirectory(dir=dest.parent, prefix=".rdp-") as tmp:
        stage = Path(tmp)
        library = stage / name
        shutil.copyfile(compiled, library)
        library.chmod(0o755)
        if system == "darwin":
            for cmd in (["strip", "-x"], ["install_name_tool", "-id", "@rpath/" + name],
                        ["codesign", "-f", "-s", "-", "--timestamp=none"]):
                subprocess.run([*cmd, library], check=True)
        info["buildSHA256"] = hashlib.sha256(library.read_bytes()).hexdigest()
        (stage / INVENTORY).write_text(json.dumps(info, indent=2) + "\n", encoding="utf-8")
        (stage / NOTICES).write_bytes(notices)
        check_rdp(stage, system, arch)
        checked = build_stamp(stage, target, sources, files)
        for filename in files:
            path = dest / filename
            if not path.is_file() or path.read_bytes() != (stage / filename).read_bytes():
                os.replace(stage / filename, path)
        stamp.write_bytes(checked)
