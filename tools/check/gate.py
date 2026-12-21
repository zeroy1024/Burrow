#!/usr/bin/env python3
"""Run background gates by default. Use foreground or all for desktop interaction tests."""

import argparse
from contextlib import contextmanager
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time

import check
import gate_metrics
import repo_rules


REPO = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(REPO / "test/fixtures"))
import docker_fixtures


CORE_DIR = REPO / "core"
DESKTOP_DIR = REPO / "desktop"
CORE = ("./...",)
DESKTOP = ("./...",)
BACKGROUND = ("core", "mygo", "protocol", "mygo-integration")
FOREGROUND = ("native", "mcp", "perf")
ALL_LAYERS = BACKGROUND + FOREGROUND


def fixtures(kinds=(), *, scratch=None):
    return docker_fixtures.fixtures(kinds, scratch=scratch, env=check.clean_env())


def go_tests(packages, *, env=None, integration=False, profile=None, cwd=None):
    command = ["go", "test", "-json", "-count=1", "-timeout=10m"]
    if sys.platform != "win32" and os.environ.get("CGO_ENABLED") != "0":
        command.append("-race")
    if profile is not None:
        command.append("-coverprofile=" + str(profile))
    if integration:
        command.append("-tags=integration")
    passed, skipped, failed = set(), [], []
    with subprocess.Popen([*command, *packages], cwd=cwd or REPO, env=env or check.clean_env(),
                          stdout=subprocess.PIPE, text=True) as process:
        for line in process.stdout:
            if not line.startswith("{"):
                print(line, end="")
                continue
            event = json.loads(line)
            action, test, package = event["Action"], event.get("Test"), event.get("Package", "")
            if action in ("output", "build-output"):
                # Keep diagnostics, including panics that never emit a test failure event.
                output = event.get("Output", "")
                if not output.startswith(("=== ", "--- PASS:", "    --- PASS:")):
                    print(output, end="")
            elif test and action == "pass" and "/" not in test:
                passed.add((package, test))
            elif action == "fail":
                failed.append(f"{package}.{test or ''}")
            elif action == "skip" and test:
                skipped.append(f"{package}.{test}")
    if process.returncode or failed:
        raise RuntimeError("Go tests failed: " + ", ".join(failed))
    if not passed:
        raise RuntimeError("no Go tests ran")
    if skipped:
        print("Skipped: " + ", ".join(skipped))
        if integration:
            raise RuntimeError("skipped tests do not pass the integration gate")
    if profile is not None:
        gate_metrics.go_coverage(profile)
    return len(passed)


def integration_files(packages, *flags, cwd=None):
    # Ask Go to evaluate platform and build constraints, including external tests.
    pattern = "".join('{{range .' + field + '}}{{$.Dir}}/{{.}}{{"\\n"}}{{end}}'
                      for field in ("TestGoFiles", "XTestGoFiles"))
    files = subprocess.check_output(["go", "list", *flags, "-f", pattern, *packages],
                                    cwd=cwd or REPO, env=check.clean_env(), text=True)
    return {Path(line) for line in files.splitlines() if line}


MESH_CASES = {"TestEmbeddedMesh", "TestMeshAppIntegration", "TestZeroVirtualTCP"}


def mesh_protocol(library):
    # The two-node fixture and libzt loopback require mutually exclusive
    # BURROW_MESH_TEST values and different native library directories.
    if sys.platform != "darwin" or not library.is_file():
        raise RuntimeError("--zt-loopback requires a local macOS loopback build of libzt")
    command = [sys.executable, "-B", "-u", str(REPO / "test/e2e/mesh/run.py"),
               "--zt-loopback", str(library.resolve())]
    if os.environ.get("CGO_ENABLED") != "0":
        command.append("--race")
    result = subprocess.run(command, cwd=REPO, env=check.clean_env(), stdout=subprocess.PIPE, text=True)
    print(result.stdout, end="")
    result.check_returncode()
    passed = re.findall(r"^--- PASS: (Test\w+) ", result.stdout, re.MULTILINE)
    if sorted(passed) != sorted(MESH_CASES) or "--- SKIP:" in result.stdout:
        raise RuntimeError("incomplete or skipped mesh gateway checks")
    return len(passed)


