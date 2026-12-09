#!/usr/bin/env python3
"""Run the pre-push E2E gate against disposable local Docker fixtures.

Layers: protocol (Go integration tests), native (macOS UI driver) and mcp
(native MCP scenarios). Each layer starts its own fixtures and removes the
containers it started. A skipped integration test fails the gate.
"""

import argparse
from contextlib import contextmanager
import json
import os
from pathlib import Path
import secrets
import shutil
import subprocess
import sys
import tempfile
import time

import repo_rules


REPO = Path(__file__).resolve().parents[2]
SERVER = REPO / "test/e2e/ssh-integration-server.py"
FIXTURES = dict(ftp=["--ftp"], ftps=["--ftps"], ftps_implicit=["--ftps", "--implicit"], gateways=["--gateways"])


def start_fixture(args, env):
    output = subprocess.run([sys.executable, "-B", str(SERVER), *args], env=env, check=True,
                            stdout=subprocess.PIPE, text=True).stdout
    return json.loads(output.strip().splitlines()[-1])


@contextmanager
def fixtures(kinds, *, scratch=None):
    run_id = secrets.token_hex(16)
    env = dict(os.environ, BURROW_INTEGRATION_RUN_ID=run_id)
    env.pop(repo_rules.PRIVATE_KEY, None)
    fixture_dir = None
    try:
        ssh = start_fixture(["--scratch", str(scratch)] if scratch else [], env)
        fixture_dir = ssh["directory"]
        env.update(BURROW_TEST_ADDRESS=ssh["address"], BURROW_TEST_DIR=fixture_dir)
        for kind in kinds:
            state = start_fixture(FIXTURES[kind], env)
            if kind == "ftp":
                env["BURROW_FTP_ADDRESS"] = state["address"]
        print("Fixture directory: " + fixture_dir, flush=True)
        yield env
    finally:
        failed = sys.exc_info()[0] is not None
        try:
            containers = subprocess.run(
                ["docker", "ps", "--all", "--quiet", "--filter", "label=dev.burrow.integration.run=" + run_id],
                stdout=subprocess.PIPE, text=True, check=True).stdout.split()
            if containers:
                subprocess.run(["docker", "rm", "--force", *containers], stdout=subprocess.DEVNULL, check=True)
        except (OSError, subprocess.CalledProcessError) as error:
            if not failed:
                raise
            print("Could not clean up Docker fixtures: " + str(error), file=sys.stderr)
        if fixture_dir and scratch is None and not os.environ.get("BURROW_KEEP_FIXTURES"):
            shutil.rmtree(fixture_dir, ignore_errors=True)


def protocol():
    with fixtures(("ftp", "ftps", "ftps_implicit", "gateways")) as env:
        # Reported paths are only valid in the fixture used for manual diagnosis.
        env.pop("BURROW_FTP_RESUME_PART", None)
        process = subprocess.Popen(
            ["go", "test", "-race", "-tags=integration", "-json", "./...", "-count=1", "-timeout=180s"],
            cwd=REPO, env=env, stdout=subprocess.PIPE, text=True)
        output, skipped, finished = {}, [], set()
        for line in process.stdout:
            if not line.startswith("{"):
                print(line, end="", flush=True)
                continue
            event = json.loads(line)
            test, action = event.get("Test"), event["Action"]
            if test is None:
                # Package results and build errors.
                if "Output" in event:
                    print(event["Output"], end="", flush=True)
                if action == "fail":
                    # A panic or race report ends the process inside a test that never reports itself.
                    for key in [key for key in output if key[0] == event.get("Package") and key not in finished]:
                        print("".join(output[key]), end="", flush=True)
                continue
            key = (event["Package"], test)
            if action == "output":
                output.setdefault(key, []).append(event["Output"])
            elif action in ("pass", "skip", "fail"):
                finished.add(key)
            if action == "fail":
                print("".join(output.get(key, [])), end="", flush=True)
            elif action == "skip":
                skipped.append(key)
        if process.wait():
            raise RuntimeError("protocol integration tests failed")
        if skipped:
            for key in skipped:
                print("".join(output[key]), end="")
            raise RuntimeError("skipped tests do not pass the gate: "
                               + ", ".join(package + "." + test for package, test in skipped))


def require_macos(layer):
    if sys.platform != "darwin":
        raise RuntimeError(layer + " layer drives a native macOS window and cannot run on " + sys.platform)


def macos_template_path(output=None, *, env=None):
    arch = subprocess.check_output(["go", "env", "GOHOSTARCH"], cwd=REPO, env=env, text=True).strip()
    config = json.loads((REPO / "mygo.json").read_text(encoding="utf-8"))
    directory = Path(output) if output is not None else REPO / config["out"]
    return directory / f"darwin-{arch}" / f"{config['name']}.app"


@contextmanager
def build_template():
    env = os.environ.copy()
    env.pop(repo_rules.PRIVATE_KEY, None)
    with tempfile.TemporaryDirectory(prefix="burrow-gate-template-") as directory:
        subprocess.run(["go", "tool", "mygo", "build", "-skip-dmg", "-sign", "-", "-o", directory],
                       cwd=REPO, env=env, check=True)
        template = macos_template_path(directory, env=env)
        if not template.is_dir():
            raise RuntimeError("native integration template was not built: " + str(template))
        yield str(template)


