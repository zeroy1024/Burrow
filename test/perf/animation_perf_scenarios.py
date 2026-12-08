"""Native animation scenarios using disposable E2E fixtures and real input."""

import json
from pathlib import Path
import sys
import time
import uuid

_E2E_DIR = str(Path(__file__).resolve().parents[2] / "test/e2e")
if _E2E_DIR not in sys.path:
    sys.path.insert(0, _E2E_DIR)

from ssh_e2e_coverage import _checked, _preferences, _settings_page
from ssh_e2e_scenarios import (
    CONNECTED, DONE, FAILED, PAUSED, _authenticate, _catalog_open, _center, _check,
    _create_site, _docker, _drag_start, _file_ready, _fill, _fixture, _node, _nodes,
    _release, _row, _task,
)


HOST = "Docker Password"


def _idle(driver):
    driver.call("idle", dict(timeout=5000))


def _click(driver, point):
    return lambda: driver.input(dict(type="click", x=point[0], y=point[1]))


def _button(driver, label, roles=("button",)):
    node = _node(driver, label, roles)
    if "offscreen" in node.get("states", []):
        driver.call("act", dict(id=node["id"], action="scrollIntoView"))
        _idle(driver)
        node = _node(driver, label, roles)
    return _click(driver, _center(node))


def _gone(driver, label, roles=None):
    driver.wait("closed " + label, lambda: not _nodes(driver, label, roles))


def _ssh(driver):
    driver.page("SSH", 0)
    if not driver.sessions():
        _catalog_open(driver, HOST)
        _authenticate(driver, lambda state: len(state.get("Sessions") or []) == 1 and
                      state["Sessions"][0]["State"] == CONNECTED)
    # The answer reaches the transport before the authentication dialog's
    # exit animation removes it from the prompt queue.
    driver.wait("initial authentication dialog dismissed", lambda: not driver.snapshot()["Prompts"])
    shells = driver.shared_shells(1)
    driver.focus_terminal(session_id=shells[0]["ID"])
    _steady_cursor(driver)
    return shells[0]["ID"]


def _steady_cursor(driver):
    driver.shell_ready()
    marker = "BURROW_PERF_CURSOR_" + uuid.uuid4().hex[:8]
    driver.command(r"printf '\033[2 q\n%s\n' " + marker)
    driver.output("\n" + marker + "\n")
    driver.shell_ready()
    _idle(driver)


def _terminal(driver, session_id):
    return _node(driver, f"{HOST} SSH 终端 #{session_id}", None)


def _pane_control(driver, label, session_id, roles=("button",)):
    pane = _terminal(driver, session_id)["bounds"]

    def inside():
        for node in _nodes(driver, label, roles):
            x, y = _center(node)
            if pane["x"] <= x < pane["x"] + pane["width"] and pane["y"] <= y < pane["y"] + pane["height"]:
                return node
        return None

    return driver.wait(label + " in target pane", inside)


def _split(driver, original, record=None):
    driver.focus_terminal(session_id=original)
    action = lambda: driver.key("Cmd+D")
    if record is None:
        action()
    else:
        record("split", action, settle=0.9)
    created = next(session["ID"] for session in driver.shared_shells(2) if session["ID"] != original)
    driver.wait_terminal_focus(created)
    _steady_cursor(driver)
    return created


def _close_pane(driver, session_id, record=None):
    _click(driver, _center(_pane_control(driver, "关闭窗格 " + HOST, session_id)))()
    _idle(driver)
    confirm = _button(driver, "关闭窗格")
    if record is None:
        confirm()
    else:
        record("close", confirm, settle=0.9)
    survivor = driver.shared_shells(1)[0]
    _check(survivor["ID"] != session_id, "pane close removed the wrong terminal")
    _idle(driver)


