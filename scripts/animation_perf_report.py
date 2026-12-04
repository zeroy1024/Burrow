"""Aggregate Metal drawable presentation timings by animation and repetition."""

from __future__ import annotations

from dataclasses import dataclass
import json
import math
from pathlib import Path


MIN_PRESENTATIONS = 4


@dataclass(frozen=True)
class Frame:
    submitted: float
    presented: float
    surface: int
    markers: tuple[str, ...]


@dataclass(frozen=True)
class Timing:
    gaps_ms: list[float]
    gaps_in_periods: list[float]
    latencies_ms: list[float]
    missed: list[int]


def number(value):
    if type(value) not in (int, float):
        return False
    try:
        return math.isfinite(value)
    except OverflowError:
        return False


def read_trace(path):
    frames = []
    with path.open(encoding="utf-8") as stream:
        for line_number, line in enumerate(stream, start=1):
            try:
                record = json.loads(line)
                submitted = record["submitted"]
                presented = record["presented"]
                surface = record.get("surface", 1)
                markers = record.get("markers", [])
                if not number(submitted) or not number(presented):
                    raise ValueError("submitted and presented must be finite timestamps")
                if submitted < 0 or presented < 0 or 0 < presented < submitted:
                    raise ValueError("invalid submission or presentation timestamp")
                if type(surface) is not int or surface < 1:
                    raise ValueError("invalid presentation surface")
                if not isinstance(markers, list) or not all(isinstance(marker, str) for marker in markers):
                    raise ValueError("presentation markers must be strings")
            except (TypeError, KeyError, ValueError) as exc:
                raise ValueError(f"line {line_number}: {exc}") from exc
            frames.append(Frame(submitted, presented, surface, tuple(markers)))
    return frames


def read_unchanged(path):
    try:
        records = json.loads(path.read_text(encoding="utf-8"))
    except FileNotFoundError:
        return None
    if not isinstance(records, list):
        raise ValueError("Expected an array of unchanged render events.")
    timestamps = []
    for index, record in enumerate(records, start=1):
        if not isinstance(record, dict):
            raise ValueError(f"Event {index} must be an object.")
        stamp, surface = record.get("at"), record.get("surface")
        if not number(stamp) or stamp < 0 or type(surface) is not int or surface < 1:
            raise ValueError(f"Event {index} has an invalid timestamp or surface.")
        if surface == 1:
            timestamps.append(stamp)
    return timestamps


def percentiles(samples):
    if not samples:
        return {"p50": None, "p95": None, "worst": None}
    ordered = sorted(samples)
    return {
        "p50": round(quantile(ordered, 0.50), 3),
        "p95": round(quantile(ordered, 0.95), 3),
        "worst": round(ordered[-1], 3),
    }


def quantile(ordered, fraction):
    index = fraction * (len(ordered) - 1)
    lower, upper = math.floor(index), math.ceil(index)
    return ordered[lower] + (ordered[upper] - ordered[lower]) * (index - lower)


def describe_timings(timings):
    gaps = [gap for timing in timings for gap in timing.gaps_ms]
    gaps_in_periods = [gap for timing in timings for gap in timing.gaps_in_periods]
    latencies = [latency for timing in timings for latency in timing.latencies_ms]
    missed = [gap for timing in timings for gap in timing.missed]
    # One observed presentation per interval, plus the first in each repetition.
    opportunities = len(gaps) + len(timings) + sum(missed)
    return {
        "frame_interval_ms": percentiles(gaps),
        "frame_interval_periods": percentiles(gaps_in_periods),
        "submit_to_present_ms": percentiles(latencies),
        "display_opportunities": opportunities if timings else None,
        "missed_display_opportunities": sum(missed) if timings else None,
        "missed_display_rate": round(sum(missed) / opportunities, 6) if timings else None,
        "max_consecutive_missed": max(missed) if timings else None,
    }


