#!/usr/bin/env python3
"""Manage disposable local Docker fixtures (SSH, FTP/FTPS, gateways) for Burrow tests.

Usable both as a Python module (`fixtures(...)`, `start_set(...)`, `cleanup_run(...)`)
and as a standalone CLI (`up`, `down`, `run`, `status`) by the protocol and desktop suites.
"""

from __future__ import annotations

import argparse
from contextlib import contextmanager
import json
import os
from pathlib import Path
import secrets
import shlex
import shutil
import signal
import socket
import ssl
import subprocess
import sys
import tempfile
import time


REPO = Path(__file__).resolve().parents[2]
SSH_DOCKER_DIR = REPO / "test/e2e/ssh-integration"
FTP_DOCKER_DIR = REPO / "test/e2e/ftp-integration"
GATEWAY_DOCKER_DIR = REPO / "test/e2e/gateway-integration"

LABEL_INTEGRATION = "dev.burrow.integration=true"
LABEL_RUN_PREFIX = "dev.burrow.integration.run="
OPTIONAL_KINDS = ("ftp", "ftps", "ftps_implicit", "gateways")
ALL_KINDS = ("ssh", *OPTIONAL_KINDS)
MANIFEST_NAME = "manifest.json"


def default_scratch_dir() -> str:
    # macOS Unix domain sockets (sockaddr_un.sun_path) cap at 103 bytes, which
    # tempfile.gettempdir() (/var/folders/...) easily exceeds for nested E2E sockets.
    if sys.platform == "darwin" and Path("/private/tmp").is_dir():
        return "/private/tmp"
    return tempfile.gettempdir()


def integration_labels(run_id: str | None = None) -> list[str]:
    labels = ["--label", LABEL_INTEGRATION]
    resolved = run_id if run_id is not None else os.environ.get("BURROW_INTEGRATION_RUN_ID")
    if resolved:
        labels += ["--label", LABEL_RUN_PREFIX + resolved]
    return labels


def _docker_build(image: str, context: Path) -> None:
    # Send build progress to stderr so stdout remains clean machine-readable JSON / shell output.
    subprocess.run(["docker", "build", "-t", image, str(context)], stdout=sys.stderr, check=True)


def fixture_files(container: str) -> None:
    subprocess.run(["docker", "exec", "-i", container, "sh"], input=b"""set -eu
install -d -o burrow -g burrow -m 0755 /home/burrow/nested /srv/burrow-staging
install -d -o burrow -g nogroup -m 2755 /srv/burrow-inherited
printf 'integration hello\\n' > /home/burrow/hello.txt
chmod 0644 /home/burrow/hello.txt
printf 'nested entry\\n' > /home/burrow/nested/inside.txt
install -d -m 000 /home/burrow/denied
""", check=True)
    subprocess.run(["docker", "exec", "-i", container, "tee", "/home/burrow/你好.txt"],
                   input=b"unicode entry\n", stdout=subprocess.DEVNULL, check=True)
    subprocess.run(["docker", "exec", container, "chown", "-R", "burrow:burrow", "/home/burrow"], check=True)


def passive_range() -> tuple[int, int]:
    # MCP tool calls and background jobs have independent FTP connections.
    # Keep room for their listeners and sockets from interrupted transfers.
    count = 64
    for _ in range(20):
        first = 40000 + secrets.randbelow(10000)
        reserved = []
        try:
            for port in range(first, first + count):
                listener = socket.socket()
                reserved.append(listener)
                listener.bind(("127.0.0.1", port))
            return first, first + count - 1
        except OSError:
            continue
        finally:
            for listener in reserved:
                listener.close()
    raise RuntimeError("no free local passive-port range for the FTP fixture")


