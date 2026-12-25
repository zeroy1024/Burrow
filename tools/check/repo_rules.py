#!/usr/bin/env python3
"""Check Burrow's release and build rules against Git objects."""

import argparse
from datetime import date
from fnmatch import fnmatchcase
import hashlib
import json
import os
from pathlib import Path
import posixpath
import re
import ssl
import subprocess
import sys


UPDATER_PUBLIC_FINGERPRINT = "82b5e0feff83ec33ab7edd1166c5e7ea5650b814a2ca810eafa74397c7cc01d3"
PRIVATE_KEY = "MYGO_UPDATER_PRIVATE_KEY"
SENSITIVE_SECRETS = (
    PRIVATE_KEY,
    "MACOS_CERTIFICATE_BASE64",
    "MACOS_CERTIFICATE_PASSWORD",
)
MYGO_CONFIG = "desktop/mygo.json"
LEGACY_MYGO_CONFIG = "mygo.json"
SIGNING_CERT = "desktop/assets/signing/burrow-local.pem"
LEGACY_SIGNING_CERT = "assets/signing/burrow-local.pem"
REQUIRED_RESOURCES = ("LICENSE", "THIRD_PARTY_NOTICES.md")
STANDALONE_DOCS = {
    "AGENTS.md", "CHANGELOG.md", "THIRD_PARTY_NOTICES.md",
    "core/design/termtheme/LICENSES.md", "internal/design/termtheme/LICENSES.md",
}
SKIP_LINK_CHECK_DOCS = {
    "CHANGELOG.md", "THIRD_PARTY_NOTICES.md",
    "core/design/termtheme/LICENSES.md", "internal/design/termtheme/LICENSES.md",
}
MARKDOWN_LINK = re.compile(r"!?\[[^\]]*\]\(([^)\s]+)\)")
NATIVE_PATHS = (
    "native/rdp/", "core/internal/infra/rdp/", "core/internal/infra/desktoptls/", "test/e2e/desktop-integration/",
    "desktop/", "core/app/", "core/internal/service/transfer/",
    "core/internal/infra/session/", "core/internal/infra/migration/",
    "core/domain/profile/", "core/domain/workspace/",
    "core/design/theme/", "core/design/termtheme/", "core/design/ansi/",
)
SHARED_ALL_LAYER_PATHS = (
    "core/internal/contract/",
    "core/app/", "core/domain/extension/",
    "core/domain/errcode/",
    "core/internal/infra/vault/",
    "core/internal/infra/store/",
    "core/internal/service/catalog/",
    "core/internal/service/conn/",
    "core/internal/service/monitor/",
    "core/internal/service/transfer/",
    "core/testkit/",
)
SHARED_ALL_LAYER_FILES = {
    "go.work", "core/go.mod", "core/go.sum",
    "desktop/go.mod", "desktop/go.sum", "desktop/mygo.json", "desktop/main.go",
}
SHARED_NATIVE_TEST_PATHS = {
    "tools/check/gate.py", "test/e2e/ssh-integration-server.py", "test/e2e/ssh-integration-ui.py",
}
SECTION = re.compile(r"^##[ \t]+(.+?)\s*$", re.MULTILINE)
RELEASE_HEADING = re.compile(r"(\S+) - (\d{4}-\d{2}-\d{2})")
CHINESE_MARKER = "**简体中文**"
PLACEHOLDER = re.compile(
    r"(?:todo|tbd|tba|fixme|placeholder|release notes(?: to come)?|coming soon|none|n/a|no changes|"
    r"待补(?:充)?|待定|暂无(?:更新|变更)?|占位|更新说明|english(?: notes)?|中文|简体中文|[-.。…]+)\s*[.!。！…]*$",
    re.IGNORECASE,
)
PACKER = re.compile(r"(?<![\w])(?:upx|mpress|aspack)(?![\w])", re.IGNORECASE)
SECRET_PATTERNS = [
    (
        secret,
        re.compile(rf"(?<![\w{{]){secret}['\"]?\s*[:=]\s*(.*?)\s*$"),
        re.compile(
            rf"\$(?:{secret}\b|\{{{secret}(?:\}}|[:?+\-]))|(?:secrets|process\.env)\.{secret}\b"
            rf"|(?:Getenv|LookupEnv|getenv|\.get)\(\s*['\"]{secret}['\"]|environ\[\s*['\"]{secret}['\"]"
        ),
        re.compile(
            rf"(?:\$\{{\{{\s*secrets\.{secret}\s*\}}\}}|\${secret}|\$\{{{secret}\}})\s*$"
        ),
    )
    for secret in SENSITIVE_SECRETS
]