def protocol(profile, *, zt_loopback=None):
    # Unrelated unit tests must not mask an empty integration suite.
    shared = CORE
    core_dir = REPO / "core"
    tagged = integration_files(shared, "-tags=integration", cwd=core_dir) - integration_files(shared, cwd=core_dir)
    packages, cases = set(), []
    for source in sorted(tagged):
        rel = source.parent.relative_to(core_dir).as_posix()
        packages.add("." if rel == "." else "./" + rel)
        cases.extend(re.findall(r"^func\s+(Test\w+)\s*\(", source.read_text(), re.MULTILINE))
    if not cases:
        raise RuntimeError("no integration cases found")
    expected = len(cases)
    completed = 0
    if zt_loopback is not None:
        if not MESH_CASES.issubset(cases):
            raise RuntimeError("mesh cases not found in the integration test set")
        completed = mesh_protocol(zt_loopback)
        cases = [case for case in cases if case not in MESH_CASES]
    with fixtures(("ftp", "ftps", "ftps_implicit", "gateways")) as env:
        env.pop("BURROW_FTP_RESUME_PART", None)
        count = go_tests(["-run=^(" + "|".join(cases) + ")$", *sorted(packages)],
                         env=env, integration=True, profile=profile, cwd=core_dir)
    count += completed
    if count != expected:
        raise RuntimeError(f"ran {count} of {expected} integration cases")
    return count


def require_macos(layer):
    if sys.platform != "darwin":
        raise RuntimeError(layer + " layer drives a native macOS window and cannot run on " + sys.platform)


def macos_template_path(output=None, *, env=None):
    arch = subprocess.check_output(["go", "env", "GOHOSTARCH"], cwd=REPO, env=env, text=True).strip()
    desktop_dir = REPO / "desktop"
    config = json.loads((desktop_dir / "mygo.json").read_text(encoding="utf-8"))
    directory = Path(output) if output is not None else (desktop_dir / config["out"]).resolve()
    return directory / f"darwin-{arch}" / f"{config['name']}.app"


@contextmanager
def build_template():
    env = os.environ.copy()
    env.pop(repo_rules.PRIVATE_KEY, None)
    with tempfile.TemporaryDirectory(prefix="burrow-gate-template-") as directory:
        subprocess.run(["go", "tool", "mygo", "build", "-skip-dmg", "-sign", "-", "-o", directory],
                       cwd=REPO / "desktop", env=env, check=True)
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


def run_layer(layer, artifacts, *, zt_loopback=None):
    profile = artifacts / f"{layer}.cover"
    if layer == "core":
        return go_tests(CORE, profile=profile, cwd=REPO / "core")
    if layer == "mygo":
        return go_tests(DESKTOP, profile=profile, cwd=REPO / "desktop")
    if layer == "protocol":
        return protocol(profile, zt_loopback=zt_loopback)
    if layer == "mygo-integration":
        with fixtures() as env:
            return go_tests(["./test/terminal-pane"], env=env, integration=True, cwd=REPO / "desktop")
    if layer == "perf":
        check.run([sys.executable, "-B", "-u", "test/perf/animation-perf.py", "--output", str(artifacts / "perf")])
    elif layer == "native":
        native()
    elif layer == "mcp":
        mcp()
    else:
        raise ValueError(f"unregistered layer {layer}")


def affected_layers(paths, tag):
    required = repo_rules.required_layers(paths, tag)
    if not required:
        return []
    # Keep the existing E2E path rules, including both desktop and MCP for shared changes.
    layers = {*BACKGROUND, *required}
    if tag or any(p.startswith(("desktop/", "core/design/", "test/perf/")) for p in paths):
        layers.add("perf")
    return [layer for layer in ALL_LAYERS if layer in layers]


def selection(requested, affected, platform):
    mode = requested[0] if requested and requested[0] in ("background", "foreground", "all") else "background"
    modules = requested[1:] if requested and requested[0] == mode else requested
    eligible = {"background": BACKGROUND, "foreground": FOREGROUND,
                "all": ALL_LAYERS}[mode]
    unknown = set(modules) - set(eligible)
    if unknown:
        raise ValueError(f"invalid {mode} selection: {', '.join(sorted(unknown))}. Use foreground before UI layers.")
    if modules and affected is not None:
        raise ValueError("select modules or a commit range, not both")
    selected = [name for name in eligible if (not modules or name in modules)
                and (affected is None or name in affected)]
    unsupported = [name for name in selected if name in FOREGROUND]
    if platform != "darwin" and unsupported:
        raise ValueError("macOS required for " + ", ".join(unsupported))
    return selected


def require_clean_head(head):
    if repo_rules.revision("HEAD") != head or repo_rules.git("status", "--porcelain", "-z"):
        raise RuntimeError("the selected commit requires a clean checkout at the tested HEAD")


