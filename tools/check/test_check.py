from contextlib import redirect_stdout
from io import StringIO
import subprocess
import unittest
from unittest.mock import patch

import check


class StagedChecksTests(unittest.TestCase):
    def test_rejects_unformatted_staged_go_blob(self):
        gofmt_result = subprocess.CompletedProcess(["gofmt"], 0, stdout=b"package p\n", stderr=b"")
        with (
            patch.object(check, "staged_paths", side_effect=[["a.go"], ["a.go"]]),
            patch.object(check.subprocess, "run", side_effect=[
                subprocess.CompletedProcess(["git"], 0),
                gofmt_result,
            ]),
            patch.object(check, "staged_blob", return_value=b"package  p\n"),
        ):
            with self.assertRaisesRegex(check.CheckError, "staged Go files need gofmt"):
                check.check_staged()

    def test_rejects_staged_python_syntax_error(self):
        with (
            patch.object(check, "staged_paths", side_effect=[["tools/check/bad.py"], ["tools/check/bad.py"]]),
            patch.object(check.subprocess, "run", return_value=subprocess.CompletedProcess(["git"], 0)),
            patch.object(check, "staged_blob", return_value=b"def broken(:\n"),
        ):
            with self.assertRaisesRegex(check.CheckError, "Python syntax error in tools/check/bad.py"):
                check.check_staged()

    def test_rejects_missing_bilingual_doc_counterpart(self):
        with (
            patch.object(check, "staged_paths", side_effect=[["docs/mcp.md"], ["docs/mcp.md"]]),
            patch.object(check.subprocess, "run", return_value=subprocess.CompletedProcess(["git"], 0)),
            patch.object(check, "staged_renamed_standalone", return_value=set()),
        ):
            with self.assertRaisesRegex(check.CheckError, r"docs/mcp\.md.*docs/mcp\.zh\.md"):
                check.check_staged()

    def test_rejects_mygo_version_bump_without_changelog(self):
        with (
            patch.object(check, "staged_paths", side_effect=[["desktop/mygo.json"], ["desktop/mygo.json"]]),
            patch.object(check.subprocess, "run", return_value=subprocess.CompletedProcess(["git"], 0)),
            patch.object(check, "staged_blob", return_value=b'{"version":"0.1.20"}'),
            patch.object(check.repo_rules, "mygo_config_blob", return_value=("desktop/mygo.json", b'{"version":"0.1.19"}')),
        ):
            with self.assertRaisesRegex(check.CheckError, "CHANGELOG.md"):
                check.check_staged()


class PrePushAndPackageSelectionTests(unittest.TestCase):
    def test_parse_pre_push_updates_skips_deletions(self):
        lines = [
            f"(delete) {check.ZERO_OID} refs/heads/old {'a' * 40}\n",
            f"refs/heads/main {'b' * 40} refs/heads/main {'c' * 40}\n",
            f"refs/tags/v0.1.20 {'d' * 40} refs/tags/v0.1.20 {check.ZERO_OID}\n",
        ]
        self.assertEqual(
            check.parse_pre_push_updates(lines),
            [
                ("refs/heads/main", "b" * 40, "refs/heads/main", "c" * 40),
                ("refs/tags/v0.1.20", "d" * 40, "refs/tags/v0.1.20", check.ZERO_OID),
            ],
        )

    def test_pre_push_delete_only_returns_immediately(self):
        with (
            patch.object(check.sys, "stdin", StringIO(f"(delete) {check.ZERO_OID} refs/heads/old {'a' * 40}\n")),
            patch.object(check.repo_rules, "check_range") as check_range,
            patch.object(check, "check_gofmt_all") as gofmt_all,
        ):
            check.run_checks(full=False, base_ref=None, head_ref="HEAD", pre_push=True)
        check_range.assert_not_called()
        gofmt_all.assert_not_called()

    def test_changed_go_packages_maps_dirs_and_adds_root(self):
        paths = [
            "core/design/theme/theme.go",
            "desktop/internal/uikit/form_control_test.go",
            "docs/mcp.md",
        ]
        default_pkgs = {
            "core": {".", "./design/theme"},
            "desktop": {".", "./internal/uikit"},
        }
        with patch.object(check, "default_go_packages", side_effect=lambda mod: default_pkgs[mod]):
            self.assertEqual(
                check.changed_go_packages(paths),
                {
                    "core": [".", "./design/theme"],
                    "desktop": [".", "./internal/uikit"],
                },
            )

    def test_changed_go_packages_skips_build_tag_only_dirs(self):
        paths = [
            "core/testkit/jumpserver/site.go",
            "core/test/remote_p0/login_test.go",
        ]
        with patch.object(check, "default_go_packages", return_value={".", "./testkit"}):
            self.assertEqual(
                check.changed_go_packages(paths),
                {"core": ["."]},
            )

    def test_default_go_packages_parses_go_list_dirs(self):
        mod_dir = check.REPO / "core"
        stdout = f"{mod_dir}\n{mod_dir / 'design' / 'theme'}\n"
        result = subprocess.CompletedProcess(["go", "list"], 0, stdout=stdout, stderr="")
        with patch.object(check.subprocess, "run", return_value=result) as run_mock:
            self.assertEqual(check.default_go_packages("core"), {".", "./design/theme"})
        args = run_mock.call_args[0][0]
        self.assertEqual(args, ["go", "list", "-find", "-f", "{{.Dir}}", "./..."])

    def test_fast_mode_skips_go_when_only_docs_or_scripts_changed(self):
        with patch.object(check, "run") as run_cmd, redirect_stdout(StringIO()):
            check.check_go(full=False, paths=["README.md", "README.zh.md", "tools/check/check.py"])
        run_cmd.assert_not_called()

    def test_full_mode_runs_race_and_english_locale_suites(self):
        seen = []

        def fake_run(args, *, env=None, quiet=False, cwd=None):
            seen.append((args, env.get("MYGO_LOCALE") if env else None, cwd.name if cwd else None))

        with patch.object(check, "run", side_effect=fake_run), redirect_stdout(StringIO()):
            check.check_go(full=True, paths=["README.md"])

        self.assertIn((["go", "mod", "verify"], None, "core"), seen)
        self.assertIn((["go", "mod", "verify"], None, "desktop"), seen)
        self.assertIn((["go", "test", "-race", "-timeout=10m", "./..."], None, "core"), seen)
        self.assertIn((["go", "test", "-race", "-timeout=10m", "./..."], None, "desktop"), seen)
        self.assertIn((["go", "test", "-timeout=10m", "./..."], "en", "desktop"), seen)

    def test_cross_targets_exclude_host_and_cover_all_other_platforms(self):
        with patch.object(check, "host_target", return_value=("darwin", "arm64")):
            self.assertEqual(
                check.cross_targets(),
                (
                    ("darwin", "amd64"),
                    ("windows", "amd64"),
                    ("windows", "arm64"),
                    ("linux", "amd64"),
                    ("linux", "arm64"),
                ),
            )


if __name__ == "__main__":
    unittest.main()
