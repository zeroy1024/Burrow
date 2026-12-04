"""Scroll a real SSH pane at the dimensions of the clear/trackpad regression."""

from concurrent.futures import ThreadPoolExecutor
import json
import shutil
import subprocess
import time


# Each read waits for the test controller independently of keyboard focus.
# Output during a fling must not introduce a keypress that snaps the view live.
STREAM = r'''
exec 3<> "$1"
for ((n=0; n<85; n++)); do
    printf '%18s\033[48;2;0;255;0;30mOLD-%03d\033[0m\n' '' "$n"
done
printf 'OLD-OUTPUT-READY'
read -r -u 3
printf '\033[H\033['
sleep .03
printf '2J\033[18G\033[48;2;0;255;255;30mCLEAR-DONE\033[0m'
read -r -u 3
printf '\033[H\033[J%18s\033[48;2;0;255;0;30m@编号-101\033[0m\n' ''
for ((n=1; n<=31; n++)); do printf '正文-%02d\n' "$n"; done
read -r -u 3
printf '正文-32\n\033[18G\033]12;#00ffff\007\033[2 q'
for n in 1 2; do
    read -r -u 3
    printf '实时输出-%d\n\033[18G' "$n"
done
read -r -u 3
printf '\033]12;#00ffff\007\033[2 q\033[18G输入位置验证 '
read -r -u 3
printf '\033]112;\007\033[0 q\n'
'''


