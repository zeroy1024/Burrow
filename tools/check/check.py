#!/usr/bin/env python3
"""Run local pre-commit, pre-push, and CI-aligned checks without Docker or GUI E2E."""

import argparse
import json
import os
from pathlib import Path
import platform
import shutil
import subprocess
import sys

import repo_rules


REPO = Path(__file__).resolve().parents[2]
ZERO_OID = "0" * 40
GO_MODULES = ("core", "desktop")
MYGO_JSON = "desktop/mygo.json"
CATALOG_GEN = Path("desktop/internal/locales/catalog_gen.go")
CROSS_TARGETS = (
    ("darwin", "arm64"),
    ("darwin", "amd64"),
    ("windows", "amd64"),
    ("windows", "arm64"),
    ("linux", "amd64"),
    ("linux", "arm64"),
)
GO_TRIGGER_FILES = {
    "go.work", "core/go.mod", "core/go.sum",
    "desktop/go.mod", "desktop/go.sum", "desktop/mygo.json",
}
GO_TRIGGER_PREFIXES = ("desktop/assets/", "desktop/internal/locales/")


class CheckError(RuntimeError):
    pass


def clean_env(**overrides):
    env = os.environ.copy()
    env.pop(repo_rules.PRIVATE_KEY, None)
    env.setdefault("GOFLAGS", "-mod=readonly")
    env.update(overrides)
    return env


def run(args, *, env=None, quiet=False, cwd=None):
    workdir = REPO if cwd is None else cwd
    if quiet:
        result = subprocess.run(
            args, cwd=workdir, env=env if env is not None else clean_env(),
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
        )
        if result.returncode != 0:
            if result.stdout:
                sys.stderr.write(result.stdout)
            raise CheckError(f"command failed ({result.returncode}): {' '.join(args)}")
        return
    result = subprocess.run(args, cwd=workdir, env=env if env is not None else clean_env())
    if result.returncode != 0:
        raise CheckError(f"command failed ({result.returncode}): {' '.join(args)}")


def git_bytes(*args):
    return subprocess.run(
        ["git", *args], cwd=REPO, check=True, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL
    ).stdout


def staged_paths(*extra):
    raw = git_bytes("diff", "--cached", "--name-only", "-z", *extra)
    return [os.fsdecode(item) for item in raw.split(b"\0") if item]


def staged_blob(path):
    result = subprocess.run(
        ["git", "show", f":{path}"], cwd=REPO, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL
    )
    return result.stdout if result.returncode == 0 else None


def staged_renamed_standalone():
    raw = git_bytes("diff", "--cached", "--name-status", "-M", "-z")
    entries = raw.split(b"\0")
    sources = set()
    i = 0
    while i < len(entries):
        status = os.fsdecode(entries[i])
        if not status:
            i += 1
            continue
        if status.startswith(("R", "C")):
            if i + 2 < len(entries):
                old_path, new_path = os.fsdecode(entries[i + 1]), os.fsdecode(entries[i + 2])
                if status.startswith("R") and new_path in repo_rules.STANDALONE_DOCS:
                    sources.add(old_path)
            i += 3
        else:
            i += 2
    return sources


