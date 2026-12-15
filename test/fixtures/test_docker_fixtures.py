from contextlib import redirect_stdout
from io import StringIO
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import call, patch

import docker_fixtures


class FixtureLifecycleTests(unittest.TestCase):
    def test_start_ssh_cleans_its_own_directory_when_setup_fails(self):
        with tempfile.TemporaryDirectory() as parent, patch.object(
            docker_fixtures, "_prepare_ssh", side_effect=RuntimeError("build failed")
        ):
            with self.assertRaisesRegex(RuntimeError, "build failed"):
                docker_fixtures.start_ssh(scratch=parent)
            self.assertEqual(list(Path(parent).iterdir()), [])

    def test_normalize_kinds_deduplicates_and_rejects_unknown(self):
        self.assertEqual(
            docker_fixtures.normalize_kinds(["ssh,ftp", "gateways,ftp", "ftps_implicit"]),
            ["ftp", "gateways", "ftps_implicit"],
        )
        with self.assertRaisesRegex(ValueError, "unknown fixture kind"):
            docker_fixtures.normalize_kinds(["bogus"])

    def test_cleans_containers_and_dir_when_startup_fails_midway(self):
        with tempfile.TemporaryDirectory() as parent:
            fixture_dir = Path(parent) / "burrow-integration-test"
            fixture_dir.mkdir()
            ssh = {"address": "127.0.0.1:12345", "directory": str(fixture_dir)}
            for successful in ([], [ssh]):
                fixture_dir.mkdir(exist_ok=True)
                with self.subTest(successful_starts=len(successful)):
                    with (
                        patch.object(docker_fixtures.secrets, "token_hex", return_value="test-run"),
                        patch.object(docker_fixtures, "start_fixture",
                                     side_effect=[*successful, RuntimeError("fixture did not start")]) as start,
                        patch.object(docker_fixtures.subprocess, "run") as run,
                    ):
                        run.return_value.stdout = "fixture-container\n"
                        with self.assertRaisesRegex(RuntimeError, "fixture did not start"):
                            with docker_fixtures.fixtures(("ftp",), announce=False):
                                self.fail("a failed fixture was yielded")
                        self.assertEqual(
                            [item.args[1]["BURROW_INTEGRATION_RUN_ID"] for item in start.call_args_list],
                            ["test-run"] * (len(successful) + 1),
                        )
                        run.assert_has_calls([
                            call(["docker", "ps", "--all", "--quiet", "--filter", "label=dev.burrow.integration.run=test-run"],
                                 stdout=subprocess.PIPE, text=True, check=True),
                            call(["docker", "rm", "--force", "fixture-container"], stdout=subprocess.DEVNULL, check=True),
                        ])
                        if successful:
                            self.assertFalse(fixture_dir.exists())

    def test_start_set_writes_manifest_and_cleanup_dir_tears_down(self):
        with tempfile.TemporaryDirectory() as parent:
            fixture_dir = Path(parent) / "burrow-integration-run"
            fixture_dir.mkdir()
            ssh = {"container": "burrow-integration-aaaa", "address": "127.0.0.1:22022",
                   "directory": str(fixture_dir), "user": "burrow"}
            ftp = {"container": "burrow-ftp-integration-bbbb", "address": "127.0.0.1:21021",
                   "directory": str(fixture_dir), "user": "burrow", "passive": [40000, 40063]}
            with (
                patch.object(docker_fixtures.secrets, "token_hex", return_value="run-abc"),
                patch.object(docker_fixtures, "start_fixture", side_effect=[ssh, ftp]),
            ):
                manifest, env = docker_fixtures.start_set(("ftp",), env={})
            self.assertEqual(manifest["run_id"], "run-abc")
            self.assertEqual(manifest["kinds"], ["ssh", "ftp"])
            self.assertEqual(env["BURROW_TEST_ADDRESS"], "127.0.0.1:22022")
            self.assertEqual(env["BURROW_FTP_ADDRESS"], "127.0.0.1:21021")
            stored = json.loads((fixture_dir / docker_fixtures.MANIFEST_NAME).read_text(encoding="utf-8"))
            self.assertEqual(stored["run_id"], "run-abc")

            with patch.object(docker_fixtures.subprocess, "run") as run:
                run.return_value.stdout = "cid-1\ncid-2\n"
                run_id, removed = docker_fixtures.cleanup_dir(fixture_dir)
            self.assertEqual(run_id, "run-abc")
            self.assertEqual(removed, ["cid-1", "cid-2"])
            self.assertFalse(fixture_dir.exists())

    def test_cleanup_dir_refuses_unmanaged_directory(self):
        with tempfile.TemporaryDirectory() as parent:
            with self.assertRaisesRegex(RuntimeError, "unmanaged directory"):
                docker_fixtures.cleanup_dir(parent)
            self.assertTrue(Path(parent).is_dir())