def measure_run(run, frames, trace_error, unchanged):
    observation = run.get("observation", "active")
    marker = run.get("presentation_marker")
    start, end, fps = (run.get(field) for field in ("start", "end", "fps"))
    min_span = run.get("min_span", 0)
    result = {"status": "invalid"}
    if not all(number(value) for value in (start, end, fps, min_span)):
        result["reason"] = "The timing window, target FPS and minimum span must be finite numbers."
        return result, None
    if not (0 <= start < end and fps > 0 and 0 <= min_span <= end - start):
        result["reason"] = "Invalid timing window, target FPS or minimum span."
        return result, None
    if observation not in ("active", "trigger", "latency"):
        result["reason"] = "Observation must be active, trigger or latency."
        return result, None
    if marker is not None and (observation != "latency" or not isinstance(marker, str) or not marker):
        result["reason"] = "A presentation target must be a nonempty marker on a latency observation."
        return result, None
    period = 1 / fps
    if not math.isfinite(period * 1000):
        result["reason"] = "Target FPS does not yield a finite period."
        return result, None
    result.update(start=start, end=end, fps=fps, observation=observation, min_span=min_span)
    if marker is not None:
        result["presentation_target"] = marker.partition(":")[0]
    if observation != "latency":
        result["expected_period_ms"] = round(period * 1000, 3)
    trace_error = trace_error or run.get("capture_error")
    if trace_error:
        result["reason"] = trace_error
        return result, None

    submissions = [frame for frame in frames if frame.surface == 1 and start <= frame.submitted < end]
    candidates = frames if observation == "active" else submissions
    presented = {
        frame.presented: frame for frame in candidates
        if frame.surface == 1 and frame.presented > 0 and start <= frame.presented < end
    }
    timestamps = sorted(presented)
    not_shown = sum(frame.presented == 0 for frame in submissions)
    result.update(
        submitted_frames=len(submissions),
        submitted_and_shown=len(submissions) - not_shown,
        submitted_not_shown=not_shown,
        presented_frames=len(timestamps),
        unchanged_frames=None if unchanged is None else sum(start <= stamp < end for stamp in unchanged),
        other_surfaces=len({frame.surface for frame in frames
                            if frame.surface != 1 and start <= frame.presented < end}),
    )
    first = timestamps[0] if timestamps else None
    if marker is not None:
        target_presentations = {
            frame.presented for frame in submissions
            if frame.presented > 0 and start <= frame.presented < end and marker in frame.markers
        }
        result["target_presented_frames"] = len(target_presentations)
        first = min(target_presentations, default=None)
    if first is not None:
        result["first_present_delay_ms"] = round((first - start) * 1000, 3)
    if observation == "latency":
        if first is not None:
            result["status"] = "ok"
        else:
            result["reason"] = ("No qualifying presentation showed the target action in the timing window."
                                if marker else "No qualifying post-trigger presentation in the timing window.")
        return result, None
    if timestamps:
        result["observed_span_ms"] = round((timestamps[-1] - timestamps[0]) * 1000, 3)
    if len(timestamps) < MIN_PRESENTATIONS:
        result["reason"] = f"Fewer than {MIN_PRESENTATIONS} distinct presentations in the timing window."
        return result, None
    span = timestamps[-1] - timestamps[0]
    if span < min_span and not math.isclose(span, min_span, abs_tol=1e-9):
        result["reason"] = f"Observed presentations span less than {min_span * 1000:g} ms."
        return result, None
    if observation == "active" and max(timestamps[0] - start, end - timestamps[-1]) > 2 * period:
        result["reason"] = "Presentation samples do not cover both edges of the active window."
        return result, None

    gaps = [right - left for left, right in zip(timestamps, timestamps[1:])]
    periods = [gap / period for gap in gaps]
    timing = Timing(
        gaps_ms=[gap * 1000 for gap in gaps],
        gaps_in_periods=periods,
        latencies_ms=[(timestamp - presented[timestamp].submitted) * 1000 for timestamp in timestamps],
        missed=[max(0, math.floor(gap + 0.5) - 1) for gap in periods],
    )
    result.update(status="ok", **describe_timings([timing]))
    return result, timing