def terminal_layout(driver, record):
    original = _ssh(driver)
    full_width = _terminal(driver, original)["bounds"]["width"]
    created = _split(driver, original, record)
    split_width = _terminal(driver, created)["bounds"]["width"]
    _check(split_width < full_width, "the second terminal did not split the workspace")
    zoom = _pane_control(driver, "放大窗格 " + HOST, created)
    record("zoom", _click(driver, _center(zoom)))
    driver.wait("maximized terminal geometry", lambda: _terminal(driver, created)["bounds"]["width"] > split_width + 10)
    _idle(driver)
    restore = driver.wait("restore button in maximized terminal", lambda:
                          max(_nodes(driver, "恢复窗格 " + HOST, ("button",)),
                              key=lambda node: _center(node)[0], default=None))
    record("restore", _click(driver, _center(restore)))
    driver.wait("restored split width", lambda: abs(_terminal(driver, created)["bounds"]["width"] - split_width) <= 2)
    _idle(driver)
    _close_pane(driver, created, record)
    _check(abs(_terminal(driver, original)["bounds"]["width"] - full_width) <= 2,
           "closing the split did not restore the workspace width")


def terminal_drag(driver, record):
    original = _ssh(driver)
    created = _split(driver, original)
    original_x = _terminal(driver, original)["bounds"]["x"]
    created_center = _center(_terminal(driver, created))

    def start_and_move(target):
        source = _pane_control(driver, "拖动窗格 " + HOST, original, None)
        start = _drag_start(driver, source)
        driver.wait("active terminal pane drag", lambda: driver.snapshot()["PaneDragActive"])
        for fraction in (0.25, 0.5, 0.75, 1):
            driver.input(dict(type="pointerMove", x=start[0] + (target[0] - start[0]) * fraction,
                              y=start[1] + (target[1] - start[1]) * fraction))

    # A pane cannot be dropped on itself, which exercises the spring return.
    invalid = _center(_terminal(driver, original))
    start_and_move(invalid)
    record("cancel", lambda: _release(driver, invalid))
    driver.wait("canceled terminal drag settled", lambda: not driver.snapshot()["DragActive"])
    _check(abs(_terminal(driver, original)["bounds"]["x"] - original_x) <= 2,
           "canceling the pane drag moved its source")
    _idle(driver)

    start_and_move(created_center)
    record("drop", lambda: _release(driver, created_center))
    driver.wait("dropped panes exchanged positions", lambda: _terminal(driver, original)["bounds"]["x"] > original_x + 10)
    driver.wait("successful terminal drag settled", lambda: not driver.snapshot()["DragActive"])
    _idle(driver)
    _close_pane(driver, created)


def panels(driver, record):
    session_id = _ssh(driver)
    start = _terminal(driver, session_id)["bounds"]
    record("sidebar-close", _button(driver, "收起会话栏"))
    driver.wait("sidebar collapsed", lambda: _nodes(driver, "展开会话栏", ("button",)) and
                _terminal(driver, session_id)["bounds"]["width"] > start["width"] + 10)
    _idle(driver)
    record("sidebar-open", _button(driver, "展开会话栏"))
    driver.wait("sidebar expanded", lambda: abs(_terminal(driver, session_id)["bounds"]["width"] - start["width"]) <= 2)
    _idle(driver)

    record("monitor-open", _button(driver, "服务器监控", ("toggleButton",)))
    _node(driver, "服务器状态", ("text",))
    driver.wait("monitor panel takes workspace width", lambda: _terminal(driver, session_id)["bounds"]["width"] < start["width"] - 10)
    record("monitor-close", _button(driver, "服务器监控", ("toggleButton",)))
    _gone(driver, "服务器状态", ("text",))
    _idle(driver)

    record("forward-open", _button(driver, "端口转发", ("toggleButton",)))
    _node(driver, "隐藏端口转发底栏")
    driver.wait("forward dock takes workspace height", lambda: _terminal(driver, session_id)["bounds"]["height"] < start["height"] - 10)
    _idle(driver)
    record("forward-close", _button(driver, "隐藏端口转发底栏"))
    _gone(driver, "隐藏端口转发底栏", ("button",))
    driver.wait("closed forward dock restores height", lambda: abs(_terminal(driver, session_id)["bounds"]["height"] - start["height"]) <= 2)
    _idle(driver)


