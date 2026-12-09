#!/usr/bin/env python3
"""Measure Burrow animations in an isolated native macOS test application."""

import argparse
from contextlib import contextmanager, nullcontext
import ctypes
import fcntl
import importlib.util
import json
import math
import os
from pathlib import Path
import platform
import re
import shutil
import subprocess
import sys
import tempfile
import time

_PERF_DIR = Path(__file__).resolve().parent
_REPO_ROOT = Path(__file__).resolve().parents[2]
for _path in (str(_PERF_DIR), str(_REPO_ROOT / "tools/check"), str(_REPO_ROOT / "test/e2e")):
    if _path not in sys.path:
        sys.path.insert(0, _path)

from animation_perf_probe import add_presentation_probe
from animation_perf_report import write_report
from animation_perf_scenarios import EXTRA_SCENARIOS, SCENARIOS, run_scenarios
from gate import REPO, build_template, fixtures, require_macos


STARTUP = "startup"
FRAME_LOG = re.compile(r"mygo: frame @([0-9.]+) (\d+ took .*)")


def native_driver():
    spec = importlib.util.spec_from_file_location("burrow_native_integration", REPO / "test/e2e/ssh-integration-ui.py")
    driver = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(driver)
    return driver


def add_animation_overlays(native, sdk, overlay_dir, mapping):
    add_presentation_probe(sdk, overlay_dir, mapping)
    write_animation_patches(native, overlay_dir, mapping, {
        sdk / "ui/framestats.go": (
            ('"github.com/egoist/mygo/internal/pacing"',
             '"github.com/egoist/mygo/internal/gpu/metal"\n\t"github.com/egoist/mygo/internal/pacing"'),
            ('"mygo: frame %d took', '"mygo: frame @%.9f %d took'),
            ('rt.frame, ms(total),', 'metal.AnimationPerfClock(), rt.frame, ms(total),'),
        ),
        sdk / "ui/preferences.go": (
            ("ReduceMotion:       p.ReduceMotion,", "ReduceMotion:       false, // Isolated full-motion benchmark."),
        ),
    })
    add_workspace_animation_overlays(native, overlay_dir, mapping)


def write_animation_patches(native, overlay_dir, mapping, patches):
    for source, replacements in patches.items():
        code = Path(mapping.get(str(source), source)).read_text()
        for before, after in replacements:
            code = native.replace_once(code, before, after)
        target = overlay_dir / ("perf-" + source.name)
        target.write_text(code)
        mapping[str(source)] = str(target)


