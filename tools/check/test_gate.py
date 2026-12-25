from contextlib import redirect_stdout
from io import StringIO
from pathlib import Path
import json
import tempfile
import sys
import unittest
from unittest.mock import Mock, patch

import gate


class NativeTemplateTests(unittest.TestCase):
    def test_perf_scratch_is_forwarded_to_fixture_manager(self):
        with patch.object(gate.docker_fixtures, "fixtures") as fixtures:
            scratch = Path("perf-run")
            gate.fixtures(("ftp",), scratch=scratch)
            self.assertEqual(fixtures.call_args.kwargs["scratch"], scratch)

    def test_selects_the_bundle_built_for_the_go_host(self):
        for arch in ("amd64", "arm64"):
            with self.subTest(arch=arch):
                relative = Path(f"darwin-{arch}/Burrow.app")

                def build(command, **_):
                    output = Path(command[command.index("-o") + 1])
                    (output / relative).mkdir(parents=True)

                with (
                    patch.object(gate.subprocess, "check_output", return_value=arch + "\n") as host_arch,
                    patch.object(gate.subprocess, "run", side_effect=build),
                ):
                    self.assertEqual(gate.macos_template_path(), gate.REPO / "build" / relative)
                    with gate.build_template() as template:
                        self.assertEqual(Path(template).parts[-2:], relative.parts)
                        self.assertTrue(Path(template).is_dir())
                self.assertEqual(host_arch.call_args.args, (["go", "env", "GOHOSTARCH"],))


