import argparse
import base64
import hashlib
import ipaddress
import json
import math
import os
import queue
import re
import struct
import subprocess
import tempfile
from pathlib import Path
import threading
import time
import uuid
import wave
import xml.etree.ElementTree as ET

ACTIVITY = "org.romate.probe/org.remote.probe.ControllerActivity"
WINDOW_XML = "/sdcard/remote-verification.xml"
VIDEO_STATS = re.compile(r"H\.264 (\d+)×(\d+) · 已解码 (\d+) 帧")


def open_session_drawer(find_node, tap):
    entry = find_node(lambda node: node.get("content-desc") == "会话设置" or node.get("text") == "关闭设置")
    if entry.get("content-desc") == "会话设置":
        tap(entry)


def verify_mini(adb, find_node, tap, lab, host):
    def enter():
        open_session_drawer(find_node, tap)
        tap(find_node(lambda node: node.get("text") == "小窗模式", 8))
        deadline = time.monotonic() + 12
        while time.monotonic() < deadline:
            state = adb("shell", "dumpsys", "activity", "activities")
            if re.search(r"Task\{[^\n]*mode=pinned", state):
                time.sleep(1.2)
                return
            time.sleep(.25)
        raise RuntimeError("Controller did not enter system picture-in-picture mode")

    def menu():
        state = adb("shell", "dumpsys", "activity", "activities")
        entry = re.search(r"mBounds=Rect\((\d+), (\d+) - (\d+), (\d+)\)[^\n]*mWindowingMode=pinned", state)
        if not entry:
            lines = [line.strip() for line in state.splitlines() if "mode=pinned" in line or "mBounds=" in line]
            raise RuntimeError("No pinned bounds " + repr(lines[:6]))
        x, y, right, bottom = map(int, entry.groups())
        print("Pinned desktop bounds:", x, y, right, bottom, flush=True)
        cx, cy = str((x + right) // 2), str((y + bottom) // 2)
        adb("shell", "input", "tap", cx, cy)
        time.sleep(.52)
        # SystemUI's PiP buttons are on a separate input surface, outside
        # the app's accessibility tree on the API 35 test device.
        return cx, cy, bottom

    previous = int(VIDEO_STATS.search(find_node(lambda n: VIDEO_STATS.search(n.get("text", "")))["text"])[3])
    start = len(lab.trace)
    enter()
    print("Android entered system PiP.", flush=True)
    time.sleep(2)
    cx, cy, _ = menu()
    adb("shell", "input", "tap", cx, cy)
    active = find_node(lambda n: n.get("text", "").startswith("键鼠已授权") and VIDEO_STATS.search(n.get("text", "")), 16)
    if int(VIDEO_STATS.search(active["text"])[3]) <= previous or any(r[0] == "lab-button" for r in lab.trace[start:]):
        raise RuntimeError("Video did not advance, or PiP forwarded a system tap")
    tap(find_node(lambda n: n.get("class") == "android.webkit.WebView", 6))
    time.sleep(1)
    if [r[2:] for r in lab.trace[start:] if r[0] == "lab-button"] != [["0", "true"], ["0", "false"]]:
        raise RuntimeError("Expanded session did not deliver exactly one click")
    enter()
    cx, _, bottom = menu()
    adb("shell", "input", "tap", cx, str(bottom - 35))
    if host.wait(timeout=12) != 0:
        raise RuntimeError("Closing PiP did not disconnect the host")
    print("Expanded PiP with advancing video and one click, then ended the session from PiP.", flush=True)


def verify_route_click(find_node, tap, lab, expected):
    view = find_node(lambda n: n.get("class") == "android.webkit.WebView", 6)
    before = len(lab.trace)
    tap(view)
    deadline = time.monotonic() + 3
    while True:
        clicks = [row[2:] for row in lab.trace[before:] if row[0] == "lab-button"]
        if len(clicks) >= 2 or time.monotonic() >= deadline:
            break
        time.sleep(.05)
    if clicks != [["0", "true"], ["0", "false"]]:
        raise RuntimeError(f"did not receive exactly one click after switching to {expected}")


def verify_wifi_roam(adb, find_node, tap, lab):
    """API 35 test AVD only. Verify the actual default network, not just the Wi-Fi toggle."""
    def route():
        state = adb("shell", "dumpsys", "connectivity")
        active = re.search(r"Active default network:\s*(\d+)", state)
        if active:
            record = re.search(r"NetworkAgentInfo\{network\{" + active[1] + r"\}[^\n]*?ni\{(MOBILE|WIFI)\b", state)
            if record:
                return record[1], active[1]
        return None, None

    def wait_route(kind, previous):
        started = time.monotonic()
        rejoin = kind == "WIFI" and previous is not None
        deadline = started + 24
        while time.monotonic() < deadline:
            current, network = route()
            if current == kind and previous != network:
                return network
            # In an offline lab Android may disable auto-join for its own
            # virtual AP. Only reselect the network checked before this test.
            if rejoin and time.monotonic() - started >= 4:
                rejoin = False
                if 'Wifi is not connected' in adb("shell", "cmd", "wifi", "status"):
                    adb("shell", "cmd", "wifi", "connect-network", "AndroidWifi", "open")
            time.sleep(.4)
        raise RuntimeError(f"The AVD did not change its default network to {kind}")

    def decoded(previous):
        def ready(n):
            text = n.get("text", "")
            report = VIDEO_STATS.search(text)
            return text.startswith("键鼠已授权") and report and int(report[3]) > previous
        report = find_node(ready, 24)["text"]
        path = next((key for key in ("直连", "中继 UDP", "中继 TCP", "中继") if key in report), None)
        if not path:
            raise RuntimeError("No selected candidate pair after switching interfaces")
        return int(VIDEO_STATS.search(report)[3]), path

    if (adb("shell", "getprop", "ro.kernel.qemu").strip() != "1"
            or adb("shell", "getprop", "ro.build.version.sdk").strip() != "35"
            or adb("shell", "settings", "get", "global", "wifi_on").strip() != "1"
            or adb("shell", "settings", "get", "global", "mobile_data").strip() != "1"
            or 'Wifi is connected to "AndroidWifi"' not in adb("shell", "cmd", "wifi", "status")):
        raise RuntimeError("Start the disposable API 35 AVD with AndroidWifi and mobile data enabled")
    prior = wait_route("WIFI", None)
    decoded(0)
    verify_route_click(find_node, tap, lab, "initial Wi-Fi")
    disabled = False
    try:
        for expected, action in (("MOBILE", "disable"), ("WIFI", "enable")):
            first = len(lab.trace)
            start = time.monotonic()
            disabled = True
            adb("shell", "svc", "wifi", action)
            prior = wait_route(expected, prior)
            disabled = action != "enable"
            observed = time.monotonic() - start
            # Give the address callback, its debounce and candidate collection
            # time to run. Verify progression after possible decoder replacement.
            time.sleep(4)
            frames, _ = decoded(0)
            last, path = decoded(frames)
            verify_route_click(find_node, tap, lab, expected)
            events = lab.trace[first:]
            pauses = [x[1] for x in events if x[0] == "interrupted"]
            resumes = [x[1] for x in events if x[0] == "resumed"]
            if len(pauses) != len(resumes) or any(end < begin for begin, end in zip(pauses, resumes)):
                raise RuntimeError("Unmatched host interruption or recovery during Wi-Fi roam")
            print(f"Default network changed to {expected} in {observed:.2f}s including polling, {path}, "
                  f"decoded {frames} -> {last}, paired click, host pause intervals (ms) "
                  f"{[end - begin for begin, end in zip(pauses, resumes)]}.", flush=True)
    finally:
        if disabled:
            adb("shell", "svc", "wifi", "enable")


def verify_routes(adb, find_node, tap, lab, relay):
    choices = ("中继 " + relay.upper(), "自动（直连优先）")
    for choice, expected in zip(choices, (choices[0], "直连")):
        open_session_drawer(find_node, tap)
        def route_button(node):
            return node.get("text") == "切换线路" and node.get("enabled") == "true"

        try:
            button = find_node(route_button, 4)
        except RuntimeError:
            pane = find_node(lambda node: node.get("class") == "android.widget.ScrollView", 6)
            x1, y1, x2, y2 = map(int, re.findall(r"\d+", pane["bounds"]))
            x, margin = str((x1 + x2) // 2), (y2 - y1) // 5
            adb("shell", "input", "swipe", x, str(y2 - margin), x, str(y1 + margin), "350")
            button = find_node(route_button, 10)
        tap(button)
        option = find_node(lambda node: node.get("text") == choice, 8)
        started = time.monotonic()
        tap(option)
        previous = 0
        for _ in range(2):
            def resumed(node):
                text = node.get("text", "")
                match = VIDEO_STATS.search(text)
                return (match and text.startswith("键鼠已授权") and expected in text
                        and int(match[3]) > previous)

            previous = int(VIDEO_STATS.search(find_node(resumed, 24)["text"])[3])
        verify_route_click(find_node, tap, lab, expected)
        print(f"Android selected {choice}, decoded on {expected} and delivered a full click in "
              f"{time.monotonic() - started:.2f}s including UI polling.", flush=True)


def disconnect_session(adb, find_node, tap):
    open_session_drawer(find_node, tap)

    def disconnect_button(node):
        return node.get("text") == "断开" and node.get("enabled") == "true"

    try:
        button = find_node(disconnect_button, 5)
    except RuntimeError:
        pane = find_node(lambda node: node.get("class") == "android.widget.ScrollView", 5)
        x1, y1, x2, y2 = map(int, re.findall(r"\d+", pane["bounds"]))
        x = str((x1 + x2) // 2)
        margin = (y2 - y1) // 5
        for _ in range(2):
            adb("shell", "input", "swipe", x, str(y2 - margin), x, str(y1 + margin), "350")
        button = find_node(disconnect_button, 8)
    tap(button)


def wait_for_ime(adb, visible):
    deadline = time.monotonic() + 8
    while time.monotonic() < deadline:
        if ("mInputShown=true" in adb("shell", "dumpsys", "input_method")) == visible:
            return
        time.sleep(0.25)
    raise RuntimeError(f"The Android native keyboard did not become {'visible' if visible else 'hidden'}")


def verify_diagnostics(find_node, tap, path, current, recovered=False):
    if current:
        open_session_drawer(find_node, tap)
    label = "连接诊断" if current else "上次连接诊断"
    tap(find_node(lambda node: node.get("text") == label))

    def valid_report(node):
        report = node.get("text", "")
        return (report.startswith("开始时间") and "收到首帧" in report and "网络往返时间" in report
                and re.search(r"视频接收码率\s+[1-9][0-9]* kbps", report))

    report = find_node(valid_report)["text"]
    timing = re.search(r"应答至首帧回调\s+(\d+) ms", report)
    clicks = re.search(r"点击至光标回报（近 30 秒，(\d+) 次）\s+P50 / P95\s+(\d+) / (\d+) ms，不含画面", report)
    if timing or clicks:
        print("Controller diagnostics first-frame ms, click count/P50/P95 ms:",
              timing[1] if timing else None, clicks.groups() if clicks else None, flush=True)
    if path and ("连接路径  " + path) not in report:
        raise RuntimeError("Connection diagnostics did not match the selected route")
    if re.search(r"\b(?:[0-9]{1,3}\.){3}[0-9]{1,3}\b|://|\bsdp\b", report, re.IGNORECASE):
        raise RuntimeError("Connection diagnostics disclosed raw network information")
    if recovered and ("网络中断，开始恢复" not in report or "视频恢复" not in report):
        raise RuntimeError("Connection diagnostics did not record the outage and recovery")
    if not current and not any(state in report for state in ("本端主动结束", "主机结束会话")):
        raise RuntimeError("Connection diagnostics did not record how the session ended")
    tap(find_node(lambda node: node.get("text") == ("关闭" if current else "复制报告")))
    if current:
        tap(find_node(lambda node: node.get("text") == "关闭设置"))
    return report


def verify_clipboard(adb, find_node, tap, host_event, host_command, previous_epoch=None, sync=False):
    epoch = host_event("clipboard-ready")["code"]
    if not re.fullmatch(r"[a-f0-9]{16}", epoch) or epoch == previous_epoch:
        raise RuntimeError("The clipboard channel reused or omitted its session epoch")
    tap(find_node(lambda node: node.get("text") == "剪贴板"))
    find_node(lambda node: node.get("text") == "复制收到的文字" and node.get("enabled") == "false")
    if sync:
        find_node(lambda node: node.get("text") == "同步本次会话中新复制的文本" and node.get("checked") == "true")
        if not host_event("clipboard-sync").get("clipboard", False):
            raise RuntimeError("Android did not advertise automatic synchronization on connection")
        host_command(f"clipboard-sync {epoch}/1")
    outgoing = find_node(lambda node: node.get("class") == "android.widget.EditText")
    from_android = "Remote-Android-synthetic"
    tap(outgoing)
    adb("shell", "input", "text", from_android)
    adb("shell", "input", "keyevent", "KEYCODE_BACK")
    tap(find_node(lambda node: node.get("text") == "发送文字"))
    if host_event("clipboard-text")["text"] != from_android:
        raise RuntimeError("Windows did not receive the synthetic Android text")
    from_windows = "Remote Windows · 合成文字 🧪"
    encoded = base64.b64encode(from_windows.encode("utf-8")).decode("ascii")
    host_command(f"clipboard-send {epoch} {encoded}")
    host_event("clipboard-sent")
    find_node(lambda node: node.get("text") == from_windows)
    find_node(lambda node: node.get("text") == "复制收到的文字" and node.get("enabled") == "true")
    if sync:
        automatic = "Remote-new-clipboard-" + uuid.uuid4().hex[:8]
        tap(find_node(lambda node: node.get("class") == "android.widget.EditText"))
        adb("shell", "input", "text", automatic)
        adb("shell", "input", "keycombination", "KEYCODE_CTRL_LEFT", "KEYCODE_A")
        adb("shell", "input", "keyevent", "KEYCODE_COPY")
        if host_event("clipboard-text")["text"] != automatic:
            raise RuntimeError("Android did not transmit its newly copied plain text")
        adb("shell", "input", "keyevent", "KEYCODE_BACK")
        synced_text = "Remote-Windows-auto-" + uuid.uuid4().hex[:8]
        encoded = base64.b64encode(synced_text.encode("utf-8")).decode("ascii")
        host_command(f"clipboard-send {epoch} {encoded}")
        host_event("clipboard-sent")
        find_node(lambda node: node.get("text") == synced_text)
        tap(find_node(lambda node: node.get("text") == "读取本机剪贴板"))
        find_node(lambda node: node.get("class") == "android.widget.EditText" and node.get("text") == synced_text)
        tap(find_node(lambda node: node.get("text") == "同步本次会话中新复制的文本" and node.get("checked") == "true"))
        if host_event("clipboard-sync").get("clipboard", False):
            raise RuntimeError("The controller did not send the explicit clipboard off preference")
        preview_only = "Remote-Windows-preview-" + uuid.uuid4().hex[:8]
        encoded = base64.b64encode(preview_only.encode("utf-8")).decode("ascii")
        host_command(f"clipboard-send {epoch} {encoded}")
        host_event("clipboard-sent")
        find_node(lambda node: node.get("text") == preview_only)
        tap(find_node(lambda node: node.get("text") == "读取本机剪贴板"))
        find_node(lambda node: node.get("class") == "android.widget.EditText" and node.get("text") == synced_text)
        tap(find_node(lambda node: node.get("text") == "同步本次会话中新复制的文本" and node.get("checked") == "false"))
        print("Android automatically sent a new clipboard copy and received peer text into its local clipboard.", flush=True)
    tap(find_node(lambda node: node.get("text") == "关闭"))
    print("Both endpoints exchanged synthetic text with the approved clipboard channel.", flush=True)
    return epoch


def verify_files(adb, nodes, find_node, tap, host_event, host_command):
    def button(*labels):
        matches = {label.casefold() for label in labels}
        return find_node(lambda node: node.get("text", "").casefold() in matches and node.get("enabled") == "true", 15)

    def open_downloads():
        if any(n.attrib.get("text") in ("Downloads", "下载内容", "下载") for n in nodes()):
            return
        tap(find_node(lambda node: node.get("content-desc") in (
            "Show roots", "Open navigation drawer", "显示根目录", "打开导航抽屉"), 10))
        tap(button("Downloads", "下载内容", "下载"))

    def local_command(action, token, path):
        encoded = base64.b64encode(str(path.resolve()).encode("utf-8")).decode("ascii")
        host_command(f"file {action} {token} {encoded}")

    epoch = host_event("file-ready")["code"]
    unique = uuid.uuid4().hex[:8]
    windows_name = f"remote-win-{unique}.bin"
    android_name = f"remote-android-{unique}.bin"
    android_sent = f"/sdcard/Download/{android_name}"
    android_saved = f"/sdcard/Download/{windows_name}"
    payload = bytes(range(256)) * 264 + b"Remote fixture"
    digest = hashlib.sha256(payload).hexdigest()
    with tempfile.TemporaryDirectory(prefix="remote-transfer-", dir="out") as folder:
        directory = Path(folder)
        source = directory / windows_name
        source.write_bytes(payload)
        try:
            local_command("send", epoch, source)
            host_event("file-offered")
            tap(button("接收文件"))
            tap(button("接收文件"))
            host_event("file-sent")
            tap(button("保存到本机"))
            find_node(lambda node: "documentsui" in node.get("package", ""), 10)
            open_downloads()
            tap(button("Save", "保存"))
            find_node(lambda node: node.get("text", "").startswith("已保存 · " + windows_name), 20)
            if not adb("shell", "sha256sum", android_saved).startswith(digest):
                raise RuntimeError("The Android file differs from the synthetic Windows file")
            adb("push", str(source), android_sent)
            tap(button("发送文件"))
            find_node(lambda node: "documentsui" in node.get("package", ""), 10)
            open_downloads()
            tap(button(android_name))
            request = host_event("file-request")
            if request["text"] != android_name or request["size"] != len(payload):
                raise RuntimeError("The Windows file request reported incorrect metadata")
            target = directory / android_name
            local_command("accept", request["code"], target)
            host_event("file-saved")
            find_node(lambda node: node.get("text", "").startswith("Windows 已接收 · " + android_name), 18)
            if hashlib.sha256(target.read_bytes()).hexdigest() != digest:
                raise RuntimeError("The Windows file differs from the synthetic Android file")
            tap(button("关闭"))
        finally:
            adb("shell", "rm", "-f", android_sent, android_saved)
    print(f"Both endpoints saved and verified a {len(payload)}-byte synthetic file.", flush=True)


def audio_processes(host, executable):
    output = subprocess.check_output([
        "powershell.exe", "-NoProfile", "-Command",
        f'Get-CimInstance Win32_Process -Filter "ParentProcessId={host.pid}" | Select-Object -ExpandProperty Name',
    ], text=True, timeout=10)
    return Path(executable).name.casefold() in {name.strip().casefold() for name in output.splitlines()}


def verify_audio(adb, find_node, tap, host, executable, resumed=False, legacy=False, auto=False, original_mute=None):
    from fixtures.endpoint_mute import default_endpoint_muted
    label = "关闭声音" if auto else "开启声音"
    play = find_node(lambda item: item.get("text") == label and item.get("enabled") == "true", 20)
    pid = adb("shell", "pidof", "org.romate.probe").strip()
    if not pid.isdecimal():
        raise RuntimeError("could not identify the Android controller process")

    def audio_log():
        return adb("logcat", "-d", f"--pid={pid}", "-s", "RemoteAudio:I")

    log = audio_log()
    baseline = log.count("Decoded system audio playing")
    stopped = log.count("Windows system audio stopped")
    if resumed and baseline == 0:
        raise RuntimeError("Android did not record audio playback before recovery")
    if not auto and not resumed and baseline != 0:
        raise RuntimeError("Android started playing audio before the audio switch was enabled")
    if not auto and not legacy and audio_processes(host, executable):
        raise RuntimeError("Windows was capturing system audio while the switch was off")
    Path("out").mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="remote-audio-", dir="out") as directory:
        fixture = (Path(directory) / "tone.wav").resolve()
        with wave.open(str(fixture), "wb") as output:
            output.setparams((1, 2, 48000, 0, "NONE", "not compressed"))
            tone = [round(1600 * math.sin(2 * math.pi * 660 * i / 48000)) for i in range(48000)]
            output.writeframes(struct.pack("<48000h", *tone) * 5)
        with subprocess.Popen([
            "powershell.exe", "-NoProfile", "-Command",
            "(New-Object System.Media.SoundPlayer $env:REMOTE_TEST_SOUND).PlaySync()",
        ], env={**os.environ, "REMOTE_TEST_SOUND": str(fixture)},
                creationflags=subprocess.CREATE_NO_WINDOW) as player:
            try:
                if not auto:
                    tap(play)
                if original_mute is not None:
                    deadline = time.monotonic() + 5
                    while not default_endpoint_muted():
                        if time.monotonic() >= deadline:
                            raise RuntimeError("The Windows playback endpoint was not muted")
                        time.sleep(0.05)
                deadline = time.monotonic() + 10
                while audio_log().count("Decoded system audio playing") <= (0 if auto else baseline):
                    if time.monotonic() >= deadline:
                        raise RuntimeError("Android did not report decoded non-silent system audio")
                    time.sleep(0.25)
                tap(find_node(lambda item: item.get("text") == "关闭声音"))
                find_node(lambda item: item.get("text") == "开启声音")
                if legacy:
                    print("A mixed-version session played and muted system audio.", flush=True)
                    return
                deadline = time.monotonic() + 8
                while audio_log().count("Windows system audio stopped") == stopped:
                    if time.monotonic() >= deadline:
                        raise RuntimeError("Windows did not acknowledge stopping the audio source")
                    time.sleep(0.25)
                if audio_processes(host, executable):
                    raise RuntimeError("Windows retained the audio capture process after muting")
                if original_mute is not None and default_endpoint_muted() != original_mute:
                    raise RuntimeError("Windows did not restore its previous mute state")
                print("Android decoded non-silent Opus; Windows stopped capture after mute.", flush=True)
            finally:
                if player.poll() is None:
                    player.terminate()


def verify_bluetooth_mouse(adb_command, allow_control, check_hover, click_bounds, measure_latency):
    from ctypes import byref, c_void_p, windll, wintypes
    win = windll.user32
    win.SetProcessDpiAwarenessContext(c_void_p(-4))

    def position():
        point = wintypes.POINT()
        if not win.GetPhysicalCursorPos(byref(point)):
            raise RuntimeError("the Windows cursor is unavailable")
        return point.x, point.y

    original = position()
    device = {"command": "register", "id": 1, "name": "Remote hover test mouse", "vid": 6353, "pid": 514,
              "bus": "bluetooth", "configuration": [{"type": 100, "data": [1, 2]},
              {"type": 101, "data": [272, 273]}, {"type": 102, "data": [0, 1]}]}
    with subprocess.Popen([*adb_command, "shell", "su", "0", "uinput", "-"], stdin=subprocess.PIPE, text=True) as mouse:
        def send(event):
            mouse.stdin.write(json.dumps(event) + "\n")
            mouse.stdin.flush()

        try:
            send(device)
            time.sleep(1.5)
            def move(dx):
                send({"id": 1, "command": "inject", "events": [2, 0, dx, 0, 0, 0]})
                time.sleep(.5)
                return position()

            baseline = move(2)  # Wake the new Android pointer device before measuring.
            if measure_latency:
                move(5)
                move(-5)
                from fixtures.mouse_latency import measure_feedback
                measure_feedback(adb_command, send, position)
            if check_hover:
                left = move(-5)
                right = move(10)
                returned = move(-10)
                if allow_control:
                    if not (left[0] < right[0] and returned[0] < right[0] and left[1] == right[1] == returned[1]):
                        raise RuntimeError(f"button-free mouse hover did not move the Windows cursor: {left}, {right}, {returned}")
                elif any(point != baseline for point in (left, right, returned)):
                    raise RuntimeError(f"Windows cursor moved during view-only hover: {baseline}, {left}, {right}, {returned}")
                print(f"Bluetooth mouse hover, control={allow_control}: {left}, {right}, {returned}", flush=True)
            if click_bounds:
                verify_primary_clicks(adb_command, allow_control, click_bounds, send, position)
        finally:
            mouse.stdin.close()
            win.SetPhysicalCursorPos(*original)


def verify_primary_clicks(adb_command, allow_control, video_bounds, send, position):
    from ctypes import windll
    import tkinter as tk

    win = windll.user32
    target = tk.Tk()
    seeded = False
    try:
        target.attributes("-fullscreen", True)
        target.attributes("-topmost", True)
        received = []
        target.bind("<ButtonPress-1>", lambda event: received.append("down"))
        target.bind("<ButtonRelease-1>", lambda event: received.append("up"))
        target.update()

        def bluetooth_click():
            for held in (1, 0):
                send({"id": 1, "command": "inject", "events": [1, 272, held, 0, 0, 0]})
                time.sleep(.15)
                target.update()

        def touch_click():
            x1, y1, x2, y2 = map(int, re.findall(r"\d+", video_bounds))
            subprocess.run([*adb_command, "shell", "input", "tap", str((x1 + x2) // 2),
                            str((y1 + y2) // 2)], check=True)

        def check_click(click, stale):
            nonlocal seeded
            if stale:
                if win.GetAsyncKeyState(1) & 0x8000 or target.winfo_containing(*position()) is None:
                    raise RuntimeError("The isolated Windows test surface cannot safely seed a left press")
                # Model a previous injector that exited between down and up.
                win.mouse_event(2, 0, 0, 0, 0)
                seeded = True
                time.sleep(.15)
                target.update()
                if not win.GetAsyncKeyState(1) & 0x8000:
                    raise RuntimeError("The test's stale left state was not established")
            received.clear()
            click()
            time.sleep(.35)
            target.update()
            expected = ["down", "up"] if allow_control else []
            if stale:
                expected.insert(0, "up")
            if received != expected:
                raise RuntimeError(f"{click.__name__}, stale={stale}: Windows received {received}, expected {expected}")
            if stale and win.GetAsyncKeyState(1) & 0x8000:
                raise RuntimeError("The remote click left the primary button held")
            seeded = False

        for click in (bluetooth_click, touch_click):
            check_click(click, False)
            if allow_control:
                check_click(click, True)
        print(f"Windows verified Bluetooth and touch primary clicks, control={allow_control}.", flush=True)
    finally:
        if seeded:
            win.mouse_event(4, 0, 0, 0, 0)
        target.destroy()


def verify_privacy(find_node, tap, host):
    # Inspect only windows created by this test process. The status area
    # must remain interactive and the panes must not be in the capture.
    import ctypes as c
    from ctypes import wintypes as w
    win = c.windll.user32
    win.GetDlgItem.restype = w.HWND

    def windows():
        found = {}

        @c.WINFUNCTYPE(w.BOOL, w.HWND, w.LPARAM)
        def visit(hw, _):
            owner = w.DWORD()
            win.GetWindowThreadProcessId(w.HWND(hw), c.byref(owner))
            if owner.value == host.pid and win.IsWindowVisible(w.HWND(hw)):
                name = c.create_unicode_buffer(128)
                win.GetClassNameW(w.HWND(hw), name, len(name))
                found.setdefault(name.value, []).append(w.HWND(hw))
            return True

        if not win.EnumWindows(visit, 0):
            raise RuntimeError("could not enumerate test windows")
        return found

    def button(text, enabled=True):
        return find_node(lambda item: item.get("text") == text and item.get("enabled") == str(enabled).lower(), 15)

    open_session_drawer(find_node, tap)
    control = find_node(lambda item: item.get("content-desc", "").startswith("控制模式 · "))
    if control.get("text") == "仅观看":
        tap(control)
        tap(find_node(lambda item: item.get("text") == "触屏" and item.get("checkable") == "true"))
    for attempt in range(2):
        tap(button("开启隐私屏"))
        button("关闭隐私屏")
        found = windows()
        panes = found.get("RemotePrivacyScreen", [])
        if len(panes) != win.GetSystemMetrics(80) or not panes or len(found.get("RemoteActiveControl", [])) != 1:
            raise RuntimeError("missing per-display curtains or control status")
        for pane in panes:
            affinity = w.DWORD()
            if not win.GetWindowDisplayAffinity(pane, c.byref(affinity)) or affinity.value != 0x11:
                raise RuntimeError("a privacy pane was not excluded from remote capture")
        status = found["RemoteActiveControl"][0]
        leave = win.GetDlgItem(status, 101)
        if not leave or not win.GetDlgItem(status, 102):
            raise RuntimeError("local privacy controls missing")
        if attempt == 0:
            tap(button("关闭隐私屏"))
            button("开启隐私屏")
        else:
            if not win.PostMessageW(w.HWND(leave), 0xf5, 0, 0):
                raise RuntimeError("could not use the test host's local exit button")
            button("本机已退出隐私屏", False)
        if windows().get("RemotePrivacyScreen"):
            raise RuntimeError("a privacy pane remained after exit")
    print("Android verified privacy on every Windows display, remote off and final local exit.", flush=True)


def verify_control(adb, find_node, tap, host, dimensions, virtual_input=False):
    # 只把可复验的测试文字和鼠标动作发送到受控的本地测试窗口。
    from ctypes import Structure, byref, c_long, c_void_p, windll

    class Point(Structure):
        _fields_ = [("x", c_long), ("y", c_long)]

    win = windll.user32
    win.FindWindowW.restype = c_void_p
    win.WindowFromPoint.argtypes = [Point]
    win.WindowFromPoint.restype = c_void_p
    win.GetAncestor.argtypes = [c_void_p, c_long]
    win.GetAncestor.restype = c_void_p
    win.GetForegroundWindow.restype = c_void_p

    def bounds(node):
        return tuple(map(int, re.findall(r"\d+", node["bounds"])))

    def keyboard_node():
        open_session_drawer(find_node, tap)
        return find_node(lambda item: item.get("content-desc") == "会话设置 · 键盘")

    def session_button(label):
        open_session_drawer(find_node, tap)
        tap(find_node(lambda item: item.get("text") == label and item.get("enabled") == "true"))

    def set_mouse_mapping(label):
        session_button("鼠标映射")
        tap(find_node(lambda item: item.get("text") == label))

    def set_control_mode(label):
        open_session_drawer(find_node, tap)
        control = find_node(lambda item: item.get("content-desc", "").startswith("控制模式 · ")
                            and item.get("enabled") == "true")
        if control.get("text") != label:
            tap(control)
            tap(find_node(lambda item: item.get("text") == label and item.get("checkable") == "true"))
            find_node(lambda item: item.get("content-desc") == "控制模式 · " + label)
        tap(find_node(lambda item: item.get("text") == "关闭设置"))

    def video_box():
        return find_node(lambda item: item.get("class") == "android.webkit.WebView")

    class Rect(Structure):
        _fields_ = [(side, c_long) for side in ("left", "top", "right", "bottom")]

    def window_rect(hwnd):
        rect = Rect()
        if not win.GetWindowRect(c_void_p(hwnd), byref(rect)):
            raise RuntimeError("the Windows test window has no screen bounds")
        return (rect.left, rect.top, rect.right, rect.bottom)

    # 捕获坐标对应物理主显示器，验证器也使用物理像素。
    win.SetProcessDpiAwarenessContext(c_void_p(-4))

    def video_point(point, box=None):
        x1, y1, x2, y2 = bounds(box or video_box())
        width, height = win.GetSystemMetrics(0), win.GetSystemMetrics(1)
        video_width, video_height = dimensions
        scale = min((x2 - x1) / video_width, (y2 - y1) / video_height)
        painted_width = video_width * scale
        painted_height = video_height * scale
        return (str(round((x1 + x2 - painted_width) / 2 + point.x * painted_width / width)),
                str(round((y1 + y2 - painted_height) / 2 + point.y * painted_height / height)))

    work = Path("out")
    work.mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="remote-input-", dir=work) as path:
        events = (Path(path) / "events.txt").resolve()

        def read_events():
            return events.read_text(encoding="ascii").splitlines() if events.exists() else []

        def await_event(check, seconds=12):
            deadline = time.monotonic() + seconds
            while time.monotonic() < deadline:
                result = check(read_events())
                if result:
                    return result
                time.sleep(0.05)
            raise RuntimeError("the Windows test window did not receive the expected event")

        runner = Path(__file__).with_name("Start-WindowsInputTarget.ps1").resolve()
        with subprocess.Popen(["powershell.exe", "-NoProfile", "-STA", "-File", str(runner),
                               "-EventLog", str(events)], creationflags=subprocess.CREATE_NO_WINDOW) as target:
            try:
                # A test interrupted while viewing leaves this preference on the emulator.
                set_control_mode("触屏")
                if virtual_input:
                    set_mouse_mapping("标准左右键")
                    tap(find_node(lambda item: item.get("text") == "关闭设置"))
                window = await_event(lambda entries: next((x for x in entries if x.startswith("window ")), None))
                handle = int(window.split()[1])
                status = win.FindWindowW(None, "Remote: Remote control active - close to stop")
                if not status or not win.IsWindowVisible(c_void_p(status)):
                    raise RuntimeError("the Windows control status window is not visible")

                def visible_target(_):
                    left, top, right, bottom = window_rect(handle)
                    for x_fraction, y_fraction in ((.5, .5), (.25, .6), (.75, .6), (.5, .8)):
                        point = Point(int(left + (right - left) * x_fraction), int(top + (bottom - top) * y_fraction))
                        if (0 <= point.x < win.GetSystemMetrics(0) and 0 <= point.y < win.GetSystemMetrics(1)
                                and win.GetAncestor(win.WindowFromPoint(point), 2) == handle):
                            return point

                box = video_box()
                for offset in ((.32, .32), (.1, .6), (.5, .65), None):
                    if offset is not None:
                        win.SetWindowPos(c_void_p(handle), c_void_p(-1),
                                         int(win.GetSystemMetrics(0) * offset[0]),
                                         int(win.GetSystemMetrics(1) * offset[1]), 0, 0, 0x0011)
                        time.sleep(.2)
                    desktop_point = visible_target(None)
                    if desktop_point is not None:
                        break
                if desktop_point is None:
                    raise RuntimeError(f"the Windows test editor is obscured at {window_rect(handle)}")
                center = video_point(desktop_point, box)
                if win.GetAncestor(win.WindowFromPoint(desktop_point), 2) != handle:
                    raise RuntimeError("the Windows test target is obscured")
                # A physical mouse enters relative touchpad mode.
                adb("shell", "input", "mouse", "tap", *center)
                await_event(lambda entries: "left-up" in entries)
                if win.GetForegroundWindow() != handle:
                    raise RuntimeError("refusing to type outside the Windows test window")

                def cursor_position():
                    point = Point()
                    if not win.GetPhysicalCursorPos(byref(point)):
                        raise RuntimeError("could not read the Windows cursor position")
                    return point.x, point.y

                anchored = cursor_position()
                before = read_events().count("left-down")
                end_x = str(int(center[0]) + 44)
                adb("shell", "input", "swipe", *center, end_x, center[1], "130")
                time.sleep(.3)
                settled = cursor_position()
                if settled[0] <= anchored[0] or abs(settled[1] - anchored[1]) > 2:
                    raise RuntimeError(f"touch movement did not start from the Windows cursor position: {anchored} to {settled}")
                time.sleep(.8)
                if cursor_position() != settled or read_events().count("left-down") != before:
                    raise RuntimeError("the Windows cursor jumped or pressed a button after the swipe")
                print("The relative touch swipe ended at a stable Windows cursor position without dragging.", flush=True)
                set_control_mode("触屏")
                touch_box = video_box()
                center = video_point(desktop_point, touch_box)
                if win.GetAncestor(win.WindowFromPoint(desktop_point), 2) != handle:
                    raise RuntimeError("the Windows test editor is obscured")
                before = read_events().count("left-up")
                pressed = threading.Event()
                finished = threading.Event()

                def poll_left():
                    while not finished.wait(.005):
                        if win.GetAsyncKeyState(1) & 0x8000:
                            pressed.set()

                sampler = threading.Thread(target=poll_left, daemon=True)
                sampler.start()
                try:
                    adb("shell", "input", "tap", *center)
                    await_event(lambda entries: entries.count("left-up") > before)
                finally:
                    finished.set()
                    sampler.join(timeout=1)
                if not pressed.is_set():
                    raise RuntimeError("the tap was not visible to a Windows button-state poller")
                print("Windows asynchronous mouse state observed during tap.", flush=True)
                positioned = cursor_position()
                if abs(positioned[0] - desktop_point.x) > 15 or abs(positioned[1] - desktop_point.y) > 15:
                    raise RuntimeError("the direct tap used the old mouse position")
                delta = -1 if desktop_point.x > (window_rect(handle)[0] + window_rect(handle)[2]) / 2 else 1
                dest = Point(desktop_point.x + delta * 150, desktop_point.y)
                if win.GetAncestor(win.WindowFromPoint(dest), 2) != handle:
                    raise RuntimeError("the Windows drag target is obscured")
                before = read_events()
                adb("shell", "input", "swipe", *center, *video_point(dest, touch_box), "160")
                after = await_event(lambda entries: entries if entries.count("left-up") > before.count("left-up") else None)
                presses = after.count("left-down") - before.count("left-down")
                endpoint = cursor_position()
                held = bool(win.GetAsyncKeyState(1) & 0x8000)
                if presses != 1 or abs(endpoint[0] - dest.x) > 15 or abs(endpoint[1] - dest.y) > 15 or held:
                    raise RuntimeError(f"swipe to {(dest.x, dest.y)} ended at {endpoint}, presses={presses}, held={held}")
                print("Touch mode targeted the editor and dragged immediately with a matching release.", flush=True)
                set_control_mode("仅观看")
                if win.GetAncestor(win.WindowFromPoint(desktop_point), 2) != handle:
                    raise RuntimeError("the Windows test editor is obscured before the view-only tap")
                before = read_events()
                fixed = cursor_position()
                adb("shell", "input", "tap", *center)
                time.sleep(.35)
                changed = read_events() != before
                moved = cursor_position() != fixed
                if changed or moved:
                    raise RuntimeError(f"input detected during view-only check: test events changed={changed}, "
                                       f"pointer moved={moved}, editor focused={win.GetForegroundWindow() == handle}")
                set_control_mode("键鼠")
                print("View-only mode did not move or click the Windows cursor.", flush=True)
                if win.GetAncestor(win.WindowFromPoint(desktop_point), 2) != handle:
                    raise RuntimeError("the Windows test editor is obscured after switching modes")
                adb("shell", "input", "mouse", "tap", *center)

                if virtual_input:
                    probe = Path(host.args[0]).resolve().with_name("Remote.exe")
                    result = subprocess.run([str(probe), "--probe-editable-focus"], timeout=4,
                                            creationflags=subprocess.CREATE_NO_WINDOW)
                    if result.returncode != 0:
                        raise RuntimeError("Windows UI Automation did not identify the focused test editor")
                    time.sleep(.4)
                    adb("shell", f"input tap {center[0]} {center[1]}; input tap {center[0]} {center[1]}")
                else:
                    tap(keyboard_node())
                wait_for_ime(adb, True)
                if virtual_input:
                    print("Android opened the native keyboard after tapping the Windows editor twice.", flush=True)
                if win.GetForegroundWindow() != handle:
                    raise RuntimeError("the Windows test window lost focus")
                adb("shell", "input", "text", "remote-smoke")
                await_event(lambda entries: "expected-text" in entries)
                adb("shell", "input", "keyevent", "KEYCODE_BACK")
                wait_for_ime(adb, False)
                if virtual_input:
                    session_button("虚拟键鼠")
                    set_mouse_mapping("交换左右键")
                    tap(find_node(lambda item: item.get("text") == "关闭设置"))
                    tap(find_node(lambda item: "主鼠标键：右键" in (item.get("text"), item.get("content-desc"))))
                    await_event(lambda entries: "right-down" in entries or "right-up" in entries)
                    tap(find_node(lambda item: item.get("text") == "Esc"))
                    set_mouse_mapping("标准左右键")
                    tap(find_node(lambda item: item.get("text") == "关闭设置"))
                    print("Android opened its keyboard on an editable Windows field and mapped a virtual right click.", flush=True)

                    def long_press_vibrations():
                        history = adb("shell", "dumpsys", "vibrator_manager").partition("Recent vibrations:")[2]
                        return {line for line in history.partition("Aggregated vibration history:")[0].splitlines()
                                if "org.romate.probe " in line and "performHapticFeedback(constant=0)" in line}

                    haptics_before = long_press_vibrations()
                    for mode in ("触屏", "键鼠"):
                        center = video_point(desktop_point)
                        if win.GetAncestor(win.WindowFromPoint(desktop_point), 2) != handle:
                            raise RuntimeError("the Windows test target is obscured")
                        adb("shell", "input", "mouse", "tap", *center)
                        set_control_mode(mode)
                        touch = video_point(desktop_point)
                        before = read_events()
                        adb("shell", "input", "swipe", *touch, *touch, "750")
                        after = await_event(lambda entries: entries if
                                            entries.count("right-down") > before.count("right-down") else None)
                        if after.count("left-down") != before.count("left-down"):
                            raise RuntimeError("Android long press sent a left click before its right click")
                        tap(find_node(lambda item: item.get("text") == "Esc"))
                    if long_press_vibrations() - haptics_before:
                        raise RuntimeError("Android requested system haptic feedback for a remote long press")
                    set_control_mode("触屏")
                    print("Long presses sent only right clicks without system haptics in both touch modes.", flush=True)
                    # Close only the isolated test form. Confirm HTCLOSE on
                    # its non-client title bar before sending any input.
                    left, top, right, bottom = window_rect(handle)
                    scale = (right - left) / 636
                    close_point = Point(right - round(31 * scale), top + round(19 * scale))
                    close_tap = video_point(close_point)
                    hit = c_void_p()
                    if (win.GetAncestor(win.WindowFromPoint(close_point), 2) != handle or
                            not win.SendMessageTimeoutW(c_void_p(handle), 0x84, 0,
                                close_point.x | close_point.y << 16, 2, 500, byref(hit)) or hit.value != 20):
                        raise RuntimeError("isolated form close button could not be verified")
                    adb("shell", "input", "tap", *close_tap)
                    if target.wait(timeout=8) != 0:
                        raise RuntimeError("remote click did not close the test window cleanly")
                    print("Direct touch closed the isolated Windows form via its title bar.", flush=True)
                    return
                center = video_point(desktop_point)
                down, up = [read_events().count(event) for event in ("left-down", "left-up")]
                if win.GetAncestor(win.WindowFromPoint(desktop_point), 2) != handle:
                    raise RuntimeError("the Windows test target is obscured")
                drag = threading.Thread(target=lambda: adb("shell", "input", "mouse", "swipe",
                    *center, *center, "9000"), daemon=True)
                drag.start()
                await_event(lambda entries: entries.count("left-down") > down, 5)
                if read_events().count("left-up") != up:
                    raise RuntimeError("the last mouse press was not held before the disconnect")
                adb("shell", "am", "force-stop", "org.romate.probe")
                await_event(lambda entries: entries.count("left-up") > up, 18)
                drag.join(timeout=12)
                # 输入必须先释放，但主机允许心跳中断后的短暂恢复窗口。
                if host.wait(timeout=28) != 0:
                    raise RuntimeError("Windows host did not exit cleanly after Android process was killed")
                print("Windows received the mouse click, test text, and mouse release after Android was killed.",
                      flush=True)
            finally:
                if host.poll() is None:
                    try:
                        host.stdin.write("stop\n")
                        host.stdin.flush()
                        host.wait(timeout=8)
                    except (OSError, subprocess.TimeoutExpired):
                        host.terminate()
                        host.wait(timeout=5)
                if target.poll() is None:
                    target.terminate()


def verify_quality(adb, find_node, tap, loss_host=None):
    def button(label, timeout=12):
        return find_node(lambda node: node.get("text") == label, timeout)

    def open_quality():
        tap(button("画质"))

    def change_setting(menu, label):
        tap(button(menu))
        tap(button(label))
        time.sleep(1)
        tap(button(menu))
        if label == "自动":
            if button("自动").get("checked") != "true":
                raise RuntimeError(f"Windows did not acknowledge automatic {menu}")
        else:
            button("当前" + menu + " · " + label)
        tap(button("关闭"))

    def decoded_frames():
        node = find_node(lambda node: VIDEO_STATS.search(node.get("text", "")), 12)
        return int(VIDEO_STATS.search(node["text"])[3]), time.monotonic()

    def fps():
        before, start = decoded_frames()
        time.sleep(6)
        after, end = decoded_frames()
        print(f"Android decoded frames {before} to {after} over {end - start:.2f} s.", flush=True)
        return (after - before) / (end - start)

    change_setting("画质", "流畅")
    change_setting("帧率", "15 FPS")
    low = fps()
    change_setting("画质", "均衡")
    change_setting("帧率", "24 FPS")
    change_setting("画质", "清晰")
    change_setting("帧率", "30 FPS")
    high = fps()
    if not 9 <= low <= 20 or not 20 <= high <= 38 or high <= 1.3 * low:
        raise RuntimeError(f"Unexpected Android decode pacing: low={low:.1f}, high={high:.1f} FPS")
    open_quality()
    tap(button("全部最高"))
    time.sleep(1.5)
    open_quality()
    selected = find_node(lambda node: node.get("checked") == "true" and
                         node.get("text") in ("清晰", "高清", "超清"))["text"]
    tap(button("关闭"))
    tap(button("帧率"))
    expected = {"清晰": "30 FPS", "高清": "60 FPS", "超清": "120 FPS"}[selected]
    if button(expected).get("checked") != "true":
        raise RuntimeError("the high quality preset did not select the matching frame rate")
    tap(button("关闭"))
    tap(button("分辨率"))
    if button("最高").get("checked") != "true":
        raise RuntimeError("the high quality preset did not select the maximum resolution")
    tap(button("关闭"))
    print(f"Windows acknowledged Android's max preset: {selected} / {expected} / 最高.", flush=True)
    open_quality()
    tap(button("全部自动"))
    time.sleep(1.5)
    for menu in ("画质", "帧率", "分辨率"):
        tap(button(menu))
        if button("自动").get("checked") != "true":
            raise RuntimeError(f"the automatic preset did not restore {menu}")
        tap(button("关闭"))
    print(f"Android switched all quality modes without reconnecting; low={low:.1f}, high={high:.1f} decoded FPS.",
          flush=True)
    if loss_host is None:
        return

    token = "remote-quality-" + uuid.uuid4().hex
    rule = ("INPUT", "-s", str(loss_host), "-p", "udp", "-m", "statistic", "--mode", "random",
            "--probability", "0.22", "-m", "comment", "--comment", token, "-j", "DROP")
    adb("shell", "su", "0", "iptables", "-I", *rule)
    try:
        time.sleep(10)
        open_quality()
        degraded = find_node(lambda node: node.get("text", "").startswith("当前画质"), 12)["text"]
        if degraded not in ("当前画质 · 流畅", "当前画质 · 均衡"):
            raise RuntimeError(f"Automatic quality did not downshift under UDP loss: {degraded}")
        tap(button("关闭"))
        rules = adb("shell", "su", "0", "iptables", "-L", "INPUT", "-n", "-v", "-x")
        dropped = next(int(line.split()[0]) for line in rules.splitlines() if token in line)
        if dropped <= 0:
            raise RuntimeError("No packets matched the test loss rule")
        print(f"Android downshifted under configured 22% UDP loss ({dropped} packets): {degraded}", flush=True)
    finally:
        adb("shell", "su", "0", "iptables", "-D", *rule)
    time.sleep(22)
    open_quality()
    find_node(lambda node: node.get("text") in ("当前画质 · 清晰", "当前画质 · 高清"), 12)
    tap(button("关闭"))
    print("Android returned to full quality in the same session after loss ended.", flush=True)


def verify_resolution(adb, find_node, tap, base_size, loss_host):
    def button(label):
        return find_node(lambda node: node.get("text") == label and node.get("enabled") == "true")

    def choose(menu, label):
        tap(button(menu))
        tap(button(label))

    def wait_size(sizes, timeout=22):
        def rendered(node):
            status = VIDEO_STATS.search(node.get("text", ""))
            return status and (int(status[1]), int(status[2])) in sizes and int(status[3]) > 0

        status = VIDEO_STATS.search(find_node(rendered, timeout)["text"])
        return int(status[1]), int(status[2]), int(status[3])

    half = tuple(value // 2 & ~1 for value in base_size)
    balanced = tuple(value * 2 // 3 & ~1 for value in base_size)
    choose("画质", "清晰")
    choose("帧率", "30 FPS")
    choose("分辨率", "最高")
    previous = wait_size({base_size})[2]
    for label, expected in (("50%（省流）", half), ("67%（均衡）", balanced), ("最高", base_size)):
        choose("分辨率", label)
        width, height, frames = wait_size({expected})
        if frames <= previous:
            raise RuntimeError("the resolution switch did not preserve the decoded-frame sequence")
        previous = frames
        print(f"Android rendered {width}x{height} in the original WebRTC session.", flush=True)
    if loss_host is not None:
        choose("分辨率", "自动")
        token = "remote-resolution-" + uuid.uuid4().hex
        rule = ("INPUT", "-s", str(loss_host), "-p", "udp", "-m", "statistic", "--mode", "random",
                "--probability", "0.08", "-m", "comment", "--comment", token, "-j", "DROP")
        adb("shell", "su", "0", "iptables", "-I", *rule)
        try:
            frames = previous
            for label, expected in (("50%（省流）", half), ("最高", base_size)):
                choose("分辨率", label)
                width, height, count = wait_size({expected})
                if count <= frames:
                    raise RuntimeError("manual resolution change under loss stalled the decoder")
                frames = count
                print(f"Manual switch under loss rendered {width}x{height} at decoded frame {count}.", flush=True)
            rules = adb("shell", "su", "0", "iptables", "-L", "INPUT", "-n", "-v", "-x")
            dropped = next(int(line.split()[0]) for line in rules.splitlines() if token in line)
            if dropped <= 0:
                raise RuntimeError("no UDP packet matched the emulator loss rule")
            print(f"Emulator dropped {dropped} UDP packets during manual switching.", flush=True)
            choose("分辨率", "自动")
            width, height, frames = wait_size({half, balanced}, 40)
            print(f"Automatic resolution dropped to {width}x{height} under configured 8% loss.", flush=True)
        finally:
            adb("shell", "su", "0", "iptables", "-D", *rule)
        # The size can recover before the sender restores the manual bitrate.
        recovery_started = time.monotonic()
        resized = wait_size({base_size}, 65)[2]
        if resized <= frames:
            raise RuntimeError("recovery did not advance the original video stream")
        print(f"Automatic resolution recovered to {base_size[0]}x{base_size[1]} "
              f"after {time.monotonic() - recovery_started:.1f} seconds.", flush=True)
        # Check the live stream as well as the requested settings in the dialog.
        last_sample = ""

        def restored(node):
            nonlocal last_sample
            status = VIDEO_STATS.search(node.get("text", ""))
            if status:
                last_sample = node.get("visible-text", "").splitlines()[0] if node.get("visible-text") else status[0]
            return (status and (int(status[1]), int(status[2])) == base_size and int(status[3]) > resized
                    and re.search(r" · 清晰 · [1-9][0-9]* FPS", last_sample))

        try:
            find_node(restored, 35)
        except RuntimeError as error:
            raise RuntimeError(f"Clear video did not resume after resizing, last sample: {last_sample}") from error
        print(f"Restored manual bitrate with advancing video: {last_sample}", flush=True)
    tap(button("画质"))
    button("当前画质 · 清晰")
    tap(button("关闭"))
    tap(button("帧率"))
    button("当前帧率 · 30 FPS")
    tap(button("关闭"))


def verify_display_switch(find_node, tap):
    def picker():
        return find_node(lambda node: node.get("text") == "显示器" and node.get("enabled") == "true")

    def frames():
        node = find_node(lambda node: VIDEO_STATS.search(node.get("text", "")))
        return int(VIDEO_STATS.search(node["text"])[3])

    before = frames()
    tap(picker())
    primary = find_node(lambda node: node.get("text", "").startswith("显示器 ") and node.get("checked") == "true")["text"]
    secondary = find_node(lambda node: node.get("text", "").startswith("显示器 ") and node.get("checked") == "false")
    label = secondary["text"]
    tap(secondary)
    for wanted in (label, primary):
        node = picker()
        if node.get("content-desc") != "显示器，当前" + wanted:
            node = find_node(lambda item: item.get("content-desc") == "显示器，当前" + wanted and
                             item.get("enabled") == "true")
        after = frames()
        if after <= before:
            raise RuntimeError("the rendered-display confirmation did not advance decoded frames")
        before = after
        if wanted == label:
            tap(node)
            tap(find_node(lambda item: item.get("text") == primary and item.get("checked") == "false"))
    print("Android rendered the selected display and returned to the initial display in one session.", flush=True)


def verify_60_fps(find_node, tap, resolution, quality):
    def button(label):
        return find_node(lambda node: node.get("text") == label and node.get("enabled") == "true")

    def choose(menu, label):
        tap(button(menu))
        tap(button(label))
        time.sleep(1.25)
        tap(button(menu))
        button("当前" + menu + " · " + label)
        tap(button("关闭"))

    def frame_count():
        node = find_node(lambda item: VIDEO_STATS.search(item.get("text", "")))
        width, height, frames = map(int, VIDEO_STATS.search(node["text"]).groups())
        limit_width, limit_height = resolution
        if resolution == (2560, 1440) and 1440 < height <= 1600:
            limit_height = 1600
        if resolution == (2560, 1600) and (width, height) != resolution:
            raise RuntimeError(f"Expected native 2560x1600, received {width}x{height}")
        if width > limit_width or height > limit_height or (width != limit_width and height != limit_height):
            raise RuntimeError(f"Expected the {limit_width}x{limit_height} capture tier, received {width}x{height}")
        return frames, time.monotonic(), (width, height)

    spatial = find_node(lambda node: node.get("text") == "分辨率")
    if spatial.get("enabled") == "true":
        tap(spatial)
        tap(button("最高"))
    choose("帧率", "60 FPS")
    choose("画质", quality)
    tap(button("帧率"))
    button("当前帧率 · 60 FPS")
    tap(button("关闭"))
    time.sleep(1)
    before, start, size = frame_count()
    time.sleep(5)
    after, end, _ = frame_count()
    fps = (after - before) / (end - start)
    print(f"Android decoded {size[0]}x{size[1]} at {fps:.1f} FPS with the 60 FPS tier ({quality}).", flush=True)
    if not 50 <= fps <= 66:
        raise RuntimeError("Android did not sustain the negotiated 60 FPS tier")
    choose("帧率", "30 FPS")
    tap(button("画质"))
    button("当前画质 · " + quality)
    tap(button("关闭"))
    time.sleep(2)
    before, start, _ = frame_count()
    time.sleep(5)
    after, end, _ = frame_count()
    restored = (after - before) / (end - start)
    if not 23 <= restored <= 34:
        raise RuntimeError(f"Android did not return to the 30 FPS tier: {restored:.1f} FPS")
    print(f"Android returned to {restored:.1f} decoded FPS without reconnecting.", flush=True)


def restore_rotation(adb, rotation, automatic):
    # Android can finish applying a rotation after the settings command
    # returns. Check both values again after the display has settled.
    original = {"user_rotation": rotation, "accelerometer_rotation": automatic}
    for _ in range(3):
        for setting, value in original.items():
            if value == "null":
                adb("shell", "settings", "delete", "system", setting)
            else:
                adb("shell", "settings", "put", "system", setting, value)
        for _ in range(2):
            time.sleep(.4)
            if any(adb("shell", "settings", "get", "system", key).strip() != value
                   for key, value in original.items()):
                break
        else:
            return
    raise RuntimeError("The isolated emulator did not retain its original rotation settings")


def select_session_input(find_node, tap, current, target):
    control = find_node(lambda node: node.get("content-desc") == "控制模式 · " + current
                        and node.get("enabled") == "true")
    tap(control)
    tap(find_node(lambda node: node.get("text") == target and node.get("checkable") == "true"))
    find_node(lambda node: node.get("content-desc") == "控制模式 · " + target)


def verify_session_ui(adb, find_node, tap, virtual_ui=False):
    def button(label):
        try:
            return find_node(lambda node: node.get("text") == label and node.get("enabled") == "true")
        except RuntimeError as missing:
            raise RuntimeError(f"The Android session did not expose {label!r}") from missing

    def active_rotation():
        displays = adb("shell", "dumpsys", "window", "displays")
        return re.search(r"(?m)^\s*mRotation=([0-3])\b", displays)[1]

    def count():
        node = find_node(lambda item: VIDEO_STATS.search(item.get("text", "")))
        return int(VIDEO_STATS.search(node["text"])[3])

    wait_for_ime(adb, False)
    if virtual_ui:
        try:
            find_node(lambda node: "主鼠标键：左键" in (node.get("text"), node.get("content-desc")), 3)
        except RuntimeError:
            pass
        else:
            raise RuntimeError("Virtual controls were visible before opening them")
    open_session_drawer(find_node, tap)
    button("退出全屏")
    select_session_input(find_node, tap, "键鼠", "触屏")
    select_session_input(find_node, tap, "触屏", "键鼠")
    print("Android started in mouse mode and switched touch and mouse modes.", flush=True)
    if virtual_ui:
        tap(button("虚拟键鼠"))
        find_node(lambda node: "主鼠标键：左键" in (node.get("text"), node.get("content-desc")))
        button("右键")
        open_session_drawer(find_node, tap)
        tap(button("鼠标映射"))
        tap(button("交换左右键"))
        tap(button("鼠标映射"))
        tap(button("标准左右键"))
    select_session_input(find_node, tap, "键鼠", "仅观看")
    select_session_input(find_node, tap, "仅观看", "触屏")
    tap(find_node(lambda node: node.get("content-desc") == "会话设置 · 键盘"))
    wait_for_ime(adb, True)
    adb("shell", "input", "keyevent", "KEYCODE_BACK")
    wait_for_ime(adb, False)
    open_session_drawer(find_node, tap)
    tap(button("隐藏状态信息"))
    tap(button("关闭设置"))
    try:
        find_node(lambda item: VIDEO_STATS.search(item.get("text", "")), 3)
    except RuntimeError:
        pass
    else:
        raise RuntimeError("The session HUD stayed visible after disabling it")
    open_session_drawer(find_node, tap)
    tap(button("显示状态信息"))
    tap(button("关闭设置"))
    before = count()
    rotation = adb("shell", "settings", "get", "system", "user_rotation").strip()
    automatic = adb("shell", "settings", "get", "system", "accelerometer_rotation").strip()
    target = "0" if active_rotation() == "1" else "1"
    try:
        # Lock and change the orientation in one WindowManager request.
        # Separate settings writes can race the emulator's sensor listener.
        adb("shell", "wm", "user-rotation", "lock", target)
        until = time.monotonic() + 8
        while active_rotation() != target and time.monotonic() < until:
            time.sleep(.2)
        if active_rotation() != target:
            raise RuntimeError("The isolated Android display did not rotate")
        time.sleep(2)
        if count() <= before:
            raise RuntimeError("Android stopped decoding when rotating the full-screen session")
        open_session_drawer(find_node, tap)
        tap(button("退出全屏"))
        tap(button("全屏"))
        tap(button("关闭设置"))
    finally:
        restore_rotation(adb, rotation, automatic)
    print("Android switched input modes and survived rotation in the same full-screen session.", flush=True)


def main():
    parser = argparse.ArgumentParser(description="Verify Remote video using the isolated Android emulator")
    parser.add_argument("--adb", default="adb")
    parser.add_argument("--serial", default="emulator-5586")
    target = parser.add_mutually_exclusive_group(required=True)
    target.add_argument("--listen")
    target.add_argument("--signal")
    parser.add_argument("--signal-ca")
    parser.add_argument("--device-dir")
    parser.add_argument("--pair-device", action="store_true")
    parser.add_argument("--expect-revoked", action="store_true")
    parser.add_argument("--host", default="out/windows/Release/remote-lan-host.exe")
    parser.add_argument("--encoder", default="out/windows/Release/remote-nvenc-probe.exe")
    parser.add_argument("--audio-capture", help="verify an opted-in Windows system audio session")
    parser.add_argument("--routed-audio", action="store_true", help="approve control and verify automatic sound routing")
    parser.add_argument("--manual-route", action="store_true", help="expect the controller's automatic sound preference to be off")
    parser.add_argument("--withhold-audio", action="store_true", help="approve video while withholding system audio")
    parser.add_argument("--legacy-audio", action="store_true", help="verify local mute against a host without capture control")
    parser.add_argument("--desktop", action="store_true", help="verify the actual supervised desktop")
    parser.add_argument("--desktop-events", action="store_true", help="use the Windows app's local event and command interface")
    parser.add_argument("--diagnostics", action="store_true", help="verify live and most recent Android connection diagnostics")
    clipboard = parser.add_mutually_exclusive_group()
    clipboard.add_argument("--clipboard", action="store_true", help="exchange synthetic text with the emulator")
    parser.add_argument("--clipboard-sync", action="store_true", help="also verify Android automatic clipboard sync")
    clipboard.add_argument("--withhold-clipboard", action="store_true", help="offer clipboard approval but keep it disabled")
    files = parser.add_mutually_exclusive_group()
    files.add_argument("--files", action="store_true", help="save synthetic files in both directions")
    files.add_argument("--withhold-files", action="store_true", help="offer file approval but keep it disabled")
    parser.add_argument("--deny-session", action="store_true", help="verify the local window's refusal path")
    parser.add_argument("--stop-on-host", action="store_true", help="verify the local window's stop action")
    parser.add_argument("--control", action="store_true", help="test control with a dedicated Windows window")
    parser.add_argument("--privacy", action="store_true", help="temporarily cover the supervised test desktop and verify local exit")
    parser.add_argument("--primary-clicks", action="store_true", help="verify Bluetooth and touch primary clicks in an isolated Windows test window")
    parser.add_argument("--mouse-hover", action="store_true", help="check button-free Bluetooth mouse movement on the isolated emulator")
    parser.add_argument("--mouse-latency", action="store_true", help="measure approved Bluetooth report to Windows cursor latency")
    parser.add_argument("--fixed-video", action="store_true", help="benchmark mouse latency at clear quality, 30 FPS and maximum resolution")
    parser.add_argument("--virtual-input", action="store_true", help="test keyboard on double-tap and mapped virtual mouse")
    parser.add_argument("--expect-path", choices=("direct", "relay"))
    parser.add_argument("--quality", action="store_true", help="verify live NVENC quality changes and Android decode pacing")
    high_resolution = parser.add_mutually_exclusive_group()
    high_resolution.add_argument("--full-hd60", action="store_true", help="verify a full HD desktop stream at 60 then 30 FPS")
    high_resolution.add_argument("--qhd60", action="store_true", help="verify a 1440p desktop stream at 60 then 30 FPS")
    high_resolution.add_argument("--qhd1600", action="store_true", help="verify native 2560x1600 desktop capture and 60 FPS")
    high_resolution.add_argument("--uhd60", action="store_true", help="verify a 3840x2160 stream at 60 then 30 FPS")
    parser.add_argument("--clear-60", action="store_true", help="measure the 60/30 FPS scenarios at clear quality")
    parser.add_argument("--uhd", action="store_true", help="verify a 3840x2160 test pattern at the receiver")
    parser.add_argument("--resolution", action="store_true", help="verify the receiver renders all live resolution tiers")
    parser.add_argument("--expected-max-size", type=lambda value: tuple(map(int, value.lower().split("x"))),
                        metavar="WIDTHxHEIGHT", help="negotiated maximum for resolution tests that start at a lower tier")
    parser.add_argument("--watch-frames", type=int, nargs="?", const=1, default=0, choices=range(1, 31), metavar="WINDOWS",
                        help="verify 1 to 30 successive windows of decoded video after the first picture (default one)")
    parser.add_argument("--resolution-loss", action="store_true", help="verify adaptive resolution under emulator UDP loss")
    parser.add_argument("--session-ui", action="store_true", help="verify input modes and rotation while full-screen")
    parser.add_argument("--mini-ui", action="store_true", help="verify PiP input isolation, restore and disconnect")
    parser.add_argument("--virtual-ui", action="store_true", help="verify the virtual controls and mouse mapping menu")
    parser.add_argument("--displays", action="store_true", help="verify selecting and rendering two displays within one session")
    parser.add_argument("--quality-loss", action="store_true", help="also verify automatic quality under emulator UDP loss")
    recovery = parser.add_mutually_exclusive_group()
    recovery.add_argument("--loss-seconds", type=int, choices=[*range(5, 19), *range(25, 31)],
                          metavar="5-18|25-30", help="drop LAN UDP to test recovery or expiry")
    recovery.add_argument("--restart-ports", action="store_true", help="replace the approved WAN session's direct UDP path")
    recovery.add_argument("--restart-relay", choices=("udp", "tcp"),
                          help="replace the approved direct path with the specified TURN transport")
    recovery.add_argument("--select-relay", choices=("udp", "tcp"), help="use the controls to select TURN, then automatic")
    recovery.add_argument("--wifi-roam", action="store_true", help="toggle Wi-Fi on the isolated AndroidWifi test AVD")
    parser.add_argument("--synthetic-wan", action="store_true", help="use synthetic video and inert input for WAN tests")
    parser.add_argument("--route-rounds", type=int, choices=range(1, 11), default=1)
    parser.add_argument("--synthetic-files", action="store_true", help="isolate the file picker test from the physical desktop and input")
    parser.add_argument("--turn-udp-port", type=int, help="preserve this local TURN UDP listener during relay fallback")
    parser.add_argument("--weak-link", choices=("lan", "cliff", "deep", "scale", "edge", "wideedge", "fastedge", "slow", "wifi", "long", "burst",
                                                    "random", "loss1", "loss8", "bucket", "cleanbucket", "sparse",
                                                    "parity", "tail", "tail16", "jitter", "outage",
                                                    "blackout", "duplex", "return", "roam", "ackgap", "cursorloss", "slowstart", "startgap"),
                        help="build a synthetic LAN host and verify sustained input during emulated congestion")
    parser.add_argument("--weak-seconds", type=int, default=70, help="duration of synthetic input and video testing (70-3600)")
    parser.add_argument("--feedback", action="store_true", help="test touch to decoded pixels with the isolated feedback builds")
    parser.add_argument("--stamp-start", action="store_true",
                        help="start after two matching RTP callbacks before UI polling, with -TouchMarkers")
    parser.add_argument("--weak-trace", action="store_true", help="log per-second synthetic encoder and queue aggregates")
    parser.add_argument("--without-repair", action="store_true", help="measure NACK only in the synthetic link fixture")
    args = parser.parse_args()
    if args.stamp_start and not args.feedback:
        parser.error("--stamp-start requires --feedback with a timestamp APK")
    if args.without_repair and not args.weak_link:
        parser.error("--without-repair requires --weak-link")
    if args.weak_link in ("parity", "tail", "tail16") and not args.feedback:
        parser.error("controlled repair trials require the timestamp fixture and --feedback")
    if args.weak_link == "scale" and not args.feedback:
        parser.error("scale requires the timestamp fixture and --feedback")
    if args.weak_link == "cursorloss" and not (args.feedback and args.stamp_start):
        parser.error("cursorloss requires the timestamp fixture, --feedback and --stamp-start")
    if args.mini_ui and (not args.weak_link or args.feedback or args.session_ui):
        parser.error("--mini-ui requires a standalone synthetic link test")
    if args.feedback and (not args.weak_link or args.session_ui or args.weak_seconds > 1200):
        parser.error("--feedback requires an isolated synthetic link test of 70 to 1200 seconds")
    lab = None
    if (args.select_relay or args.wifi_roam) and not args.synthetic_wan:
        parser.error("network tests involving clicks require --synthetic-wan")
    if args.route_rounds > 1 and not args.select_relay:
        parser.error("--route-rounds requires --select-relay")
    if args.synthetic_files:
        if (not args.listen or not (args.files or args.withhold_files) or args.desktop or args.signal or args.control
                or args.audio_capture or args.weak_link or args.session_ui or args.clipboard or args.privacy):
            parser.error("--synthetic-files needs --listen and an isolated --files or --withhold-files run")
        from weak_link import WeakLink
        lab = WeakLink("lan")
        args.host = lab.build(Path(args.encoder))
        args.desktop = args.desktop_events = True
    if args.synthetic_wan:
        if (not args.signal or not args.desktop
                or not (args.select_relay or args.restart_ports or args.restart_relay or args.wifi_roam)
                or args.control or args.desktop_events or args.audio_capture or args.weak_link or args.session_ui):
            parser.error("--synthetic-wan requires an isolated WAN restart test")
        from weak_link import WeakLink
        lab = WeakLink("lan")
        args.host = lab.build(Path(args.encoder))
    if args.weak_link:
        if not 70 <= args.weak_seconds <= 3600:
            parser.error("--weak-seconds must be in the range 70-3600")
        if (not args.listen or args.control or args.audio_capture or args.privacy or args.desktop_events
                or args.desktop or args.mouse_latency or args.displays or args.clipboard or args.files):
            parser.error("--weak-link requires --listen and an isolated synthetic source and input sink")
        from weak_link import WeakLink
        lab = WeakLink(args.weak_link, args.feedback, args.without_repair)
        args.desktop = True
        args.host = lab.build()
    if args.control and not args.desktop:
        parser.error("--control requires --desktop")
    if args.privacy and (not args.desktop or args.control):
        parser.error("--privacy requires a separate --desktop run")
    if args.diagnostics and (args.control or args.deny_session or args.expect_revoked or (args.loss_seconds or 0) >= 25):
        parser.error("--diagnostics requires a regular connected session and clean disconnect")
    if (args.mouse_hover or args.primary_clicks or args.mouse_latency) and not args.desktop:
        parser.error("mouse input testing requires --desktop")
    if args.fixed_video and not args.mouse_latency:
        parser.error("--fixed-video requires --mouse-latency")
    if args.virtual_input and not args.control:
        parser.error("--virtual-input requires --control")
    if args.clipboard_sync and not args.clipboard:
        parser.error("--clipboard-sync requires --clipboard")
    if args.full_hd60 and not args.desktop:
        parser.error("--full-hd60 requires a display at least 1920x1080 in one dimension")
    if args.clear_60 and not (args.full_hd60 or args.qhd60 or args.qhd1600 or args.uhd60):
        parser.error("--clear-60 requires a 60 FPS scenario")
    if (args.qhd60 or args.qhd1600) and not args.desktop:
        parser.error("--qhd60 requires a desktop with a 1440p-capable display")
    if args.session_ui and not args.desktop:
        parser.error("--session-ui requires a desktop that can grant remote input")
    if args.virtual_ui and not args.session_ui:
        parser.error("--virtual-ui requires --session-ui")
    if args.displays and not args.desktop:
        parser.error("--displays requires a desktop or synthetic display encoder")
    if args.desktop_events and not args.desktop:
        parser.error("--desktop-events requires --desktop")
    if args.quality_loss and (not args.quality or not args.listen):
        parser.error("--quality-loss requires --quality with a LAN host")
    if args.resolution_loss and (not args.resolution or not args.listen):
        parser.error("--resolution-loss requires --resolution with a LAN host")
    if args.expected_max_size and (not args.resolution or len(args.expected_max_size) != 2 or min(args.expected_max_size) < 2):
        parser.error("--expected-max-size requires --resolution and two positive dimensions")
    if (args.deny_session or args.stop_on_host) and not args.desktop_events:
        parser.error("the window scenarios require --desktop-events")
    if (args.clipboard or args.withhold_clipboard) and (not args.desktop_events or args.control or args.restart_ports
                                                       or args.restart_relay):
        parser.error("clipboard testing requires --desktop-events without input or WAN restart testing")
    if (args.files or args.withhold_files) and (not args.desktop_events or args.control):
        parser.error("file testing requires --desktop-events without input testing")
    if (args.audio_capture and not args.desktop) or ((args.withhold_audio or args.legacy_audio) and not args.audio_capture):
        parser.error("audio testing requires --desktop and --audio-capture")
    if args.withhold_audio and args.legacy_audio:
        parser.error("--withhold-audio and --legacy-audio are mutually exclusive")
    if ((args.device_dir and not args.signal)
            or ((args.pair_device or args.expect_revoked) and not args.device_dir)):
        parser.error("device binding requires --signal and --device-dir")
    if args.loss_seconds is not None and (not args.listen or args.control):
        parser.error("--loss-seconds requires a LAN viewing session")
    if args.loss_seconds is not None or args.quality_loss or args.resolution_loss:
        try:
            udp_host = ipaddress.IPv4Address(args.listen.rsplit(":", 1)[0])
        except ValueError:
            parser.error("UDP loss testing requires a private IPv4 LAN host")
        if not udp_host.is_private or udp_host.is_loopback:
            parser.error("UDP loss testing requires a private IPv4 LAN host")
    if (args.restart_ports or args.restart_relay or args.select_relay or args.wifi_roam) and (
            not args.signal or args.expect_path != "direct" or args.control):
        parser.error("ICE restart requires a direct WAN viewing session")
    if args.restart_relay == "udp":
        if not 1 <= (args.turn_udp_port or 0) <= 65535:
            parser.error("--restart-relay udp requires --turn-udp-port")
    elif args.turn_udp_port is not None:
        parser.error("--turn-udp-port requires --restart-relay udp")

    def adb(*command):
        return subprocess.check_output(
            [args.adb, "-s", args.serial, *command], text=True, encoding="utf-8", timeout=15
        )

    if adb("emu", "avd", "name").splitlines()[0] != "RemoteLanApi35":
        raise RuntimeError("select the isolated RemoteLanApi35 emulator")
    touch_feedback = args.feedback and bool(re.search(r"(?m)^\s*versionName=0\.1-touch-feedback\s*$",
                                                      adb("shell", "dumpsys", "package", "org.romate.probe")))
    if args.stamp_start and not touch_feedback:
        raise RuntimeError("expected a -TouchMarkers test APK for --stamp-start")
    adb("shell", "am", "force-stop", "org.romate.probe")
    adb("shell", "am", "start", "-W", "-n", ACTIVITY)

    def nodes():
        if WINDOW_XML not in adb("shell", "uiautomator", "dump", "--compressed", WINDOW_XML):
            return []
        items = list(ET.fromstring(adb("exec-out", "cat", WINDOW_XML)).iter("node"))
        if any(item.get("text") in ("Viewing full screen", "正在全屏显示") for item in items):
            dismiss = next((item for item in items if item.get("text") in ("Got it", "知道了", "我知道了")), None)
            if dismiss is not None:
                tap(dismiss.attrib)
                return []
        for item in items:
            description = item.get("content-desc", "")
            if VIDEO_STATS.search(description):
                item.set("visible-text", item.get("text", ""))
                item.set("text", description)
        return items

    def find_node(predicate, timeout=30):
        deadline = time.monotonic() + timeout
        last_error = None
        while time.monotonic() < deadline:
            try:
                visible_nodes = nodes()
            except (subprocess.CalledProcessError, subprocess.TimeoutExpired, ET.ParseError) as error:
                last_error = error
                visible_nodes = ()
            else:
                last_error = None
            for node in visible_nodes:
                if predicate(node.attrib):
                    return node.attrib
            time.sleep(0.3)
        raise RuntimeError("expected Remote screen state did not appear") from last_error

    def tap(node):
        x1, y1, x2, y2 = map(int, re.findall(r"\d+", node["bounds"]))
        adb("shell", "input", "tap", str((x1 + x2) // 2), str((y1 + y2) // 2))

    def paste(invitation):
        tap(find_node(lambda n: n.get("class") == "android.widget.EditText", 12))
        # The first key events can race the recreated input connection after
        # rotating or resizing the AVD. Never print invitation credentials.
        wait_for_ime(adb, True)
        try:
            for offset in range(0, len(invitation), 28):
                adb("shell", "input", "text", invitation[offset:offset+28].replace(" ", "%s"))
            find_node(lambda n: n.get("class") == "android.widget.EditText" and
                      len(n.get("text", "")) == len(invitation), 6)
        except (subprocess.CalledProcessError, subprocess.TimeoutExpired):
            raise RuntimeError("could not enter the invitation on the Android emulator") from None
        adb("shell", "input", "keyevent", "KEYCODE_BACK")
        wait_for_ime(adb, False)
        tap(find_node(lambda n: n.get("text") == "连接" and n.get("enabled") == "true", 12))

    allow_control = (args.control or args.session_ui or args.routed_audio or args.mouse_latency or args.privacy
                     or bool(args.weak_link) or bool(args.select_relay) or args.wifi_roam)
    original_mute = None
    if args.manual_route and not args.routed_audio:
        parser.error("--manual-route requires --routed-audio")
    if args.routed_audio:
        if not args.audio_capture or not args.desktop_events:
            parser.error("--routed-audio requires --audio-capture and --desktop-events")
        from fixtures.endpoint_mute import default_endpoint_muted
        original_mute = default_endpoint_muted()
    if args.desktop_events:
        command = [args.host, "-desktop-ui"]
        settings = dict(address=args.listen or "", signal=args.signal or "", certificate=args.signal_ca or "",
                        deviceDir=args.device_dir or "", pairDevice=args.pair_device,
                        control=allow_control, audio=bool(args.audio_capture),
                        clipboard=args.clipboard or args.withhold_clipboard, files=args.files or args.withhold_files)
    else:
        command = [args.host, "-encoder", args.encoder]
        if args.audio_capture:
            command += ["-audio-capture", args.audio_capture]
        if args.signal:
            command += ["-signal", args.signal]
            if args.signal_ca:
                command += ["-signal-ca", args.signal_ca]
            if args.device_dir:
                command += ["-device-dir", args.device_dir]
            if args.pair_device:
                command.append("-pair-device")
        else:
            command += ["-listen", args.listen]
        if not args.desktop:
            command.append("-test-pattern")
        if args.desktop:
            command.append("-enable-control")
    with subprocess.Popen(command, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                          stderr=subprocess.STDOUT, text=True, encoding="utf-8", env=lab.environment if lab else None) as host:
        messages = queue.Queue()

        def collect():
            for line in host.stdout:
                if lab and lab.collect(line):
                    continue
                if args.wifi_roam and ("Route handoff" in line or "Network interrupted" in line
                                       or "Network recovered" in line or "ICE restart" in line):
                    print(line.strip(), flush=True)
                messages.put(line.strip())
            messages.put(None)

        threading.Thread(target=collect, daemon=True).start()

        def host_line(match):
            deadline = time.monotonic() + 12
            while time.monotonic() < deadline:
                try:
                    line = messages.get(timeout=max(0.1, deadline - time.monotonic()))
                except queue.Empty:
                    break
                if line is None:
                    raise RuntimeError("Windows host exited early")
                if (args.restart_ports or args.restart_relay or args.select_relay or args.wifi_roam) and any(marker in line for marker in (
                    "ICE restart", "Route handoff", "Network interrupted", "Network recovered", "Network recovery window expired",
                )):
                    print(line, flush=True)
                if match(line):
                    return line
            raise RuntimeError("Windows host did not reach the expected state")

        def host_command(text):
            host.stdin.write(text + "\n")
            host.stdin.flush()

        def host_event(event_type):
            def matches(line):
                if not line.startswith("{"):
                    return False
                event = json.loads(line)
                if event["type"] == "error":
                    raise RuntimeError("Windows reported a desktop session error: " + event["text"])
                return event["type"] == event_type
            return json.loads(host_line(matches))

        try:
            if args.weak_link:
                host_line(lambda line: line == "Remote synthetic link fixture")
            if args.desktop_events:
                host_command(json.dumps(settings, ensure_ascii=False))
                invitation = host_event("invitation")["text"]
            else:
                invitation = host_line(lambda line: re.match(r"^(?:remote|romate)[123] ", line))
            fields = invitation.split()
            pin_index = 3 if fields[0] in ("remote1", "romate1") else 4
            pin = fields[pin_index]
            if pin != "-":
                fields[pin_index] = pin[:-1] + ("0" if pin[-1] != "0" else "1")
                paste(" ".join(fields))
                failure = find_node(lambda n: n.get("text", "").startswith("连接失败"), 20)
                if not any(term in failure["text"].lower() for term in ("fingerprint", "certificate", "证书")):
                    raise RuntimeError("a mismatched certificate pin did not cause a TLS error")
                print("Android rejected the incorrect TLS certificate pin.", flush=True)

            paste(invitation)
            if args.expect_revoked:
                find_node(lambda n: "已解除设备绑定" in n.get("text", ""), 25)
                if host.wait(timeout=12) != 0:
                    raise RuntimeError("revocation did not close the host attempt cleanly")
                print("Windows rejected the revoked controller before approval.", flush=True)
                return
            awaiting = find_node(lambda n: n.get("text", "").startswith("等待主机确认"), 15)
            find_node(lambda n: n.get("text") == "正在连接", 8)
            if any(node.get("text") in ("连接 Windows", "通过邀请连接") for node in nodes()):
                raise RuntimeError("The home screen remained visible over a pending connection")
            if args.desktop_events:
                event = host_event("request")
                request, code = event["text"], event["code"]
                if (event.get("control", False) != allow_control or event.get("audio", False) != bool(args.audio_capture)
                        or event.get("clipboard", False) != (args.clipboard or args.withhold_clipboard)
                        or event.get("files", False) != (args.files or args.withhold_files)):
                    raise RuntimeError("desktop request advertised incorrect permission choices")
            else:
                request = host_line(lambda line: line.startswith("Incoming session request"))
                match = re.search(r"Compare code ([a-f0-9]{8})", request)
                code = match[1] if match else ""
            if not re.fullmatch(r"[a-f0-9]{8}", code) or code not in awaiting["text"]:
                raise RuntimeError("Android and Windows displayed different confirmation codes")
            if args.device_dir:
                expected = "new controller" if args.pair_device else "bound controller"
                if expected not in request:
                    raise RuntimeError("Windows did not recognize the expected controller binding state")
            print("Both endpoints displayed the same approval code.", flush=True)
            if args.deny_session:
                host_command("deny")
                host_event("declined")
                find_node(lambda n: n.get("text", "").startswith("连接失败"), 20)
                host_event("closed")
                if host.wait(timeout=12) != 0:
                    raise RuntimeError("Windows did not exit cleanly after refusing the session")
                print("The desktop interface refused the request and closed the session.", flush=True)
                return
            approval = "control" if allow_control else "allow"
            audio_approved = bool(args.audio_capture) and not args.withhold_audio
            if audio_approved:
                approval += "-audio"
            if args.clipboard:
                approval += "-clipboard"
            if args.files:
                approval += "-files"
            approval_sent = time.monotonic()
            host_command(f"{approval} {code}")
            if args.desktop_events:
                host_event("connecting")
                session = host_event("sharing")
                if (session.get("control", False) != allow_control or session.get("audio", False) != audio_approved
                        or session.get("clipboard", False) != args.clipboard or session.get("files", False) != args.files):
                    raise RuntimeError("Windows reported unexpected approved sharing permissions")
            else:
                host_line(lambda line: "Screen sharing is active" in line)
            if args.stamp_start:
                lab.await_markers(adb, host)
                lab.exercise(adb, host, nodes, VIDEO_STATS, args.weak_seconds, args.weak_trace,
                             [args.adb, "-s", args.serial])
            expected_path = {"direct": "直连", "relay": "中继"}.get(args.expect_path, "")
            video = find_node(lambda n: expected_path in n.get("text", "")
                              and re.search(r"已解码 [1-9][0-9]* 帧", n.get("text", "")), 25)
            stats = VIDEO_STATS.search(video["text"])
            if not stats:
                raise RuntimeError("Android reported malformed decoded video statistics")
            if args.weak_link and args.weak_trace and not args.stamp_start:
                print("Host approval to Android decoded status including UI polling (ms):",
                      round(1000 * (time.monotonic() - approval_sent)), flush=True)
            print(f"Android decoded H.264 {stats[1]}x{stats[2]}, frames={stats[3]}.", flush=True)
            if args.desktop or args.desktop_events:
                find_node(lambda n: re.search(r"[0-9]+×[0-9]+ · (流畅|均衡|清晰|超清|高清)",
                                              n.get("visible-text", ""))
                          and any(path in n.get("visible-text", "") for path in ("直连", "中继"))
                          and expected_path in n.get("visible-text", ""), 15)
            if args.mini_ui:
                verify_mini(adb, find_node, tap, lab, host)
                return
            if args.weak_link and not args.session_ui and not args.stamp_start:
                if args.feedback and not touch_feedback:
                    # Synthetic markers encode the absolute tap position.
                    open_session_drawer(find_node, tap)
                    select_session_input(find_node, tap, "键鼠", "触屏")
                    tap(find_node(lambda node: node.get("text") == "关闭设置"))
                lab.exercise(adb, host, nodes, VIDEO_STATS, args.weak_seconds, args.weak_trace,
                             [args.adb, "-s", args.serial])
            if args.select_relay:
                for _ in range(args.route_rounds):
                    verify_routes(adb, find_node, tap, lab, args.select_relay)
            if args.wifi_roam:
                verify_wifi_roam(adb, find_node, tap, lab)
            if args.watch_frames:
                first = int(stats[3])

                def progressed(node):
                    current = VIDEO_STATS.search(node.get("text", ""))
                    return current and int(current[3]) > first + 4

                for _ in range(args.watch_frames):
                    start = time.monotonic()
                    time.sleep(8)
                    latest = VIDEO_STATS.search(find_node(progressed, 15)["text"])
                    print(f"Decoded frames advanced from {first} to {latest[3]} in the original session. "
                          f"{latest[1]}x{latest[2]}, {time.monotonic() - start:.1f}s including UI polling.", flush=True)
                    first = int(latest[3])
            if args.uhd and (int(stats[1]), int(stats[2])) != (3840, 2160):
                raise RuntimeError("Android did not negotiate a 4K decode path")
            if args.expect_path:
                print(f"Android confirmed the {args.expect_path} WebRTC path.", flush=True)
            if args.mouse_hover or args.primary_clicks or args.mouse_latency:
                if args.fixed_video:
                    open_session_drawer(find_node, tap)
                    for menu, selection in (("画质", "清晰"), ("帧率", "30 FPS"), ("分辨率", "最高")):
                        for label in (menu, selection):
                            tap(find_node(lambda n: n.get("text") == label and n.get("enabled") == "true"))
                    tap(find_node(lambda n: n.get("text") == "关闭设置"))
                bounds = None
                if args.primary_clicks:
                    bounds = find_node(lambda item: item.get("class") == "android.webkit.WebView")["bounds"]
                verify_bluetooth_mouse([args.adb, "-s", args.serial], allow_control, args.mouse_hover, bounds, args.mouse_latency)
                if args.mouse_latency:
                    report = verify_diagnostics(find_node, tap, expected_path, current=True)
                    for line in report.splitlines():
                        if line.startswith("画面  ") or any(label in line for label in ("网络往返时间", "每帧平均", "帧率")):
                            print(line, flush=True)
            drawer_required = (args.resolution or args.quality or args.full_hd60 or args.qhd60 or args.qhd1600 or args.uhd60
                               or args.displays or args.clipboard
                               or args.files or args.audio_capture)
            if drawer_required:
                open_session_drawer(find_node, tap)
            if args.quality:
                verify_quality(adb, find_node, tap, udp_host if args.quality_loss else None)
            fps_quality = "清晰" if args.clear_60 else "流畅"
            if args.full_hd60:
                verify_60_fps(find_node, tap, (1920, 1080), fps_quality)
            if args.qhd60 or args.qhd1600:
                verify_60_fps(find_node, tap, (2560, 1600 if args.qhd1600 else 1440), fps_quality)
            if args.uhd60:
                verify_60_fps(find_node, tap, (3840, 2160), fps_quality)
            if args.resolution:
                verify_resolution(adb, find_node, tap, args.expected_max_size or (int(stats[1]), int(stats[2])),
                                  udp_host if args.resolution_loss else None)
            if args.session_ui:
                verify_session_ui(adb, find_node, tap, args.virtual_ui)
                if lab:
                    for label, code in (("显示桌面", "68"), ("展开所有窗口", "9")):
                        open_session_drawer(find_node, tap)
                        tap(find_node(lambda node: node.get("text") == label))
                        find_node(lambda node: node.get("content-desc") == "会话设置")
                        if [row[-1] for row in lab.trace if row[0] == "lab-shortcut"].count(code) != 1:
                            raise RuntimeError(f"missing or repeated {label} action at the mock input sink")
            if args.privacy:
                verify_privacy(find_node, tap, host)
            if args.displays:
                verify_display_switch(find_node, tap)
            clipboard_epoch = None
            if args.clipboard:
                clipboard_epoch = verify_clipboard(adb, find_node, tap, host_event, host_command, sync=args.clipboard_sync)
            elif args.withhold_clipboard:
                if any(node.attrib.get("text") == "剪贴板" for node in nodes()):
                    raise RuntimeError("Android exposed the clipboard without a separate Windows grant")
                print("Android displayed video with clipboard approval withheld.", flush=True)
            if args.files:
                verify_files(adb, nodes, find_node, tap, host_event, host_command)
            elif args.withhold_files:
                if any(node.attrib.get("text") == "文件" for node in nodes()):
                    raise RuntimeError("Android exposed file transfer without a separate Windows grant")
                print("Android displayed video with file approval withheld.", flush=True)
            if args.withhold_audio:
                find_node(lambda n: n.get("text") in ("声音未开", "远端声音不可用") and n.get("enabled") == "false")
                if any(n.attrib.get("text") == "开启声音" for n in nodes()) or audio_processes(host, args.audio_capture):
                    raise RuntimeError("Android exposed audio for a viewing-only approval")
                print("Android displayed video with system audio withheld by Windows.", flush=True)
            elif args.audio_capture:
                verify_audio(adb, find_node, tap, host, args.audio_capture, legacy=args.legacy_audio,
                             auto=allow_control and not (args.legacy_audio or args.manual_route), original_mute=original_mute)
                if not args.legacy_audio and not args.restart_ports:
                    verify_audio(adb, find_node, tap, host, args.audio_capture, resumed=True)
            if args.control:
                if drawer_required:
                    tap(find_node(lambda node: node.get("text") == "关闭设置"))
                verify_control(adb, find_node, tap, host, (int(stats[1]), int(stats[2])), args.virtual_input)
                return
            if not allow_control and video["text"].startswith("键鼠已授权"):
                raise RuntimeError("view-only approval enabled the Android input controls")
            if args.loss_seconds or args.restart_ports or args.restart_relay:
                rule_id = "remote-test-" + uuid.uuid4().hex
                def endpoints():
                    output = subprocess.check_output([
                        "powershell.exe", "-NoProfile", "-Command",
                        f"Get-NetUDPEndpoint -OwningProcess {host.pid} -ErrorAction Stop | "
                        "ForEach-Object { '{0} {1}' -f $_.LocalAddress, $_.LocalPort }",
                    ], text=True, timeout=12)
                    result = set()
                    for line in output.splitlines():
                        address, port = line.split()
                        address = ipaddress.ip_address(address)
                        if address.version == 4 and not (address.is_loopback or address.is_unspecified):
                            result.add((str(address), int(port)))
                    return result

                def fresh(n):
                    sample = VIDEO_STATS.search(n.get("text", ""))
                    return sample is not None and int(sample[3]) > int(stats[3])

                installed = []

                def block(sockets, except_port=None):
                    if not sockets:
                        raise RuntimeError("no test host UDP sockets found")
                    for address, port in sorted(sockets):
                        for chain, side, port_flag in (("OUTPUT", "-d", "--dport"), ("INPUT", "-s", "--sport")):
                            rule = (chain, "-p", "udp", side, address)
                            if port is not None:
                                rule += (port_flag, str(port))
                            if except_port is not None:
                                rule += ("!", port_flag, str(except_port))
                            rule += ("-m", "comment", "--comment", rule_id, "-j", "DROP")
                            adb("shell", "su", "0", "iptables", "-w", "2", "-I", *rule)
                            installed.append(rule)

                try:
                    if args.restart_ports:
                        blocked = set()
                        for round_number in (1, 2):
                            previous = endpoints() - blocked
                            block(previous)
                            blocked.update(previous)
                            print(f"Blocked {len(previous)} host UDP endpoints for restart {round_number}.", flush=True)
                            host_line(lambda line: "Network interrupted" in line)
                            host_line(lambda line: f"ICE restart {round_number} negotiated" in line or
                                      f"Route handoff {round_number} committed" in line)
                            host_line(lambda line: "Network recovered" in line)
                            result = find_node(lambda n: fresh(n) and expected_path in n["text"], 20)
                            if not endpoints().difference(blocked) or result["text"].startswith("键鼠已授权"):
                                raise RuntimeError("restart did not preserve viewing on new direct UDP ports")
                            stats = VIDEO_STATS.search(result["text"])
                            print(f"ICE restart {round_number} resumed decoding with all old ports blocked. "
                                  f"{result['text']}", flush=True)
                        if args.audio_capture and not args.withhold_audio:
                            verify_audio(adb, find_node, tap, host, args.audio_capture,
                                         resumed=True, legacy=args.legacy_audio)
                    elif args.restart_relay:
                        host_addresses = {(address, None) for address, _ in endpoints()}
                        block(host_addresses, except_port=args.turn_udp_port)
                        label = "中继 " + args.restart_relay.upper()
                        result = find_node(lambda n: fresh(n) and label in n.get("visible-text", ""), 20)
                        stats = VIDEO_STATS.search(result["text"])
                        result = find_node(lambda n: fresh(n) and label in n.get("visible-text", ""), 12)
                        if not result["text"].startswith("已连接"):
                            raise RuntimeError("TURN fallback changed the viewing scope")
                        print(f"Approved session resumed through TURN {args.restart_relay.upper()}. "
                              f"{result['text']}", flush=True)
                    else:
                        block({(str(udp_host), None)})
                        blocked_at = time.monotonic()
                        if args.clipboard:
                            host_event("clipboard-unavailable")
                        host_line(lambda line: "Network interrupted" in line)
                        find_node(lambda n: n.get("text", "").startswith("网络暂时中断"), 12)
                        if args.clipboard and any(node.attrib.get("text") == "剪贴板" for node in nodes()):
                            raise RuntimeError("Android kept the clipboard open during recovery")
                        time.sleep(max(0, args.loss_seconds - (time.monotonic() - blocked_at)))
                    if args.loss_seconds and args.loss_seconds >= 25:
                        find_node(lambda n: "网络恢复超时" in n.get("text", "")
                                  or n.get("text") == "主机会话已结束。", 26)
                        host_line(lambda line: "Network recovery window expired" in line)
                        if host.wait(timeout=6) != 0:
                            raise RuntimeError("Windows host did not close the expired session")
                        print("A prolonged UDP outage closed the approved session.", flush=True)
                        return
                finally:
                    failures = []
                    for rule in reversed(installed):
                        try:
                            adb("shell", "su", "0", "iptables", "-w", "2", "-D", *rule)
                        except subprocess.SubprocessError as error:
                            failures.append(error)
                    if failures:
                        raise RuntimeError("Could not remove this test's isolated-emulator UDP rules") from failures[0]
            if args.loss_seconds:
                restored = time.monotonic()
                marker = "UDP_restored_" + rule_id
                adb("shell", "log", "-p", "i", "-t", "RemoteTest", marker)
                result = find_node(fresh, 17)
                observed = time.monotonic() - restored
                host_line(lambda line: "Network recovered" in line)
                log = adb("logcat", "-d", "-v", "monotonic", "-s", "RemoteTest:I", "RemoteRecovery:I")
                samples = list(re.finditer(r"(?m)^\s*(\d+\.\d+)\s+\d+\s+\d+\s+I\s+"
                                           r"(RemoteTest|RemoteRecovery): (.*)$", log))
                timestamp = next((float(item[1]) for item in reversed(samples)
                                  if item[2] == "RemoteTest" and item[3] == marker), None)
                if timestamp is not None:
                    resumed = next((float(item[1]) for item in samples if item[2] == "RemoteRecovery"
                                    and item[3] == "Video resumed" and float(item[1]) >= timestamp), None)
                    if resumed is not None:
                        print(f"Android monotonic log confirmed recovery after {resumed - timestamp:.2f}s.", flush=True)
                print(f"Android showed resumed decoding {observed:.2f}s after UDP returned. "
                      f"{result['text']}", flush=True)
                if args.clipboard:
                    verify_clipboard(adb, find_node, tap, host_event, host_command, clipboard_epoch)
            diagnostic_route = "中继" if args.restart_relay else {"direct": "直连", "relay": "中继"}.get(args.expect_path)
            if args.diagnostics:
                verify_diagnostics(find_node, tap, diagnostic_route, current=True, recovered=bool(args.loss_seconds))
            if args.routed_audio and not args.withhold_audio:
                tap(find_node(lambda n: n.get("text") == "开启声音"))
                find_node(lambda n: n.get("text") == "关闭声音")
                if not audio_processes(host, args.audio_capture) or not default_endpoint_muted():
                    raise RuntimeError("The audio route was not active before disconnect")
            if args.stop_on_host:
                host_command("stop")
                find_node(lambda n: n.get("text") == "主机会话已结束。", 18)
            else:
                disconnect_session(adb, find_node, tap)
                find_node(lambda n: n.get("text") == "已断开。", 12)
            if args.clipboard and any(node.attrib.get("text") == "剪贴板" for node in nodes()):
                raise RuntimeError("Android kept the clipboard open after disconnect")
            if args.desktop_events:
                host_event("closed")
            if host.wait(timeout=12) != 0:
                raise RuntimeError("Windows host did not exit cleanly")
            if args.routed_audio and default_endpoint_muted() != original_mute:
                raise RuntimeError("Disconnect did not restore the original endpoint mute state")
            print(f"{'Windows Stop' if args.stop_on_host else 'Android disconnect'} ended the session.", flush=True)
            if args.diagnostics:
                adb("shell", "am", "force-stop", "org.romate.probe")
                adb("shell", "am", "start", "-W", "-n", ACTIVITY)
                report = verify_diagnostics(find_node, tap, diagnostic_route, current=False,
                                            recovered=bool(args.loss_seconds))
                tap(find_node(lambda node: node.get("class") == "android.widget.EditText"))
                adb("shell", "input", "keyevent", "KEYCODE_PASTE")
                # The invite input masks the pasted diagnostic text in accessibility output.
                clipboard_size = min(len(report.encode("utf-16-le")) // 2, 512)
                find_node(lambda node: node.get("class") == "android.widget.EditText"
                          and node.get("password") == "true" and len(node.get("text", "")) == clipboard_size)
                adb("shell", "input", "keycombination", "KEYCODE_CTRL_LEFT", "KEYCODE_A")
                adb("shell", "input", "keyevent", "KEYCODE_DEL")
                adb("shell", "input", "keyevent", "KEYCODE_BACK")
                tap(find_node(lambda node: node.get("text") == "上次连接诊断"))
                tap(find_node(lambda node: node.get("text") == "清除记录"))
                tap(find_node(lambda node: node.get("text") == "上次连接诊断"))
                find_node(lambda node: node.get("text") == "暂无连接报告。")
                tap(find_node(lambda node: node.get("text") == "关闭"))
                print("Android reported live WebRTC stats, retained the report after restart, copied and cleared it.", flush=True)
        finally:
            if host.poll() is None:
                try:
                    host_command("stop")
                    host.wait(timeout=6)
                except (OSError, subprocess.TimeoutExpired):
                    host.terminate()


if __name__ == "__main__":
    main()