def check_staged():
    added_or_modified = staged_paths("--diff-filter=ACMR")
    all_staged = staged_paths()
    if not all_staged:
        return

    # 1. Check whitespace and conflict markers on staged changes.
    diff_check = subprocess.run(["git", "diff", "--cached", "--check"], cwd=REPO)
    if diff_check.returncode != 0:
        raise CheckError("staged diff contains whitespace errors or conflict markers")

    # 2. Check gofmt against staged Go blobs so partial staging works accurately.
    unformatted = []
    for path in added_or_modified:
        if not path.endswith(".go"):
            continue
        content = staged_blob(path)
        if content is None:
            continue
        formatted = subprocess.run(
            ["gofmt"], cwd=REPO, input=content, stdout=subprocess.PIPE, stderr=subprocess.PIPE
        )
        if formatted.returncode != 0:
            detail = formatted.stderr.decode("utf-8", errors="replace").strip()
            raise CheckError(f"gofmt failed on {path}: {detail}")
        if formatted.stdout != content:
            unformatted.append(path)
    if unformatted:
        listed = "\n".join("  " + path for path in unformatted)
        raise CheckError(
            "staged Go files need gofmt:\n"
            + listed
            + "\nrun: gofmt -w "
            + " ".join(unformatted)
        )

    # 3. Compile staged Python files in memory.
    for path in added_or_modified:
        if not path.endswith(".py"):
            continue
        content = staged_blob(path)
        if content is None:
            continue
        try:
            compile(content, path, "exec")
        except SyntaxError as error:
            raise CheckError(f"Python syntax error in {path}:{error.lineno}: {error.msg}") from None

    # 4. Enforce bilingual doc counterpart rule before commit.
    staged_set = set(all_staged)
    missing_pairs = [
        (path, pair)
        for path in all_staged
        if (pair := repo_rules.doc_counterpart(path)) is not None and pair not in staged_set
    ]
    if missing_pairs:
        renamed_standalone = staged_renamed_standalone()
        for path, pair in missing_pairs:
            if path not in renamed_standalone:
                raise CheckError(f"{path} and its bilingual counterpart {pair} must be updated in the same commit")

    # 5. Enforce CHANGELOG.md update in the same commit when bumping desktop/mygo.json version.
    if MYGO_JSON in staged_set and "CHANGELOG.md" not in staged_set:
        staged_cfg = staged_blob(MYGO_JSON)
        _, head_cfg = repo_rules.mygo_config_blob("HEAD")
        if staged_cfg is not None and head_cfg is not None:
            try:
                new_version = json.loads(staged_cfg).get("version")
                old_version = json.loads(head_cfg).get("version")
            except ValueError as error:
                raise CheckError(f"invalid {MYGO_JSON}: {error}") from None
            if new_version != old_version:
                raise CheckError(f"{MYGO_JSON} version changed without staging CHANGELOG.md in the same commit")


def resolve_default_base(head):
    for ref in ("@{upstream}", "origin/main", "origin/HEAD"):
        try:
            target = repo_rules.revision(ref)
        except subprocess.CalledProcessError:
            continue
        merge_base = git_bytes("merge-base", target, head).decode().strip()
        if merge_base:
            return merge_base
    return head


def parse_pre_push_updates(lines):
    """Parse git pre-push stdin lines into (local_ref, local_oid, remote_ref, remote_oid)."""
    updates = []
    for raw in lines:
        parts = raw.strip().split()
        if len(parts) != 4:
            continue
        local_ref, local_oid, remote_ref, remote_oid = parts
        if local_oid == ZERO_OID:
            continue
        updates.append((local_ref, local_oid, remote_ref, remote_oid))
    return updates


def resolve_push_base(local_oid, remote_oid):
    if remote_oid != ZERO_OID:
        try:
            return repo_rules.revision(remote_oid)
        except subprocess.CalledProcessError:
            pass
    return resolve_default_base(local_oid)


def check_gofmt_all():
    raw = git_bytes("ls-files", "-z", "--", "*.go")
    files = [
        path for raw_path in raw.split(b"\0")
        if raw_path and (REPO / (path := os.fsdecode(raw_path))).is_file()
    ]
    if not files:
        return
    output = subprocess.check_output(["gofmt", "-l", "--", *files], cwd=REPO, text=True).strip()
    if output:
        raise CheckError("unformatted Go files:\n" + output + "\nrun: gofmt -w " + " ".join(output.splitlines()))


def check_python_files():
    for root_name in ("tools", "test"):
        root = REPO / root_name
        if not root.is_dir():
            continue
        for source in sorted(root.rglob("*.py")):
            rel = source.relative_to(REPO).as_posix()
            try:
                compile(source.read_bytes(), rel, "exec")
            except SyntaxError as error:
                raise CheckError(f"Python syntax error in {rel}:{error.lineno}: {error.msg}") from None
    run([sys.executable, "-B", "-m", "unittest", "discover", "-s", "tools/check", "-p", "test_*.py"])
    run([sys.executable, "-B", "-m", "unittest", "discover", "-s", "test/fixtures", "-p", "test_*.py"])
    run([sys.executable, "-B", "-m", "unittest", "discover", "-s", "test/perf", "-p", "test_*.py"])