def add_workspace_animation_overlays(native, overlay_dir, mapping):
    desktop = REPO / "internal/desktop"
    shell = desktop / "shell"
    ssh = desktop / "views/ssh"
    mapping[str(ssh / "zz_animation_monitor.go")] = str(REPO / "test/e2e/ssh-integration/animation-monitor.go.in")
    mapping[str(shell / "zz_animation_startup.go")] = str(REPO / "test/e2e/ssh-integration/animation-startup.go.in")
    # Reuse the same host clock for timing windows and diagnostic logs.
    patches = {
        shell / "startup_splash.go": (
            ('"time"', '"time"\n\n\t"github.com/egoist/mygo"'),
            ("s.visible, s.returnFocus = false, true",
             "s.visible, s.returnFocus = false, true\n\t\tanimationStartup.End = mygo.AnimationPerfClock()"),
            ("s.started, s.reduced = now, reduced",
             "s.started, s.reduced = now, reduced\n\t\tanimationStartup.Start = mygo.AnimationPerfClock()\n"
             "\t\tanimationStartup.Reduced = reduced"),
            ("s.opening = now", "s.opening = now\n\t\tanimationStartup.Opening = mygo.AnimationPerfClock()"),
        ),
        ssh / "status.go": (
            ("if snap, ok := v.sessionMonitorSnapshot(session); ok {",
             "if snap, ok := v.sessionMonitorSnapshot(session); ok && !AnimationHideMonitorSamples {"),
            ('"github.com/egoist/mygo/ui"', '"github.com/egoist/mygo"\n\t"github.com/egoist/mygo/ui"'),
            ("progress := uikit.Easing(t.Motion.Easing.Out)(float32(max(elapsed, 0)) / float32(t.Motion.Duration.LiveBeat))",
             'recordAnimationWindow("monitor-pulse", elapsed, live.beat, t.Motion.Duration.LiveBeat)\n'
             "\t\t\t\t\tprogress := uikit.Easing(t.Motion.Easing.Out)(float32(max(elapsed, 0)) / float32(t.Motion.Duration.LiveBeat))"),
            ("/ float32(t.Motion.Duration.Shimmer)\n",
             '/ float32(t.Motion.Duration.Shimmer)\n\tmygo.MarkAnimationPerfActivity("monitor-skeleton", phase < .5)\n'),
        ),
        REPO / "internal/desktop/vt/view.go": (
            ('"github.com/egoist/mygo/ui"', '"github.com/egoist/mygo"\n\t"github.com/egoist/mygo/ui"'),
            ("mask := t.pageClip()",
             'mygo.MarkAnimationPerfActivity("terminal-slide", t.lag > 0)\n\tmask := t.pageClip()'),
            ("t.barBack, t.barLit = back, lit",
             't.barBack, t.barLit = back, lit\n\tanimationAge := now.Sub(t.barSeen)\n'
             '\tmygo.MarkAnimationPerfActivity("scrollbar-fade", bar.Scrolls() && !lit && !t.barSeen.IsZero() && '
             'animationAge >= scrollbarHold && animationAge < scrollbarHold+scrollbarFade)'),
        ),
        REPO / "internal/desktop/uikit/progress.go": (
            ('"github.com/egoist/mygo/ui"', '"github.com/egoist/mygo"\n\t"github.com/egoist/mygo/ui"'),
            ('shown, moving := motion.Sample(painter.Now())',
             'shown, moving := motion.Sample(painter.Now())\n'
             '\t\tmygo.MarkAnimationPerfActivity("transfer-progress", props.Tone == ProgressRunning && moving)'),
        ),
        REPO / "internal/desktop/uikit/transfer.go": (
            ("row := result.Root",
             'row := result.Root\n\trow.DrawOver(func(p *ui.Painter, bounds ui.Rect) {\n'
             '\t\tp.MarkAnimationPerfFrame(bounds, "transfer-row:"+transfer.Name)\n\t})'),
        ),
        REPO / "internal/desktop/uikit/toast.go": (
            ("for _, toast := range toasts {",
             'if len(toasts) == 0 {\n\t\t\tviewport.DrawOver(func(p *ui.Painter, bounds ui.Rect) {\n'
             '\t\t\t\tp.MarkAnimationPerfFrame(bounds, "toast-cleared")\n\t\t\t})\n\t\t}\n'
             '\t\tfor _, toast := range toasts {'),
            ("root.Children(func() {",
             'root.DrawOver(func(p *ui.Painter, bounds ui.Rect) {\n'
             '\t\t\t\tp.MarkAnimationPerfFrame(bounds, "toast-visible:"+toast.Title)\n\t\t\t})\n'
             "\t\t\troot.Children(func() {"),
        ),
        shell / "zz_docker_integration_probe.go": (
            ('{Label: "Quit",', '{Label: "Toggle held monitor samples", Click: func(*mygo.MenuItem, *mygo.Window) { toggleAnimationMonitorSamples() }},\n'
             '\t\t{Label: "Observe display", Click: func(*mygo.MenuItem, *mygo.Window) { writeAnimationDisplay() }},\n'
             '\t\t{Label: "Quit",'),
        ),
    }
    write_animation_patches(native, overlay_dir, mapping, patches)


def host_clock():
    quartz = ctypes.CDLL("/System/Library/Frameworks/QuartzCore.framework/QuartzCore")
    quartz.CACurrentMediaTime.restype = ctypes.c_double
    return quartz.CACurrentMediaTime


