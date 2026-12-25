#!/usr/bin/env python3
"""Exercise desktop MCP -> native Burrow -> disposable SSH/SFTP/FTP/FTPS servers.

Production UI sources remain unchanged. The existing native integration overlay
isolates data/credentials and provides test-only controller actions.
"""

import argparse
import base64
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timezone
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import plistlib
import shutil
import socket
import sqlite3
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
import uuid

_CHECK_DIR = str(Path(__file__).resolve().parents[2] / "tools/check")
if _CHECK_DIR not in sys.path:
    sys.path.insert(0, _CHECK_DIR)

from gate import macos_template_path


def load_native(repo):
    spec = importlib.util.spec_from_file_location("burrow_native_integration", repo / "test/e2e/ssh-integration-ui.py")
    native = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(native)
    return native


def write_private(path, value):
    path.write_text(json.dumps(value, ensure_ascii=False))
    os.chmod(path, 0o600)


def seed_files(repo, task_dir, config_root):
    database = config_root / "Burrow/burrow.db"
    now = datetime.now(timezone.utc).isoformat()
    password = (task_dir / "password").read_text().strip()
    credentials = {}
    with sqlite3.connect(database) as db:
        preferences = json.loads(db.execute("SELECT value FROM settings WHERE key='preferences'").fetchone()[0])
        preferences.update(locale="zh-Hans", transferParallel=1, restoreSessions=True,
                           windowClose="background", showTray=True)
        db.execute("UPDATE settings SET value=? WHERE key='preferences'", (json.dumps(preferences),))
        group = db.execute("SELECT id FROM catalog_groups WHERE scope='files'").fetchone()[0]
        for index, (name, metadata_file, tls_mode) in enumerate([
            ("MCP FTP", "ftp-server.json", "none"),
            ("MCP FTPS Explicit", "ftps-server.json", "explicit"),
            ("MCP FTPS Implicit", "ftps-implicit-server.json", "implicit"),
            ("MCP FTPS Untrusted", "ftps-server.json", "explicit"),
        ], start=4):
            metadata = json.loads((task_dir / metadata_file).read_text())
            host, port = metadata["address"].rsplit(":", 1)
            if host != "127.0.0.1":
                raise RuntimeError("MCP integration server is not on loopback")
            profile, revision = str(uuid.uuid4()), str(uuid.uuid4())
            value = dict(id=profile, auth="password", protocol="ftp", name=name, user="burrow", host=host,
                         port=int(port), os=0, system="Linux", createdAt=now, updatedAt=now,
                         passwordSaved=True, passwordRevision=revision,
                         files=dict(encoding="UTF-8", ftpMode="passive", ftpTls=tls_mode))
            db.execute("INSERT INTO profiles VALUES(?,?,?,?,?,?)", (profile, group, index, None, None, json.dumps(value)))
            secret = json.dumps(dict(revision=revision, secret=password)).encode()
            credentials["dev.burrow.app.integration\x00session/" + profile + "/credential"] = base64.b64encode(secret).decode()
        # An init command must never run on the MCP exec connection.
        rows = db.execute("SELECT id,value FROM profiles WHERE value LIKE '%Docker Plain Key%'").fetchall()
        for profile, value in rows:
            value = json.loads(value)
            if value["protocol"] == "ssh":
                value["ssh"]["initCommand"] = "touch /home/burrow/mcp-init-command-must-not-run"
                db.execute("UPDATE profiles SET value=? WHERE id=?", (json.dumps(value), profile))
    write_private(config_root / "integration-secrets.json", credentials)


