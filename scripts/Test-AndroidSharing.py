"""Exercise one-use projection on the dedicated empty Romate test AVD only."""
import argparse
import contextlib
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import queue
import re
import secrets
import socket
import subprocess
import threading
import time
import urllib.parse
import xml.etree.ElementTree as ET

PACKAGE = "org.romate.sharingtest"
ROOT = Path(__file__).resolve().parents[1]
SYSTEM = "com.android.systemui"
PERMISSIONS = "com.google.android.permissioncontroller"


@contextlib.contextmanager
def child(*args, **kwargs):
    proc = subprocess.Popen(args, creationflags=subprocess.CREATE_NO_WINDOW, **kwargs)
    try:
        yield proc
    finally:
        if proc.poll() is None:
            proc.terminate()
        proc.wait(timeout=8)


class Device:
    def __init__(self, serial, *, viewing=False):
        name = "RomateViewerApi35" if viewing else "RomateLanApi35"
        self.serial = serial
        if not serial.startswith("emulator-") or self.adb("emu", "avd", "name").splitlines()[0] != name:
            raise ValueError("Use the dedicated test emulator")

    def adb(self, *args):
        return subprocess.check_output(["adb", "-s", self.serial, *args], encoding="utf8", timeout=25)

    def tree(self):
        xml = self.adb("exec-out", "uiautomator", "dump", "--compressed", "/dev/tty")
        try:
            return list(ET.fromstring(xml[:xml.index("</hierarchy>") + 12]).iter("node"))
        except (ValueError, ET.ParseError):
            return []

    def find(self, labels, timeout=14, packages=(PACKAGE,), tap=True):
        until = time.monotonic() + timeout
        while time.monotonic() < until:
            tree = self.tree()
            for node in tree:
                text = next((value for value in (node.get("text"), node.get("content-desc")) if value in labels), None)
                if node.get("package") in packages and text and node.get("enabled") == "true":
                    if tap:
                        left, top, right, bottom = map(int, re.findall(r"\d+", node.get("bounds")))
                        self.adb("shell", "input", "tap", str((left+right)//2), str((top+bottom)//2))
                    return text
            time.sleep(.18)
        visible = [n.get("text", "")[:32] for n in tree if n.get("package") in (PACKAGE, SYSTEM)
                   and n.get("text", "") and not re.search("[0-9a-f]{8}|romate(?:2|-view)", n.get("text", ""))]
        raise RuntimeError("Expected test control " + (labels[0] if tap else "state") + ", visible " + str(visible[:11]))

    def open(self):
        self.adb("shell", "am", "force-stop", PACKAGE)
        self.adb("shell", "am", "start", "-W", "-n", PACKAGE + "/org.romate.probe.AccountActivity")
        self.find(["设置"])
        self.find(["共享本机屏幕"])
        self.find(["生成观看邀请"])
        first = self.find(["复制一次性邀请", "Allow", "允许"],
                          packages=(PACKAGE, PERMISSIONS, "com.android.permissioncontroller"))
        if first != "复制一次性邀请":
            self.find(["复制一次性邀请"])
        return self.adb("exec-out", "run-as", PACKAGE, "cat", "files/invite-test").strip()

    def approve(self, mode, code, playback=False):
        self.find([code], tap=False)
        print("Same approval code displayed by both isolated peers.", flush=True)
        if mode == "reject":
            self.find(["拒绝"])
            return
        if mode == "deny-sound":
            self.find(["共享应用声音 · 关闭"])
            self.find(["本次允许"])
            self.find(["Don't allow", "Don’t allow", "不允许", "拒绝"],
                      packages=(PERMISSIONS, "com.android.permissioncontroller"))
            self.find(["共享应用声音 · 关闭"], tap=False)
        elif playback:
            self.find(["共享应用声音 · 关闭"])
            self.find(["本次允许"])
            ready = "共享应用声音 · 本次允许"
            choice = self.find([ready, "While using the app", "仅在使用该应用时允许", "仅在使用应用时允许",
                                "Only this time", "仅限这一次"],
                               packages=(PACKAGE, PERMISSIONS, "com.android.permissioncontroller"), tap=False)
            if choice != ready:
                self.find([choice], packages=(PERMISSIONS, "com.android.permissioncontroller"))
                self.find([ready], tap=False)
        self.find(["同意并选择共享范围"])
        if mode == "cancel":
            self.find(["Cancel", "取消"], packages=(SYSTEM,))
            return
        first = self.find(["Share one app", "共享单个应用", "共享一个应用", "A single app", "单个应用",
                           "Start now", "立即开始", "Entire screen", "整个屏幕"], packages=(SYSTEM,))
        if first not in ("Start now", "立即开始"):
            self.find(["Entire screen", "整个屏幕", "Share entire screen", "共享整个屏幕"], packages=(SYSTEM,))
            self.find(["Start", "开始", "Start now", "立即开始", "Share screen", "共享屏幕"], packages=(SYSTEM,))

    def allow_pointer(self):
        self.find(["允许本次标注"])
        self.find(["仅本次允许"])

    def verify_pointer(self):
        def visible():
            return "Romate · 远端标注" in self.adb("shell", "dumpsys", "window", "windows")
        deadline = time.monotonic() + 4
        while not visible():
            if time.monotonic() >= deadline:
                raise RuntimeError("No visible temporary pointer on the sending AVD")
            time.sleep(.1)
        time.sleep(1.85)
        if visible():
            raise RuntimeError("Pointer did not clear automatically")
        self.find(["停止远端标注"])
        if visible() or any(n.get("text") == "允许本次标注" for n in self.tree()):
            raise RuntimeError("Pointer could be re-enabled after local withdrawal")
        print("Temporary pointer shown once, cleared and withdrawn by phone.", flush=True)

    def finished(self):
        until = time.monotonic() + 10
        while time.monotonic() < until:
            projection = self.adb("shell", "dumpsys", "media_projection")
            if PACKAGE not in projection:
                return
            time.sleep(.4)
        raise RuntimeError("Test projection did not stop")

    def stop_from_notification(self):
        self.adb("shell", "cmd", "statusbar", "expand-notifications")
        try:
            for _ in range(5):
                items = [n for n in self.tree() if n.get("package") == SYSTEM]
                title = next((n for n in items if "正在共享手机屏幕" in n.get("text", "")), None)
                if title is None:
                    continue
                if any(n.get("text") == "停止共享" for n in items):
                    self.find(["停止共享"], packages=(SYSTEM,))
                    return
                left, top, right, bottom = map(int, re.findall(r"\d+", title.get("bounds")))
                x, y = str((left+right)//2), (top+bottom)//2
                self.adb("shell", "input", "swipe", x, str(y), x, str(min(y+230, 1190)), "350")
            raise RuntimeError("No visible stop action for the projection service")
        finally:
            self.adb("shell", "cmd", "statusbar", "collapse")


def results(stream, events):
    for line in stream:
        events.put(line.decode("utf8", errors="replace").strip())
    events.put("EOF")


def verify(device, directory, origin, ffmpeg, mode):
    if mode == "deny-sound":
        # The isolated package may already have chosen "While using the app".
        device.adb("shell", "pm", "revoke", PACKAGE, "android.permission.RECORD_AUDIO")
        device.adb("shell", "pm", "clear-permission-flags", PACKAGE, "android.permission.RECORD_AUDIO",
                   "user-set", "user-fixed")
    invitation = device.open()
    if not invitation.startswith("romate-view " + origin + " "):
        raise AssertionError("Wrong test channel")
    with child(directory / "viewer.exe", origin, directory / "server.pem", mode,
               stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE) as viewer, child(
            ffmpeg, "-v", "error", "-f", "h264", "-i", "pipe:0", "-threads", "1", "-an",
            "-f", "null", "-", "-progress", "pipe:1", stdin=viewer.stdout, stdout=subprocess.PIPE,
            stderr=subprocess.PIPE) as decoder:
        viewer.stdout.close()
        events = queue.Queue()
        threading.Thread(target=results, args=(viewer.stderr, events), daemon=True).start()
        viewer.stdin.write(invitation.encode("ascii") + b"\n")
        viewer.stdin.close()
        try:
            challenge = events.get(timeout=15)
            if not re.fullmatch("CHECK [a-f0-9]{8}", challenge):
                raise RuntimeError("Local viewer did not submit an offer")
            device.approve(mode, challenge[6:])
            first = events.get(timeout=34)
            if mode in ("reject", "cancel"):
                if first != "DECLINED" or viewer.wait(timeout=6):
                    raise RuntimeError("Denial was not sent")
                device.finished()
                print(mode, "no video after rejection.")
                return
            if first != "VIDEO":
                raise RuntimeError("No verified H.264 stream: " + first[:72])
            if mode == "deny-sound":
                device.find(["正在共享手机屏幕"], tap=False)
                if any(n.get("text") == "停止共享声音" for n in device.tree() if n.get("package") == PACKAGE):
                    raise RuntimeError("Audio authorization survived permission denial")
                device.find(["停止共享"])
            elif mode == "local":
                device.find(["停止共享"])
            elif mode == "notification":
                device.stop_from_notification()
            elif mode == "off":
                device.adb("shell", "input", "keyevent", "KEYCODE_SLEEP")
            end = events.get(timeout=38)
            if not re.fullmatch("CLOSED [0-9]+", end) or viewer.wait(timeout=8):
                raise RuntimeError("Unexpected stream stop: " + end[:72])
            stats, errors = decoder.communicate(timeout=12)
            counts = re.findall(rb"frame=([0-9]+)", stats)
            if decoder.returncode or not counts or int(counts[-1]) < 4:
                raise RuntimeError("Decoder check failed " + str(errors[:120]))
            device.finished()
            print(mode, int(counts[-1]), "decoded H.264 frames, no input, file or clipboard grants, projection ended.")
        except queue.Empty:
            raise RuntimeError("Timed out waiting for the test viewer") from None
        finally:
            if mode == "off":
                device.adb("shell", "input", "keyevent", "KEYCODE_WAKEUP")


def install(device, apk):
    device.adb("install", "-r", str(apk))
    path = device.adb("shell", "pm", "path", PACKAGE).strip().removeprefix("package:")
    if not path.startswith("/data/app/") or not device.adb("shell", "sha256sum", path).startswith(hashlib.sha256(apk.read_bytes()).hexdigest()):
        raise RuntimeError("Test package did not match")


def viewer_text(device, pattern, timeout=24):
    deadline = time.monotonic() + timeout
    visible = []
    while time.monotonic() < deadline:
        for node in device.tree():
            if node.get("package") in (SYSTEM, "android") and node.get("text", "").lower() in ("got it", "知道了", "我知道了"):
                left, top, right, bottom = map(int, re.findall(r"\d+", node.get("bounds")))
                device.adb("shell", "input", "tap", str((left+right)//2), str((top+bottom)//2))
                break
            if node.get("package") != PACKAGE:
                continue
            for field in ("text", "content-desc"):
                text = node.get(field, "")
                if text and re.search(r"解码|观看|确认|连接|会话设置|已结束", text):
                    visible.append(re.sub(r"[A-Za-z0-9_-]{8,}|https?://\S+", "…", text)[:100])
                if match := re.search(pattern, text):
                    return match
                if text.startswith(("连接失败", "跨网邀请格式无效")):
                    safe = re.sub(r"[a-zA-Z0-9_-]{8,}|https?://\S+", "…", text[:120])
                    raise RuntimeError("The test viewer could not connect: " + safe)
        time.sleep(.12)
    raise RuntimeError("Viewer did not reach the requested state: " + str(visible[-4:]))


def verify_webview(sender, viewer, origin, expected, playback=False, pointer=False):
    invitation = sender.open()
    if not invitation.startswith("romate-view " + origin + " ") or len(invitation) > 512:
        raise RuntimeError("Unexpected sharing invitation")
    viewer.adb("shell", "am", "force-stop", PACKAGE)
    viewer.adb("shell", "run-as", PACKAGE, "mkdir", "-p", "files")
    viewer.adb("shell", "input", "keyevent", "KEYCODE_WAKEUP")
    # No invitation on the command line, system clipboard or shared storage.
    subprocess.run(["adb", "-s", viewer.serial, "shell", "-T", "run-as", PACKAGE, "tee", "files/viewer-test"],
                   input=invitation.encode("ascii"), stdout=subprocess.DEVNULL, timeout=8, check=True)
    viewer.adb("shell", "am", "start", "-W", "-n", PACKAGE + "/org.romate.probe.ControllerActivity")
    challenge = viewer_text(viewer, r"等待手机确认 · 仅观看 · 核对码 ([0-9a-f]{8})")
    sender.approve("viewer", challenge.group(1), playback)
    sample = r"手机共享 · 仅观看 · H\.264 (\d+)×(\d+) · 已解码 (\d+) 帧.*? · (直连|中继)( UDP| TCP| TLS)?"
    first = viewer_text(viewer, sample, timeout=34)
    print("WebView video", first[1], first[2], "frames", first[3], first[4], first[5] or "", flush=True)
    if expected and (first[4] != "中继" or (first[5] or "").strip().lower() != expected):
        raise RuntimeError("Wrong WebView relay path")
    # Exercise a changed desktop so a still screen is not mistaken for a stall.
    if pointer:
        if any(n.get("text") == "标注位置" for n in viewer.tree()):
            raise RuntimeError("Viewer could mark before sender approval")
        sender.allow_pointer()
        viewer.find(["标注位置"])
        view = next(n for n in viewer.tree() if n.get("class") == "android.webkit.WebView" and n.get("package") == PACKAGE)
        left, top, right, bottom = map(int, re.findall(r"\d+", view.get("bounds")))
        viewer.adb("shell", "input", "tap", str((left+right)//2), str((top+bottom)//2))
        sender.verify_pointer()
        if any(n.get("text") == "标注位置" for n in viewer.tree()):
            raise RuntimeError("Pointer still present after withdrawal")
    if playback:
        viewer.find(["会话设置"])
        viewer.find(["开启声音"])
        sender.find(["正在共享手机屏幕和应用声音"], tap=False)
        viewer.find(["关闭声音"])
        sender.find(["正在共享手机屏幕"], tap=False)
        viewer.find(["开启声音"])
        sender.find(["正在共享手机屏幕和应用声音"], tap=False)
        sender.find(["停止共享声音"])
        sender.find(["正在共享手机屏幕"], tap=False)
        print("Viewer enabled and disabled audio. Sender withdrew it during video.", flush=True)
    sender.adb("shell", "input", "keyevent", "KEYCODE_HOME")
    second = viewer_text(viewer, sample)
    if int(second[3]) <= int(first[3]):
        second = viewer_text(viewer, sample)
    if int(second[3]) <= int(first[3]):
        raise RuntimeError("No progress in the WebView frame counter")
    if not playback:
        viewer.find(["会话设置"])
    if any(node.get("text") in ("文件", "剪贴板", "鼠标右键", "操作模式", "声音未开", "开启声音", "关闭声音", "重试声音", "切换线路")
           for node in viewer.tree() if node.get("package") == PACKAGE):
        raise RuntimeError("Unexpected desktop tools in the watch-only panel")
    viewer.find(["断开"])
    sender.finished()
    print("WebView frames", second[3], "viewer disconnect ended MediaProjection; read-only controls verified.", flush=True)


def verify_windows(sender, directory, native, origin, rotate, playback=False, pointer=False):
    invitation = sender.open()
    if not invitation.startswith("romate-view " + origin + " ") or len(invitation) > 512:
        raise RuntimeError("Unexpected sharing invitation")
    profile = directory / ("viewer-" + secrets.token_hex(8))
    profile.mkdir()
    options = dict(signal=origin, certificate=str(directory / "server.pem"), profile=str(profile),
                   synthetic=True, phone=invitation, rotate=rotate, playback=playback, pointer=pointer)
    with child(native / "Romate.DesktopSmoke.exe", native / "romate-lan-host.exe", "--controller-session",
               stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE) as viewer:
        events = queue.Queue()
        threading.Thread(target=results, args=(viewer.stdout, events), daemon=True).start()
        viewer.stdin.write(json.dumps(options).encode("ascii") + b"\n")
        viewer.stdin.close()
        try:
            challenge = events.get(timeout=35)
            if not re.fullmatch("CHECK [a-f0-9]{8}", challenge):
                raise RuntimeError("Windows did not submit a read-only offer")
            stats = events.get(timeout=6)
            if not re.fullmatch(r"ICE \[\d+,\d+,\d+,\d+\]", stats):
                raise RuntimeError("Missing local ICE candidate counts")
            print("Windows host, mDNS, reflexive and relay counts:", stats[4:], flush=True)
            sender.approve("viewer", challenge[6:], playback)
            result = events.get(timeout=45)
            if not re.fullmatch("VIDEO (direct|relay)", result):
                raise RuntimeError("Missing verified WebView2 video")
            if playback:
                if events.get(timeout=18) != "AUDIO":
                    raise RuntimeError("No received Opus audio in WebView2")
                sender.find(["正在共享手机屏幕和应用声音"], tap=False)
                sender.find(["停止共享声音"])
                if events.get(timeout=16) != "REVOKED":
                    raise RuntimeError("Windows did not honor sender withdrawal")
                print("WebView2 received phone playback samples and honored local withdrawal.", flush=True)
            if pointer:
                sender.allow_pointer()
                if events.get(timeout=25) != "POINT":
                    raise RuntimeError("Expected the Windows viewer to point at the phone")
                sender.verify_pointer()
                if events.get(timeout=16) != "POINT_OFF":
                    raise RuntimeError("The Windows viewer did not lose its pointer")
            if rotate:
                try:
                    sender.adb("shell", "wm", "user-rotation", "lock", "1")
                    if events.get(timeout=19) != "ROTATED":
                        raise RuntimeError("Expected landscape streaming")
                    print("Windows received the rotated 1280x720 phone screen in this session.")
                finally:
                    sender.adb("shell", "wm", "user-rotation", "free")
            if viewer.wait(timeout=16):
                raise RuntimeError("Windows viewer failed to shut down cleanly")
            sender.finished()
            if any(profile.glob("controller-access-*")) or (profile / "controller-identity").exists():
                raise RuntimeError("One-time viewer created a desktop identity or grant")
            print("WebView2", result, "H.264 without input or clipboard, stopped projection, no grant persisted.")
        except queue.Empty:
            raise RuntimeError("Windows viewing test timed out") from None


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--directory", type=Path, required=True)
    parser.add_argument("--serial", default="emulator-5586")
    parser.add_argument("--viewer-serial", default="emulator-5590")
    parser.add_argument("--relay", type=Path)
    parser.add_argument("--stun-only", action="store_true")
    parser.add_argument("--rotate", action="store_true")
    parser.add_argument("--native", type=Path)
    parser.add_argument("--transport", choices=("udp", "tcp"), default="udp")
    parser.add_argument("--signaling", type=Path, required=True)
    parser.add_argument("--ffmpeg", type=Path, required=True)
    parser.add_argument("--modes", nargs="+", choices=("reject", "cancel", "local", "viewer", "off", "notification",
                                                     "webview", "windows", "webview-audio", "windows-audio", "deny-sound",
                                                     "webview-pointer", "windows-pointer"),
                        default=["reject", "cancel", "local", "viewer", "off"])
    args = parser.parse_args()
    folder = args.directory.resolve()
    if folder.parent != (ROOT / "out").resolve():
        parser.error("Use the test folder produced by Build-ShareFixture.ps1 under out")
    origin = (folder / "test.properties").read_text().splitlines()[0].split("=", 1)[1]
    uri = urllib.parse.urlparse(origin)
    if uri.scheme != "https" or not ipaddress.ip_address(uri.hostname).is_private or not uri.port:
        parser.error("Only the private network test fixture is supported")
    device = Device(args.serial)
    if args.stun_only and not args.relay:
        parser.error("A local test relay is required for binding-only candidates")
    if args.rotate and device.adb("shell", "wm", "user-rotation").strip() != "free":
        parser.error("Use an unlocked test orientation for rotation testing")
    if "Override" in device.adb("shell", "wm", "size"):
        parser.error("The emulator already has an active size override")
    if not re.search(r"(?:Media Projection:\s*|mProjectionGrant=)null\s*$",
                     device.adb("shell", "dumpsys", "media_projection")):
        raise RuntimeError("Expected an idle emulator projection")
    env = {k: v for k, v in os.environ.items() if not k.startswith("ROMATE_")}
    env.update(ROMATE_ENROLLMENT_TOKEN=secrets.token_urlsafe(32), ROMATE_AUTO_REGISTER="1")
    apk = folder / "fixture.apk"
    install(device, apk)
    with contextlib.ExitStack() as stack:
        if any(mode.startswith("webview") for mode in args.modes):
            if not args.relay:
                parser.error("--relay is required to connect two isolated AVDs")
            viewer = Device(args.viewer_serial, viewing=True)
            install(viewer, apk)
            stack.callback(viewer.adb, "shell", "am", "force-stop", PACKAGE)
        if args.relay:
            with socket.socket() as listener:
                listener.bind((uri.hostname, 0))
                host = uri.hostname + ":" + str(listener.getsockname()[1])
            env.update(ROMATE_TURN_SECRET=secrets.token_urlsafe(32),
                       ROMATE_TURN_URLS=f"turn:{host}?transport={args.transport}")
            relay = stack.enter_context(child(args.relay, "-listen", host, env=env))
            if args.stun_only:
                env.pop("ROMATE_TURN_URLS")
                env.pop("ROMATE_TURN_SECRET")
                env["ROMATE_STUN_URLS"] = "stun:" + host
        server = stack.enter_context(child(args.signaling, "-listen", uri.netloc, "-cert", folder / "server.pem", "-key",
                       folder / "server-key.pem", "-accounts-db", folder / "test.db", env=env))
        for _ in range(50):
            if server.poll() is not None:
                raise RuntimeError("Signal server failed")
            try:
                with socket.create_connection((uri.hostname, uri.port), timeout=.2):
                    break
            except OSError:
                time.sleep(.15)
        device.adb("shell", "input", "keyevent", "KEYCODE_WAKEUP")
        device.adb("shell", "wm", "size", "720x1280")
        try:
            for mode in args.modes:
                print("Checking", mode, flush=True)
                if mode.startswith("webview"):
                    if relay.poll() is not None:
                        raise RuntimeError("Test relay failed")
                    verify_webview(device, viewer, origin, args.transport if (folder / "relay-only").exists() else None,
                                   mode.endswith("-audio"), mode.endswith("-pointer"))
                elif mode.startswith("windows"):
                    if args.native is None or (ROOT / "out").resolve() not in args.native.resolve().parents:
                        parser.error("Provide the local smoke-test directory under out")
                    verify_windows(device, folder, args.native.resolve(), origin, args.rotate, mode.endswith("-audio"),
                                   mode.endswith("-pointer"))
                else:
                    verify(device, folder, origin, args.ffmpeg, mode)
        finally:
            if re.search(r"topResumedActivity=.*com\.android\.systemui/.*MediaProjectionPermissionActivity",
                         device.adb("shell", "dumpsys", "activity", "activities")):
                device.adb("shell", "input", "keyevent", "KEYCODE_BACK")
            device.adb("shell", "am", "force-stop", PACKAGE)
            device.adb("shell", "wm", "size", "reset")


if __name__ == "__main__":
    main()