class CommitGateTests(unittest.TestCase):
    def test_affected_background_and_foreground_are_separate(self):
        layers = gate.affected_layers(["desktop/internal/views/ssh/terminal.go"], "")
        self.assertEqual(gate.selection([], layers, "darwin"), list(gate.BACKGROUND))
        self.assertEqual(gate.selection(["foreground"], layers, "darwin"), ["native", "perf"])
        self.assertEqual(gate.selection(["core"], None, "linux"), ["core"])
        self.assertEqual(gate.affected_layers(["README.md"], ""), [])
        self.assertEqual(gate.affected_layers([], "v1.0.1"), list(gate.ALL_LAYERS))
        with self.assertRaisesRegex(ValueError, "invalid background"):
            gate.selection(["background", "native"], None, "darwin")
        with self.assertRaisesRegex(ValueError, "macOS required"):
            gate.selection(["foreground"], None, "linux")

    def test_range_verifies_checkout_before_and_after_layers(self):
        sequence = Mock()
        with (
            tempfile.TemporaryDirectory() as temp,
            patch.object(gate, "REPO", Path(temp)),
            patch.object(gate.repo_rules, "git", return_value=b""),
            patch.object(gate, "check_range", sequence.validate),
            patch.object(gate, "run_layer", return_value=1) as run,
            patch.object(gate, "require_clean_head", sequence.clean),
            redirect_stdout(StringIO()),
        ):
            sequence.attach_mock(run, "run")
            gate.execute(["core", "mygo"], ["native"], "head", base="base", paths=["main.go"])
        self.assertEqual([item[0] for item in sequence.mock_calls], ["validate", "run", "run", "clean"])
        sequence.clean.assert_called_once_with("head")

    def test_plan_never_needs_docker_or_a_clean_checkout(self):
        with (
            patch.object(sys, "argv", ["gate.py", "--base", "base", "--plan"]),
            patch.object(gate.repo_rules, "revision", side_effect=["head", "base"]),
            patch.object(gate.repo_rules, "changed_paths", return_value=["desktop/internal/mcp/http.go"]),
            patch.object(gate, "execute") as execute,
            redirect_stdout(StringIO()) as output,
        ):
            gate.main()
            execute.assert_not_called()
            self.assertIn("Not run: native, mcp", output.getvalue())

    def test_failed_run_keeps_remaining_layers_unexecuted(self):
        with (
            tempfile.TemporaryDirectory() as temp,
            patch.object(gate, "REPO", Path(temp)),
            patch.object(gate.repo_rules, "git", return_value=b""),
            patch.object(gate, "run_layer", side_effect=[2, RuntimeError("failed")]),
            redirect_stdout(StringIO()),
        ):
            with self.assertRaisesRegex(RuntimeError, "failed"):
                gate.execute(["core", "protocol", "mygo"], ["native"], "head")
            report = json.loads(next(Path(temp).rglob("result.json")).read_text())
            self.assertEqual(report["status"], "failed")
            self.assertEqual(report["deferred"], ["native"])
            self.assertEqual([v["status"] for v in report["layers"].values()], ["passed", "failed", "not-run"])

    def test_empty_or_skipped_integration_cannot_pass(self):
        for actions in ([], ["skip"], ["pass", "skip"], ["fail"]):
            with patch.object(gate.subprocess, "Popen") as popen, redirect_stdout(StringIO()):
                process = popen.return_value.__enter__.return_value
                process.returncode = 0
                process.stdout = [json.dumps({"Action": kind, "Package": "pkg", "Test": "TestA"}) for kind in actions]
                with self.assertRaises(RuntimeError):
                    gate.go_tests(["./pkg"], integration=True)

    def test_mesh_requires_every_separate_fixture_and_no_skips(self):
        passed = [f"--- PASS: {name} (0.5s)\n" for name in sorted(gate.MESH_CASES)]
        with (
            patch.object(gate.sys, "platform", "darwin"),
            patch.object(gate.subprocess, "run") as run,
            redirect_stdout(StringIO()),
        ):
            run.return_value.stdout = "".join(passed)
            self.assertEqual(gate.mesh_protocol(Path(__file__)), 3)
            self.assertIn("--zt-loopback", run.call_args.args[0])
            for malformed in (passed[1:], passed + [passed[0]], passed + ["    --- SKIP: TestEmbeddedMesh/login"]):
                run.return_value.stdout = "".join(malformed)
                with self.assertRaisesRegex(RuntimeError, "incomplete or skipped"):
                    gate.mesh_protocol(Path(__file__))

    def test_protocol_counts_both_docker_and_mesh(self):
        cases = [*sorted(gate.MESH_CASES), "TestGatewayIntegration"]
        with (
            tempfile.TemporaryDirectory() as tmp,
            patch.object(gate, "REPO", Path(tmp)),
            patch.object(gate, "integration_files") as files,
            patch.object(gate, "mesh_protocol", return_value=3),
            patch.object(gate, "fixtures"),
            patch.object(gate, "go_tests", return_value=1) as go_tests,
        ):
            (Path(tmp) / "core").mkdir()
            source = Path(tmp) / "core/gateway_test.go"
            source.write_text("".join(f"func {case}(t *testing.T) {{}}\n" for case in cases))
            files.side_effect = [{source}, set(), {source}, set()]
            self.assertEqual(gate.protocol(None, zt_loopback=source), 4)
            self.assertEqual(go_tests.call_args.args[0][0], "-run=^(TestGatewayIntegration)$")
            go_tests.return_value = 0
            with self.assertRaisesRegex(RuntimeError, "ran 3 of 4"):
                gate.protocol(None, zt_loopback=source)

    def test_go_counts_statements_and_excludes_generated_and_harness_code(self):
        with tempfile.TemporaryDirectory() as folder, redirect_stdout(StringIO()):
            profile = Path(folder) / "shared.cover"
            profile.write_text("""mode: atomic
example/Burrow/internal/app/service.go:10.1,10.50 3 1
example/Burrow/internal/app/service.go:11.1,12.10 2 0
example/Burrow/internal/app/catalog_gen.go:1.2,2.10 90 1
example/Burrow/test/architecture/fixture.go:1.1,5.1 100 0
""")
            gate.gate_metrics.go_coverage(profile)
            result = json.loads((profile.parent / "coverage.json").read_text())["shared"]
            self.assertEqual(result["unit"], "statements")
            self.assertEqual((result["total"], result["percent"]), (5, 60))
            self.assertEqual(list(result["files"]), ["internal/app/service.go"])


if __name__ == "__main__":
    unittest.main()