def prepare(repo, task_dir, native):
    address = json.loads((task_dir / "server.json").read_text())["address"]
    overlay, config_root = native.prepare(repo, task_dir, address)
    seed_files(repo, task_dir, config_root)
    mapping = json.loads(overlay.read_text())["Replace"]
    probe = Path(mapping[str(repo / "desktop/internal/shell/zz_docker_integration_probe.go")])
    source = probe.read_text()
    before = 'Label:"Integration", Submenu:[]*mygo.MenuItem{'
    if source.count(before) != 1:
        raise RuntimeError("native MCP menu isolation seam changed")
    probe.write_text(source.replace(before, before + '\n mcpIntegrationMenu(),', 1))
    extra = overlay.parent / "mcp-integration-probe.go"
    extra.write_text((repo / "test/e2e/mcp-integration/probe.go.tmpl").read_text())
    mapping[str(repo / "desktop/internal/shell/zz_mcp_integration_probe.go")] = str(extra)
    mcp_view_probe = overlay.parent / "mcp-view-probe.go"
    mcp_view_probe.write_text('''package mcpview

func (v *View) E2EShowAuditOperation(operationID string) {
    v.state.activeTab = int(TabAudit)
    if operationID != "" {
        v.state.selectedAuditID = operationID
        v.state.auditDrawerOpen = true
    }
    v.Refresh()
}
''')
    mapping[str(repo / "desktop/internal/views/mcp/zz_e2e_probe.go")] = str(mcp_view_probe)
    conn_tls_probe = overlay.parent / "conn-mcp-tls.go"
    conn_tls_probe.write_text('''package conn

import (
    "crypto/tls"
    "crypto/x509"
    "encoding/json"
    "os"
    "path/filepath"
)

func mcpIntegrationTLSConfig(name string) *tls.Config {
    if name == "MCP FTPS Untrusted" { return nil }
    filename := "ftps-server.json"
    if name == "MCP FTPS Implicit" { filename = "ftps-implicit-server.json" }
    data, err := os.ReadFile(filepath.Join(os.Getenv("BURROW_TEST_DIR"), filename))
    if err != nil { panic(err) }
    var metadata struct { CA string `json:"ca"` }
    if err := json.Unmarshal(data, &metadata); err != nil { panic(err) }
    ca, err := os.ReadFile(metadata.CA)
    if err != nil { panic(err) }
    pool := x509.NewCertPool()
    if !pool.AppendCertsFromPEM(ca) { panic("integration CA is invalid") }
    return &tls.Config{RootCAs: pool}
}
''')
    mapping[str(repo / "core/internal/service/conn/zz_mcp_tls.go")] = str(conn_tls_probe)
    original = repo / "core/internal/service/conn/files.go"
    source = original.read_text()
    before = "TLSMode:     options.FTPTLS,\n\t\tMode:        options.FTPMode,\n\t\tEncoding:    options.Encoding,"
    if source.count(before) != 1:
        raise RuntimeError("FTPS CA injection seam changed")
    replacement = overlay.parent / "conn_files.go"
    replacement.write_text(source.replace(before, before + "\n\t\tTLSConfig:   mcpIntegrationTLSConfig(spec.Endpoint.Name),", 1))
    mapping[str(original)] = str(replacement)
    overlay.write_text(json.dumps(dict(Replace=mapping)))
    return overlay, config_root


def build(repo, task_dir, overlay, template):
    run_dir = Path(tempfile.mkdtemp(prefix="mcp-native-run-", dir=task_dir))
    binary = run_dir / "burrow-mcp-integration"
    env = dict(os.environ, GOWORK="off")
    env.setdefault("GOCACHE", str(Path(tempfile.gettempdir()) / f"burrow-go-build-{os.getuid()}"))
    subprocess.run(["go", "build", "-race", "-modfile", str(overlay.parent / "integration.mod"),
                    "-overlay", str(overlay), "-o", str(binary), "."], cwd=repo / "desktop", env=env, check=True)
    bundle = run_dir / "Burrow MCP Integration.app"
    shutil.copytree(template, bundle)
    info_path = bundle / "Contents/Info.plist"
    info = plistlib.loads(info_path.read_bytes())
    info["CFBundleIdentifier"] += ".mcp.integration." + str(os.getpid())
    info["CFBundleName"] = "Burrow MCP Integration"
    info_path.write_bytes(plistlib.dumps(info))
    shutil.copy2(binary, bundle / "Contents/MacOS" / info["CFBundleExecutable"])
    subprocess.run(["codesign", "--force", "--deep", "--sign", "-", str(bundle)],
                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=True)
    return bundle, run_dir