def terminal_output(driver, record):
    session_id = _ssh(driver)
    session = driver.focused()
    padding = int(session["Columns"] * 0.37)
    driver.command(r"printf '%*s\033[48;2;0;255;0;30m@ perf history\033[0m\n' "
                   + f"{padding} ''; seq 1 {session['Rows'] + 8}; " + r"printf '\nBURROW_PERF_HISTORY_READY\n'")
    driver.output("\nBURROW_PERF_HISTORY_READY\n")
    driver.shell_ready()
    _idle(driver)
    x, y = _center(_terminal(driver, session_id))

    def wheel(dy):
        return lambda: driver.input(dict(type="wheel", x=x, y=y, dx=0, dy=dy, precise=True))

    def scroll_gesture(dy):
        def send():
            count = 48
            event = dict(type="wheel", x=x, y=y, dx=0, dy=dy / count, precise=True)
            next_event = time.monotonic()
            for _ in range(count):
                driver.call("input", dict(events=[event]), check_focus=False)
                next_event += 0.007
                time.sleep(max(0, next_event - time.monotonic()))

        return send

    def marker_visible():
        driver.menu("Measure pane ink")
        bands = json.loads((driver.task_dir / "pane-pixels.json").read_text())
        return bands[0][0] >= 0

    _check(not marker_visible(), "terminal benchmark marker is not in history yet")
    record("history-scroll", scroll_gesture(-330), settle=0.25)
    driver.wait("scrolled history marker painted", marker_visible)
    record("scrollbar-fade", wheel(2), settle=1.55, frame_window="scrollbar-fade")
    record("return-to-live", scroll_gesture(400), settle=0.25)
    driver.wait("history marker out of terminal view", lambda: not marker_visible())

    driver.focus_terminal(session_id=session_id)
    driver.text(r"sleep .25; printf '\nBURROW_PERF_LIVE_OUTPUT\n'")
    _idle(driver)
    record("live-output", lambda: driver.key("Enter"), settle=0.85, target_fps=60, frame_window="terminal-slide")
    driver.output("\nBURROW_PERF_LIVE_OUTPUT\n")
    driver.shell_ready()
    _idle(driver)


def navigation_and_overlays(driver, record):
    driver.page("SSH", 0)
    record("files-page", _button(driver, "SFTP / FTP", ("tab",)))
    driver.wait("files page selected", lambda: driver.snapshot()["Section"] == 1)
    _idle(driver)
    record("ssh-page", _button(driver, "SSH", ("tab",)))
    driver.wait("SSH page selected", lambda: driver.snapshot()["Section"] == 0)
    _idle(driver)

    record("menu-open", _button(driver, "添加", ("menuButton",)))
    _node(driver, "添加主机", ("menuItem",))
    record("dialog-open", _button(driver, "添加主机", ("menuItem",)))
    _node(driver, "新建 SSH 会话", ("dialog",))
    _idle(driver)
    if _nodes(driver, "远端系统", ("popUpButton",)):
        _button(driver, "高级", ("disclosure",))()
        _gone(driver, "远端系统", ("popUpButton",))
        _idle(driver)
    record("disclosure-open", _button(driver, "高级", ("disclosure",)))
    _node(driver, "远端系统", ("popUpButton",))
    _idle(driver)
    record("disclosure-close", _button(driver, "高级", ("disclosure",)))
    _gone(driver, "远端系统", ("popUpButton",))
    _idle(driver)
    record("dialog-dismiss", _button(driver, "取消"))
    _gone(driver, "新建 SSH 会话", ("dialog",))
    _idle(driver)

    record("settings-open", _button(driver, "设置", ("tab",)))
    driver.wait("settings page opened", lambda: driver.snapshot()["SettingsOpen"])
    _idle(driver)
    _button(driver, "通用")()
    _idle(driver)
    record("dropdown-open", _button(driver, "语言", ("popUpButton",)))
    _node(driver, "English", ("listItem", "menuItem"))
    record("dropdown-dismiss", lambda: driver.key("Escape"))
    _gone(driver, "English", ("listItem", "menuItem"))
    _idle(driver)
    record("settings-category", _button(driver, "终端"))
    driver.wait("terminal settings selected", lambda: _checked(driver, "终端", "button"))
    _idle(driver)
    initial = _checked(driver, "光标闪烁", "switch")
    record("switch", _button(driver, "光标闪烁", ("switch",)))
    driver.wait("cursor preference changed", lambda: _checked(driver, "光标闪烁", "switch") != initial)
    _button(driver, "光标闪烁", ("switch",))()
    driver.wait("cursor preference restored", lambda: _checked(driver, "光标闪烁", "switch") == initial)
    driver.page("SSH", 0)
    driver.wait("settings closed", lambda: not driver.snapshot()["SettingsOpen"])
    _idle(driver)


