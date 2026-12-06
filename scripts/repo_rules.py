#!/usr/bin/env python3
"""Check Burrow's release and build rules against Git objects."""

import argparse
from datetime import date
from fnmatch import fnmatchcase
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys


UPDATER_PUBLIC_FINGERPRINT = "82b5e0feff83ec33ab7edd1166c5e7ea5650b814a2ca810eafa74397c7cc01d3"
PRIVATE_KEY = "MYGO_UPDATER_PRIVATE_KEY"
NATIVE_PATHS = (
    "internal/desktop/", "internal/session/", "internal/profile/", "internal/workspace/",
    "internal/transfer/", "internal/persistence/", "internal/uikit/", "internal/terminalpane/",
    "internal/theme/", "internal/locales/", "internal/termtheme/",
)
SHARED_NATIVE_TEST_PATHS = {
    "scripts/gate.py", "scripts/ssh-integration-server.py", "scripts/ssh-integration-ui.py",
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
KEY_ASSIGNMENT = re.compile(rf"(?<![\w{{]){PRIVATE_KEY}['\"]?\s*[:=]\s*(.*?)\s*$")
KEY_REFERENCE = re.compile(
    rf"\$(?:{PRIVATE_KEY}\b|\{{{PRIVATE_KEY}(?:\}}|[:?+\-]))|(?:secrets|process\.env)\.{PRIVATE_KEY}\b"
    rf"|(?:Getenv|LookupEnv|getenv|\.get)\(\s*['\"]{PRIVATE_KEY}['\"]|environ\[\s*['\"]{PRIVATE_KEY}['\"]"
)
VALUE_REFERENCE = re.compile(
    rf"(?:\$\{{\{{\s*secrets\.{PRIVATE_KEY}\s*\}}\}}|\${PRIVATE_KEY}|\$\{{{PRIVATE_KEY}\}})\s*$"
)


class RuleError(RuntimeError):
    pass


def git(*args):
    return subprocess.run(["git", *args], check=True, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL).stdout


def revision(ref):
    return git("rev-parse", "--verify", "--end-of-options", ref + "^{commit}").decode().strip()


def changed_paths(base, head):
    return [os.fsdecode(path) for path in git("diff", "--name-only", "-z", "--no-renames", base, head).split(b"\0") if path]


def doc_only(path):
    return path.endswith(".md") or path.startswith("docs/")


def required_layers(paths, tag=""):
    if tag.startswith("v"):
        return ["protocol", "native", "mcp"]
    if all(doc_only(path) for path in paths):
        return []
    layers = ["protocol"]
    shared_native = any(
        path in SHARED_NATIVE_TEST_PATHS or matches_file(path, "dev/ssh-integration", "pane-*.go.in")
        for path in paths
    )
    if shared_native or any(
        path.startswith(NATIVE_PATHS) or matches_file(path, "scripts", "ssh_e2e_*.py") for path in paths
    ):
        layers.append("native")
    if shared_native or any(
        path.startswith("internal/mcpserver/")
        or matches_file(path, "internal/desktop", "mcp*.go")
        or matches_file(path, "internal/desktop", "agent*.go")
        or matches_file(path, "internal/store", "mcp*.go")
        or matches_file(path, "internal/store", "mcp*.sql")
        or path in ("internal/uikit/mcp.go", "scripts/mcp-integration-ui.py", "dev/mcp-integration/probe.go.tmpl")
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


def mygo_config(commit):
    data = blob(commit, "mygo.json")
    if data is None:
        raise RuleError("mygo.json is missing")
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
    if updates.get("changelog", "CHANGELOG.md") != "CHANGELOG.md":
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
    return path.startswith(".github/workflows/") or path in {"mise.toml", "mygo.json", "Makefile"} or (
        path.startswith("scripts/") and not name.startswith("test_") and name != "repo_rules.py"
    )


def check_added_lines(path, lines):
    automation = build_automation(path)
    for line in lines:
        stripped = line.strip()
        if stripped.startswith(("#", "//", "/*", "*", "<!--")):
            continue
        if automation and PACKER.search(stripped):
            raise RuleError(f"{path} adds an executable packer to build or release automation")
        if PRIVATE_KEY not in stripped or doc_only(path):
            continue
        assignment = KEY_ASSIGNMENT.search(stripped)
        if assignment:
            value = assignment.group(1).split(" #", 1)[0].rstrip("; ").strip("\"'")
            if value and not VALUE_REFERENCE.fullmatch(value):
                raise RuleError(f"{path} assigns a possible updater private key outside the secret reference")
        if KEY_REFERENCE.search(stripped) and re.search(r"\b(?:echo|print(?:f|ln)?|logger|log)\b", stripped, re.IGNORECASE):
            raise RuleError(f"{path} may print the updater private key")


def check_range(base, head):
    current_version = mygo_config(head)["version"]
    for commit in git("rev-list", "--reverse", f"{base}..{head}").decode().splitlines():
        parents = git("show", "-s", "--format=%P", commit).decode().split()
        if not parents:
            continue
        parent = parents[0]
        paths = changed_paths(parent, commit)
        try:
            if "mygo.json" in paths:
                config = mygo_config(commit)
                version = config["version"]
                previous = blob(parent, "mygo.json")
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
            for path in paths:
                if doc_only(path):
                    continue
                patch = git("diff", "--no-ext-diff", "--no-textconv", "--unified=0", parent, commit, "--", path)
                added = (line[1:] for line in patch.decode("utf-8", errors="replace").splitlines()
                         if line.startswith("+") and not line.startswith("+++"))
                check_added_lines(path, added)
        except RuleError as error:
            raise RuleError(f"{commit[:12]}: {error}") from None
    release_section(changelog_at(head), current_version)


def check_release(commit, tag):
    version = mygo_config(commit)["version"]
    if tag != "v" + version:
        raise RuleError("the release tag must match the version in mygo.json")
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