def write_report(output: Path, metadata: dict, runs: list, traces: list[Path], failure: str | None = None,
                 *, baseline: Path | None = None) -> dict:
    """Write report.json and report.md under output and return the report data.

    Window markers and frame callbacks use QuartzCore host time in seconds.
    Each run has name, start, end and fps, and can specify one trace path.
    An optional .ndjson.unchanged.json file adds unchanged render events.
    Trigger windows additionally accept a minimum observed span in seconds.
    Latency windows can require a marker on the first presentation showing the action.
    An optional baseline is a previous report.json or its directory.
    """
    traces = list(dict.fromkeys(Path(path).resolve() for path in traces))
    run_traces = [Path(run["trace"]).resolve() if run.get("trace") is not None else None for run in runs]
    frames_by_trace, unchanged_by_trace, errors = {}, {}, {}
    for path in dict.fromkeys(traces + [path for path in run_traces if path is not None]):
        try:
            frames_by_trace[path] = read_trace(path)
        except (OSError, ValueError) as exc:
            errors[path] = str(exc)
        else:
            sidecar = path.with_suffix(path.suffix + ".unchanged.json")
            try:
                unchanged_by_trace[path] = read_unchanged(sidecar)
            except (OSError, ValueError) as exc:
                errors[path] = f"{sidecar}: {exc}"

    scenarios = {}
    timings_by_name = {}
    for run, specific_trace in zip(runs, run_traces):
        name = run["name"]
        scenario = scenarios.setdefault(name, {"name": name, "repetitions": []})
        timings = timings_by_name.setdefault(name, [])
        sources = traces if specific_trace is None else [specific_trace]
        frames = [frame for path in sources for frame in frames_by_trace.get(path, [])]
        unchanged = None
        if sources and all(unchanged_by_trace.get(path) is not None for path in sources):
            unchanged = [stamp for path in sources for stamp in unchanged_by_trace[path]]
        error = next((f"Could not read {path}: {errors[path]}" for path in sources if path in errors), None)
        if not sources:
            error = "No presentation trace was provided."
        repetition, timing = measure_run(run, frames, error, unchanged)
        repetition["repetition"] = len(scenario["repetitions"]) + 1
        scenario["repetitions"].append(repetition)
        if timing is not None:
            timings.append(timing)

    for name, scenario in scenarios.items():
        repetitions, timings = scenario["repetitions"], timings_by_name[name]
        valid = [run for run in repetitions if run["status"] == "ok"]
        invalid = len(repetitions) - len(valid)
        observed = [run for run in repetitions if "submitted_frames" in run]
        unchanged = [run["unchanged_frames"] for run in observed if run["unchanged_frames"] is not None]
        scenario["status"] = "invalid" if invalid else "ok"
        scenario["summary"] = {
            "valid_repetitions": len(valid),
            "invalid_repetitions": invalid,
            "cadence_repetitions": len(timings),
            "submitted_frames": sum(run["submitted_frames"] for run in observed),
            "submitted_and_shown": sum(run["submitted_and_shown"] for run in observed),
            "submitted_not_shown": sum(run["submitted_not_shown"] for run in observed),
            "presented_frames": sum(run["presented_frames"] for run in observed),
            "unchanged_frames": sum(unchanged) if unchanged and len(unchanged) == len(observed) else None,
            "first_present_delay_ms": percentiles([run["first_present_delay_ms"] for run in valid]),
            **describe_timings(timings),
        }

    ranking = sorted(
        (scenario for scenario in scenarios.values() if scenario["status"] == "ok"
         and scenario["summary"]["cadence_repetitions"] == scenario["summary"]["valid_repetitions"]),
        key=lambda scene: (
            -scene["summary"]["missed_display_rate"],
            -scene["summary"]["max_consecutive_missed"],
            -scene["summary"]["frame_interval_periods"]["p95"],
        ),
    )
    invalid = any(scenario["status"] != "ok" for scenario in scenarios.values())
    report = {
        "schema_version": 1,
        "status": "invalid" if failure or errors or not scenarios or invalid else "ok",
        "metadata": metadata,
        "failure": failure,
        "trace_errors": {str(path): error for path, error in errors.items()},
        "scenarios": list(scenarios.values()),
        "watch_ranking": [scenario["name"] for scenario in ranking],
    }
    if baseline is not None:
        report["comparison"] = compare_baseline(report, Path(baseline))
    output.mkdir(parents=True, exist_ok=True)
    (output / "report.json").write_text(json.dumps(report, ensure_ascii=False, indent=2, allow_nan=False) + "\n", encoding="utf-8")
    (output / "report.md").write_text(markdown_report(report), encoding="utf-8")
    return report