def ftps_certificate(runtime: Path, mode: str) -> Path:
    directory = Path(tempfile.mkdtemp(prefix="ftps-" + mode + "-pki-", dir=runtime))
    os.chmod(directory, 0o700)
    extensions = directory / "server.ext"
    extensions.write_text("subjectAltName=IP:127.0.0.1,DNS:localhost\nextendedKeyUsage=serverAuth\n")
    commands = [
        ["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "2",
         "-subj", "/CN=Burrow disposable FTPS CA", "-keyout", str(directory / "ca.key"), "-out", str(directory / "ca.pem")],
        ["openssl", "req", "-newkey", "rsa:2048", "-nodes", "-subj", "/CN=localhost",
         "-keyout", str(directory / "server.key"), "-out", str(directory / "server.csr")],
        ["openssl", "x509", "-req", "-days", "2", "-in", str(directory / "server.csr"),
         "-CA", str(directory / "ca.pem"), "-CAkey", str(directory / "ca.key"), "-CAcreateserial",
         "-extfile", str(extensions), "-out", str(directory / "server.pem")],
    ]
    for command in commands:
        subprocess.run(command, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    for source in directory.iterdir():
        os.chmod(source, 0o600)
    return directory


def container_address(container: str) -> str:
    return subprocess.check_output(
        ["docker", "inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", container],
        text=True).strip()


def start_ssh(*, scratch: str | Path | None = None, run_id: str | None = None) -> dict:
    scratch_root = str(scratch) if scratch is not None else default_scratch_dir()
    runtime = Path(tempfile.mkdtemp(prefix="burrow-integration-", dir=scratch_root))
    try:
        return _prepare_ssh(runtime, run_id)
    except BaseException:
        # start_set cannot clean this path until start_ssh has returned it.
        shutil.rmtree(runtime)
        raise


def _prepare_ssh(runtime: Path, run_id: str | None) -> dict:
    os.chmod(runtime, 0o700)
    for name in ("password", "key_passphrase"):
        path = runtime / name
        path.write_text(secrets.token_urlsafe(24))
        os.chmod(path, 0o600)
    for name, passphrase in (
        ("key_plain", ""),
        ("key_encrypted", (runtime / "key_passphrase").read_text()),
    ):
        generated = subprocess.run(
            ["ssh-keygen", "-q", "-t", "ed25519", "-f", str(runtime / name), "-N", passphrase],
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
        )
        if generated.returncode:
            raise RuntimeError("fixture key generation failed")
    authorized = runtime / "authorized_keys"
    authorized.write_bytes((runtime / "key_plain.pub").read_bytes() + (runtime / "key_encrypted.pub").read_bytes())
    image = "burrow/integration-sshd:local"
    _docker_build(image, SSH_DOCKER_DIR)
    name = "burrow-integration-" + secrets.token_hex(4)
    subprocess.run(
        ["docker", "run", "-d", "--name", name, *integration_labels(run_id),
         "--publish", "127.0.0.1::22", image],
        check=True, stdout=subprocess.DEVNULL,
    )
    # Only disposable public keys cross into the local Docker fixture.
    subprocess.run(["docker", "cp", str(authorized), name + ":/tmp/authorized_keys"], check=True)
    subprocess.run(
        ["docker", "exec", name, "install", "-o", "burrow", "-g", "burrow", "-m", "0600",
         "/tmp/authorized_keys", "/home/burrow/.ssh/authorized_keys"], check=True,
    )
    subprocess.run(
        ["docker", "exec", "-i", name, "chpasswd"],
        input=("burrow:" + (runtime / "password").read_text() + "\n").encode(), check=True,
    )
    subprocess.run(["docker", "cp", name + ":/etc/ssh/ssh_host_ed25519_key.pub", str(runtime / "host.pub")], check=True)
    subprocess.run(["docker", "exec", "-i", name, "tee", "-a", "/home/burrow/.bashrc"],
                   input=b'\nBURROW_INITIAL_GRID="$(stty size)"\n', stdout=subprocess.DEVNULL, check=True)
    fixture_files(name)
    address = subprocess.check_output(["docker", "port", name, "22/tcp"], text=True).strip()
    state = {"container": name, "address": address, "directory": str(runtime), "user": "burrow"}
    (runtime / "server.json").write_text(json.dumps(state, indent=2) + "\n")
    host, port = address.rsplit(":", 1)
    deadline = time.monotonic() + 15
    while time.monotonic() < deadline:
        try:
            with socket.create_connection((host, int(port)), timeout=1) as connection:
                if connection.recv(128).startswith(b"SSH-"):
                    return state
        except OSError:
            time.sleep(0.1)
    raise RuntimeError("OpenSSH fixture did not become ready; inspect the task container logs")


def start_ftp(runtime: Path, *, tls_mode: str = "none", run_id: str | None = None) -> dict:
    runtime = Path(runtime).resolve()
    password = (runtime / "password").read_text()
    image = "burrow/integration-ftpd:local"
    _docker_build(image, FTP_DOCKER_DIR)
    first, last = passive_range()
    name = "burrow-" + ("ftp" if tls_mode == "none" else "ftps-" + tls_mode) + "-integration-" + secrets.token_hex(4)
    port = 990 if tls_mode == "implicit" else 21
    certificate = ftps_certificate(runtime, tls_mode) if tls_mode != "none" else None
    subprocess.run(["docker", "create", "--init", "--name", name, *integration_labels(run_id),
                    "--publish", f"127.0.0.1::{port}", "--publish", f"127.0.0.1:{first}-{last}:{first}-{last}",
                    "--env", f"BURROW_PASV_START={first}", "--env", f"BURROW_PASV_END={last}",
                    "--env", f"BURROW_FTP_TLS={tls_mode}", image],
                   check=True, stdout=subprocess.DEVNULL)
    if certificate is not None:
        for source, destination in (("server.pem", "/run/ftps-server.pem"), ("server.key", "/run/ftps-server.key")):
            subprocess.run(["docker", "cp", str(certificate / source), name + ":" + destination], check=True)
    subprocess.run(["docker", "start", name], check=True, stdout=subprocess.DEVNULL)
    subprocess.run(["docker", "exec", "-i", name, "chpasswd"],
                   input=("burrow:" + password + "\n").encode(), check=True)
    fixture_files(name)
    address = subprocess.check_output(["docker", "port", name, str(port) + "/tcp"], text=True).strip()
    state = dict(container=name, address=address, directory=str(runtime), user="burrow", passive=[first, last])
    metadata = "ftp-server.json"
    if certificate is not None:
        state.update(tls_mode=tls_mode, ca=str(certificate / "ca.pem"), certificate=str(certificate / "server.pem"))
        metadata = "ftps-implicit-server.json" if tls_mode == "implicit" else "ftps-server.json"
    (runtime / metadata).write_text(json.dumps(state, indent=2) + "\n")
    host, port_str = address.rsplit(":", 1)
    with socket.create_connection((host, int(port_str)), timeout=5) as connection:
        if tls_mode == "implicit":
            with ssl.create_default_context(cafile=state["ca"]).wrap_socket(connection, server_hostname=host) as secure:
                greeting = secure.recv(128)
        else:
            greeting = connection.recv(128)
        if not greeting.startswith(b"220"):
            raise RuntimeError("FTP fixture did not send a greeting")
    return state


def start_gateways(runtime: Path, *, run_id: str | None = None) -> dict:
    """Start an SSH jump host, a SOCKS5 proxy and a WireGuard peer beside the SSH fixture.

    The route target is the SSH fixture's bridge address, which the host cannot
    reach directly; a successful connection therefore proves the gateway path.
    """
    runtime = Path(runtime).resolve()
    target = json.loads((runtime / "server.json").read_text())
    password = (runtime / "password").read_text()
    suffix = secrets.token_hex(4)
    containers = []
    labels = [*integration_labels(run_id), "--label", "dev.burrow.gateway=" + target["container"]]

    jump = "burrow-jump-integration-" + suffix
    subprocess.run(["docker", "run", "-d", "--name", jump, *labels,
                    "--publish", "127.0.0.1::22", "burrow/integration-sshd:local"],
                   check=True, stdout=subprocess.DEVNULL)
    containers.append(jump)
    subprocess.run(["docker", "cp", str(runtime / "authorized_keys"), jump + ":/tmp/authorized_keys"], check=True)
    subprocess.run(["docker", "exec", jump, "install", "-o", "burrow", "-g", "burrow", "-m", "0600",
                    "/tmp/authorized_keys", "/home/burrow/.ssh/authorized_keys"], check=True)
    subprocess.run(["docker", "exec", "-i", jump, "chpasswd"],
                   input=("burrow:" + password + "\n").encode(), check=True)

    image = "burrow/integration-gateway:local"
    _docker_build(image, GATEWAY_DOCKER_DIR)

    socks = "burrow-socks-integration-" + suffix
    subprocess.run(["docker", "create", "--name", socks, *labels,
                    "--publish", "127.0.0.1::1080", "--env", "BURROW_GATEWAY=socks", image],
                   check=True, stdout=subprocess.DEVNULL)
    containers.append(socks)
    subprocess.run(["docker", "cp", str(runtime / "password"), socks + ":/run/socks-password"], check=True)
    subprocess.run(["docker", "start", socks], check=True, stdout=subprocess.DEVNULL)

    def wg(*args: str, data: str | None = None) -> str:
        return subprocess.run(["docker", "run", "--rm", "-i", "--entrypoint", "wg", image, *args],
                              input=data, check=True, stdout=subprocess.PIPE, text=True).stdout.strip()
    server_key, client_key = wg("genkey"), wg("genkey")
    server_public, client_public = wg("pubkey", data=server_key), wg("pubkey", data=client_key)
    subnet = subprocess.check_output(
        ["docker", "network", "inspect", "bridge", "--format", "{{(index .IPAM.Config 0).Subnet}}"], text=True).strip()
    server_conf = runtime / "wg-server.conf"
    server_conf.write_text("[Interface]\nPrivateKey = " + server_key + "\nListenPort = 51820\n"
                           "[Peer]\nPublicKey = " + client_public + "\nAllowedIPs = 10.99.0.2/32\n")
    os.chmod(server_conf, 0o600)
    wireguard = "burrow-wireguard-integration-" + suffix
    subprocess.run(["docker", "create", "--name", wireguard, *labels,
                    "--cap-add", "NET_ADMIN", "--sysctl", "net.ipv4.ip_forward=1",
                    "--publish", "127.0.0.1::51820/udp", "--env", "BURROW_GATEWAY=wireguard",
                    "--env", "BURROW_WG_ADDRESS=10.99.0.1/24", image],
                   check=True, stdout=subprocess.DEVNULL)
    containers.append(wireguard)
    subprocess.run(["docker", "cp", str(server_conf), wireguard + ":/run/wg0.conf"], check=True)
    subprocess.run(["docker", "start", wireguard], check=True, stdout=subprocess.DEVNULL)
    endpoint = subprocess.check_output(["docker", "port", wireguard, "51820/udp"], text=True).strip()
    client_conf = runtime / "wg-client.conf"
    client_conf.write_text("[Interface]\nPrivateKey = " + client_key + "\nAddress = 10.99.0.2/32\n"
                           "[Peer]\nPublicKey = " + server_public + "\nEndpoint = " + endpoint + "\n"
                           "AllowedIPs = 10.99.0.0/24, " + subnet + "\n")
    os.chmod(client_conf, 0o600)

    state = dict(
        containers=containers, directory=str(runtime), user="burrow",
        target=dict(container=target["container"], address=container_address(target["container"]), port=22),
        jump=dict(container=jump, internal=container_address(jump),
                  address=subprocess.check_output(["docker", "port", jump, "22/tcp"], text=True).strip()),
        socks=dict(container=socks, internal=container_address(socks), user="burrow",
                   address=subprocess.check_output(["docker", "port", socks, "1080/tcp"], text=True).strip()),
        wireguard=dict(container=wireguard, internal=container_address(wireguard), endpoint=endpoint,
                       config=str(client_conf), tunnel="10.99.0.1"),
    )
    (runtime / "gateway-server.json").write_text(json.dumps(state, indent=2) + "\n")
    for name in ("jump", "socks"):
        host, port_str = state[name]["address"].rsplit(":", 1)
        deadline = time.monotonic() + 15
        while True:
            try:
                socket.create_connection((host, int(port_str)), timeout=1).close()
                break
            except OSError:
                if time.monotonic() > deadline:
                    raise RuntimeError(name + " gateway fixture did not become ready")
                time.sleep(0.1)
    deadline = time.monotonic() + 15
    while subprocess.run(["docker", "exec", wireguard, "wg", "show", "wg0", "listen-port"],
                         stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode:
        if time.monotonic() > deadline:
            raise RuntimeError("WireGuard gateway fixture did not become ready; inspect the container logs")
        time.sleep(0.1)
    return state


def start_fixture(kind: str, env: dict[str, str], *, scratch: str | Path | None = None) -> dict:
    run_id = env.get("BURROW_INTEGRATION_RUN_ID")
    if kind == "ssh":
        return start_ssh(scratch=scratch, run_id=run_id)
    runtime_raw = env.get("BURROW_TEST_DIR")
    if not runtime_raw:
        raise RuntimeError(f"BURROW_TEST_DIR is required before starting fixture '{kind}'")
    runtime = Path(runtime_raw)
    if kind == "ftp":
        return start_ftp(runtime, tls_mode="none", run_id=run_id)
    if kind == "ftps":
        return start_ftp(runtime, tls_mode="explicit", run_id=run_id)
    if kind == "ftps_implicit":
        return start_ftp(runtime, tls_mode="implicit", run_id=run_id)
    if kind == "gateways":
        return start_gateways(runtime, run_id=run_id)
    raise ValueError(f"unknown fixture kind: {kind}")


def normalize_kinds(kinds) -> list[str]:
    result: list[str] = []
    for raw in kinds:
        for item in str(raw).split(","):
            name = item.strip()
            if not name or name == "ssh":
                continue
            if name not in OPTIONAL_KINDS:
                raise ValueError(f"unknown fixture kind '{name}' (expected one of: {', '.join(OPTIONAL_KINDS)})")
            if name not in result:
                result.append(name)
    return result


def cleanup_containers(*, run_id: str | None = None) -> list[str]:
    label_filter = LABEL_RUN_PREFIX + run_id if run_id else LABEL_INTEGRATION
    containers = subprocess.run(
        ["docker", "ps", "--all", "--quiet", "--filter", "label=" + label_filter],
        stdout=subprocess.PIPE, text=True, check=True,
    ).stdout.split()
    if containers:
        subprocess.run(["docker", "rm", "--force", *containers], stdout=subprocess.DEVNULL, check=True)
    return containers


def cleanup_run(run_id: str, *, fixture_dir: str | Path | None = None, keep_dir: bool = False) -> list[str]:
    try:
        return cleanup_containers(run_id=run_id)
    finally:
        if fixture_dir and not keep_dir and not os.environ.get("BURROW_KEEP_FIXTURES"):
            shutil.rmtree(fixture_dir)


def cleanup_dir(directory: str | Path, *, keep_dir: bool = False) -> tuple[str, list[str]]:
    runtime = Path(directory).resolve()
    manifest_path = runtime / MANIFEST_NAME
    if not manifest_path.is_file():
        raise RuntimeError(f"{manifest_path} not found; refusing to remove an unmanaged directory")
    manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
    run_id = manifest.get("run_id")
    if not isinstance(run_id, str) or not run_id:
        raise RuntimeError(f"{manifest_path} is missing run_id")
    removed = cleanup_run(run_id, fixture_dir=runtime, keep_dir=keep_dir)
    return run_id, removed


def list_containers(*, run_id: str | None = None) -> list[dict]:
    label_filter = LABEL_RUN_PREFIX + run_id if run_id else LABEL_INTEGRATION
    raw = subprocess.run(
        ["docker", "ps", "--all", "--filter", "label=" + label_filter,
         "--format", "{{.ID}}\t{{.Names}}\t{{.Status}}\t{{.Ports}}\t{{.Label \"dev.burrow.integration.run\"}}"],
        stdout=subprocess.PIPE, text=True, check=True,
    ).stdout
    items = []
    for line in raw.splitlines():
        if not line.strip():
            continue
        cid, name, status, ports, item_run = (line.split("\t") + ["", "", "", "", ""])[:5]
        items.append({"id": cid, "name": name, "status": status, "ports": ports, "run_id": item_run})
    return items


def start_set(kinds=(), *, scratch: str | Path | None = None, env: dict[str, str] | None = None,
              run_id: str | None = None) -> tuple[dict, dict[str, str]]:
    selected = normalize_kinds(kinds)
    resolved_run_id = run_id or secrets.token_hex(16)
    fixture_env = dict(os.environ if env is None else env)
    fixture_env["BURROW_INTEGRATION_RUN_ID"] = resolved_run_id
    fixture_dir: str | None = None
    started: dict[str, dict] = {}
    try:
        ssh = start_fixture("ssh", fixture_env, scratch=scratch)
        fixture_dir = ssh["directory"]
        started["ssh"] = ssh
        fixture_env.update(BURROW_TEST_ADDRESS=ssh["address"], BURROW_TEST_DIR=fixture_dir)
        for kind in selected:
            state = start_fixture(kind, fixture_env)
            started[kind] = state
            if kind == "ftp":
                fixture_env["BURROW_FTP_ADDRESS"] = state["address"]
        exported_env = {
            "BURROW_INTEGRATION_RUN_ID": resolved_run_id,
            "BURROW_TEST_DIR": fixture_dir,
            "BURROW_TEST_ADDRESS": ssh["address"],
        }
        if "BURROW_FTP_ADDRESS" in fixture_env and "ftp" in started:
            exported_env["BURROW_FTP_ADDRESS"] = fixture_env["BURROW_FTP_ADDRESS"]
        manifest = {
            "run_id": resolved_run_id,
            "directory": fixture_dir,
            "kinds": ["ssh", *selected],
            "env": exported_env,
            "fixtures": started,
        }
        manifest_path = Path(fixture_dir) / MANIFEST_NAME
        if manifest_path.parent.is_dir():
            manifest_path.write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
        return manifest, fixture_env
    except BaseException:
        try:
            cleanup_run(resolved_run_id, fixture_dir=fixture_dir)
        except (OSError, subprocess.CalledProcessError) as cleanup_error:
            print("Could not clean up Docker fixtures: " + str(cleanup_error), file=sys.stderr)
        raise


@contextmanager
def fixtures(kinds=(), *, scratch: str | Path | None = None, env: dict[str, str] | None = None,
             keep_fixtures: bool = False, announce: bool = True):
    manifest, fixture_env = start_set(kinds, scratch=scratch, env=env)
    run_id = manifest["run_id"]
    fixture_dir = manifest["directory"]
    if announce:
        print("Fixture directory: " + fixture_dir, flush=True)
    try:
        yield fixture_env
    finally:
        failed = sys.exc_info()[0] is not None
        try:
            cleanup_run(
                run_id,
                fixture_dir=fixture_dir if scratch is None else None,
                keep_dir=keep_fixtures,
            )
        except (OSError, subprocess.CalledProcessError) as error:
            if not failed:
                raise
            print("Could not clean up Docker fixtures: " + str(error), file=sys.stderr)


def legacy_server_main(argv: list[str] | None = None) -> int:
    """Backward-compatible single-fixture entry point used by test/e2e/ssh-integration-server.py."""
    parser = argparse.ArgumentParser(
        description="Start an isolated local OpenSSH/FTP/gateway fixture without storing credentials in the repo."
    )
    parser.add_argument("--gateways", action="store_true",
                        help="start SSH jump, SOCKS5 and WireGuard gateways beside the BURROW_TEST_DIR SSH fixture")
    parser.add_argument("--ftp", action="store_true", help="start FTP using BURROW_TEST_DIR credentials")
    parser.add_argument("--ftps", action="store_true", help="start FTPS with a disposable trusted CA")
    parser.add_argument("--implicit", action="store_true", help="use implicit FTPS instead of explicit AUTH TLS")
    parser.add_argument("--scratch", default=default_scratch_dir(),
                        help="parent directory for isolated SSH fixture data")
    args = parser.parse_args(argv)
    if args.ftp and args.ftps or args.implicit and not args.ftps:
        parser.error("use --ftp, --ftps, or --ftps --implicit")
    if args.gateways:
        if args.ftp or args.ftps:
            parser.error("--gateways cannot be combined with --ftp or --ftps")
        state = start_fixture("gateways", dict(os.environ))
    elif args.ftp or args.ftps:
        kind = "ftps_implicit" if args.implicit else "ftps" if args.ftps else "ftp"
        state = start_fixture(kind, dict(os.environ))
    else:
        state = start_fixture("ssh", dict(os.environ), scratch=args.scratch)
    print(json.dumps(state))
    return 0


def _selected_from_args(args) -> list[str]:
    return list(OPTIONAL_KINDS) if args.all else normalize_kinds(args.kinds)


def _cmd_up(args) -> int:
    manifest, _ = start_set(_selected_from_args(args), scratch=args.scratch)
    if args.shell:
        for key, value in manifest["env"].items():
            print(f"export {key}={shlex.quote(value)}")
        return 0
    print(json.dumps(manifest, indent=2))
    return 0


def _cmd_down(args) -> int:
    if args.all:
        removed = cleanup_containers()
        print(json.dumps({"scope": "all", "removed": removed}))
        return 0
    if args.directory:
        run_id, removed = cleanup_dir(args.directory, keep_dir=args.keep_dir)
        print(json.dumps({"run_id": run_id, "directory": str(Path(args.directory).resolve()), "removed": removed}))
        return 0
    removed = cleanup_run(args.run_id, keep_dir=args.keep_dir)
    print(json.dumps({"run_id": args.run_id, "removed": removed}))
    return 0


def _cmd_run(args) -> int:
    command = list(args.command)
    if command and command[0] == "--":
        command = command[1:]
    if not command:
        raise SystemExit("run requires a command after '--'")

    previous_sigterm = signal.getsignal(signal.SIGTERM)
    child: subprocess.Popen | None = None

    def _forward_sigterm(signum, _frame):
        if child is not None and child.poll() is None:
            child.terminate()
        raise SystemExit(128 + signum)

    signal.signal(signal.SIGTERM, _forward_sigterm)
    try:
        with fixtures(
            _selected_from_args(args),
            scratch=args.scratch,
            keep_fixtures=args.keep_fixtures,
            announce=not args.quiet,
        ) as env:
            child = subprocess.Popen(command, env=env)
            return child.wait()
    except KeyboardInterrupt:
        if child is not None and child.poll() is None:
            child.terminate()
            child.wait()
        return 130
    finally:
        signal.signal(signal.SIGTERM, previous_sigterm)


def _cmd_status(args) -> int:
    items = list_containers(run_id=args.run_id)
    if args.json:
        print(json.dumps(items, indent=2))
        return 0
    if not items:
        print("No Burrow integration containers found.")
        return 0
    for item in items:
        run_label = item["run_id"] or "-"
        ports = item["ports"] or "-"
        print(f"{item['name']}\trun={run_label}\t{item['status']}\t{ports}")
    return 0


def _add_fixture_selection_args(parser: argparse.ArgumentParser) -> None:
    parser.add_argument(
        "--with", dest="kinds", action="append", default=[],
        help="additional fixtures to start (comma-separated or repeated): ftp, ftps, ftps_implicit, gateways",
    )
    parser.add_argument("--all", action="store_true",
                        help="start all fixtures (ssh, ftp, ftps, ftps_implicit, gateways)")
    parser.add_argument("--scratch", help="parent directory for isolated fixture data")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description="Start, inspect, run commands against, and clean up shared Burrow Docker test fixtures."
    )
    sub = parser.add_subparsers(dest="subcommand", required=True)

    up_parser = sub.add_parser("up", help="start Docker fixtures and print manifest JSON (or shell exports)")
    _add_fixture_selection_args(up_parser)
    up_parser.add_argument("--shell", action="store_true",
                           help="print POSIX shell export commands instead of JSON")
    up_parser.set_defaults(handler=_cmd_up)

    down_parser = sub.add_parser("down", help="remove Docker fixtures and optionally their scratch directory")
    target = down_parser.add_mutually_exclusive_group(required=True)
    target.add_argument("--run-id", help="remove containers matching dev.burrow.integration.run=<ID>")
    target.add_argument("--dir", dest="directory", help="read manifest.json from DIR, remove its containers and DIR")
    target.add_argument("--all", action="store_true", help="remove all dev.burrow.integration=true containers")
    down_parser.add_argument("--keep-dir", action="store_true", help="keep the fixture scratch directory when using --dir")
    down_parser.set_defaults(handler=_cmd_down)

    run_parser = sub.add_parser("run", help="start fixtures, execute a command with fixture env vars, then clean up")
    _add_fixture_selection_args(run_parser)
    run_parser.add_argument("--keep-fixtures", action="store_true",
                            help="keep the scratch directory after teardown for diagnosis")
    run_parser.add_argument("--quiet", action="store_true", help="do not print the fixture directory banner")
    run_parser.add_argument("command", nargs=argparse.REMAINDER, help="command to execute (prefix with --)")
    run_parser.set_defaults(handler=_cmd_run)

    status_parser = sub.add_parser("status", help="list active or stopped Burrow Docker fixture containers")
    status_parser.add_argument("--run-id", help="filter to a specific integration run ID")
    status_parser.add_argument("--json", action="store_true", help="print container list as JSON")
    status_parser.set_defaults(handler=_cmd_status)

    args = parser.parse_args(argv)
    try:
        return args.handler(args)
    except (OSError, RuntimeError, ValueError, subprocess.CalledProcessError) as error:
        print("FAIL docker_fixtures: " + str(error), file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