def check_i18n_and_licenses():
    desktop_dir = REPO / "desktop"
    run([sys.executable, "-B", "tools/check/licenses.py", "--check"])
    run([sys.executable, "-B", "tools/check/i18n.py"])
    run(["go", "tool", "mygo", "i18n", "check"], cwd=desktop_dir)
    catalog_path = REPO / CATALOG_GEN
    is_clean = subprocess.run(
        ["git", "diff", "--quiet", "--", str(CATALOG_GEN)], cwd=REPO
    ).returncode == 0
    if not is_clean or not catalog_path.is_file():
        return
    original = catalog_path.read_bytes()
    run(["go", "tool", "mygo", "generate"], cwd=desktop_dir)
    if catalog_path.read_bytes() != original:
        catalog_path.write_bytes(original)
        raise CheckError(f"{CATALOG_GEN} is out of date; run: mise run i18n")


def working_tree_paths():
    raw = git_bytes("status", "--porcelain", "-z")
    paths = []
    entries = raw.split(b"\0")
    i = 0
    while i < len(entries):
        entry = entries[i]
        if not entry:
            i += 1
            continue
        status = entry[:2].decode("ascii", errors="replace")
        path = os.fsdecode(entry[3:])
        paths.append(path)
        i += 2 if ("R" in status or "C" in status) else 1
    return paths


def needs_go_checks(paths):
    return any(
        path.endswith(".go")
        or path in GO_TRIGGER_FILES
        or path.startswith(GO_TRIGGER_PREFIXES)
        for path in paths
    )


