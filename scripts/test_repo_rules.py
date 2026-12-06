import hashlib
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import repo_rules


CURRENT = """## Unreleased

- Resume interrupted transfers safely.

**简体中文**

- 安全恢复中断的传输。

## 1.0.0 - 2025-01-01

- Open a terminal tab.

**简体中文**

- 打开终端标签页。
"""
NEXT = """## Unreleased

**简体中文**

## 1.0.1 - 2025-01-02

- Resume interrupted transfers safely.

**简体中文**

- 安全恢复中断的传输。
""" + CURRENT[CURRENT.index("\n## 1.0.0"):]


class RepositoryRuleTests(unittest.TestCase):
    def test_gate_layers_from_repository_paths(self):
        for paths, tag, expected in (
            (["CONTRIBUTING.md", "docs/image.png"], "", []),
            (["main.go"], "", ["protocol"]),
            (["internal/uikit/widget.go"], "", ["protocol", "native"]),
            (["internal/theme/theme.go"], "", ["protocol", "native"]),
            (["internal/locales/text.go"], "", ["protocol", "native"]),
            (["internal/termtheme/scheme.go"], "", ["protocol", "native"]),
            (["internal/uikit/mcp.go"], "", ["protocol", "native", "mcp"]),
            (["dev/ssh-integration/pane-capture.go.in"], "", ["protocol", "native", "mcp"]),
            (["scripts/ssh_e2e_terminal.py"], "", ["protocol", "native"]),
            (["other/scripts/ssh_e2e_terminal.py"], "", ["protocol"]),
            (["scripts/gate.py"], "", ["protocol", "native", "mcp"]),
            (["scripts/ssh-integration-server.py"], "", ["protocol", "native", "mcp"]),
            (["scripts/ssh-integration-ui.py"], "", ["protocol", "native", "mcp"]),
            (["scripts/mcp-integration-ui.py"], "", ["protocol", "mcp"]),
            (["dev/mcp-integration/probe.go.tmpl"], "", ["protocol", "mcp"]),
            (["internal/desktop/mcp_backend.go"], "", ["protocol", "native", "mcp"]),
            (["internal/desktop/agent_sessions.go"], "", ["protocol", "native", "mcp"]),
            (["internal/store/mcp_payloads.go"], "", ["protocol", "mcp"]),
            (["internal/store/mcp_schema.sql"], "", ["protocol", "mcp"]),
            (["internal/desktop/window.go", "internal/mcpserver/tool.go"], "", ["protocol", "native", "mcp"]),
            (["CHANGELOG.md"], "v1.0.1", ["protocol", "native", "mcp"]),
        ):
            with self.subTest(paths=paths, tag=tag):
                self.assertEqual(repo_rules.required_layers(paths, tag), expected)

    def test_release_requires_content_with_real_date_and_both_languages(self):
        self.assertEqual(repo_rules.release_section(NEXT, "1.0.1"),
                         ({"Resume interrupted transfers safely."}, {"安全恢复中断的传输。"}))
        for notes in (
            NEXT.replace("2025-01-02", "2025-02-30"),
            NEXT.replace("安全恢复中断的传输。", "Coming soon"),
            NEXT.replace("安全恢复中断的传输。", "待补"),
            NEXT.replace("Resume interrupted transfers safely.", "TBD"),
            NEXT + NEXT,
        ):
            with self.subTest(notes=notes):
                with self.assertRaises(repo_rules.RuleError):
                    repo_rules.release_section(notes, "1.0.1")

    def test_build_policy_distinguishes_secret_references_from_literals_and_logs(self):
        key = repo_rules.PRIVATE_KEY
        allowed = [f"{key}: ${{{{ secrets.{key} }}}}", f': "${{{key}:?configure this secret}}"',
                   f'    env.pop("{key}", None)', f"export {key}=${key}", "python3 -m zipfile --create bundle.zip app/"]
        repo_rules.check_added_lines(".github/workflows/package.yml", allowed)
        for line in (f"{key}=local-disposable-value", f'printf "%s" "${key}"',
                     f'log.Printf("%s", os.Getenv("{key}"))', "apt-get install upx-ucl", 'tool = ["./upx.exe"]'):
            with self.subTest(kind=line.split()[0]):
                with self.assertRaises(repo_rules.RuleError) as caught:
                    repo_rules.check_added_lines(".github/workflows/package.yml", [line])
                self.assertNotIn("local-disposable-value", str(caught.exception))
        repo_rules.check_added_lines("scripts/build.py", ["# UPX is prohibited"])
        repo_rules.check_added_lines("docs/development.md", ["UPX is prohibited"])

    def test_built_binary_with_known_packer_headers_is_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            binary = Path(directory) / "app.exe"
            binary.write_bytes(b"MZ\0ordinary PE header")
            repo_rules.check_runtime_binaries([binary])
            binary.write_bytes(b"MZ\0UPX0\0\0UPX1\0")
            with self.assertRaisesRegex(repo_rules.RuleError, "packer signature"):
                repo_rules.check_runtime_binaries([binary])