def monitor_updates(driver, record):
    _ssh(driver)
    driver.menu("Toggle held monitor samples")
    try:
        _button(driver, "服务器监控", ("toggleButton",))()
        _node(driver, "采集中", ("status",))
        time.sleep(0.65)
        record("skeleton", lambda: None, settle=2.25, target_fps=30, frame_window="monitor-skeleton")
        _node(driver, "采集中", ("status",))
    finally:
        driver.menu("Toggle held monitor samples")
    _node(driver, "实时", ("status",))
    # Allow a full pulse after the next two-second sample, even if one just arrived.
    record("live-samples", lambda: None, settle=3.25, target_fps=30, frame_window="monitor-pulse")
    _check(bool(_nodes(driver, "实时", ("status",))), "monitor lost its live connection during sampling")
    _button(driver, "服务器监控", ("toggleButton",))()
    _gone(driver, "服务器状态", ("text",))
    _idle(driver)


def transfers(driver, record):
    driver.page("SFTP / FTP", 1)
    local = driver.config_root / "animation-transfer"
    local.mkdir(mode=0o700, exist_ok=True)
    ftp = _fixture(driver, "ftp")
    # vsftpd is rate-limited to 1 MiB/s. Build a disposable, read-only
    # download source, large enough to observe intermediate progress.
    token = uuid.uuid4().hex[:12]
    name = f"animation-{token}.bin"
    remote = "/home/burrow/" + name
    size = 8 << 20
    _docker(ftp, "truncate", "-s", str(size), remote)
    _docker(ftp, "chmod", "0644", remote)
    site = "Animation FTP " + token[:6]
    _create_site(driver, site, "ftp", local, "/")

    if not driver.snapshot()["LocalOpen"]:
        _button(driver, "显示本地面板", ("toggleButton",))()
        driver.wait("initial local file pane opened", lambda: driver.snapshot()["LocalOpen"])
        _idle(driver)
    record("local-pane-close", _button(driver, "隐藏本地面板", ("toggleButton",)))
    driver.wait("local file pane closed", lambda: not driver.snapshot()["LocalOpen"])
    _idle(driver)
    record("local-pane-open", _button(driver, "显示本地面板", ("toggleButton",)))
    driver.wait("local file pane opened", lambda: driver.snapshot()["LocalOpen"])
    _file_ready(driver, site)

    record("dock-collapse", _button(driver, "折叠传输列表"))
    _node(driver, "展开传输列表")
    _idle(driver)
    record("dock-expand", _button(driver, "展开传输列表"))
    _node(driver, "折叠传输列表")
    _idle(driver)

    row = _row(driver, name, True)
    target = _file_ready(driver, site)["LocalBounds"]
    start = _drag_start(driver, row)
    end = target["x"] + target["width"] * 0.6, target["y"] + target["height"] * 0.65
    for fraction in (0.25, 0.5, 0.75, 1):
        driver.input(dict(type="pointerMove", x=start[0] + (end[0] - start[0]) * fraction,
                          y=start[1] + (end[1] - start[1]) * fraction))
    record("queue-drop", lambda: _release(driver, end), settle=1.5, observation="latency",
           presentation_marker="transfer-row:" + name)
    _task(driver, name, lambda task: task["Transferred"] > 0 and task["State"] == CONNECTED)
    _button(driver, "全部暂停")()
    paused = _task(driver, name, lambda task: task["State"] == PAUSED and not task["RunPresent"])
    _idle(driver)
    # The FTP fixture must resend the verified source prefix before new
    # bytes move the progress bar. This wait is outside the active interval.
    verification = paused["Transferred"] / (1 << 20)
    record("resume-progress", _button(driver, "全部继续"), settle=verification + 1.55,
           frame_window="transfer-progress")
    _task(driver, name, lambda task: task["Transferred"] > paused["Transferred"])
    _task(driver, name, lambda task: task["State"] == DONE)
    _check((local / name).stat().st_size == size, "file transfer did not publish the expected fixture bytes")
    _button(driver, "清除已完成")()
    _idle(driver)
    driver.close_file_tab(site)
    driver.page("SSH", 0)