class MCP:
    def __init__(self, state, role="full", protocol="2026-07-28"):
        self.endpoint = state["Endpoint"]
        self.key = state["Keys"][role]["Secret"]
        self.counter = 0
        self.protocol = protocol

    def request(self, method, params=None, timeout=150):
        self.counter += 1
        params = dict(params or {}, _meta={
            "io.modelcontextprotocol/protocolVersion": self.protocol,
            "io.modelcontextprotocol/clientInfo": dict(name="burrow-native-e2e", version="1"),
            "io.modelcontextprotocol/clientCapabilities": {},
        })
        body = json.dumps(dict(jsonrpc="2.0", id=self.counter, method=method, params=params)).encode()
        request = urllib.request.Request(self.endpoint, body, {
            "Authorization": "Bearer " + self.key,
            "Content-Type": "application/json", "Accept": "application/json, text/event-stream",
            "MCP-Protocol-Version": self.protocol,
        })
        try:
            with urllib.request.urlopen(request, timeout=timeout) as response:
                result = json.load(response)
        except urllib.error.HTTPError as error:
            return dict(http_error=error.code, message=error.read().decode("utf-8", "replace"))
        if "error" in result:
            raise RuntimeError("MCP protocol error: " + result["error"].get("message", "unknown"))
        return result.get("result", {})

    def call(self, name, arguments=None, expect_error=False):
        result = self.request("tools/call", dict(name=name, arguments=arguments or {}))
        if "http_error" in result:
            if result["http_error"] != 401:
                raise RuntimeError("MCP HTTP " + str(result["http_error"]) + ": " + result.get("message", ""))
            return result
        value = result.get("structuredContent")
        if value is None:
            value = json.loads(result["content"][0]["text"])
        if bool(result.get("isError")) != expect_error:
            code = value.get("error", {}).get("code", "no_error")
            message = value.get("error", {}).get("message", "")
            raise RuntimeError("MCP " + name + " unexpected result: " + code + " " + message)
        return value