def native():
    require_macos("native")
    with build_template() as template, fixtures(("ftp", "gateways")) as env:
        for mode in ([], ["--concurrent-split"], ["--file-protocols"], ["--core-e2e"], ["--coverage"], ["--migration"]):
            subprocess.run([sys.executable, "-B", "-u", str(REPO / "test/e2e/ssh-integration-ui.py"),
                            "--template", template, *mode],
                           cwd=REPO, env=env, check=True)


def mcp():
    require_macos("mcp")
    with build_template() as template, fixtures(("ftp", "ftps", "ftps_implicit")) as env:
        subprocess.run([sys.executable, "-B", "-u", str(REPO / "test/e2e/mcp-integration-ui.py"),
                        "--template", template],
                       cwd=REPO, env=env, check=True)


LAYERS = dict(protocol=protocol, native=native, mcp=mcp)


def standard_checks(base, head, paths):
    env = os.environ.copy()
    env.pop(repo_rules.PRIVATE_KEY, None)

    def run(*args):
        subprocess.run(args, cwd=REPO, env=env, check=True)

    go_files = [path for path in paths if path.endswith(".go") and (REPO / path).is_file()]
    if go_files:
        formatted = subprocess.check_output(["gofmt", "-l", "--", *go_files], cwd=REPO, env=env)
        if formatted:
            raise RuntimeError("gofmt reports unformatted changed Go files")
    if subprocess.run(["git", "diff", "--check", base, head], cwd=REPO, env=env,
                      stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode:
        raise RuntimeError("git diff --check failed for the selected commits")
    run(sys.executable, "-B", "-m", "unittest", "discover", "-s", "tools/check", "-p", "test_*.py")
    run(sys.executable, "-B", "-m", "unittest", "discover", "-s", "test/perf", "-p", "test_*.py")
    run(sys.executable, "-B", "tools/check/licenses.py", "--check")
    run(sys.executable, "-B", "tools/check/i18n.py")
    run("go", "tool", "mygo", "i18n", "check")
    run("go", "tool", "mygo", "generate")
    for command in (("go", "mod", "verify"), ("go", "vet", "./..."), ("go", "test", "./..."),
                    ("go", "test", "-race", "./..."), ("go", "build", "./...")):
        run(*command)
    subprocess.run(["go", "test", "./..."], cwd=REPO, env=dict(env, MYGO_LOCALE="en"), check=True)


def require_clean_head(head):
    if repo_rules.revision("HEAD") != head or repo_rules.git("status", "--porcelain", "-z"):
        raise RuntimeError("the selected commit requires a clean checkout at the tested HEAD")


def gate_range(base_ref, tag, plan):
    head = repo_rules.revision("HEAD")
    base = repo_rules.revision(base_ref or "HEAD^")
    paths = repo_rules.changed_paths(base, head)
    layers = repo_rules.required_layers(paths, tag)
    print(f"Gate range {base[:12]}..{head[:12]} requires: " + (", ".join(layers) if layers else "none"), flush=True)
    if plan:
        return [], None
    require_clean_head(head)
    repo_rules.check_range(base, head)
    if tag:
        repo_rules.check_release(head, tag)
        try:
            tagged = repo_rules.revision("refs/tags/" + tag)
        except subprocess.CalledProcessError:
            tagged = head  # The intended tag may be created after verification.
        if tagged != head:
            raise RuntimeError("the specified tag points to a different commit")
    if layers:
        standard_checks(base, head, paths)
        require_clean_head(head)
    return layers, head


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("layers", nargs="*", metavar="layer",
                        help="protocol, native, mcp or all, run in order; default: protocol")
    parser.add_argument("--base", help="check a clean HEAD and run all layers required by changes after this Git ref")
    parser.add_argument("--tag", help="also check a release tag and require all layers")
    parser.add_argument("--plan", action="store_true", help="show the required layers without running the gate")
    args = parser.parse_args()
    unknown = set(args.layers) - {*LAYERS, "all"}
    if unknown:
        parser.error("unknown layer: " + ", ".join(sorted(unknown)))
    selected_range = args.base or args.tag
    if (args.layers and selected_range) or (args.plan and not selected_range):
        parser.error("use --base/--tag to select the range, or choose layers by name")
    if args.tag and not args.tag.startswith("v"):
        parser.error("a release tag must begin with 'v'")
    os.chdir(REPO)
    try:
        head = None
        if selected_range:
            layers, head = gate_range(args.base, args.tag or "", args.plan)
        else:
            layers = list(LAYERS) if "all" in args.layers else list(dict.fromkeys(args.layers or ["protocol"]))
    except (OSError, RuntimeError, subprocess.CalledProcessError) as error:
        print("FAIL gate: " + str(error), file=sys.stderr)
        sys.exit(1)
    if any(layer in ("native", "mcp") for layer in layers):
        print("Native UI tests will take keyboard focus. Keep the macOS desktop unlocked.", flush=True)
    for layer in layers:
        started = time.monotonic()
        print("== gate: " + layer, flush=True)
        try:
            LAYERS[layer]()
        except (RuntimeError, subprocess.CalledProcessError) as error:
            print("FAIL gate " + layer + ": " + str(error), file=sys.stderr)
            sys.exit(1)
        print("PASS gate " + layer + " in " + str(round(time.monotonic() - started)) + "s", flush=True)
    if head is not None:
        try:
            require_clean_head(head)
        except (RuntimeError, subprocess.CalledProcessError) as error:
            print("FAIL gate: " + str(error), file=sys.stderr)
            sys.exit(1)


if __name__ == "__main__":
    main()