def check_scrollback(driver, sid):
    driver.menu("52 by 34 pane")
    driver.wait("52 by 34 SSH grid", lambda: (s := driver.focused()) and
                (s["Columns"], s["Rows"], s["TerminalColumns"], s["TerminalRows"]) == (52, 34, 52, 34))
    driver.focus_terminal(session_id=sid)
    driver.check_grid()
    bounds = driver.node(f"Docker Password SSH 终端 #{sid}")["bounds"]
    x, y = bounds["x"] + bounds["width"] / 2, bounds["y"] + bounds["height"] / 2

    def wheel(dy):
        driver.input(dict(type="wheel", x=x, y=y, dx=0, dy=dy, precise=True))

    def observation(menu, filename):
        driver.menu(menu)
        return json.loads((driver.task_dir / filename).read_text())

    def bands():
        return observation("Measure pane ink", "pane-pixels.json")

    def ink(band=0):
        return bands()[band]

    def keep(label):
        shutil.copyfile(driver.task_dir / "pane-capture.png", driver.task_dir / f"pane-{label}.png")

    def trace():
        return observation("End pane trace", "pane-trace.json") or []

    def check_motion(frames, distance, animation=False):
        positions = [f["Y"] for f in frames]
        if (len(positions) < 2 or any(b > a + .02 for a, b in zip(positions, positions[1:]))
                or abs(positions[0] - positions[-1] - distance) > .55):
            raise RuntimeError(f"unexpected painted marker positions (expected {distance} pt): {frames}")
        if animation and not any(positions[-1] + .1 < v < positions[0] - .1 for v in positions):
            raise RuntimeError(f"live output skipped every intermediate frame: {positions}")
        if not frames[-1]["Following"] or sum(a["Following"] and not b["Following"]
                                               for a, b in zip(frames, frames[1:])):
            raise RuntimeError(f"lost live follow after reaching the edge: {frames}")

    def fixture(*args, **kwargs):
        return subprocess.run(["docker", "exec", "-i", "--user", "burrow", driver.container, *args],
                              capture_output=True, text=True, timeout=8, check=True, **kwargs)

    path = fixture("mktemp", "-d").stdout.strip()
    fixture("tee", path + "/stream", input=STREAM)
    fixture("mkfifo", path + "/step")

    def advance():
        fixture("sh", "-c", 'echo next > "$1"', "pane-test", path + "/step")

    driver.command(f"bash {path}/stream {path}/step")
    driver.output("OLD-OUTPUT-READY")
    driver.wait("original colored rows painted", lambda: ink()[0] >= 0)
    advance()
    driver.output("CLEAR-DONE")
    # Input and SSH output can precede the compositor's next presented frame.
    # Identify the clear frame by its cyan row, then check the old green ink
    # in that same screenshot.
    def clear_frame():
        old, row = bands()
        if row != [38, 57]:
            return None
        if old != [-1, -1]:
            raise RuntimeError(f"old rows visible above the top-aligned prompt: {old}")
        return row

    clear_row = driver.wait("cleared row starts 2 pt below the 36 pt header", clear_frame)
    if "OLD-007" not in driver.focused()["Text"]:
        raise RuntimeError("clearing the display erased retained history")
    keep("clear")
    wheel(-95)
    driver.wait("cleared history painted on scrollback", lambda: ink()[0] >= 0)
    keep("history")
    wheel(190)
    driver.wait("clean prompt restored at the live top after review", clear_frame)

    advance()
    driver.output("正文-31")
    driver.menu("Start pane trace")
    driver.wait("penultimate row painted with the marker still top-aligned",
                lambda: ink() == [38, 57])
    advance()
    driver.output("正文-32")
    footer = bounds["height"] - 32
    expected_cursor = [clear_row[0] + 33 * 19, clear_row[0] + 34 * 19]
    driver.wait("input cursor painted in the final row", lambda: ink(1)[0] > footer - 38)
    # Also sample past the former alignment animation's duration.
    time.sleep(.15)
    filled_row, filled_cursor = bands()
    fill_trace = trace()
    if (filled_row != clear_row or filled_cursor != expected_cursor or footer - filled_cursor[1] != 7
            or [frame["Y"] for frame in fill_trace] != [clear_row[0]]
            or not all(frame["Following"] for frame in fill_trace)):
        raise RuntimeError(f"grid moved while filling row 34: {fill_trace}, {filled_row}, {filled_cursor}")
    keep("filled")
    wheel(-45.6)
    driver.menu("Start pane trace")
    time.sleep(.05)
    # Replay the same single-direction, decaying precise deltas as the original fling.
    for i in range(90):
        wheel(3.4 - .031 * i)
        time.sleep(.008)
    landing = trace()
    check_motion(landing, 45.6)

    driver.menu("Start pane trace")
    time.sleep(.05)
    with ThreadPoolExecutor(max_workers=1) as worker:
        newline = worker.submit(advance)
        for _ in range(24):
            wheel(.6)
            time.sleep(.008)
        newline.result()
    driver.output("实时输出-1")
    time.sleep(.14)
    live = trace()
    check_motion(live, 12, animation=True)
    partial, live_cursor = bands()
    body_slice = partial[1] - clear_row[0]
    if not 0 <= partial[0] < 36 or body_slice != 7 or live_cursor != [footer - 19, footer]:
        raise RuntimeError(f"first overflow missed the 7 pt history slice or the footer: {partial}, {live_cursor}")
    keep("crossing")
    advance()
    driver.output("实时输出-2")
    time.sleep(.16)
    body_marker = ink()
    first, last = json.loads((driver.task_dir / "pane-glass-pixels.json").read_text())
    if body_marker != [-1, -1] or not 0 <= first < last <= 36 or last - first < 10:
        raise RuntimeError(f"marker did not move fully under the glass: {[first, last]}, body={body_marker}")
    keep("under-glass")
    advance()
    driver.output("输入位置验证")
    driver.wait("steady input row flush with the status bar after overflow", lambda: ink(1) == live_cursor)
    keep("input")
    (driver.task_dir / "pane-regression.json").write_text(json.dumps(
        dict(grid=[52, 34], clear_row=clear_row, header_bottom=36, fill_trace=fill_trace,
             filled_row=filled_row, filled_cursor=filled_cursor, landing=landing, live_output=live,
             first_overflow_band=partial, history_slice_pt=body_slice, fully_under=[first, last],
             cursor_bottom=ink(1)[1], footer_top=bounds["height"] - 32), indent=2))
    advance()
    driver.shell_ready()
    print("PASS native UI: 52x34 fixed 2 pt body inset, stable fill, first scroll 12 pt, 7 pt history slice, input flush with footer")