def compare_baseline(report, path):
    if path.is_dir():
        path = path / "report.json"
    result = {"status": "unavailable", "path": str(path)}
    try:
        old = json.loads(path.read_text(encoding="utf-8"))
        if old["schema_version"] != report["schema_version"] or old["status"] != "ok" or report["status"] != "ok":
            raise ValueError("Both reports need valid timing data and the same report schema.")
        for key in ("machine", "os", "display"):
            current_value = report["metadata"].get(key)
            if not current_value or current_value != old["metadata"].get(key):
                raise ValueError(f"Baseline and current {key} do not match or are missing.")
        if report["metadata"].get("toolchain") != old["metadata"].get("toolchain"):
            raise ValueError("Baseline and current toolchains do not match.")

        prior = {scenario["name"]: scenario for scenario in old["scenarios"]}
        comparisons = []
        for current in report["scenarios"]:
            previous = prior.get(current["name"])
            if previous is None or observation_modes(current) != observation_modes(previous):
                continue
            before, after = previous["summary"], current["summary"]
            before_delay = before.get("first_present_delay_ms", {}).get("p50")
            after_delay = after["first_present_delay_ms"]["p50"]
            cadence = before["display_opportunities"] is not None and after["display_opportunities"] is not None
            delay = before_delay is not None and after_delay is not None
            if not (cadence or delay):
                continue
            comparison = {
                "name": current["name"],
                "missed_display_rate_change_pp": None,
                "max_consecutive_missed_change": None,
                "p95_frame_interval_change_ms": None,
                "p50_first_present_change_ms": round(after_delay - before_delay, 3) if delay else None,
            }
            if cadence:
                comparison.update(
                    missed_display_rate_change_pp=round((after["missed_display_rate"] - before["missed_display_rate"]) * 100, 3),
                    max_consecutive_missed_change=after["max_consecutive_missed"] - before["max_consecutive_missed"],
                    p95_frame_interval_change_ms=round(after["frame_interval_ms"]["p95"] - before["frame_interval_ms"]["p95"], 3),
                )
            comparisons.append(comparison)
        if not comparisons:
            raise ValueError("No comparable scenario has matching target FPS, observation mode, and presentation target.")
    except (OSError, TypeError, KeyError, ValueError) as exc:
        result["reason"] = str(exc)
        return result
    result.update(status="ok", scenarios=comparisons)
    return result


def observation_modes(scenario):
    return {(run["fps"], run["observation"], run.get("min_span", 0), run.get("presentation_target"))
            for run in scenario["repetitions"]}


def table_cell(value):
    return str(value).replace("|", r"\|").replace("\n", " ")


