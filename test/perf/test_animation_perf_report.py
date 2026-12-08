import json
from pathlib import Path
import runpy
import tempfile
import unittest

from animation_perf_report import write_report


class AnimationPerfReportTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.directory = Path(temporary.name)

    def trace(self, name, presentations, not_shown=()):
        trace = self.directory / f"{name}.ndjson"
        callbacks = [
            {"submitted": timestamp - 0.004, "presented": timestamp, "extra": "ignored"}
            for timestamp in presentations
        ]
        callbacks += [{"submitted": timestamp, "presented": 0} for timestamp in not_shown]
        trace.write_text("".join(json.dumps(callback) + "\n" for callback in reversed(callbacks)), encoding="utf-8")
        return trace

    def test_workspace_probe_matches_desktop_sources(self):
        perf = runpy.run_path(Path(__file__).with_name("animation-perf.py"))
        native = perf["native_driver"]()
        desktop = perf["REPO"] / "internal/desktop"
        menu = desktop / "shell/zz_docker_integration_probe.go"
        probe = self.directory / "shell-menu.go"
        probe.write_text(native.PROBE_SOURCE)
        mapping = {str(menu): str(probe)}
        perf["add_workspace_animation_overlays"](native, self.directory, mapping)
        for source, overlay in mapping.items():
            with self.subTest(source=source):
                siblings = Path(source).parent.glob("*.go")
                owner = next(p for p in siblings if not p.name.endswith("_test.go"))
                package = next(line for line in owner.read_text().splitlines() if line.startswith("package "))
                self.assertIn(package, Path(overlay).read_text().splitlines())
        self.assertIn("toggleAnimationMonitorSamples()", Path(mapping[str(menu)]).read_text())

    def test_bounded_sample_can_measure_part_of_an_ongoing_animation(self):
        completed_windows = runpy.run_path(Path(__file__).with_name("animation-perf.py"))["completed_windows"]
        trace = self.trace("progress", [10.005 + index / 60 for index in range(25)])
        marker = {"windows": {"progress": [{"Start": 9.5, "End": 12}]}}
        observation = {"name": "Progress", "start": 10, "end": 10.5, "fps": 60,
                       "observation": "trigger", "frame_window": "progress"}
        runs = list(completed_windows([observation], marker, trace, 60, False))
        report = write_report(self.directory, {}, runs, [trace])
        measured = report["scenarios"][0]["repetitions"][0]
        self.assertEqual((measured["status"], measured["start"], measured["end"]), ("ok", 10, 10.5))

        runs = list(completed_windows([observation], {"windows": {}}, trace, 60, False))
        report = write_report(self.directory, {}, runs, [trace])
        invalid = report["scenarios"][0]["repetitions"][0]
        self.assertIn("never active", invalid["reason"])

    def test_clean_cadence_at_both_refresh_rates(self):
        trace60 = self.trace("60", [10 + index / 60 for index in range(6)])
        trace30 = self.trace("30", [10 + index / 30 for index in range(6)])
        runs = [
            {"name": "60 FPS", "start": 10, "end": 10.1, "fps": 60, "trace": trace60},
            {"name": "30 FPS", "start": 10, "end": 10.2, "fps": 30, "trace": trace30},
        ]
        output = self.directory / "baseline"
        report = write_report(output, {"revision": "abc123"}, runs, [trace60, trace30])

        self.assertEqual(report["status"], "ok")
        for scene, expected_interval in zip(report["scenarios"], (16.667, 33.333)):
            stats = scene["summary"]
            self.assertEqual(stats["frame_interval_ms"], {"p50": expected_interval, "p95": expected_interval, "worst": expected_interval})
            self.assertEqual(stats["submit_to_present_ms"]["worst"], 4)
            self.assertEqual(stats["display_opportunities"], 6)
            self.assertEqual(stats["missed_display_opportunities"], 0)

        self.assertEqual(json.loads((output / "report.json").read_text()), report)
        self.assertIn("abc123", (output / "report.md").read_text())

    def test_counts_interior_gaps_and_explicit_nonpresentation_separately(self):
        trace = self.trace("gaps", [10, 10.017, 10.067, 10.083, 10.117, 10.134], [10.032, 10.05, 10.14])
        report = write_report(self.directory, {}, [{"name": "Split", "start": 10, "end": 10.15, "fps": 60}], [trace])
        run = report["scenarios"][0]["repetitions"][0]

        self.assertEqual(run["status"], "ok")
        self.assertEqual(run["presented_frames"], 6)
        self.assertEqual(run["missed_display_opportunities"], 3)
        self.assertEqual(run["display_opportunities"], 9)
        self.assertEqual(run["max_consecutive_missed"], 2)
        self.assertEqual(run["submitted_not_shown"], 3)
        self.assertEqual(run["frame_interval_ms"]["worst"], 50)

    def test_trigger_counts_leading_delay_and_interior_gap_not_trailing_wait(self):
        times = [10 + index / 60 for index in (12, 13, 14, 16, 17)]
        trace = self.trace("trigger", [10.001] + times + [20.005 + index / 60 for index in (0, 1, 2, 3)])
        runs = [
            {"name": "Trigger", "start": 10, "end": 10.8, "fps": 60, "observation": "trigger", "min_span": 0.08},
            {"name": "Trigger", "start": 20, "end": 20.8, "fps": 60, "observation": "trigger", "min_span": 0.08},
        ]
        report = write_report(self.directory, {}, runs, [trace])
        scene = report["scenarios"][0]
        first, second = scene["repetitions"]

        self.assertEqual(first["first_present_delay_ms"], 200)
        self.assertEqual(first["missed_display_opportunities"], 1)
        self.assertEqual(scene["summary"]["valid_repetitions"], 1)
        self.assertEqual(second["status"], "invalid")
        self.assertIn("span", second["reason"])
        self.assertEqual(report["status"], "invalid")
        self.assertEqual(report["watch_ranking"], [])

    def test_missing_sparse_partial_and_malformed_traces_are_invalid(self):
        malformed = self.directory / "malformed.ndjson"
        malformed.write_text('{"submitted":7,"presented":6}\n', encoding="utf-8")
        sparse = self.trace("sparse", [10, 10.017, 10.017, 10.034])
        partial = self.trace("partial", [10 + index / 60 for index in range(12)])
        paths = [self.directory / "missing", sparse, partial, malformed]
        runs = [{"name": "Scroll", "start": 10, "end": 10.5, "fps": 60, "trace": trace} for trace in paths]
        report = write_report(self.directory, {}, runs, paths, failure="test recorder stopped")
        repetitions = report["scenarios"][0]["repetitions"]

        self.assertEqual(report["status"], "invalid")
        self.assertEqual(report["failure"], "test recorder stopped")
        self.assertEqual(len(report["trace_errors"]), 2)
        self.assertIn("Could not read", repetitions[0]["reason"])
        self.assertIn("Fewer than", repetitions[1]["reason"])
        self.assertIn("cover both edges", repetitions[2]["reason"])
        self.assertIn("line 1", repetitions[3]["reason"])
        self.assertIsNone(report["scenarios"][0]["summary"]["missed_display_opportunities"])

    def test_other_surface_cannot_fill_a_missed_refresh(self):
        trace = self.trace("main-window", [10 + index / 60 for index in (0, 1, 3, 4, 5)])
        with trace.open("a", encoding="utf-8") as stream:
            stream.write(json.dumps({"submitted": 10.03, "presented": 10 + 2 / 60, "surface": 2}) + "\n")
        run = {"name": "Pane", "start": 10, "end": 10.1, "fps": 60}
        report = write_report(self.directory, {}, [run], [trace])
        observed = report["scenarios"][0]["repetitions"][0]
        self.assertEqual(observed["missed_display_opportunities"], 1)
        self.assertEqual(observed["other_surfaces"], 1)

    def test_unchanged_renders_are_separate_from_submissions_and_cadence(self):
        trace = self.trace("unchanged", [10.01, 10.027, 10.060, 10.077, 10.093], [10.04])
        run = {"name": "Progress", "start": 10, "end": 10.1, "fps": 60}
        legacy = write_report(self.directory, {}, [run], [trace])
        self.assertIsNone(legacy["scenarios"][0]["repetitions"][0]["unchanged_frames"])

        sidecar = trace.with_suffix(".ndjson.unchanged.json")
        sidecar.write_text(json.dumps([
            {"at": 10, "surface": 1},
            {"at": 10.045, "surface": 1},
            {"at": 10.055, "surface": 2},
            {"at": 10.1, "surface": 1},
        ]), encoding="utf-8")
        report = write_report(self.directory, {}, [run], [trace])
        scene = report["scenarios"][0]
        for stats in (scene["repetitions"][0], scene["summary"]):
            self.assertEqual(stats["unchanged_frames"], 2)
            self.assertEqual(stats["submitted_frames"], 6)
            self.assertEqual(stats["submitted_and_shown"], 5)
            self.assertEqual(stats["submitted_not_shown"], 1)
            self.assertEqual(stats["presented_frames"], 5)
            self.assertEqual(stats["missed_display_opportunities"], 1)
        self.assertIn("Unchanged renders were 2.", (self.directory / "report.md").read_text())

        sidecar.write_text('[{"at":10.01,"surface":0}]', encoding="utf-8")
        malformed = write_report(self.directory, {}, [run], [trace])
        self.assertEqual(malformed["status"], "invalid")
        self.assertIn("invalid timestamp or surface", malformed["scenarios"][0]["repetitions"][0]["reason"])

    def test_latency_accepts_one_post_trigger_presentation_without_cadence_claims(self):
        trace = self.trace("latency", [10.001, 10.030] + [20 + index / 60 for index in range(6)], [9.99, 10.01])
        runs = [
            {"name": "Drop", "start": 10, "end": 10.2, "fps": 60, "observation": "latency"},
            {"name": "Animate", "start": 20, "end": 20.1, "fps": 60},
        ]
        metadata = {"machine": "test machine", "os": "test OS", "display": {"refresh_hz": 60}}
        baseline = self.directory / "baseline"
        write_report(baseline, metadata, runs, [trace])
        report = write_report(self.directory, metadata, runs, [trace], baseline=baseline)
        latency, cadence = report["scenarios"]
        observed = latency["repetitions"][0]

        self.assertEqual(report["status"], "ok")
        self.assertEqual(latency["summary"]["valid_repetitions"], 1)
        self.assertEqual(latency["summary"]["cadence_repetitions"], 0)
        self.assertEqual(observed["presented_frames"], 1)
        self.assertEqual(observed["first_present_delay_ms"], 30)
        self.assertEqual(observed["submitted_not_shown"], 1)
        self.assertNotIn("frame_interval_ms", observed)
        self.assertIsNone(latency["summary"]["display_opportunities"])
        self.assertEqual(cadence["summary"]["display_opportunities"], 6)
        self.assertEqual(report["watch_ranking"], ["Animate"])
        self.assertEqual(report["comparison"]["status"], "ok")
        latency_comparison, cadence_comparison = report["comparison"]["scenarios"]
        self.assertEqual(latency_comparison["name"], "Drop")
        self.assertEqual(latency_comparison["p50_first_present_change_ms"], 0)
        self.assertIsNone(latency_comparison["missed_display_rate_change_pp"])
        self.assertIsNone(latency_comparison["max_consecutive_missed_change"])
        self.assertIsNone(latency_comparison["p95_frame_interval_change_ms"])
        self.assertEqual(cadence_comparison["name"], "Animate")
        self.assertIn("| Drop | — | — | — | +0.000 |", (self.directory / "report.md").read_text())

        no_positive = write_report(self.directory, metadata, [{**runs[0], "end": 10.015}], [trace])
        self.assertEqual(no_positive["status"], "invalid")
        self.assertIn("No qualifying", no_positive["scenarios"][0]["repetitions"][0]["reason"])

    def test_latency_requires_a_presented_main_window_frame_with_the_target(self):
        marker = "transfer-row:target.bin"
        trace = self.trace("target", [10.012, 10.02])
        with trace.open("a", encoding="utf-8") as stream:
            for submitted, presented, surface in ((9.99, 10.015, 1), (10.02, 0, 1),
                                                  (10.025, 10.034, 2), (10.04, 10.068, 1)):
                stream.write(json.dumps(dict(submitted=submitted, presented=presented, surface=surface,
                                             markers=[marker])) + "\n")
        run = dict(name="Drop", start=10, end=10.2, fps=60, observation="latency", presentation_marker=marker)
        metadata = {"machine": "test machine", "os": "test OS", "display": {"refresh_hz": 60}}
        baseline = self.directory / "baseline"
        write_report(baseline, metadata, [run], [trace])
        report = write_report(self.directory, metadata, [run], [trace], baseline=baseline)
        measured = report["scenarios"][0]["repetitions"][0]
        self.assertEqual(measured["first_present_delay_ms"], 68)
        self.assertEqual(measured["target_presented_frames"], 1)
        self.assertEqual(report["comparison"]["status"], "ok")
        self.assertEqual(report["comparison"]["scenarios"][0]["name"], "Drop")

        invalid = write_report(self.directory, metadata, [{**run, "end": 10.05}], [trace])
        self.assertEqual(invalid["status"], "invalid")
        self.assertIn("No qualifying", invalid["scenarios"][0]["repetitions"][0]["reason"])

        legacy = write_report(self.directory, metadata, [{**run, "presentation_marker": None}], [trace],
                              baseline=baseline)
        self.assertEqual(legacy["comparison"]["status"], "unavailable")

    def test_baseline_comparison_requires_matching_display_and_target_fps(self):
        baseline = self.directory / "baseline"
        trace_before = self.trace("clean", [10 + index / 60 for index in range(6)])
        trace_after = self.trace("miss", [10.005 + index / 60 for index in (0, 1, 3, 4, 5)])
        metadata = {"machine": "test machine", "os": "test OS", "display": {"refresh_hz": 60}}
        run = {"name": "Pane", "start": 10, "end": 10.1, "fps": 60}
        write_report(baseline, metadata, [run], [trace_before])
        after = write_report(self.directory, metadata, [run], [trace_after], baseline=baseline)
        different_display = write_report(self.directory, {**metadata, "display": {"refresh_hz": 120}}, [run],
                                         [trace_after], baseline=baseline)
        different_fps = write_report(self.directory, metadata, [{**run, "fps": 30}], [trace_after], baseline=baseline)

        self.assertEqual(after["comparison"]["status"], "ok")
        self.assertEqual(after["comparison"]["scenarios"][0]["missed_display_rate_change_pp"], 16.667)
        self.assertEqual(after["comparison"]["scenarios"][0]["max_consecutive_missed_change"], 1)
        self.assertEqual(after["comparison"]["scenarios"][0]["p50_first_present_change_ms"], 5)
        self.assertIn("display", different_display["comparison"]["reason"])
        self.assertIn("target FPS", different_fps["comparison"]["reason"])

        old_path = baseline / "report.json"
        old = json.loads(old_path.read_text())
        del old["scenarios"][0]["summary"]["first_present_delay_ms"]
        old_path.write_text(json.dumps(old), encoding="utf-8")
        legacy = write_report(self.directory, metadata, [run], [trace_after], baseline=baseline)
        self.assertEqual(legacy["comparison"]["status"], "ok")
        self.assertIsNone(legacy["comparison"]["scenarios"][0]["p50_first_present_change_ms"])

    def test_baseline_ignores_stale_cadence_when_opportunities_are_unavailable(self):
        baseline = self.directory / "baseline"
        trace = self.trace("cadence", [10.002 + index / 60 for index in range(6)])
        metadata = {"machine": "test machine", "os": "test OS", "display": {"refresh_hz": 60}}
        run = {"name": "Pane", "start": 10, "end": 10.1, "fps": 60}
        old = write_report(baseline, metadata, [run], [trace])
        summary = old["scenarios"][0]["summary"]
        self.assertIsNotNone(summary["missed_display_rate"])
        summary["display_opportunities"] = None
        (baseline / "report.json").write_text(json.dumps(old), encoding="utf-8")

        report = write_report(self.directory, metadata, [run], [trace], baseline=baseline)
        self.assertEqual(report["comparison"]["status"], "ok")
        scene = report["comparison"]["scenarios"][0]
        self.assertEqual(scene["p50_first_present_change_ms"], 0)
        self.assertIsNone(scene["missed_display_rate_change_pp"])
        self.assertIsNone(scene["max_consecutive_missed_change"])
        self.assertIsNone(scene["p95_frame_interval_change_ms"])


if __name__ == "__main__":
    unittest.main()