class Suite:
    def __init__(self, driver, task_dir, config_root, report):
        self.driver, self.task_dir, self.config_root, self.report = driver, task_dir, config_root, report
        self.executor = ThreadPoolExecutor(max_workers=4)
        self.state = None
        self.full = None

    def action(self, action, **values):
        identity = str(uuid.uuid4())
        write_private(self.task_dir / "mcp-action.json", dict(id=identity, action=action, **values))
        self.driver.menu("MCP integration action")

        def result():
            path = self.task_dir / "mcp-action-result.json"
            if not path.exists():
                return None
            value = json.loads(path.read_text())
            return value if value.get("id") == identity else None

        value = self.driver.wait("MCP action " + action, result, timeout=45)
        if not value["ok"]:
            raise RuntimeError("MCP action " + action + ": " + value["error"])

    def start(self):
        self.action("setup")
        self.state = json.loads((self.config_root / "mcp-state.json").read_text())
        self.full = MCP(self.state)

    def connection(self, name, protocol=None):
        return next(c for c in self.state["Connections"] if c["name"] == name and (protocol is None or c["protocol"] == protocol))

    def case(self, name):
        self.report["cases"].append(dict(name=name, status="passed"))
        print("PASS MCP E2E: " + name, flush=True)

    def remote(self, container, command):
        if not container.startswith(("burrow-integration-", "burrow-ftp-integration-", "burrow-ftps-")):
            raise RuntimeError("refusing non-fixture container")
        return subprocess.check_output(["docker", "exec", container, "sh", "-c", command], text=True).strip()

    def with_prompt(self, future, secret=None):
        deadline = time.monotonic() + 120
        while not future.done():
            if time.monotonic() > deadline:
                raise RuntimeError("MCP call did not finish while processing authentication")
            trust = self.driver.node("信任并连接", "button")
            if trust:
                try:
                    self.driver.call("act", dict(id=trust["id"], action="press"))
                except RuntimeError as error:
                    if str(error) != "act: no_element":
                        raise
            elif secret is not None and self.driver.node("连接", "button"):
                self.driver.text(secret)
                self.driver.click("连接")
            else:
                time.sleep(0.05)
        return future.result()

    def basics(self):
        tools = {tool["name"] for tool in self.full.request("tools/list")["tools"]}
        expected = {
            "connections_list", "ssh_exec", "files_list", "files_stat",
            "files_read", "files_write", "files_upload", "files_download",
        }
        if tools != expected:
            raise RuntimeError("unexpected tool surface: " + repr(sorted(tools)))
        readonly_tools = {tool["name"] for tool in MCP(self.state, "readonly").request("tools/list")["tools"]}
        if "ssh_exec" in readonly_tools or "files_write" in readonly_tools or "files_upload" in readonly_tools:
            raise RuntimeError("read-only key exposed write/exec tools: " + repr(sorted(readonly_tools)))
        listed = self.full.call("connections_list", dict(query="Docker Plain Key"))["connections"]
        if not listed or any("Docker Plain Key" not in c["name"] for c in listed):
            raise RuntimeError("connections_list query filter failed")
        self.case("8-tool surface, dynamic visibility, and connections_list query filter")

        ssh = self.connection("Docker Plain Key", "ssh")
        future = self.executor.submit(self.full.call, "ssh_exec", dict(connection_id=ssh["id"], command="printf 'MCP-SSH-OK'; printf 'diagnostic' >&2; exit 0"))
        value = self.with_prompt(future)
        if value["stdout"] != "MCP-SSH-OK" or value["stderr"] != "diagnostic" or value["exit_code"] != 0:
            raise RuntimeError("SSH stdout/stderr/exit status mismatch")
        self.case("SSH real channel, first host trust, separate stderr with exit zero")

        value = self.full.call("ssh_exec", dict(connection_id=ssh["id"], command="printf 'seven'; exit 7"), expect_error=True)
        if value["exit_code"] != 7 or value["stdout"] != "seven":
            raise RuntimeError("SSH nonzero exit lost output/status")
        self.case("SSH nonzero exit preserves stdout and exact exit code")

        value = self.full.call("ssh_exec", dict(connection_id=ssh["id"], command="test ! -t 0 && test ! -e /home/burrow/mcp-init-command-must-not-run && printf isolated"))
        if value["stdout"] != "isolated":
            raise RuntimeError("MCP inherited PTY or terminal init command")
        self.case("SSH no PTY and no terminal initialization command")

        value = self.full.call("ssh_exec", dict(connection_id=ssh["id"], command="sleep 10", timeout_seconds=1), expect_error=True)
        if value["error"]["code"] != "timed_out" or value["exit_code"] is not None:
            raise RuntimeError("SSH timeout fabricated an exit code")
        if self.full.call("ssh_exec", dict(connection_id=ssh["id"], command="printf alive"))["stdout"] != "alive":
            raise RuntimeError("SSH timeout damaged the shared MCP transport")
        self.case("SSH timeout cancels only its channel and transport remains usable")

    def confirmation_modal(self):
        ssh = self.connection("Docker Plain Key", "ssh")
        confirm_client = MCP(self.state, "confirm")
        future = self.executor.submit(confirm_client.call, "ssh_exec", dict(connection_id=ssh["id"], command="printf confirmed-ok"))
        self.driver.wait("confirmation modal visible", lambda: self.driver.node("仅允许本次", "button"))
        time.sleep(0.35)
        self.driver.click("仅允许本次")
        value = future.result(timeout=30)
        if value["stdout"] != "confirmed-ok":
            raise RuntimeError("confirmed SSH command returned unexpected output")

        future = self.executor.submit(confirm_client.call, "ssh_exec", dict(connection_id=ssh["id"], command="printf denied-ok"), True)
        self.driver.wait("confirmation modal visible for deny", lambda: self.driver.node("拒绝", "button"))
        self.driver.click("拒绝")
        denied = future.result(timeout=30)
        if denied["error"]["code"] != "approval_denied":
            raise RuntimeError("denied SSH command did not return approval_denied")
        self.case("writes_and_exec confirmation modal approves and denies interactive requests")

    def cancellation(self):
        ssh = self.connection("Docker Plain Key", "ssh")
        command = "sleep 8; printf client-disconnect-" + uuid.uuid4().hex
        try:
            self.full.request("tools/call", dict(name="ssh_exec", arguments=dict(connection_id=ssh["id"], command=command)), timeout=0.5)
        except (TimeoutError, socket.timeout, urllib.error.URLError):
            pass
        else:
            raise RuntimeError("synchronous command unexpectedly completed before disconnect")
        database = self.config_root / "Burrow/burrow.db"

        def cancelled():
            with sqlite3.connect("file:" + str(database) + "?mode=ro", uri=True) as db:
                row = db.execute("SELECT status FROM mcp_operations WHERE action='ssh_exec' AND summary=?", (command,)).fetchone()
                return row is not None and row[0] == "cancelled"

        self.driver.wait("HTTP disconnect cancels synchronous SSH", cancelled, timeout=5)
        self.case("HTTP disconnect cancels synchronous SSH and records cancellation")

    def files_and_transfers(self):
        ssh_server = json.loads((self.task_dir / "server.json").read_text())
        protocols = [(self.connection("Docker Plain Key", "ssh"), ssh_server, "/home/burrow")]
        for name, filename in [("MCP FTP", "ftp-server.json"), ("MCP FTPS Explicit", "ftps-server.json"), ("MCP FTPS Implicit", "ftps-implicit-server.json")]:
            protocols.append((self.connection(name), json.loads((self.task_dir / filename).read_text()), "/"))
        for connection, server, remote_root in protocols:
            label = connection["name"]
            entries = self.full.call("files_list", dict(connection_id=connection["id"], path=remote_root))["entries"]
            if not any(entry["name"] == "你好.txt" for entry in entries):
                raise RuntimeError(label + " Unicode listing missing")
            filename = remote_root.rstrip("/") + "/mcp-text-" + uuid.uuid4().hex + ".txt"
            content = "MCP 真实文本\nsecond line\n"
            self.full.call("files_write", dict(connection_id=connection["id"], path=filename, text=content, mode="create"))
            actual = self.full.call("files_read", dict(connection_id=connection["id"], path=filename))["text"]
            if actual != content:
                raise RuntimeError(label + " text round trip mismatch")
            self.full.call("files_write", dict(connection_id=connection["id"], path=filename, text="must not replace", mode="create"), expect_error=True)
            self.full.call("files_write", dict(connection_id=connection["id"], path=filename, text="replaced", mode="replace"))
            physical = filename if remote_root != "/" else "/home/burrow" + filename
            digest = self.remote(server["container"], "sha256sum " + physical).split()[0]
            if digest != hashlib.sha256(b"replaced").hexdigest():
                raise RuntimeError(label + " independent server hash mismatch")

            # Synchronous upload & download within allowlisted local directory.
            src = self.task_dir / "mcp-local" / ("sync-" + uuid.uuid4().hex + ".bin")
            payload = ("sync-transfer-" + label + "\n").encode() * 64
            src.write_bytes(payload)
            remote_copy = remote_root.rstrip("/") + "/" + src.name
            up = self.full.call("files_upload", dict(connection_id=connection["id"], path=remote_copy, local_path=str(src), conflict="error"))
            if up["bytes"] != len(payload):
                raise RuntimeError(label + " upload byte count mismatch")
            dst = self.task_dir / "mcp-local" / ("down-" + uuid.uuid4().hex + ".bin")
            down = self.full.call("files_download", dict(connection_id=connection["id"], path=remote_copy, local_path=str(dst), conflict="error"))
            if down["bytes"] != len(payload) or hashlib.sha256(dst.read_bytes()).digest() != hashlib.sha256(payload).digest():
                raise RuntimeError(label + " download digest mismatch")
            self.case(label + " list/stat/read/write + synchronous upload/download SHA-256")

        outside = self.task_dir / "outside-authorized-root.txt"
        outside.write_text("outside")
        ssh = self.connection("Docker Plain Key", "ssh")
        self.full.call("files_upload", dict(connection_id=ssh["id"], path="/home/burrow/outside.txt", local_path=str(outside), conflict="error"), expect_error=True)
        untrusted = self.connection("MCP FTPS Untrusted")
        self.full.call("files_list", dict(connection_id=untrusted["id"], path="/"), expect_error=True)
        self.case("local allowlist boundary and FTPS untrusted certificate rejection")

    def lifecycle(self):
        self.action("disable", role="lifecycle")
        if MCP(self.state, "lifecycle").call("connections_list").get("http_error") != 401:
            raise RuntimeError("disabled key still authenticated")
        self.action("enable", role="lifecycle")
        MCP(self.state, "lifecycle").call("connections_list")
        self.action("revoke", role="lifecycle")
        if MCP(self.state, "lifecycle").call("connections_list").get("http_error") != 401:
            raise RuntimeError("revoked key still authenticated")

        ftp = self.connection("MCP FTP")
        self.action("shrink", role="scope", connection_id=ftp["id"])
        MCP(self.state, "scope").call("files_write", dict(connection_id=ftp["id"], path="/denied.txt", text="no", mode="create"), expect_error=True)
        self.case("key disable/enable/revoke and narrowed connection grant enforcement")

    def close(self):
        self.executor.shutdown(wait=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--prepare-only", action="store_true")
    parser.add_argument("--reuse-run", type=Path)
    parser.add_argument("--scenario", choices=("all", "lifecycle"), default="all")
    parser.add_argument("--fixture", default=os.environ.get("BURROW_TEST_DIR"))
    parser.add_argument("--template", type=Path)
    args = parser.parse_args()
    if not args.fixture:
        parser.error("--fixture or BURROW_TEST_DIR is required")
    repo = Path(__file__).resolve().parents[2]
    task_dir = Path(args.fixture).resolve()
    native = load_native(repo)
    native.ensure_unlocked()
    address = json.loads((task_dir / "server.json").read_text())["address"]
    os.environ.update(BURROW_TEST_DIR=str(task_dir), BURROW_TEST_ADDRESS=address)
    if args.reuse_run:
        previous = json.loads((args.reuse_run / "report.json").read_text())
        config_root, bundle = Path(previous["configuration"]), Path(previous["bundle"])
        run_dir = Path(tempfile.mkdtemp(prefix="mcp-native-retry-", dir=task_dir))
    else:
        overlay, config_root = prepare(repo, task_dir, native)
        if args.prepare_only:
            print(overlay)
            return
        bundle, run_dir = build(repo, task_dir, overlay, args.template or macos_template_path())
    report = dict(status="failed", scenario=args.scenario, cases=[], configuration=str(config_root), bundle=str(bundle))
    write_private(run_dir / "report.json", report)
    print("MCP native integration artifacts: " + str(run_dir), flush=True)
    try:
        with native.isolated_agent(task_dir) as agent:
            env = dict(os.environ, BURROW_INTEGRATION_CONFIG=str(config_root), SSH_AUTH_SOCK=agent,
                       MYGO_AUTOMATION=str(run_dir / "native.sock"))
            with native.native_window(repo, bundle, env, config_root, run_dir, 1, "主导航", "tabList") as driver:
                suite = Suite(driver, task_dir, config_root, report)
                try:
                    suite.start()
                    suite.basics()
                    suite.confirmation_modal()
                    suite.cancellation()
                    suite.files_and_transfers()
                    suite.lifecycle()
                    driver.menu("Quit")
                finally:
                    suite.close()
        report["status"] = "passed"
    except Exception as error:
        report["error"] = type(error).__name__ + ": " + str(error)
        raise
    finally:
        write_private(run_dir / "report.json", report)


if __name__ == "__main__":
    main()