class RuleError(RuntimeError):
    pass


def git(*args):
    return subprocess.run(["git", *args], check=True, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL).stdout


def revision(ref):
    return git("rev-parse", "--verify", "--end-of-options", ref + "^{commit}").decode().strip()


def changed_paths(base, head):
    return [os.fsdecode(path) for path in git("diff", "--name-only", "-z", "--no-renames", base, head).split(b"\0") if path]


def renamed_standalone_sources(base, head):
    entries = git("diff", "--name-status", "-M", "-z", base, head).split(b"\0")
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
                if status.startswith("R") and new_path in STANDALONE_DOCS:
                    sources.add(old_path)
            i += 3
        else:
            i += 2
    return sources


def doc_only(path):
    return path.endswith(".md") or path.startswith("docs/")


def required_layers(paths, tag=""):
    if tag.startswith("v"):
        return ["protocol", "native", "mcp"]
    if all(doc_only(path) for path in paths):
        return []
    layers = ["protocol"]
    shared_all = any(
        path in SHARED_NATIVE_TEST_PATHS
        or path.startswith("test/fixtures/")
        or path in SHARED_ALL_LAYER_FILES
        or path.startswith(SHARED_ALL_LAYER_PATHS)
        or matches_file(path, "test/e2e/ssh-integration", "pane-*.go.in")
        for path in paths
    )
    if shared_all or any(
        path.startswith(NATIVE_PATHS) or path in {"tools/build/native.py", "tools/build/rdp.py"}
        or matches_file(path, "test/e2e", "ssh_e2e_*.py") for path in paths
    ):
        layers.append("native")
    if shared_all or any(
        path.startswith("desktop/internal/mcp/")
        or path.startswith("core/app/agenttools/")
        or path.startswith("desktop/internal/views/mcp/")
        or matches_file(path, "core/internal/infra/store", "mcp*.go")
        or matches_file(path, "core/internal/infra/store", "mcp*.sql")
        or path in ("desktop/internal/uikit/mcp.go", "test/e2e/mcp-integration-ui.py", "test/e2e/mcp-integration/probe.go.tmpl")
        for path in paths
    ):
        layers.append("mcp")
    return layers


def matches_file(path, directory, pattern):
    parent, _, name = path.rpartition("/")
    return parent == directory and fnmatchcase(name, pattern)


def blob(commit, path):
    result = subprocess.run(["git", "show", f"{commit}:{path}"], stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)
    return result.stdout if result.returncode == 0 else None


def mygo_config_blob(commit):
    for candidate in (MYGO_CONFIG, LEGACY_MYGO_CONFIG):
        data = blob(commit, candidate)
        if data is not None:
            return candidate, data
    return None, None


def mygo_config(commit):
    cfg_path, data = mygo_config_blob(commit)
    if data is None:
        raise RuleError(f"{MYGO_CONFIG} is missing")
    try:
        config = json.loads(data)
        version = config["version"]
        updates = config["updates"]
        public_key = updates["publicKey"]
    except (ValueError, KeyError, TypeError):
        raise RuleError("mygo.json must contain version and updates.publicKey") from None
    if not isinstance(version, str) or not version:
        raise RuleError("mygo.json version must be a nonempty string")
    if not isinstance(public_key, str) or hashlib.sha256(public_key.encode()).hexdigest() != UPDATER_PUBLIC_FINGERPRINT:
        raise RuleError("mygo.json changes the trusted updater public key")
    if "changelog" in updates:
        changelog = updates["changelog"]
        if not isinstance(changelog, str) or not changelog:
            raise RuleError("the updater must read release notes from CHANGELOG.md")
        resolved = posixpath.normpath(posixpath.join(posixpath.dirname(cfg_path), changelog))
        if resolved != "CHANGELOG.md":
            raise RuleError("the updater must read release notes from CHANGELOG.md")
    return config


def changelog_sections(text):
    headings = list(SECTION.finditer(text))
    return [(heading.group(1).strip(), text[heading.end():headings[i + 1].start() if i + 1 < len(headings) else len(text)])
            for i, heading in enumerate(headings) if heading.group(1).strip()]


def note_lines(text):
    text = re.sub(r"<!--.*?-->", "", text, flags=re.DOTALL)
    return [clean for line in text.splitlines()
            if line.strip() and not line.lstrip().startswith("#")
            and (clean := re.sub(r"^\s*(?:[-*+]\s+)?", "", line).strip(" `*_"))]