class FixtureCLITests(unittest.TestCase):
    def test_up_shell_prints_exports(self):
        manifest = {
            "run_id": "run-123",
            "directory": "/private/tmp/burrow-integration-x",
            "env": {
                "BURROW_INTEGRATION_RUN_ID": "run-123",
                "BURROW_TEST_DIR": "/private/tmp/burrow-integration-x",
                "BURROW_TEST_ADDRESS": "127.0.0.1:2222",
            },
        }
        with (
            patch.object(docker_fixtures, "start_set", return_value=(manifest, manifest["env"])) as start_set,
            redirect_stdout(out := StringIO()),
        ):
            code = docker_fixtures.main(["up", "--with", "ftp,gateways", "--shell"])
        self.assertEqual(code, 0)
        start_set.assert_called_once_with(["ftp", "gateways"], scratch=None)
        self.assertIn("export BURROW_TEST_ADDRESS=127.0.0.1:2222", out.getvalue())

    def test_down_all_removes_all_integration_containers(self):
        with (
            patch.object(docker_fixtures, "cleanup_containers", return_value=["c1", "c2"]) as cleanup,
            redirect_stdout(out := StringIO()),
        ):
            code = docker_fixtures.main(["down", "--all"])
        self.assertEqual(code, 0)
        cleanup.assert_called_once_with()
        self.assertEqual(json.loads(out.getvalue()), {"scope": "all", "removed": ["c1", "c2"]})

    def test_run_injects_env_and_forwards_exit_code(self):
        fake_env = dict(os.environ, BURROW_TEST_DIR="/tmp/fake-dir", BURROW_TEST_ADDRESS="127.0.0.1:2200")
        with (
            patch.object(docker_fixtures, "fixtures") as fixtures_cm,
            patch.object(docker_fixtures.subprocess, "Popen") as popen,
        ):
            fixtures_cm.return_value.__enter__.return_value = fake_env
            fixtures_cm.return_value.__exit__.return_value = False
            popen.return_value.wait.return_value = 7
            code = docker_fixtures.main(["run", "--quiet", "--with", "ftp", "--", "echo", "hi"])
        self.assertEqual(code, 7)
        fixtures_cm.assert_called_once_with(["ftp"], scratch=None, keep_fixtures=False, announce=False)
        self.assertEqual(popen.call_args.args[0], ["echo", "hi"])
        self.assertEqual(popen.call_args.kwargs["env"]["BURROW_TEST_ADDRESS"], "127.0.0.1:2200")

    def test_legacy_server_main_dispatches_and_validates(self):
        with (
            patch.object(docker_fixtures, "start_fixture", return_value={"address": "127.0.0.1:990"}) as start,
            redirect_stdout(out := StringIO()),
        ):
            code = docker_fixtures.legacy_server_main(["--ftps", "--implicit"])
        self.assertEqual(code, 0)
        self.assertEqual(start.call_args.args[0], "ftps_implicit")
        self.assertEqual(json.loads(out.getvalue()), {"address": "127.0.0.1:990"})


if __name__ == "__main__":
    unittest.main()