def display_mode(driver, configured_fps, clock):
    requested = clock()
    driver.menu("Observe display")
    display = json.loads((driver.config_root / "display.json").read_text())
    if display["at"] < requested:
        raise RuntimeError("The workspace did not publish a fresh display observation")
    if not display["id"] or not display["onscreen"]:
        raise RuntimeError("The Burrow workspace is hidden or has no active display")
    graphics = ctypes.CDLL("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics")
    foundation = ctypes.CDLL("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation")
    graphics.CGDisplayCopyDisplayMode.argtypes = [ctypes.c_uint32]
    graphics.CGDisplayCopyDisplayMode.restype = ctypes.c_void_p
    foundation.CFRelease.argtypes = [ctypes.c_void_p]
    foundation.CFRelease.restype = None
    mode = graphics.CGDisplayCopyDisplayMode(display["id"])
    if not mode:
        raise RuntimeError("No display mode from the logged-in macOS graphics session")
    try:
        def read(name, result):
            get = getattr(graphics, "CGDisplayModeGet" + name)
            get.argtypes, get.restype = [ctypes.c_void_p], result
            return get(mode)

        refresh = read("RefreshRate", ctypes.c_double)
        if not configured_fps and refresh <= 0:
            raise RuntimeError("The display did not report a refresh rate; configure a fixed mode and pass --refresh-hz")
        if configured_fps and refresh > 0 and abs(refresh - configured_fps) > 0.75:
            raise RuntimeError(f"Configured refresh target ({configured_fps:g} Hz) differs from the active mode ({refresh:g} Hz)")
        return dict(width=read("Width", ctypes.c_size_t), height=read("Height", ctypes.c_size_t),
                    pixel_width=read("PixelWidth", ctypes.c_size_t), pixel_height=read("PixelHeight", ctypes.c_size_t),
                    window_width=display["window_width"], window_height=display["window_height"],
                    mode_hz=refresh, target_hz=configured_fps or refresh)
    finally:
        foundation.CFRelease(mode)


@contextmanager
def exclusive_session():
    path = Path("/private/tmp") / f"burrow-animation-{os.getuid()}.lock"
    with path.open("a") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError as error:
            raise RuntimeError("Another animation performance run already owns this desktop") from error
        yield


def app_env(base, config, run_dir):
    return dict(base, BURROW_INTEGRATION_CONFIG=str(config), MYGO_AUTOMATION=str(run_dir / "app.sock"))


def checked_markers(trace):
    summary = json.loads(trace.with_suffix(".ndjson.summary.json").read_text())
    missing = any(summary[key] for key in ("pending", "unmatched", "duplicate", "overflow"))
    if missing or summary.get("error") or summary["recorded"] == 0 or summary["recorded"] != summary["submitted"]:
        raise RuntimeError(f"The Metal presentation trace is incomplete ({summary})")
    with trace.open() as stream:
        if sum(1 for _ in stream) != summary["recorded"]:
            raise RuntimeError("The Metal presentation trace has fewer or more records than its summary")
    unchanged = json.loads(trace.with_suffix(".ndjson.unchanged.json").read_text())
    if len(unchanged) != summary["unchanged"]:
        raise RuntimeError("The Metal unchanged-frame trace does not match its summary")
    markers = json.loads(trace.with_suffix(".ndjson.startup.json").read_text())
    markers["windows"].update(json.loads(trace.with_suffix(".ndjson.activity.json").read_text()))
    return markers


def completed_windows(observations, markers, trace, fps, include_startup):
    if include_startup:
        splash = markers["startup"]
        if not 0 < splash["Start"] < splash["Opening"] < splash["End"]:
            raise RuntimeError("The startup animation did not play to completion")
        if not splash["Reduced"]:
            yield dict(name="startup/intro", start=splash["Start"], end=splash["Opening"], fps=fps,
                       observation="trigger", min_span=0.2, trace=trace)
        name = "startup/reduced-fade" if splash["Reduced"] else "startup/reveal"
        yield dict(name=name, start=splash["Opening"], end=splash["End"], fps=fps,
                   observation="trigger", min_span=0.06, trace=trace)
    for observation in observations:
        window = observation.get("frame_window")
        if window is None:
            yield observation
            continue
        start, end = observation["start"], observation["end"]
        candidates = [(max(start, interval["Start"]), min(end, interval["End"]))
                      for interval in markers["windows"].get(window, ())
                      if interval["Start"] < end and interval["End"] > start]
        if not candidates:
            yield dict(observation, capture_error="The target animation was never active during sampling.")
            continue
        active_start, active_end = max(candidates, key=lambda value: value[1] - value[0])
        # Let frames drawn during the animation reach the display after it settles.
        tail = 2 / observation["fps"]
        yield dict(observation, start=active_start, end=min(end, active_end + tail))