def bilingual_notes(body, label, *, allow_empty=False):
    lines = body.splitlines()
    markers = [i for i, line in enumerate(lines) if line.strip() == CHINESE_MARKER]
    if len(markers) != 1:
        raise RuleError(f"CHANGELOG.md {label} needs one {CHINESE_MARKER} divider")
    marker = markers[0]
    english = note_lines("\n".join(lines[:marker]))
    chinese = note_lines("\n".join(lines[marker + 1:]))
    if allow_empty and not english and not chinese:
        return set(), set()
    if not any(re.search(r"[A-Za-z]", line) for line in english) or not any(re.search(r"[\u3400-\u9fff]", line) for line in chinese):
        raise RuleError(f"CHANGELOG.md {label} needs both English and Simplified Chinese notes")
    if any(PLACEHOLDER.fullmatch(line) for line in (*english, *chinese)):
        raise RuleError(f"CHANGELOG.md {label} contains placeholder notes")
    return set(english), set(chinese)


def release_section(text, version):
    matches = [(heading, body) for heading, body in changelog_sections(text) if heading.split()[0] == version]
    if len(matches) != 1 or not (heading := RELEASE_HEADING.fullmatch(matches[0][0])):
        raise RuleError(f"CHANGELOG.md needs exactly one '## {version} - YYYY-MM-DD' section")
    try:
        date.fromisoformat(heading.group(2))
    except ValueError:
        raise RuleError(f"CHANGELOG.md {version} has an invalid date") from None
    return bilingual_notes(matches[0][1], version)


def unreleased_section(text):
    matches = [body for heading, body in changelog_sections(text) if heading == "Unreleased"]
    if len(matches) != 1:
        raise RuleError("CHANGELOG.md needs exactly one Unreleased section")
    return bilingual_notes(matches[0], "Unreleased", allow_empty=True)


def changelog_at(commit):
    data = blob(commit, "CHANGELOG.md")
    if data is None:
        raise RuleError("CHANGELOG.md is missing")
    return data.decode("utf-8")


def build_automation(path):
    name = Path(path).name
    return path.startswith(".github/workflows/") or path in {"mise.toml", MYGO_CONFIG, LEGACY_MYGO_CONFIG, "Makefile"} or (
        path.startswith("tools/") and not name.startswith("test_") and name != "repo_rules.py"
    )


def check_added_lines(path, lines):
    automation = build_automation(path)
    for line in lines:
        stripped = line.strip()
        if stripped.startswith(("#", "//", "/*", "*", "<!--")):
            continue
        if automation and PACKER.search(stripped):
            raise RuleError(f"{path} adds an executable packer to build or release automation")
        if doc_only(path):
            continue
        for secret, assignment_re, reference_re, value_ref_re in SECRET_PATTERNS:
            if secret not in stripped:
                continue
            assignment = assignment_re.search(stripped)
            if assignment:
                value = assignment.group(1).split(" #", 1)[0].rstrip("; ").strip("\"'")
                if value and not value_ref_re.fullmatch(value):
                    raise RuleError(f"{path} assigns a possible {secret} literal outside the secret reference")
            if reference_re.search(stripped) and re.search(r"\b(?:echo|print(?:f|ln)?|logger|log)\b", stripped, re.IGNORECASE):
                raise RuleError(f"{path} may print {secret}")


def doc_counterpart(path):
    if not path.endswith(".md") or path in STANDALONE_DOCS:
        return None
    if path.endswith(".zh.md"):
        return path[:-6] + ".md"
    return path[:-3] + ".zh.md"


def check_signing_and_resources(commit, config):
    resources = config.get("resources")
    basenames = {posixpath.basename(item) for item in resources if isinstance(item, str)} if isinstance(resources, list) else set()
    if not isinstance(resources, list) or any(item not in basenames for item in REQUIRED_RESOURCES):
        raise RuleError("mygo.json resources must include LICENSE and THIRD_PARTY_NOTICES.md")
    signing_id = (config.get("macos") or {}).get("signingIdentity")
    cert_path, cert_bytes = SIGNING_CERT, blob(commit, SIGNING_CERT)
    if cert_bytes is None:
        cert_path, cert_bytes = LEGACY_SIGNING_CERT, blob(commit, LEGACY_SIGNING_CERT)
    if cert_bytes is None:
        raise RuleError(f"{SIGNING_CERT} is missing for pinned macOS signingIdentity")
    cert_text = cert_bytes.decode("utf-8", errors="replace")
    if "PRIVATE KEY" in cert_text:
        raise RuleError(f"{cert_path} must contain only the public certificate, never a private key")
    try:
        der = ssl.PEM_cert_to_DER_cert(cert_text)
    except ValueError:
        raise RuleError(f"{cert_path} is not a valid PEM certificate") from None
    expected = hashlib.sha1(der).hexdigest().upper()
    if not isinstance(signing_id, str) or signing_id.upper() != expected:
        raise RuleError(f"mygo.json macos.signingIdentity must match {cert_path}")


