"""Build only the requested native gateway libraries in the target staging directory."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess

ROOT = Path(__file__).resolve().parents[2]
CACHE = ROOT / ".cache/mesh"
SOURCE = ROOT / "native/mesh"
ARCHIVES = {
    "easytier": ("EasyTier/EasyTier", "469614084533781d4352668042a31594718f604a", "fb1b84a2d68a225df062d97db0405c4efef91fbea51a71490b002e4ceec36364"),
    "libzt": ("zerotier/libzt", "a707ea6ae0910efdc1125d04758c411e2e9ea4f9", "4aeabe808c477d23c9699a765030fae6b1121805d591f63eb40cc2df018405a0"),
    "ZeroTierOne": ("zerotier/ZeroTierOne", "c53c6bd9c320ea839c525972d8afba448a58606e", "2993872877da1fa1b64d0043b071e54eb152e5ae1338e5810cbba32607d244bc"),
    "lwip": ("joseph-henry/lwip", "32708c0a8b140efb545cc35101ee5fdeca6d6489", "49e5a5a1c5b4eedcc749abd60e839d4552618fbbe72a6920447e7dcacb3ea4bf"),
    "lwip-contrib": ("joseph-henry/lwip-contrib", "4fd612c9c72dfcd1db6618bd59c1a17d9f5b55f8", "8d0f2c9c54dc2f51e213afc52ebc3be1615a2269d4aa0f93198de86ac67178f3"),
}


def mygo_env():
    env = os.environ.copy()
    env["GOFLAGS"] = (env.get("GOFLAGS", "") + " -tags=ts_omit_logtail").strip()
    return env


def run(*args, **kwargs):
    subprocess.run(args, check=True, **kwargs)


def extract(key, dest):
    repo, revision, digest = ARCHIVES[key]
    archive = CACHE / "src" / (key + ".tar.gz")
    archive.parent.mkdir(parents=True, exist_ok=True)
    if not archive.exists() or hashlib.sha256(archive.read_bytes()).hexdigest() != digest:
        run("curl", "-fsSL", "--retry", "2", f"https://codeload.github.com/{repo}/tar.gz/{revision}", "-o", archive)
    if hashlib.sha256(archive.read_bytes()).hexdigest() != digest:
        raise ValueError(f"Source checksum mismatch for {key}")
    dest.mkdir(parents=True, exist_ok=True)
    run("tar", "-xzf", archive, "--strip-components=1", "-C", dest)


def build_easy(system, arch, host_arch, env):
    work = CACHE / "engine"
    extract("easytier", work)
    manifest = work / "Cargo.toml"
    text = manifest.read_text(encoding="utf-8")
    text = text[:text.index("members = [")] + 'members = ["easytier-core", "easytier-proto"]\n\n' + text[text.index("[workspace.package]"):]
    text = text[:text.index("[patch.crates-io]")] + text[text.index("[profile.dev]"):]
    manifest.write_text(text, encoding="utf-8")
    shutil.copyfile(SOURCE / "Cargo.lock", work / "Cargo.lock")
    core = work / "easytier-core"
    manifest = core / "Cargo.toml"
    text = manifest.read_text(encoding="utf-8").replace('crate-type = ["rlib", "cdylib"]', 'crate-type = ["cdylib"]')
    manifest.write_text(text.replace('    "rt",', '    "rt-multi-thread", "net", "rt",', 1), encoding="utf-8")
    with (core / "src/lib.rs").open("a", encoding="utf-8") as f:
        f.write("\nmod burrow;\n")
    shutil.copyfile(SOURCE / "burrow.rs", core / "src/burrow.rs")
    env["CARGO_TARGET_DIR"] = str(CACHE / "target")
    env.setdefault("RUSTUP_TOOLCHAIN", "stable")
    if "PROTOC" not in env and not shutil.which("protoc"):
        proto = next((Path.home() / ".cargo/registry/src").glob("*/protoc-bin-vendored-macos-aarch_64-3.2.0/bin/protoc"), None) if system == "darwin" and host_arch == "arm64" else None
        if not proto:
            raise RuntimeError("Install protoc or set PROTOC before building EasyTier")
        env["PROTOC"] = str(proto)
        env["PROTOC_INCLUDE"] = str(proto.parent.parent / "include")
    target = []
    output = CACHE / "target"
    if arch != host_arch:
        cpu = {"amd64": "x86_64", "arm64": "aarch64"}[arch]
        triple = cpu + {"darwin": "-apple-darwin", "windows": "-pc-windows-msvc", "linux": "-unknown-linux-gnu"}[system]
        target = ["--target", triple]
        output = output / triple
    run("cargo", "build", "--locked", "--profile", "mini", "-p", "easytier-core", "--lib",
        "--no-default-features", "--features", "management,proxy-smoltcp-stack,aes-gcm,tcp-hole-punch",
        *target, cwd=work, env=env)
    return output / "mini"


def build_zero(system, arch, env):
    work = CACHE / "libzt"
    extract("libzt", work)
    for key in ("ZeroTierOne", "lwip", "lwip-contrib"):
        extract(key, work / "ext" / key)
    with (work / "src/Controls.cpp").open("a", encoding="utf-8") as f:
        f.write("\n" + (SOURCE / "zerotier.inc").read_text(encoding="utf-8"))
    with (work / "src/Sockets.cpp").open("a", encoding="utf-8") as f:
        f.write("\n" + (SOURCE / "zerotier_sockets.inc").read_text(encoding="utf-8"))
    cmake = ["uv", "run", "--no-project", "--with", "cmake>=3.28,<4", "--", "cmake"]
    out = CACHE / ("zt-" + system + "-" + arch)
    flags = []
    if system == "darwin":
        flags += ["-DCMAKE_OSX_DEPLOYMENT_TARGET=13.0", "-DCMAKE_OSX_ARCHITECTURES=" + ("arm64" if arch == "arm64" else "x86_64")]
    elif system == "windows":
        flags += ["-A", "ARM64" if arch == "arm64" else "x64"]
    run(*cmake, "-S", work, "-B", out, "-DCMAKE_BUILD_TYPE=Release", "-DBUILD_SHARED_LIB=ON",
        "-DBUILD_HOST_SELFTEST=OFF", *flags, env=env)
    run(*cmake, "--build", out, "--config", "Release", "--target", "zt-shared", "--parallel", "5", env=env)
    return out


def build_mesh(system, arch, providers=("easytier", "zerotier")):
    host = json.loads(subprocess.check_output(["go", "env", "-json", "GOHOSTOS", "GOHOSTARCH"]))
    dest = ROOT / "resources" / f"{system}-{arch}"
    ext = {"darwin": "dylib", "linux": "so", "windows": "dll"}[system]
    libs = {"easytier": "libeasytier_core." + ext, "zerotier": "libzt." + ext}
    inputs = {"easytier": ("Cargo.lock", "burrow.rs"), "zerotier": ("zerotier.inc", "zerotier_sockets.inc")}
    env = {k: v for k, v in os.environ.items() if k != "MYGO_UPDATER_PRIVATE_KEY"}
    if system == "darwin":
        env["MACOSX_DEPLOYMENT_TARGET"] = "13.0"
    for provider in providers:
        lib = libs[provider]
        if host["GOHOSTOS"] != system or system == "linux" and arch != host["GOHOSTARCH"]:
            if (dest / lib).is_file():
                continue
            raise RuntimeError(f"Prepare {lib} in {dest} on the target platform first")
        fingerprint = hashlib.sha256(Path(__file__).read_bytes())
        for source in inputs[provider]:
            fingerprint.update((SOURCE / source).read_bytes())
        stamp = CACHE / f"{provider}-{system}-{arch}.stamp"
        if stamp.exists() and stamp.read_text() == fingerprint.hexdigest() and (dest / lib).is_file():
            continue
        if provider == "easytier":
            folder = build_easy(system, arch, host["GOHOSTARCH"], env.copy())
        else:
            folder = build_zero(system, arch, env.copy())
        dest.mkdir(exist_ok=True, parents=True)
        name = {"libzt.dll": "zt-shared.dll", "libeasytier_core.dll": "easytier_core.dll"}.get(lib, lib)
        source = next(folder.rglob(name), None)
        if not source:
            raise FileNotFoundError(f"Missing native library {name}")
        path = dest / lib
        shutil.copyfile(source, path)
        path.chmod(0o755)
        if system == "darwin":
            run("strip", "-x", path)
            run("install_name_tool", "-id", "@rpath/" + lib, path)
            run("codesign", "-f", "-s", "-", "--timestamp=none", path)
        stamp.write_text(fingerprint.hexdigest())


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--platform", default=subprocess.check_output(["go", "env", "GOHOSTOS"], text=True).strip())
    parser.add_argument("--arch", default=subprocess.check_output(["go", "env", "GOHOSTARCH"], text=True).strip())
    args = parser.parse_args()
    build_mesh(args.platform, args.arch)