def capture(native, bundle, env, prepared_config, work, output, name, selected, clock, metadata, args, runs, traces,
            *, diagnostic=False):
    run_dir = work / name
    run_dir.mkdir()
    config = run_dir / "config"
    shutil.copytree(prepared_config, config)
    trace = output / (name + ".ndjson")
    launch = app_env(env, config, run_dir)
    launch["BURROW_ANIMATION_TRACE"] = str(trace)
    launch["MYGO_FRAME_STATS"] = "all" if diagnostic else "off"
    observations = []
    fps = None

    def measure(scene, target_fps, action, *, settle, frame_window=None, observation="trigger", presentation_marker=None):
        print(f"{name}: {scene}", flush=True)
        start = clock()
        action()
        # Accept intermediate frames without asking the app to draw or capture while measuring.
        time.sleep(settle)
        # Match MyGo's tolerance for modes such as 59.94 Hz.
        cadence = fps / max(1, int(fps / target_fps + 0.05)) if target_fps else fps
        observations.append(dict(name=scene, start=start, end=clock(), fps=cadence,
                                 observation=observation, trace=trace, frame_window=frame_window,
                                 presentation_marker=presentation_marker))

    scenarios = [scene for scene in selected if scene != STARTUP]
    if STARTUP in selected:
        print(f"{name}: {STARTUP}", flush=True)
    capture_error = None
    try:
        with native.native_window(REPO, bundle, launch, config, run_dir, name, require_focus=False,
                                  launch_env=("BURROW_ANIMATION_TRACE", "MYGO_FRAME_STATS")) as driver:
            try:
                mode = display_mode(driver, args.refresh_hz, clock)
                if metadata.setdefault("display", mode) != mode:
                    raise RuntimeError("The Burrow workspace moved to a different display mode between launches")
                fps = mode["target_hz"]
                if scenarios and not any(window["focused"] for window in driver.call("windows")["windows"]):
                    # Reopening an existing window can dismiss the splash. Give the initial animation its own frames.
                    time.sleep(2.7)
                if scenarios:
                    driver.focus_bundle = bundle
                    driver.require_focus = True
                    driver.window_focused()
                completed = run_scenarios(driver, measure, scenarios)
                if completed != scenarios:
                    raise RuntimeError("Some requested scenarios did not run: " + ", ".join(set(scenarios) - set(completed)))
                time.sleep(0.3)
                if display_mode(driver, args.refresh_hz, clock) != mode:
                    raise RuntimeError("The display mode changed during a measurement")
            except Exception:
                try:
                    driver.menu("Quit")
                except (RuntimeError, OSError) as error:
                    print(f"Graceful shutdown after scenario failure failed: {error}", flush=True)
                raise
            driver.menu("Quit")
    except (RuntimeError, OSError, ValueError, KeyError, subprocess.SubprocessError) as error:
        capture_error = error
    # A failed later scene can still leave an otherwise complete trace.
    if fps and trace.with_suffix(".ndjson.summary.json").exists():
        try:
            markers = checked_markers(trace)
            traces.append(trace)
            runs.extend(completed_windows(observations, markers, trace, fps, STARTUP in selected))
        except (RuntimeError, OSError, ValueError, KeyError) as error:
            if capture_error is None:
                raise
            print(f"Could not recover all timings from {name}: {error}", flush=True)
    if capture_error is not None:
        raise capture_error

    if trace not in traces:
        raise RuntimeError(f"No Metal presentation trace was written for {name}")

    if diagnostic:
        entries = []
        for line in (run_dir / ("native-app-" + name + ".log")).read_text().splitlines():
            match = FRAME_LOG.search(line)
            if match:
                stamp, details = float(match[1]), match[2]
                entries.extend(dict(scene=run["name"], at=stamp, frame=details) for run in runs
                               if run["start"] <= stamp < run["end"])
        if not entries:
            raise RuntimeError("Diagnostic pass did not produce any attributed MyGo frame timings")
        (output / "slow-frame-breakdown.json").write_text(json.dumps(entries, indent=2) + "\n")


def diagnostic_scenarios(report, selected):
    return [name for name in selected if any(scene["name"].startswith(name + "/")
            and scene["summary"]["missed_display_opportunities"] for scene in report["scenarios"])]