def catalog_drag(driver, record):
    driver.page("SSH", 0)
    _button(driver, "添加", ("menuButton",))()
    _button(driver, "新建分组", ("menuItem",))()
    group = "Animation Folder " + uuid.uuid4().hex[:6]
    _fill(driver, "分组名称", group)
    _button(driver, "创建")()
    _gone(driver, "新建分组", ("dialog",))
    driver.settled()
    _idle(driver)

    def groups():
        return {item["Name"]: item["Hosts"] for item in driver.snapshot()["SSHGroups"]}

    host = "Docker Agent"
    host_id = next(profile["ID"] for profile in driver.profiles(0) if profile["Name"] == host)

    def move(destination, phase):
        node = driver.wait("visible sidebar host " + host, lambda: driver.node(host, "listItem"))
        target = _center(_node(driver, destination))
        start = _drag_start(driver, node)
        for fraction in (0.25, 0.5, 0.75, 1):
            driver.input(dict(type="pointerMove", x=start[0] + (target[0] - start[0]) * fraction,
                              y=start[1] + (target[1] - start[1]) * fraction))
        record(phase, lambda: _release(driver, target))
        driver.wait("host dropped into " + destination, lambda: host_id in groups().get(destination, ()))
        driver.settled()
        _idle(driver)

    move(group, "move-in")
    move("Docker integration", "move-out")
    x, y = _center(_node(driver, group))
    driver.input(dict(type="click", x=x, y=y, button="right"))
    _button(driver, "删除分组", ("menuItem",))()
    _node(driver, "删除分组？", ("dialog",))
    _button(driver, "删除")()
    driver.wait("temporary catalog group removed", lambda: group not in groups())
    driver.settled()
    _idle(driver)