def default_go_packages(mod):
    mod_dir = REPO / mod
    result = subprocess.run(
        ["go", "list", "-find", "-f", "{{.Dir}}", "./..."],
        cwd=mod_dir,
        env=clean_env(GOWORK="off"),
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    if result.returncode != 0:
        raise CheckError(f"go list failed in {mod}: {result.stderr.strip()}")
    pkgs = set()
    for line in result.stdout.splitlines():
        line = line.strip()
        if not line:
            continue
        rel = Path(line).resolve().relative_to(mod_dir.resolve())
        pkgs.add("." if rel == Path(".") else "./" + rel.as_posix())
    return pkgs


def changed_go_packages(paths):
    by_mod = {mod: set() for mod in GO_MODULES}
    default_pkgs = {}
    for path in paths:
        if not path.endswith(".go"):
            continue
        mod, sep, rest = path.partition("/")
        if not sep or mod not in by_mod:
            continue
        if mod not in default_pkgs:
            default_pkgs[mod] = default_go_packages(mod)
        parent = Path(rest).parent
        rel_pkg = "." if parent == Path(".") else "./" + parent.as_posix()
        if rel_pkg in default_pkgs[mod]:
            by_mod[mod].add(rel_pkg)
        if "." in default_pkgs[mod]:
            by_mod[mod].add(".")
    return {mod: sorted(pkgs) for mod, pkgs in by_mod.items() if pkgs}


def host_target():
    goos = {"darwin": "darwin", "linux": "linux", "win32": "windows"}.get(sys.platform, sys.platform)
    arch = platform.machine().lower()
    goarch = {"arm64": "arm64", "aarch64": "arm64", "x86_64": "amd64", "amd64": "amd64"}.get(arch, arch)
    return (goos, goarch)


def cross_targets():
    host = host_target()
    return tuple(target for target in CROSS_TARGETS if target != host)


def check_go(*, full, paths, compile_only=False):
    if not full and not needs_go_checks(paths):
        print("== check: no Go or module changes detected; skipping Go build/test checks", flush=True)
        return

    print("== check: Go vet, integration compile, and build", flush=True)
    for mod in GO_MODULES:
        mod_dir = REPO / mod
        mod_env = clean_env(GOWORK="off")
        if full:
            run(["go", "mod", "verify"], env=mod_env, cwd=mod_dir)
        run(["go", "vet", "./..."], env=mod_env, cwd=mod_dir)
        run(["go", "test", "-tags=integration", "-run=^$", "./..."], env=mod_env, quiet=True, cwd=mod_dir)
        run(["go", "build", "./..."], env=mod_env, cwd=mod_dir)

    targets = cross_targets()
    print("== check: cross-platform compile (" + ", ".join(f"{os_}/{arch_}" for os_, arch_ in targets) + ")", flush=True)
    for goos, goarch in targets:
        env = clean_env(GOOS=goos, GOARCH=goarch, CGO_ENABLED="0", GOWORK="off")
        for mod in GO_MODULES:
            mod_dir = REPO / mod
            run(["go", "vet", "./..."], env=env, cwd=mod_dir)
            run(["go", "test", "-exec", "true", "-run=^$", "./..."], env=env, quiet=True, cwd=mod_dir)
            run(["go", "build", "./..."], env=env, cwd=mod_dir)

    if compile_only:
        return
    if full:
        print("== check: full Go race test suite", flush=True)
        for mod in GO_MODULES:
            run(["go", "test", "-race", "-timeout=10m", "./..."], env=clean_env(GOWORK="off"), cwd=REPO / mod)
        print("== check: full Go English locale test suite", flush=True)
        run(["go", "test", "-timeout=10m", "./..."], env=clean_env(MYGO_LOCALE="en", GOWORK="off"), cwd=REPO / "desktop")
        return

    by_mod = changed_go_packages(paths)
    for mod, packages in by_mod.items():
        print(f"== check: Go race tests for changed {mod} packages: " + " ".join(packages), flush=True)
        run(["go", "test", "-race", "-timeout=5m", *packages], env=clean_env(GOWORK="off"), cwd=REPO / mod)


def check_secrets(*, full):
    if shutil.which("gitleaks") is not None:
        print("== check: gitleaks secret scan", flush=True)
        run(["bash", "tools/check/check-secrets.sh"])
    elif full:
        print("note: gitleaks not found in PATH; install with `brew install gitleaks` to scan secrets locally", flush=True)


def run_checks(*, full, base_ref, head_ref, pre_push):
    ranges = []
    tags = []
    if pre_push:
        updates = parse_pre_push_updates(sys.stdin)
        if not updates:
            return
        if working_tree_paths():
            print("note: working tree has uncommitted changes; Go checks inspect the working tree", flush=True)
        for local_ref, local_oid, remote_ref, remote_oid in updates:
            if remote_ref.startswith("refs/tags/"):
                tag = remote_ref.removeprefix("refs/tags/")
                if tag.startswith("v"):
                    tags.append((local_oid, tag))
                continue
            ranges.append((resolve_push_base(local_oid, remote_oid), local_oid))
    else:
        head = repo_rules.revision(head_ref)
        base = repo_rules.revision(base_ref) if base_ref else resolve_default_base(head)
        ranges.append((base, head))

    print("== check: repository rules", flush=True)
    changed = set()
    e2e_layers = []
    for base, head in ranges:
        repo_rules.check_range(base, head)
        if base != head:
            diff_check = subprocess.run(["git", "diff", "--check", base, head], cwd=REPO)
            if diff_check.returncode != 0:
                raise CheckError(f"git diff --check failed for {base[:12]}..{head[:12]}")
            range_paths = repo_rules.changed_paths(base, head)
            changed.update(range_paths)
            for layer in repo_rules.required_layers(range_paths):
                if layer not in e2e_layers:
                    e2e_layers.append(layer)
    for commit, tag in tags:
        repo_rules.check_release(commit, tag)
        for layer in repo_rules.required_layers([], tag):
            if layer not in e2e_layers:
                e2e_layers.append(layer)
    if not pre_push:
        changed.update(working_tree_paths())

    print("== check: Go formatting", flush=True)
    check_gofmt_all()

    print("== check: Python syntax and check/perf tests", flush=True)
    check_python_files()

    print("== check: licenses and i18n", flush=True)
    check_i18n_and_licenses()

    check_go(full=full, paths=sorted(changed))
    check_secrets(full=full)

    if e2e_layers:
        print("note: CI/release gate E2E layers for these changes: " + ", ".join(e2e_layers), flush=True)
    print("PASS local check", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--staged", action="store_true", help="check staged files only (used by pre-commit)")
    mode.add_argument("--pre-push", action="store_true", help="read pushed refs from stdin and run fast checks")
    parser.add_argument("--full", action="store_true", help="run full Go race and English locale test suites")
    parser.add_argument("--base", help="base Git ref for diff range (default: upstream or origin/main)")
    parser.add_argument("--head", default="HEAD", help="head Git ref for diff range (default: HEAD)")
    args = parser.parse_args()
    if args.staged and (args.full or args.base):
        parser.error("--staged cannot be combined with --full or --base")

    os.chdir(REPO)
    try:
        if args.staged:
            check_staged()
        else:
            run_checks(full=args.full, base_ref=args.base, head_ref=args.head, pre_push=args.pre_push)
    except (CheckError, repo_rules.RuleError, OSError, subprocess.CalledProcessError) as error:
        print("FAIL check: " + str(error), file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
