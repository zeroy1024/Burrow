"""Hermetic gateway tests. No user profiles or external peers."""
import argparse
import os
from pathlib import Path
import secrets
import shutil
import socket
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent.parent.parent
SANDBOX = ["sandbox-exec", "-f", HERE / "loopback.sb"]
PEER = "github.com/easytier/easytier/easytier-go@v0.0.0-20261215164037-f7d6fc8787a8"


def build(directory, *, race=False, target=None):
    # The independent EasyTier reference peer uses the Go SDK only in this
    # temporary module. It is not a dependency of the desktop executable.
    src = directory / "peer"
    src.mkdir()
    for f in ("go.mod", "go.sum"):
        shutil.copyfile(ROOT / "core" / f, src / f)
    shutil.copyfile(HERE / "peer_test.go.in", src / "peer_test.go")
    env = dict(os.environ, CGO_ENABLED="0", GOWORK="off")
    if target:
        env.update(GOOS="linux", GOARCH=target)
    subprocess.run(["go", "mod", "edit", "-require=" + PEER], cwd=src, env=env, check=True)
    subprocess.run(["go", "test", "-c", "-tags=integration,ts_omit_logtail", "-mod=mod", "-o", directory / "peer.test", "."],
                   cwd=src, env=env, check=True)
    sys.path.insert(0, str(ROOT / "tools/build"))
    from mesh import TS_OMIT_TAGS
    tags = "integration," + ",".join(TS_OMIT_TAGS)
    command = ["go", "test", "-c", "-tags=" + tags]
    if race:
        env["CGO_ENABLED"] = "1"
        command.append("-race")
    (directory / "MacOS").mkdir(parents=True, exist_ok=True)
    for package in ("internal/infra/mesh", "app"):
        out = directory / "MacOS" / (Path(package).name + ".test")
        subprocess.run([*command, "-o", out, "./" + package], cwd=ROOT / "core", env=env, check=True)


def isolated(directory):
    directory.mkdir()
    return dict(HOME=str(directory), TMPDIR=str(directory) + "/", USER=os.environ["USER"],
                TS_NO_LOGS_NO_SUPPORT="true", PATH="/usr/bin:/bin:/usr/sbin:/sbin", LANG="en_US.UTF-8")


def exercise(directory, binary, name, env, prefix=SANDBOX):
    seconds = 165 if name == "TestPluginSFTP" else 95
    command = [*prefix, binary, "-test.v", f"-test.timeout={seconds}s", "-test.run", f"^{name}$"]
    if name != "TestMeshAppIntegration" or env.get("BURROW_MESH_RSS") != "1":
        subprocess.run(command, env=env, cwd=directory, check=True, timeout=seconds + 5)
        return
    with subprocess.Popen(command, env=env, cwd=directory, stdin=subprocess.PIPE,
                          stdout=subprocess.PIPE, text=True) as app:
        for line in app.stdout:
            if not line.startswith("MESH_RSS "):
                print(line.rstrip())
                continue
            _, host, worker, label = line.split(maxsplit=3)
            if int(host) != app.pid:
                raise RuntimeError("unexpected host PID")
            values = []
            for pid in (host, worker):
                if pid == "0":
                    values.append(0)
                    continue
                ppid, rss = subprocess.check_output(["/bin/ps", "-p", str(int(pid)), "-o", "ppid=,rss="],
                                                    text=True).split()
                if pid != host and int(ppid) != app.pid:
                    raise RuntimeError("unexpected worker PID")
                values.append(int(rss) / 1024)
            print(f"{label.strip()} RSS MiB: test host {values[0]:.2f}, worker {values[1]:.2f}, sum {sum(values):.2f}")
            app.stdin.write("sampled\n")
            app.stdin.flush()
        if app.wait(timeout=5):
            raise RuntimeError("application mesh test failed")