def markdown_report(report):
    lines = ["# Animation presentation timings", "", f"**Status** {report['status']}"]
    if report["failure"]:
        lines += ["", f"Runner failure — {report['failure']}"]
    for path, error in report["trace_errors"].items():
        lines += ["", f"Trace error for `{path}` — {error}"]
    if report["metadata"]:
        lines += ["", "## Build and environment", ""]
        lines += [f"- **{key}** {value}" for key, value in report["metadata"].items()]

    lines += [
        "", "## Watch ranking", "",
        "Ordered by missed display opportunity rate, longest missed streak, then p95 interval relative to target. "
        "Only scenarios with valid cadence measurements for every repetition are ranked.", "",
        "| Scenario | Missed / observed opportunities | Longest missed streak | Interval p50 / p95 / worst (ms) |",
        "| --- | ---: | ---: | ---: |",
    ]
    by_name = {scenario["name"]: scenario for scenario in report["scenarios"]}
    for name in report["watch_ranking"]:
        stats = by_name[name]["summary"]
        intervals = stats["frame_interval_ms"]
        lines.append(
            f"| {table_cell(name)} | {stats['missed_display_opportunities']}/{stats['display_opportunities']} "
            f"({stats['missed_display_rate']:.1%}) | {stats['max_consecutive_missed']} | "
            f"{intervals['p50']:.2f} / {intervals['p95']:.2f} / {intervals['worst']:.2f} |"
        )
    if not report["watch_ranking"]:
        lines += ["", "No scenario had a complete set of valid cadence measurements."]

    comparison = report.get("comparison")
    if comparison is not None:
        lines += ["", "## Baseline comparison", "", f"Baseline `{comparison['path']}`", ""]
        if comparison["status"] == "ok":
            lines += [
                "| Scenario | Missed rate change (percentage points) | Longest missed streak change | p95 interval change (ms) | "
                "First presentation p50 change (ms) |",
                "| --- | ---: | ---: | ---: | ---: |",
            ]
            for scene in comparison["scenarios"]:
                changes = (("missed_display_rate_change_pp", "+.3f"), ("max_consecutive_missed_change", "+d"),
                           ("p95_frame_interval_change_ms", "+.3f"), ("p50_first_present_change_ms", "+.3f"))
                values = [format(scene[key], spec) if scene[key] is not None else "—" for key, spec in changes]
                lines.append(f"| {table_cell(scene['name'])} | " + " | ".join(values) + " |")
        else:
            lines += [comparison["reason"]]

    lines += [
        "", "## Repetitions", "",
        "Missed opportunities estimate absent presentations between observed frames at the target FPS. "
        "Unchanged renders skip submission. Submitted frames are split by callback outcome, while actual presentations "
        "are counted in the observation window. These counts do not reduce the estimated gaps. "
        "An em dash means a measure was unavailable or did not apply. "
        "Trigger windows measure leading delay separately and ignore the wait after the final presentation. "
        "Latency windows measure only the delay to presentation. When a target is recorded, the first presented "
        "frame with that target qualifies.",
    ]
    for scenario in report["scenarios"]:
        summary = scenario["summary"]
        lines += [
            "", f"### {scenario['name']}", "",
            f"{summary['valid_repetitions']} valid and {summary['invalid_repetitions']} invalid repetitions.", "",
        ]
        if summary["valid_repetitions"]:
            lines += [
                f"First presentation p50 / p95 / worst was {format_percentiles(summary['first_present_delay_ms'])} ms.",
                "",
            ]
        if summary["cadence_repetitions"]:
            lines += [
                f"Across valid cadence repetitions, submit-to-present p50 / p95 / worst was "
                f"{format_percentiles(summary['submit_to_present_ms'])} ms. There were "
                f"{summary['missed_display_opportunities']} missed display opportunities across "
                f"{summary['display_opportunities']} observed opportunities.", "",
            ]
        if any("submitted_frames" in run for run in scenario["repetitions"]):
            unchanged = summary["unchanged_frames"]
            unchanged = "unavailable" if unchanged is None else str(unchanged)
            lines += [
                f"Observed {summary['presented_frames']} actual presentations. Among {summary['submitted_frames']} "
                f"in-window submissions, {summary['submitted_and_shown']} were shown and "
                f"{summary['submitted_not_shown']} were explicitly not shown. Unchanged renders were {unchanged}.", "",
            ]
        lines += [
            "| Run | Target FPS | Presented | First presentation (ms) | Span (ms) | Interval p50 / p95 / worst (ms) | "
            "Submit-to-present p50 / p95 / worst (ms) | Missed / longest streak | Submitted / not shown | Unchanged |",
            "| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |",
        ]
        for run in scenario["repetitions"]:
            misses = None
            if run.get("missed_display_opportunities") is not None:
                misses = f"{run['missed_display_opportunities']} / {run['max_consecutive_missed']}"
            submissions = None
            if "submitted_frames" in run:
                submissions = f"{run['submitted_frames']} / {run['submitted_not_shown']}"
            row = [
                run["repetition"], run.get("fps"), run.get("presented_frames"), run.get("first_present_delay_ms"),
                run.get("observed_span_ms"), format_percentiles(run.get("frame_interval_ms")),
                format_percentiles(run.get("submit_to_present_ms")), misses, submissions, run.get("unchanged_frames"),
            ]
            lines.append("| " + " | ".join("—" if value is None else table_cell(value) for value in row) + " |")
        for run in scenario["repetitions"]:
            if run["status"] == "invalid":
                lines += ["", f"Run {run['repetition']} invalid. {run['reason']}"]
    return "\n".join(lines) + "\n"


def format_percentiles(stats):
    if stats is None:
        return None
    return " / ".join(f"{stats[key]:.2f}" for key in ("p50", "p95", "worst"))
