from contextlib import redirect_stdout
from io import StringIO
from pathlib import Path
import subprocess
import sys
import unittest
from unittest.mock import Mock, call, patch

import gate


class FixtureCleanupTests(unittest.TestCase):
    def test_cleans_containers_created_before_startup_failed(self):
        ssh = {"address": "127.0.0.1:12345", "directory": "/tmp/fixture"}
        for successful in ([], [ssh]):
            with self.subTest(successful_starts=len(successful)):
                with (
                    patch.object(gate.secrets, "token_hex", return_value="test-run"),
                    patch.object(gate, "start_fixture", side_effect=[*successful, RuntimeError("fixture did not start")]) as start,
                    patch.object(gate.subprocess, "run") as run,
                ):
                    run.return_value.stdout = "fixture-container\n"
                    with self.assertRaisesRegex(RuntimeError, "fixture did not start"):
                        with gate.fixtures(("ftp",)):
                            self.fail("a failed fixture was yielded")
                    self.assertEqual([item.args[1]["BURROW_INTEGRATION_RUN_ID"] for item in start.call_args_list],
                                     ["test-run"] * (len(successful) + 1))
                    run.assert_has_calls([
                        call(["docker", "ps", "--all", "--quiet", "--filter", "label=dev.burrow.integration.run=test-run"],
                             stdout=subprocess.PIPE, text=True, check=True),
                        call(["docker", "rm", "--force", "fixture-container"], stdout=subprocess.DEVNULL, check=True),
                    ])


class NativeTemplateTests(unittest.TestCase):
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
    def test_range_runs_required_layers_in_sequence(self):
        layers = {name: Mock() for name in ("protocol", "native", "mcp")}
        sequence = Mock()
        for name, layer in layers.items():
            sequence.attach_mock(layer, name)
        paths = ["internal/desktop/app.go", "internal/mcpserver/tools.go"]
        with (
            patch.object(sys, "argv", ["gate.py", "--base", "base"]),
            patch.object(gate, "LAYERS", layers),
            patch.object(gate.repo_rules, "revision", side_effect=["head", "base"]),
            patch.object(gate.repo_rules, "changed_paths", return_value=paths),
            patch.object(gate.repo_rules, "check_range") as history,
            patch.object(gate, "standard_checks") as standard,
            patch.object(gate, "require_clean_head") as clean,
            redirect_stdout(output := StringIO()),
        ):
            sequence.attach_mock(history, "history")
            sequence.attach_mock(standard, "standard")
            sequence.attach_mock(clean, "clean")
            gate.main()
        self.assertEqual(sequence.mock_calls, [call.clean("head"), call.history("base", "head"),
                                               call.standard("base", "head", paths), call.clean("head"),
                                               call.protocol(), call.native(), call.mcp(), call.clean("head")])
        self.assertIn("keyboard focus", output.getvalue())

    def test_plan_does_not_require_or_change_clean_checkout(self):
        with (
            patch.object(gate.repo_rules, "revision", side_effect=["head", "base"]),
            patch.object(gate.repo_rules, "changed_paths", return_value=["internal/mcpserver/tools.go"]),
            patch.object(gate, "require_clean_head") as clean,
            patch.object(gate, "standard_checks") as standard,
            redirect_stdout(StringIO()),
        ):
            self.assertEqual(gate.gate_range("base", "", True), ([], None))
        clean.assert_not_called()
        standard.assert_not_called()


if __name__ == "__main__":
    unittest.main()
