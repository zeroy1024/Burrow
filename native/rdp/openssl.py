"""Build pinned static libraries for one Cargo target. Only stdout is the result path."""
import hashlib
import os
from pathlib import Path
import subprocess
import sys
import tempfile

VERSION = "4.1.1"
SHA256 = "cb6a1080edd2f71fd0cf785d57df479fe67998aa166151f407cb50e50db8fc62"
CACHE = Path(__file__).resolve().parents[2] / ".cache/rdp/openssl"
PLATFORMS = {
    "aarch64-apple-darwin": "darwin64-arm64-cc",
    "x86_64-apple-darwin": "darwin64-x86_64-cc",
    "x86_64-unknown-linux-gnu": "linux-x86_64",
    "aarch64-unknown-linux-gnu": "linux-aarch64",
    "x86_64-pc-windows-msvc": "VC-WIN64A",
    "aarch64-pc-windows-msvc": "VC-WIN64-ARM",
}


def build(target):
    platform = PLATFORMS[target]
    windows = platform.startswith("VC-")
    libs = ("libssl.lib", "libcrypto.lib") if windows else ("libssl.a", "libcrypto.a")
    stamp = hashlib.sha256(Path(__file__).read_bytes()).hexdigest()[:12]
    dest = CACHE / f"{target}-{stamp}"
    if all((dest / f).is_file() for f in (*libs, "LICENSE.txt", "include/openssl/ssl.h")):
        return dest
    CACHE.mkdir(parents=True, exist_ok=True)
    name = f"openssl-{VERSION}"
    archive = CACHE / (name + ".tar.gz")
    with tempfile.TemporaryDirectory(dir=CACHE) as folder:
        tmp = Path(folder)
        if not archive.exists() or hashlib.sha256(archive.read_bytes()).hexdigest() != SHA256:
            url = f"https://github.com/openssl/openssl/releases/download/{name}/{archive.name}"
            download = tmp / archive.name
            subprocess.run(["curl", "-fsSL", "--retry", "2", url, "-o", download], check=True)
            if hashlib.sha256(download.read_bytes()).hexdigest() != SHA256:
                raise ValueError("OpenSSL source checksum mismatch")
            os.replace(download, archive)
        subprocess.run(["tar", "-xzf", archive, "-C", tmp], check=True)
        root = tmp / name
        args = ["perl", "Configure", platform, "no-shared", "no-tests", "no-module", "no-dso",
                "no-legacy", "no-autoload-config", "no-ssl3", "no-comp", "no-zlib"]
        if windows:
            args.append("no-asm")
        else:
            args.append("-fPIC")
        make = [os.environ["NMAKE"]] if windows else ["make", "-j4"]
        with (tmp / "build.log").open("w+b") as log:
            for cmd in (args, [*make, "build_libs"]):
                rc = subprocess.run(cmd, cwd=root, stdout=log, stderr=subprocess.STDOUT).returncode
                if rc:
                    log.seek(max(0, log.tell() - 4000))
                    raise RuntimeError(log.read().decode(errors="replace"))
        out = tmp / "result"
        out.mkdir()
        for f in (*libs, "LICENSE.txt", "include"):
            (root / f).rename(out / f)
        try:
            out.rename(dest)
        except OSError:
            if not all((dest / f).is_file() for f in libs):
                raise
    return dest


if __name__ == "__main__":
    print(build(sys.argv[1]))
