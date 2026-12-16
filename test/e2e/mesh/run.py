"""macOS-only hermetic gateway tests. No user profiles or external peers."""
import argparse
import os
from pathlib import Path
import secrets
import shutil
import socket
import subprocess
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
SANDBOX = ["sandbox-exec", "-f", HERE / "loopback.sb"]
PEER = "github.com/easytier/easytier/easytier-go@v0.0.0-20261215164037-f7d6fc8787a8"


def build(directory):
    # The independent EasyTier reference peer uses the Go SDK only in this
    # temporary module. It is not a dependency of the desktop executable.
    src = directory / "peer"
    src.mkdir()
    for f in ("go.mod", "go.sum"):
        shutil.copyfile(ROOT / f, src / f)
    shutil.copyfile(HERE / "peer_test.go.in", src / "peer_test.go")
    env = dict(os.environ, CGO_ENABLED="0")
    subprocess.run(["go", "mod", "edit", "-require=" + PEER], cwd=src, env=env, check=True)
    command = ["go", "test", "-c", "-tags=integration,ts_omit_logtail"]
    subprocess.run([*command, "-mod=mod", "-o", directory / "peer.test", "."], cwd=src, env=env, check=True)
    for package in ("internal/infra/mesh", "internal/app"):
        out = directory / "MacOS" / (Path(package).name + ".test")
        subprocess.run([*command, "-o", out, "./" + package], cwd=ROOT, env=env, check=True)


def isolated(directory):
    directory.mkdir()
    return dict(HOME=str(directory), TMPDIR=str(directory) + "/", USER=os.environ["USER"],
                TS_NO_LOGS_NO_SUPPORT="true", PATH="/usr/bin:/bin:/usr/sbin:/sbin", LANG="en_US.UTF-8")


def exercise(directory, binary, name, env):
    subprocess.run([*SANDBOX, binary, "-test.v", "-test.timeout=95s", "-test.run", f"^{name}$"],
                   env=env, cwd=directory, check=True, timeout=100)


def test_peers(directory):
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        addr = "127.0.0.1:" + str(s.getsockname()[1])
    params = dict(LAB_NET=secrets.token_hex(16), LAB_EASY=addr)
    with subprocess.Popen([*SANDBOX, directory / "peer.test", "-test.v", "-test.timeout=160s"],
                          env=dict(isolated(directory / "home"), **params), cwd=directory,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True) as peer:
        try:
            for line in peer.stdout:
                if line.startswith("LAB_READY "):
                    _, ctl, login, tip, pub = line.split()
                    break
                print(line.rstrip())
            else:
                raise RuntimeError("Test peer exited before startup")
            params.update(LAB_CONTROL=ctl, LAB_LOGIN=login, LAB_TS_DEST=tip + ":23145", LAB_HOSTKEY=pub,
                          BURROW_MESH_TEST="loopback")
            for binary, test in [("mesh", "TestEmbeddedMesh"), ("app", "TestMeshAppIntegration")]:
                env = dict(isolated(directory / binary), **params)
                exercise(directory, directory / "MacOS" / (binary + ".test"), test, env)
            output, _ = peer.communicate("\n", timeout=12)
            if peer.returncode:
                raise RuntimeError(output)
        finally:
            if peer.poll() is None:
                peer.terminate()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--resources", type=Path, help="Use the actual Contents/Resources of a local macOS build")
    parser.add_argument("--zt-loopback", type=Path, help="Additional test-only libzt with LWIP_NETIF_LOOPBACK enabled")
    args = parser.parse_args()
    if not shutil.which("sandbox-exec"):
        parser.error("macOS sandbox-exec is required for loopback isolation")
    resources = args.resources
    if not resources:
        arch = subprocess.check_output(["go", "env", "GOHOSTARCH"], text=True).strip()
        resources = ROOT / "resources" / ("darwin-" + arch)
    with tempfile.TemporaryDirectory(prefix="mesh-", dir=ROOT / ".cache") as temp:
        directory = Path(temp)
        (directory / "Resources").symlink_to(resources.resolve(), target_is_directory=True)
        build(directory)
        test_peers(directory)
        if args.zt_loopback:
            (directory / "libzt.dylib").symlink_to(args.zt_loopback.resolve())
            shutil.copy(directory / "MacOS/mesh.test", directory / "zt.test")
            env = dict(isolated(directory / "zt"), BURROW_MESH_TEST="zt-loopback")
            exercise(directory, directory / "zt.test", "TestZeroVirtualTCP", env)


if __name__ == "__main__":
    main()
