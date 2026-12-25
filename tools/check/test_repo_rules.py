import hashlib
import json
import os
from pathlib import Path
import ssl
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import repo_rules

REPO_SIGNING_CERT = (Path(__file__).resolve().parents[2] / repo_rules.SIGNING_CERT).read_text(encoding="utf-8")
REPO_SIGNING_FP = hashlib.sha1(ssl.PEM_cert_to_DER_cert(REPO_SIGNING_CERT)).hexdigest().upper()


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
            (["desktop/main.go"], "", ["protocol", "native", "mcp"]),
            (["core/go.mod"], "", ["protocol", "native", "mcp"]),
            (["core/app/app.go"], "", ["protocol", "native", "mcp"]),
            (["core/internal/service/conn/ssh.go"], "", ["protocol", "native", "mcp"]),
            (["core/internal/infra/migration/archive.go"], "", ["protocol", "native"]),
            (["core/internal/infra/sshclient/client.go"], "", ["protocol"]),
            (["native/rdp/src/desktop.rs"], "", ["protocol", "native"]),
            (["tools/build/rdp.py"], "", ["protocol", "native"]),
            (["core/domain/extension/extension.go"], "", ["protocol", "native", "mcp"]),
            (["core/internal/contract/runtime.go"], "", ["protocol", "native", "mcp"]),
            (["desktop/internal/uikit/widget.go"], "", ["protocol", "native"]),
            (["core/design/theme/theme.go"], "", ["protocol", "native"]),
            (["desktop/internal/locales/text.go"], "", ["protocol", "native"]),
            (["core/design/termtheme/scheme.go"], "", ["protocol", "native"]),
            (["desktop/internal/uikit/mcp.go"], "", ["protocol", "native", "mcp"]),
            (["test/e2e/ssh-integration/pane-capture.go.in"], "", ["protocol", "native", "mcp"]),
            (["test/e2e/ssh_e2e_terminal.py"], "", ["protocol", "native"]),
            (["other/test/e2e/ssh_e2e_terminal.py"], "", ["protocol"]),
            (["tools/check/gate.py"], "", ["protocol", "native", "mcp"]),
            (["test/e2e/ssh-integration-server.py"], "", ["protocol", "native", "mcp"]),
            (["test/e2e/ssh-integration-ui.py"], "", ["protocol", "native", "mcp"]),
            (["test/e2e/mcp-integration-ui.py"], "", ["protocol", "mcp"]),
            (["test/e2e/mcp-integration/probe.go.tmpl"], "", ["protocol", "mcp"]),
            (["desktop/internal/views/mcp/mcp_ui.go"], "", ["protocol", "native", "mcp"]),
            (["desktop/internal/views/mcp/approval_ui.go"], "", ["protocol", "native", "mcp"]),
            (["desktop/internal/mcp/http.go"], "", ["protocol", "native", "mcp"]),
            (["core/app/agenttools/exec.go"], "", ["protocol", "native", "mcp"]),
            (["core/internal/infra/store/mcp.go"], "", ["protocol", "native", "mcp"]),
            (["core/internal/infra/store/mcp_schema.sql"], "", ["protocol", "native", "mcp"]),
            (["desktop/internal/shell/shell.go", "desktop/internal/mcp/http.go"], "", ["protocol", "native", "mcp"]),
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
        workflow = ".github/workflows/package.yml"
        for secret in repo_rules.SENSITIVE_SECRETS:
            allowed = [
                f"{secret}: ${{{{ secrets.{secret} }}}}",
                f': "${{{secret}:?configure this secret}}"',
                f'    env.pop("{secret}", None)',
                f"export {secret}=${secret}",
            ]
            repo_rules.check_added_lines(workflow, allowed)
            rejected = (
                f"{secret}=local-disposable-value",
                f'printf "%s" "${secret}"',
                f'log.Printf("%s", os.Getenv("{secret}"))',
            )
            for line in rejected:
                with self.subTest(secret=secret, kind=line.split()[0]):
                    with self.assertRaises(repo_rules.RuleError) as caught:
                        repo_rules.check_added_lines(workflow, [line])
                    self.assertNotIn("local-disposable-value", str(caught.exception))
        repo_rules.check_added_lines(workflow, ["python3 -m zipfile --create bundle.zip app/"])
        for line in ("apt-get install upx-ucl", 'tool = ["./upx.exe"]'):
            with self.assertRaisesRegex(repo_rules.RuleError, "executable packer"):
                repo_rules.check_added_lines(workflow, [line])
        repo_rules.check_added_lines("tools/build/build.py", ["# UPX is prohibited"])
        with self.assertRaises(repo_rules.RuleError):
            repo_rules.check_added_lines("tools/build/build.py", ["apt-get install upx-ucl"])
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
        Path(repo_rules.SIGNING_CERT).parent.mkdir(parents=True)
        Path(repo_rules.SIGNING_CERT).write_text(REPO_SIGNING_CERT, encoding="utf-8")
        self.write_version("1.0.0")
        Path("CHANGELOG.md").write_text(CURRENT, encoding="utf-8")
        self.base = self.commit()

    def write_version(self, version, public=None, changelog="../CHANGELOG.md"):
        Path(repo_rules.MYGO_CONFIG).parent.mkdir(parents=True, exist_ok=True)
        updates = {"publicKey": public or self.public}
        if changelog is not None:
            updates["changelog"] = changelog
        Path(repo_rules.MYGO_CONFIG).write_text(json.dumps({
            "version": version,
            "resources": ["../LICENSE", "../THIRD_PARTY_NOTICES.md"],
            "macos": {"signingIdentity": REPO_SIGNING_FP},
            "updates": updates,
        }), encoding="utf-8")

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

    def test_markdown_pairing_same_commit_sync_and_links(self):
        Path("docs").mkdir()
        Path("docs/guide.md").write_text("# Guide\n\nSee [Index](guide.md).\n", encoding="utf-8")
        head = self.commit()
        with self.assertRaisesRegex(repo_rules.RuleError, "same commit"):
            repo_rules.check_range(self.base, head)
        with self.assertRaisesRegex(repo_rules.RuleError, "bilingual counterpart"):
            repo_rules.check_markdown_tree(head)

        Path("docs/guide.zh.md").write_text("# 指南\n\n见 [缺失](missing.zh.md)。\n", encoding="utf-8")
        bad_link = self.commit()
        with self.assertRaisesRegex(repo_rules.RuleError, "broken relative link"):
            repo_rules.check_markdown_tree(bad_link)

        Path("docs/guide.zh.md").write_text("# 指南\n\n见 [英文](guide.md)。\n", encoding="utf-8")
        wrong_lang = self.commit()
        with self.assertRaisesRegex(repo_rules.RuleError, "English doc"):
            repo_rules.check_markdown_tree(wrong_lang)

        Path("docs/guide.md").write_text("# Guide\n\n[English](guide.md) | [简体中文](guide.zh.md)\n\nSee [Guide](guide.md).\n", encoding="utf-8")
        Path("docs/guide.zh.md").write_text("# 指南\n\n[English](guide.md) | [简体中文](guide.zh.md)\n\n见[指南](guide.zh.md)。\n", encoding="utf-8")
        ok = self.commit()
        repo_rules.check_markdown_tree(ok)

    def test_renaming_standalone_doc_passes_range_check(self):
        Path("internal/design/termtheme").mkdir(parents=True)
        Path("internal/design/termtheme/LICENSES.md").write_text("# Licenses\n\nMIT\n", encoding="utf-8")
        before = self.commit()
        Path("core/design/termtheme").mkdir(parents=True)
        Path("internal/design/termtheme/LICENSES.md").rename("core/design/termtheme/LICENSES.md")
        after = self.commit()
        repo_rules.check_range(before, after)

    def test_signing_cert_and_resources_are_checked(self):
        Path(repo_rules.SIGNING_CERT).parent.mkdir(parents=True, exist_ok=True)
        Path(repo_rules.SIGNING_CERT).write_text("-----BEGIN PRIVATE KEY-----\nfake\n-----END PRIVATE KEY-----\n", encoding="utf-8")
        Path(repo_rules.MYGO_CONFIG).write_text(json.dumps({
            "version": "1.0.0",
            "resources": ["../LICENSE", "../THIRD_PARTY_NOTICES.md"],
            "macos": {"signingIdentity": "0" * 40},
            "updates": {"publicKey": self.public},
        }), encoding="utf-8")
        bad = self.commit()
        with self.assertRaisesRegex(repo_rules.RuleError, "never a private key"):
            repo_rules.check_signing_and_resources(bad, repo_rules.mygo_config(bad))

        Path(repo_rules.MYGO_CONFIG).write_text(json.dumps({
            "version": "1.0.0",
            "resources": ["../LICENSE"],
            "updates": {"publicKey": self.public},
        }), encoding="utf-8")
        missing_res = self.commit()
        with self.assertRaisesRegex(repo_rules.RuleError, "THIRD_PARTY_NOTICES.md"):
            repo_rules.check_signing_and_resources(missing_res, repo_rules.mygo_config(missing_res))

        # Omitting resources or deleting signing cert + signingIdentity must fail closed.
        Path(repo_rules.SIGNING_CERT).unlink()
        Path(repo_rules.MYGO_CONFIG).write_text(json.dumps({
            "version": "1.0.0",
            "updates": {"publicKey": self.public},
        }), encoding="utf-8")
        stripped_res = self.commit()
        with self.assertRaisesRegex(repo_rules.RuleError, "THIRD_PARTY_NOTICES.md"):
            repo_rules.check_signing_and_resources(stripped_res, repo_rules.mygo_config(stripped_res))

        Path(repo_rules.MYGO_CONFIG).write_text(json.dumps({
            "version": "1.0.0",
            "resources": ["../LICENSE", "../THIRD_PARTY_NOTICES.md"],
            "updates": {"publicKey": self.public},
        }), encoding="utf-8")
        stripped_cert = self.commit()
        with self.assertRaisesRegex(repo_rules.RuleError, "missing for pinned macOS signingIdentity"):
            repo_rules.check_signing_and_resources(stripped_cert, repo_rules.mygo_config(stripped_cert))

    def test_updates_changelog_must_resolve_to_root_changelog(self):
        self.write_version("1.0.0", changelog=None)
        missing = self.commit()
        with self.assertRaisesRegex(repo_rules.RuleError, "must read release notes from CHANGELOG.md"):
            repo_rules.check_release(missing, "v1.0.0")
        self.write_version("1.0.0", changelog="CHANGELOG.md")
        wrong = self.commit()
        with self.assertRaisesRegex(repo_rules.RuleError, "must read release notes from CHANGELOG.md"):
            repo_rules.check_release(wrong, "v1.0.0")


if __name__ == "__main__":
    unittest.main()