def output_dir(path):
    if path is None:
        return Path(tempfile.mkdtemp(prefix="burrow-animation-report-"))
    path = path.resolve()
    path.mkdir(mode=0o700, parents=True, exist_ok=True)
    if any(path.iterdir()):
        raise ValueError(f"Report directory must be empty: {path}")
    return path


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--scenario", action="append", choices=(STARTUP, *SCENARIOS, *EXTRA_SCENARIOS),
                        help="repeat to select scenes")
    parser.add_argument("--repeats", type=int, default=3, help="independent app launches per scene")
    parser.add_argument("--refresh-hz", type=float, help="target FPS for full-rate animations on a fixed-rate display")
    parser.add_argument("--output", type=Path, help="empty directory for timings and reports; defaults to a temporary directory")
    parser.add_argument("--baseline", type=Path, help="previous report from the same Mac and display mode")
    parser.add_argument("--template", type=Path, help="existing Burrow.app for the native libraries and resources")
    args = parser.parse_args()
    if args.repeats < 1 or args.refresh_hz is not None and (not math.isfinite(args.refresh_hz) or args.refresh_hz <= 0):
        parser.error("repeats and refresh rate must be positive")
    output = output_dir(args.output)
    selected = list(dict.fromkeys(args.scenario or [STARTUP, *SCENARIOS]))
    runs, traces, metadata = [], [], {"requested": selected, "repeats": args.repeats, "system_reduce_motion": False}
    failure = None
    try:
        require_macos("animation performance")
        native = native_driver()
        native.ensure_unlocked()
        metadata.update(os=platform.mac_ver()[0], machine={"model": command("sysctl", "-n", "hw.model"),
                        "arch": platform.machine(), "runner": os.environ.get("RUNNER_NAME")},
                        commit=command("git", "rev-parse", "HEAD"),
                        worktree_dirty=bool(command("git", "status", "--porcelain")), toolchain=command("go", "version"))
        clock = host_clock()
        scratch_parent = "/private/tmp" if Path("/private/tmp").is_dir() else tempfile.gettempdir()
        with exclusive_session(), tempfile.TemporaryDirectory(prefix="banim-", dir=scratch_parent) as scratch:
            work = Path(scratch)
            template = nullcontext(args.template.resolve()) if args.template else build_template()
            with template as template_app, fixtures(("ftp",), scratch=work) as env:
                # Initialize the isolated vault, then copy it so each sample starts with identical data.
                task_dir = Path(env["BURROW_TEST_DIR"])
                overlay, seed = native.prepare(REPO, task_dir, env["BURROW_TEST_ADDRESS"],
                                               extra_overlays=lambda *parts: add_animation_overlays(native, *parts))
                env.setdefault("GOCACHE", str(Path(tempfile.gettempdir()) / f"burrow-go-cache-{os.getuid()}"))
                bundle = native.build_native_bundle(REPO, template_app, overlay, work, env, race=False)
                with native.isolated_agent(task_dir) as agent_socket:
                    env["SSH_AUTH_SOCK"] = agent_socket
                    with native.native_window(REPO, bundle, app_env(env, seed, work), seed, work, "prepare",
                                              require_focus=False) as driver:
                        driver.menu("Quit")
                    for index in range(1, args.repeats + 1):
                        print(f"Animation performance repetition {index}/{args.repeats}", flush=True)
                        capture(native, bundle, env, seed, work, output, f"run-{index}", selected, clock, metadata,
                                args, runs, traces)
                    report = write_report(output, metadata, runs, traces, baseline=args.baseline)
                    diagnose = diagnostic_scenarios(report, selected) if report["status"] == "ok" else []
                    if diagnose:
                        print("Attributing slow frames: " + ", ".join(diagnose), flush=True)
                        capture(native, bundle, env, seed, work, output, "diagnostic", diagnose, clock, metadata, args, [], [],
                                diagnostic=True)
                        metadata["diagnostic"] = "slow-frame-breakdown.json"
        native.ensure_unlocked()
    except (RuntimeError, OSError, ValueError, KeyError, subprocess.SubprocessError) as error:
        failure = f"{type(error).__name__}: {error}"
        print(failure, flush=True)

    report = write_report(output, metadata, runs, traces, failure, baseline=args.baseline)
    print(f"Animation performance report ({report['status']}): {output / 'report.md'}", flush=True)
    return 0 if report["status"] == "ok" else 1


def command(*args):
    return subprocess.check_output(args, cwd=REPO, text=True).strip()


if __name__ == "__main__":
    raise SystemExit(main())