def reduced_motion_toast(driver, record):
    motions = {"system": "跟随系统", "on": "始终开启", "off": "关闭"}
    previous_motion = _preferences(driver).get("reduceMotion", "system")
    local_was_open = driver.snapshot()["LocalOpen"]

    def set_motion(mode):
        _settings_page(driver, "外观")
        label = motions[mode]

        def option():
            nodes = driver.nodes()
            groups = {node["id"] for node in nodes
                      if node.get("label") == "减少动态效果" and node.get("role") == "radioGroup"}
            return next((node for node in nodes if node.get("parent") in groups
                         and node.get("label") == label and node.get("role") in ("radio", "radioButton")), None)

        node = driver.wait("reduce motion option " + label, option)
        if "offscreen" in node.get("states", []):
            driver.call("act", dict(id=node["id"], action="scrollIntoView"))
            _idle(driver)
            node = driver.wait("scrolled reduce motion option " + label, option)
        if "checked" not in node.get("states", []):
            _click(driver, _center(node))()
        driver.wait("selected and saved reduce motion " + label, lambda:
                    "checked" in (option() or {}).get("states", [])
                    and _preferences(driver).get("reduceMotion", "system") == mode)
        _idle(driver)

    set_motion("on")
    ftp = _fixture(driver, "ftp")
    token = uuid.uuid4().hex[:8]
    folder = "toast-denied-" + token
    local = driver.config_root / folder
    local.mkdir(mode=0o700)
    name = "toast-" + token + ".txt"
    (local / name).write_text("permission-denied fixture\n")
    remote = "/home/burrow/" + folder
    _docker(ftp, "install", "-d", "-o", "burrow", "-g", "burrow", "-m", "000", remote)
    site = "Toast FTP " + token
    _create_site(driver, site, "ftp", local, "/")
    dock_was_collapsed = bool(_nodes(driver, "展开传输列表", ("button",)))
    if dock_was_collapsed:
        _button(driver, "展开传输列表")()
        _idle(driver)
    _check(not _nodes(driver, "关闭通知", ("button",)), "a notification was already open")

    end = _center(_row(driver, folder, True))
    start = _drag_start(driver, _row(driver, name, False))
    for step in range(1, 9):
        fraction = step / 8
        driver.input(dict(type="pointerMove", x=start[0] + (end[0] - start[0]) * fraction,
                          y=start[1] + (end[1] - start[1]) * fraction))
    title = name + " 传输失败"
    record("denied-upload", lambda: _release(driver, end), settle=2, observation="latency",
           presentation_marker="toast-visible:" + title)
    _node(driver, title, ("text",))
    tasks = driver.snapshot().get("TransferTasks") or []
    _check(any(task["Name"] == name and task["State"] == FAILED and task["ErrorText"]
               for task in tasks), "notification did not correspond to a failed upload")
    record("toast-dismiss", _button(driver, "关闭通知"), settle=0.3, observation="latency",
           presentation_marker="toast-cleared")
    driver.wait("notification dismissed by its close button",
                lambda: not _nodes(driver, title, ("text",)) and not _nodes(driver, "关闭通知", ("button",)),
                timeout=0.5)

    _docker(ftp, "chmod", "755", remote)
    _docker(ftp, "test", "!", "-e", remote + "/" + name)
    _check(len(_nodes(driver, "移除失败任务", ("button",))) == 1, "failed fixture task removal is not unique")
    _button(driver, "移除失败任务")()
    driver.wait("failed fixture upload removed", lambda:
                not any(task["Name"] == name for task in driver.snapshot().get("TransferTasks") or []))
    if dock_was_collapsed:
        _button(driver, "折叠传输列表")()
        _node(driver, "展开传输列表")
    if not local_was_open:
        _button(driver, "隐藏本地面板", ("toggleButton",))()
        driver.wait("restored local panel visibility", lambda: not driver.snapshot()["LocalOpen"])
    driver.close_file_tab(site)
    set_motion(previous_motion)
    driver.page("SSH", 0)
    _idle(driver)


SCENARIOS = {
    "terminal-layout": (None, terminal_layout),
    "terminal-drag": (None, terminal_drag),
    "panels": (None, panels),
    "terminal-output": (None, terminal_output),
    "navigation-and-overlays": (None, navigation_and_overlays),
    "monitor-updates": (None, monitor_updates),
    "transfers": (None, transfers),
    "catalog-drag": (None, catalog_drag),
}


EXTRA_SCENARIOS = {"reduced-motion-toast": (None, reduced_motion_toast)}


def run_scenarios(driver, measure, selected=None):
    """Measure each named action, with selectors and assertions outside sampling."""
    completed = []
    available = SCENARIOS | EXTRA_SCENARIOS
    for name in SCENARIOS if selected is None else selected:
        fps, scenario = available[name]

        def record(phase, action, *, settle=0.65, frame_window=None, target_fps=fps, observation="trigger",
                   presentation_marker=None):
            driver.window_focused()
            measure(f"{name}/{phase}", target_fps, action, settle=settle, frame_window=frame_window,
                    observation=observation, presentation_marker=presentation_marker)

        try:
            scenario(driver, record)
        except RuntimeError as error:
            raise RuntimeError(f"{name}: {error}") from error
        completed.append(name)
    return completed