def check_changelog_path(commit, config):
    cfg_path, _ = mygo_config_blob(commit)
    if cfg_path is None:
        return
    changelog = (config.get("updates") or {}).get("changelog") or "CHANGELOG.md"
    resolved = posixpath.normpath(posixpath.join(posixpath.dirname(cfg_path), changelog))
    if resolved != "CHANGELOG.md":
        raise RuleError("the updater must read release notes from CHANGELOG.md")


def check_markdown_tree(commit):
    tracked = {
        os.fsdecode(path)
        for path in git("ls-tree", "-r", "--name-only", "-z", commit).split(b"\0")
        if path
    }
    directories = set()
    for path in tracked:
        parent = posixpath.dirname(path)
        while parent:
            directories.add(parent)
            parent = posixpath.dirname(parent)

    for path in sorted(p for p in tracked if p.endswith(".md")):
        pair = doc_counterpart(path)
        if pair is not None and pair not in tracked:
            raise RuleError(f"{path} is missing its bilingual counterpart {pair}")
        if path in SKIP_LINK_CHECK_DOCS:
            continue
        raw = blob(commit, path)
        if raw is None:
            continue
        text = raw.decode("utf-8", errors="replace")
        is_zh = path.endswith(".zh.md")
        base_dir = posixpath.dirname(path)
        for line_no, line in enumerate(text.splitlines(), 1):
            line_targets = []
            for match in MARKDOWN_LINK.finditer(line):
                target = match.group(1).strip()
                if target.startswith(("http://", "https://", "mailto:", "#")):
                    continue
                target_path = target.split("#", 1)[0]
                if not target_path:
                    continue
                resolved = posixpath.normpath(posixpath.join(base_dir, target_path))
                if resolved.startswith("..") or (resolved not in tracked and resolved not in directories):
                    raise RuleError(f"{path}:{line_no} has broken relative link {target}")
                line_targets.append((target, resolved))
            if line_no <= 6 and ("[English](" in line or "[简体中文](" in line):
                continue
            resolved_set = {resolved for _, resolved in line_targets}
            for target, resolved in line_targets:
                target_pair = doc_counterpart(resolved)
                if target_pair is None or target_pair in resolved_set:
                    continue
                if is_zh and not resolved.endswith(".zh.md"):
                    raise RuleError(f"{path}:{line_no} links to English doc {target} instead of its .zh.md counterpart")
                if not is_zh and resolved.endswith(".zh.md"):
                    raise RuleError(f"{path}:{line_no} links to Chinese doc {target} instead of its English counterpart")