class RepositoryHistoryTests(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        prior = Path.cwd()
        os.chdir(directory.name)
        self.addCleanup(os.chdir, prior)
        subprocess.run(["git", "init", "-q"], check=True)
        self.public = "disposable-test-public-key"
        digest = hashlib.sha256(self.public.encode()).hexdigest()
        patcher = patch.object(repo_rules, "UPDATER_PUBLIC_FINGERPRINT", digest)
        patcher.start()
        self.addCleanup(patcher.stop)
        self.write_version("1.0.0")
        Path("CHANGELOG.md").write_text(CURRENT, encoding="utf-8")
        self.base = self.commit()

    def write_version(self, version, public=None):
        Path("mygo.json").write_text(json.dumps({"version": version, "updates": {"publicKey": public or self.public}}),
                                     encoding="utf-8")

    def commit(self):
        subprocess.run(["git", "add", "."], check=True)
        subprocess.run(["git", "-c", "user.name=Test", "-c", "user.email=test@example.invalid",
                        "-c", "commit.gpgsign=false", "commit", "-qm", "test fixture"], check=True)
        return repo_rules.revision("HEAD")

    def test_version_and_bilingual_notes_must_ship_in_same_commit(self):
        self.write_version("1.0.1")
        self.commit()
        Path("CHANGELOG.md").write_text(NEXT, encoding="utf-8")
        head = self.commit()
        with self.assertRaisesRegex(repo_rules.RuleError, "same commit"):
            repo_rules.check_range(self.base, head)

    def test_version_change_with_released_entries_moved_is_accepted(self):
        self.write_version("1.0.1")
        Path("CHANGELOG.md").write_text(NEXT, encoding="utf-8")
        head = self.commit()
        repo_rules.check_range(self.base, head)
        repo_rules.check_release(head, "v1.0.1")
        with self.assertRaisesRegex(repo_rules.RuleError, "must match"):
            repo_rules.check_release(head, "v1.0.2")

    def test_changed_updater_trust_root_is_rejected_even_when_reverted(self):
        self.write_version("1.0.0", "different-test-public-key")
        self.commit()
        self.write_version("1.0.0")
        head = self.commit()
        with self.assertRaisesRegex(repo_rules.RuleError, "trusted updater public key"):
            repo_rules.check_range(self.base, head)

    def test_changed_fingerprint_does_not_allow_a_commit_to_replace_the_key(self):
        other = "different-test-public-key"
        self.write_version("1.0.0", other)
        head = self.commit()
        with patch.object(repo_rules, "UPDATER_PUBLIC_FINGERPRINT", hashlib.sha256(other.encode()).hexdigest()):
            with self.assertRaisesRegex(repo_rules.RuleError, "remain unchanged"):
                repo_rules.check_range(self.base, head)


if __name__ == "__main__":
    unittest.main()