def test_peers(directory, benchmark=False, prefix=SANDBOX):
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        addr = "127.0.0.1:" + str(s.getsockname()[1])
    params = dict(LAB_NET=secrets.token_hex(16), LAB_EASY=addr)
    with subprocess.Popen([*prefix, directory / "peer.test", "-test.v", "-test.timeout=300s"],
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
            if benchmark:
                params["BURROW_MESH_RSS"] = "1"
            for binary, test in [("mesh", "TestEmbeddedMesh"), ("app", "TestMeshAppIntegration")]:
                env = dict(isolated(directory / binary), **params)
                exercise(directory, directory / "MacOS" / (binary + ".test"), test, env, prefix)
            if benchmark:
                exercise(directory, directory / "MacOS/mesh.test", "TestPluginSFTP",
                         dict(isolated(directory / "benchmark"), **params))
            output, _ = peer.communicate("\n", timeout=12)
            if peer.returncode:
                raise RuntimeError(output)
        finally:
            if peer.poll() is None:
                peer.terminate()


def docker_test(directory, resources, image):
    # Keep test credentials, control plane and reference peers in one network
    # namespace. Stage only test artifacts, never the source tree or user data.
    arch = subprocess.check_output(["docker", "image", "inspect", "--format", "{{.Architecture}}", image], text=True).strip()
    if arch not in ("arm64", "amd64"):
        raise ValueError("unsupported fixture architecture")
    build(directory, target=arch)
    stage = directory / "fixture"
    stage.mkdir()
    for name in ("libeasytier_core.so", "libzt.so"):
        shutil.copyfile(resources / name, directory / "MacOS" / name)
    shutil.move(directory / "MacOS", stage / "MacOS")
    shutil.move(directory / "peer.test", stage / "peer.test")
    shutil.copyfile(HERE / "run.py", stage / "run.py")
    # tsnet needs a non-loopback interface. No external route or published ports.
    network = "burrow-mesh-" + secrets.token_hex(6)
    subprocess.run(["docker", "network", "create", "--internal", network], check=True)
    try:
        subprocess.run(["docker", "run", "--rm", "--platform", f"linux/{arch}",
                        "--network", network, "--read-only",
                        "--tmpfs", "/tmp:exec", "-v", f"{stage}:/fixture:ro", image,
                        "sh", "-ec", "cp -R /fixture /tmp/lab; cd /tmp/lab; USER=test python3 -B -c "
                        "'import run; run.test_peers(run.Path.cwd(), prefix=[])'"], check=True)
    finally:
        subprocess.run(["docker", "network", "rm", network], check=True)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--resources", type=Path, help="Directory containing the staged native libraries")
    parser.add_argument("--zt-loopback", type=Path, help="Additional test-only libzt with LWIP_NETIF_LOOPBACK enabled")
    parser.add_argument("--benchmark", action="store_true", help="compare in-process and plugin SFTP throughput")
    parser.add_argument("--race", action="store_true", help="enable the Go race detector on Burrow test binaries")
    parser.add_argument("--docker", metavar="IMAGE", help="Run with Linux native libraries and python3 on an internal Docker bridge")
    args = parser.parse_args()
    if args.docker:
        if not args.resources or args.race or args.zt_loopback or args.benchmark:
            parser.error("--docker requires --resources and runs Linux peer tests only")
        with tempfile.TemporaryDirectory(prefix="mesh-", dir=ROOT / ".cache") as temp:
            docker_test(Path(temp), args.resources, args.docker)
        return
    if not shutil.which("sandbox-exec"):
        parser.error("macOS sandbox-exec is required for loopback isolation")
    resources = args.resources
    if not resources:
        arch = subprocess.check_output(["go", "env", "GOHOSTARCH"], text=True).strip()
        resources = ROOT / "desktop/resources" / ("darwin-" + arch)
    with tempfile.TemporaryDirectory(prefix="mesh-", dir=ROOT / ".cache") as temp:
        directory = Path(temp)
        (directory / "Resources").symlink_to(resources.resolve(), target_is_directory=True)
        build(directory, race=args.race)
        test_peers(directory, args.benchmark)
        if args.zt_loopback:
            (directory / "libzt.dylib").symlink_to(args.zt_loopback.resolve())
            shutil.copy(directory / "MacOS/mesh.test", directory / "zt.test")
            env = dict(isolated(directory / "zt"), BURROW_MESH_TEST="zt-loopback")
            exercise(directory, directory / "zt.test", "TestZeroVirtualTCP", env)


if __name__ == "__main__":
    main()