def check_range(base, head):
    head_config = mygo_config(head)
    current_version = head_config["version"]
    for commit in git("rev-list", "--reverse", f"{base}..{head}").decode().splitlines():
        parents = git("show", "-s", "--format=%P", commit).decode().split()
        if not parents:
            continue
        parent = parents[0]
        paths = changed_paths(parent, commit)
        path_set = set(paths)
        try:
            config_changed = MYGO_CONFIG in path_set or LEGACY_MYGO_CONFIG in path_set
            cert_changed = SIGNING_CERT in path_set or LEGACY_SIGNING_CERT in path_set
            if config_changed or cert_changed:
                config = mygo_config(commit)
                check_signing_and_resources(commit, config)
            if config_changed:
                version = config["version"]
                _, previous = mygo_config_blob(parent)
                old = json.loads(previous) if previous is not None else {}
                old_key = (old.get("updates") or {}).get("publicKey")
                if old_key is not None and config["updates"]["publicKey"] != old_key:
                    raise RuleError("the updater public key must remain unchanged across commits")
                old_version = old.get("version")
                if version != old_version:
                    if "CHANGELOG.md" not in paths:
                        raise RuleError("the version change and its release notes must be in the same commit")
                    text = changelog_at(commit)
                    released = release_section(text, version)
                    if previous is not None:
                        old_notes = dict(changelog_sections(changelog_at(parent)))
                        if any(heading.split()[0] == version and old_notes.get(heading) == body
                               for heading, body in changelog_sections(text)):
                            raise RuleError("the version change must add or update its release notes")
                    pending = unreleased_section(text)
                    if any(release & unreleased for release, unreleased in zip(released, pending)):
                        raise RuleError("move released notes out of Unreleased instead of duplicating them")
            if "CHANGELOG.md" in paths:
                unreleased_section(changelog_at(commit))
            missing_pairs = [
                (path, pair)
                for path in paths
                if (pair := doc_counterpart(path)) is not None and pair not in path_set
            ]
            if missing_pairs:
                renamed_standalone = renamed_standalone_sources(parent, commit)
                for path, pair in missing_pairs:
                    if path not in renamed_standalone:
                        raise RuleError(f"{path} and its bilingual counterpart {pair} must be updated in the same commit")
            for path in paths:
                if doc_only(path):
                    continue
                patch = git("diff", "--no-ext-diff", "--no-textconv", "--unified=0", parent, commit, "--", path)
                added = (line[1:] for line in patch.decode("utf-8", errors="replace").splitlines()
                         if line.startswith("+") and not line.startswith("+++"))
                check_added_lines(path, added)
        except RuleError as error:
            raise RuleError(f"{commit[:12]}: {error}") from None
    check_signing_and_resources(head, head_config)
    check_changelog_path(head, head_config)
    check_markdown_tree(head)
    release_section(changelog_at(head), current_version)


def check_release(commit, tag):
    config = mygo_config(commit)
    version = config["version"]
    if tag != "v" + version:
        raise RuleError("the release tag must match the version in mygo.json")
    check_signing_and_resources(commit, config)
    check_changelog_path(commit, config)
    check_markdown_tree(commit)
    release_section(changelog_at(commit), version)
    for path in git("ls-tree", "-r", "--name-only", "-z", commit).split(b"\0"):
        if path and build_automation(name := os.fsdecode(path)):
            data = blob(commit, name)
            if data is not None:
                check_added_lines(name, data.decode("utf-8", errors="replace").splitlines())


def check_runtime_binaries(paths):
    """Reject known UPX headers and PE section markers in built runtimes."""
    for path in paths:
        with path.open("rb") as stream:
            header = stream.read(64 * 1024)
        if b"UPX!" in header or header.startswith(b"MZ") and b"UPX0\0" in header and b"UPX1\0" in header:
            raise RuleError(f"{path.name} has an executable packer signature")


def github_range():
    event = json.loads(Path(os.environ["GITHUB_EVENT_PATH"]).read_text(encoding="utf-8"))
    if "pull_request" in event:
        pull = event["pull_request"]
        head = revision(pull["head"]["sha"])
        base = git("merge-base", revision(pull["base"]["sha"]), head).decode().strip()
        return base, head
    head = revision(event.get("after") or os.environ["GITHUB_SHA"])
    before = event.get("before", "")
    if before and set(before) != {"0"}:
        return revision(before), head
    branch = "refs/remotes/origin/" + event["repository"]["default_branch"]
    return git("merge-base", revision(branch), head).decode().strip(), head


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base", help="first parent to exclude from the checked range")
    parser.add_argument("--head", default="HEAD")
    parser.add_argument("--github", action="store_true", help="read the exact push or pull request range from the event")
    parser.add_argument("--tag", help="check release notes and updater trust root for this tag")
    args = parser.parse_args()
    if sum((bool(args.base), args.github, bool(args.tag))) != 1:
        parser.error("supply one of --base, --github or --tag")
    try:
        if args.tag:
            check_release(revision(args.head), args.tag)
        else:
            base, head = github_range() if args.github else (revision(args.base), revision(args.head))
            check_range(base, head)
            ref = os.environ.get("GITHUB_REF", "") if args.github else ""
            tag = ref.removeprefix("refs/tags/") if ref.startswith("refs/tags/") else ""
            layers = required_layers(changed_paths(base, head), tag)
            print("Required E2E layers: " + (", ".join(layers) if layers else "none"))
    except (RuleError, OSError, ValueError, subprocess.CalledProcessError) as error:
        message = str(error) if isinstance(error, RuleError) else "unable to read the requested Git history or repository metadata"
        print("Repository rules: " + message, file=sys.stderr)
        return 1
    print("Repository rules passed")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