def check_range(base, head, paths, tag):
    require_clean_head(head)
    repo_rules.check_range(base, head)
    if tag:
        repo_rules.check_release(head, tag)
        try:
            tagged = repo_rules.revision("refs/tags/" + tag)
        except subprocess.CalledProcessError:
            tagged = head
        if tagged != head:
            raise RuntimeError("the specified tag points to a different commit")
    check.run(["git", "diff", "--check", base, head])
    affected = repo_rules.required_layers(paths, tag)
    if affected:
        check.check_gofmt_all()
        check.check_python_files()
        check.check_i18n_and_licenses()
        check.check_go(full=bool(tag), paths=paths, compile_only=True)
        require_clean_head(head)


def execute(layers, deferred, commit, *, base=None, paths=None, tag="", zt_loopback=None):
    root = REPO / ".cache/gate"
    root.mkdir(parents=True, exist_ok=True)
    artifacts = Path(tempfile.mkdtemp(prefix=time.strftime("%Y%m%d-%H%M%S-"), dir=root))
    report = {"commit": commit, "dirty": bool(repo_rules.git("status", "--porcelain", "-z")),
              "status": "running", "deferred": deferred,
              "layers": {name: {"status": "not-run"} for name in layers}}
    print(f"Report: {artifacts / 'result.json'}", flush=True)

    def save():
        (artifacts / "result.json").write_text(json.dumps(report, indent=2) + "\n")

    save()
    try:
        if base:
            check_range(base, commit, paths, tag)
        for layer in layers:
            started = time.monotonic()
            entry = report["layers"][layer]
            print(f"== gate: {layer}", flush=True)
            entry["status"] = "running"
            save()
            try:
                count = run_layer(layer, artifacts, zt_loopback=zt_loopback)
                if count is not None:
                    entry["tests"] = count
                entry["status"] = "passed"
            finally:
                entry["seconds"] = round(time.monotonic() - started, 2)
                if entry["status"] == "running":
                    entry["status"] = "failed"
                save()
            print(f"PASS gate {layer} in {entry['seconds']}s", flush=True)
        if base:
            require_clean_head(commit)
        report["status"] = "passed" if layers else "not-applicable"
    finally:
        if report["status"] == "running":
            report["status"] = "failed"
        save()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("layers", nargs="*", metavar="layer",
                        help="[background|foreground|all] [modules...]. Use --plan for the list.")
    parser.add_argument("--base", help="select all affected layers in a clean commit range")
    parser.add_argument("--tag", default="", help="check a release at HEAD (requires all)")
    parser.add_argument("--zt-loopback", type=Path, help="run the three mesh protocol tests in their isolated macOS fixtures with this test libzt")
    parser.add_argument("--plan", action="store_true", help="show the plan without building or opening windows")
    args = parser.parse_args()
    # Preserve explicit legacy invocations such as "gate native".
    if args.layers and all(layer in FOREGROUND for layer in args.layers):
        args.layers.insert(0, "foreground")
    if args.tag and args.plan and not args.layers:
        args.layers = ["all"]
    if args.tag and (not args.tag.startswith("v") or args.layers != ["all"]):
        parser.error("release checks require 'all --tag v...' explicitly")
    os.chdir(REPO)
    try:
        head = repo_rules.revision("HEAD")
        base = repo_rules.revision(args.base or "HEAD^") if args.base or args.tag else None
        paths = repo_rules.changed_paths(base, head) if base else None
        affected = affected_layers(paths, args.tag) if base else None
        selected = selection(args.layers, affected, sys.platform)
        scope = affected if affected is not None else ALL_LAYERS
        deferred = [name for name in scope if name not in selected]
        print("Selected: " + (", ".join(selected) or "none"))
        print("Not run: " + (", ".join(deferred) or "none"))
        if args.plan:
            return
        if affected and not selected:
            raise RuntimeError("no applicable layers on this platform in the selected mode")
        if set(selected).intersection(FOREGROUND):
            print("Foreground tests will use the mouse and keyboard. Keep the desktop available.", flush=True)
        execute(selected, deferred, head, base=base, paths=paths, tag=args.tag, zt_loopback=args.zt_loopback)
    except (check.CheckError, repo_rules.RuleError, OSError, RuntimeError, ValueError,
            subprocess.CalledProcessError) as error:
        sys.exit("FAIL gate: " + str(error))


if __name__ == "__main__":
    main()
