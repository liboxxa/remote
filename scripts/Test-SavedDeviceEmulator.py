import argparse
import contextlib
import hashlib
import json
import os
from pathlib import Path
import queue
import re
import secrets
import ssl
import subprocess
import tempfile
import threading
import time
import urllib.request
import xml.etree.ElementTree as ET


PACKAGE = "org.romate.probe"
ACTIVITY = PACKAGE + "/org.remote.probe.ControllerActivity"
WINDOW = "/sdcard/remote-saved-device-test.xml"


class Emulator:
    def __init__(self, adb, serial):
        self.arguments = [adb, "-s", serial]
        if self.run("emu", "avd", "name").splitlines()[0] != "RemoteLanApi35":
            raise RuntimeError("select the isolated RemoteLanApi35 emulator")

    def run(self, *args):
        try:
            result = subprocess.run(self.arguments + list(args), capture_output=True, text=True,
                                    encoding="utf-8", check=True, timeout=20)
        except (subprocess.CalledProcessError, subprocess.TimeoutExpired):
            raise RuntimeError("the emulator did not complete a test action") from None
        return result.stdout

    def restart_app(self, invitation=False):
        self.run("shell", "am", "force-stop", PACKAGE)
        if invitation:
            self.run("shell", "am", "start", "-W", "-n", ACTIVITY)
        else:
            launcher = self.run("shell", "cmd", "package", "resolve-activity", "--brief",
                                "-a", "android.intent.action.MAIN", "-c", "android.intent.category.LAUNCHER",
                                "-p", PACKAGE).strip().splitlines()[-1]
            if not launcher.startswith(PACKAGE + "/"):
                raise RuntimeError("the installed Remote APK did not expose a launcher")
            self.run("shell", "am", "start", "-W", "-n", launcher)

    def device_home(self):
        home = self.find(lambda node: node.get("text") in ("可控设备", "设备列表", "已保存设备", "账号"),
                         "device list or account login")
        if home["text"] == "已保存设备":
            self.tap(home)

    def sign_in(self, username, password, origin, pin, defaults=False):
        self.device_home()
        page = self.find(lambda node: node.get("text") in ("可控设备", "设备列表", "账号", "退出登录"),
                         "account sign-in or a saved account")
        if page["text"] in ("可控设备", "设备列表"):
            self.button("设置")
            entry = self.find(lambda node: node.get("text") in ("退出登录", "登录已有账号"), "account menu")
            self.tap(entry)
            if entry["text"] == "退出登录":
                page = self.find(lambda node: node.get("text") in ("可控设备", "设备列表", "账号"), "sign-out result")
                if page["text"] in ("可控设备", "设备列表"):
                    self.button("设置")
                    self.button("登录已有账号")
        elif page["text"] == "退出登录":
            self.tap(page)
        if not defaults:
            self.fill("信令服务器 HTTPS 地址", origin)
            self.fill("证书指纹（可选）", pin)
        self.fill("账号", username)
        self.fill("密码", password)
        self.button("登录")

    def find(self, predicate, description, timeout=35):
        until = time.monotonic() + timeout
        while time.monotonic() < until:
            try:
                self.run("shell", "uiautomator", "dump", "--compressed", WINDOW)
                nodes = list(ET.fromstring(self.run("exec-out", "cat", WINDOW)).iter("node"))
                if any(node.get("text") in ("Viewing full screen", "正在全屏显示") for node in nodes):
                    confirm = next((node for node in nodes if node.get("text") in ("Got it", "知道了", "我知道了")), None)
                    if confirm is not None:
                        self.tap(confirm.attrib)
                        continue
                for node in nodes:
                    accessible_label = node.get("content-desc", "")
                    if "已解码" in accessible_label or accessible_label.endswith((" · 在线", " · 离线")):
                        node.set("text", accessible_label)
                    if predicate(node.attrib):
                        return node.attrib
            except (RuntimeError, ET.ParseError):
                pass
            time.sleep(0.3)
        raise RuntimeError(f"Android did not show {description}")

    def tap(self, node):
        x1, y1, x2, y2 = map(int, re.findall(r"\d+", node["bounds"]))
        self.run("shell", "input", "tap", str((x1 + x2) // 2), str((y1 + y2) // 2))

    def button(self, text):
        if text == "断开":
            entry = self.find(lambda node: node.get("content-desc") == "会话设置"
                              or node.get("text") == "关闭设置", "session settings")
            if entry.get("content-desc") == "会话设置":
                self.tap(entry)
        self.tap(self.find(lambda node: node.get("text") == text and node.get("enabled") == "true", text))

    def fill(self, hint, value):
        target = self.find(lambda node: node.get("class") == "android.widget.EditText"
                           and node.get("text") == hint, hint)
        self.tap(target)
        self.run("shell", "input", "text", value.replace(" ", "%s"))
        self.run("shell", "input", "keyevent", "KEYCODE_BACK")

    def visible_video(self, path="直连"):
        self.find(lambda node: path in node.get("text", "") and
                  re.search(r"已解码 [1-9][0-9]* 帧", node.get("text", "")), f"decoded video via {path}")

    @contextlib.contextmanager
    def relay_only(self, turn_port):
        if turn_port is None:
            yield "直连"
            return
        tag = "remote-saved-" + secrets.token_hex(4)
        installed = []
        try:
            for chain, port_option in (("OUTPUT", "--dport"), ("INPUT", "--sport")):
                rule = (chain, "-p", "udp", "!", port_option, str(turn_port), "-m", "comment", "--comment", tag, "-j", "DROP")
                self.run("shell", "su", "0", "iptables", "-w", "2", "-I", *rule)
                installed.append(rule)
            yield "中继 UDP"
        finally:
            failure = None
            for rule in reversed(installed):
                try:
                    self.run("shell", "su", "0", "iptables", "-w", "2", "-D", *rule)
                except RuntimeError as error:
                    failure = error
            if failure is not None:
                raise RuntimeError("the emulator's temporary relay test rule could not be removed") from failure


@contextlib.contextmanager
def desktop(host_path, environment, options, on_log=None):
    with subprocess.Popen([host_path, "-desktop-ui"], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                          stderr=subprocess.PIPE if on_log else subprocess.DEVNULL,
                          env=environment, text=True, encoding="utf-8") as host:
        messages = queue.Queue()

        def collect():
            for line in host.stdout:
                messages.put(json.loads(line))
            messages.put(None)

        threading.Thread(target=collect, daemon=True).start()
        if on_log:
            def collect_log():
                for line in host.stderr:
                    on_log(line)
            threading.Thread(target=collect_log, daemon=True).start()

        def command(value):
            host.stdin.write(value + "\n")
            host.stdin.flush()

        def event(wanted, forbid=None, timeout=18):
            until = time.monotonic() + timeout
            while time.monotonic() < until:
                try:
                    message = messages.get(timeout=max(0.1, until - time.monotonic()))
                except queue.Empty:
                    break
                if message is None:
                    raise RuntimeError(f"Windows host exited before {wanted}")
                if message["type"] == "error":
                    raise RuntimeError("Windows host: " + message["text"])
                if message["type"] in (forbid if isinstance(forbid, tuple) else (forbid,)):
                    raise RuntimeError(f"Windows unexpectedly reported {message['type']}")
                if message["type"] == wanted:
                    return message
            raise RuntimeError(f"Windows did not report {wanted}")
        try:
            command(json.dumps(options, ensure_ascii=False))
            yield command, event
        finally:
            if host.poll() is None:
                try:
                    command("stop")
                    host.wait(timeout=10)
                except (OSError, subprocess.TimeoutExpired):
                    host.terminate()


def verify_simplified(android, host_path, environment, settings, name, correct, wrong, relay_port):
    entry = name + " · 在线"
    with desktop(host_path, environment, dict(settings, directory=True, control=True, temporaryAccess=True,
                                             passwordAccess=True, newDevicePassword=correct)) as (send, event):
        online = event("online")
        code = online.get("dashboard", {}).get("code", "")
        temporary = online.get("temporary", "")
        if not re.fullmatch("[1-9][0-9]{8}", code) or not re.fullmatch("[0-9]{12}", temporary) or not online.get("fixed"):
            raise RuntimeError("Windows home did not receive the numeric ID and both password states")
        android.find(lambda node: node.get("text") == entry, "online Windows device")
        android.fill("设备 ID 或邀请链接", code)
        android.tap(android.find(lambda node: node.get("text") == "连接" and node.get("enabled") == "true",
                                 "connect by ID"))
        android.button("申请连接")
        pending = event("request", forbid="connecting")
        android.find(lambda node: pending["code"] in node.get("text", ""), "matching first-use pairing code")
        send("control " + pending["code"])
        if not event("sharing").get("control"):
            raise RuntimeError("first-use approval did not grant the selected control")
        android.visible_video()
        android.button("断开")
        event("online")
        print("The numeric ID opened the correct device and first use paired after local approval.", flush=True)

        def connect_with_password(password, port=None):
            android.button(entry)
            android.fill("设备连接密码", password)
            confirm = android.find(lambda node: node.get("text") == "连接" and node.get("enabled") == "true",
                                   "password dialog confirmation")
            with android.relay_only(port) as path:
                android.tap(confirm)
                if not event("connecting", forbid="request").get("password"):
                    raise RuntimeError("Windows did not authenticate the saved-device password")
                if not event("sharing", forbid="request").get("control"):
                    raise RuntimeError("Windows did not grant configured keyboard and mouse control")
                android.visible_video(path)
                android.button("断开")
            return event("online", forbid="request")

        second = connect_with_password(temporary)
        if not second.get("temporary") or second["temporary"] == temporary:
            raise RuntimeError("Windows reused a consumed temporary password")
        print("A temporary password connected directly and was replaced after use.", flush=True)

        for rejected in (wrong, temporary):
            android.button(entry)
            android.fill("设备连接密码", rejected)
            android.tap(android.find(lambda node: node.get("text") == "连接" and node.get("enabled") == "true",
                                     "reject test confirmation"))
            android.find(lambda node: "Windows 拒绝了密码连接" in node.get("text", ""), "password rejected")
            event("online", forbid="request")
        print("Windows refused an incorrect password and a previously consumed temporary password.", flush=True)

        connect_with_password(correct)
        if relay_port is not None:
            connect_with_password(correct, relay_port)
        print("The fixed password connected without local approval on each verified path.", flush=True)

        android.button(entry)
        android.button("申请连接")
        pending = event("request", forbid="connecting")
        android.find(lambda node: pending["code"] in node.get("text", ""), "matching attended request code")
        send("deny")
        android.find(lambda node: "连接失败" in node.get("text", ""), "local denial")
        print("A passwordless request still required approval and respected Windows denial.", flush=True)


def verify_automatic(android, host_path, settings, relay_port, remembered, rename, device_link):
    environment = os.environ.copy()
    environment.pop("REMOTE_DEVICE_TOKEN", None)
    options = dict(settings, directory=True, automatic=True, temporaryAccess=True, control=True)
    if remembered:
        options.update(passwordAccess=True, newDevicePassword="Remote-fixed-test-first")

    def direct_home():
        android.restart_app()
        android.device_home()
        android.button("设置")
        mode = android.find(lambda node: node.get("text") in ("登录已有账号", "按 ID 连接"), "direct connection menu")
        if mode["text"] == "按 ID 连接":
            android.tap(mode)
        else:
            android.run("shell", "input", "keyevent", "KEYCODE_BACK")

    def enter_code(code):
        direct_home()
        android.fill("设备 ID 或邀请链接", code)
        android.button("连接")

    def device_actions(code, name=None):
        saved = android.find(lambda node: node.get("text") == code, "saved device ID")
        _, top, _, bottom = map(int, re.findall(r"\d+", saved["bounds"]))
        center = (top + bottom) // 2

        def matches(node):
            label = node.get("content-desc", "")
            if not label.startswith("设备操作 · ") or (name is not None and label != "设备操作 · " + name):
                return False
            _, row_top, _, row_bottom = map(int, re.findall(r"\d+", node["bounds"]))
            return row_top <= center < row_bottom

        return saved, android.find(matches, "actions for the saved device")

    with desktop(host_path, environment, options) as (send, event):
        started = event("online")
        code = started.get("dashboard", {}).get("code", "")
        temporary = started.get("temporary", "")
        if not re.fullmatch("[1-9][0-9]{8}", code) or not re.fullmatch("[0-9]{12}", temporary):
            raise RuntimeError("Windows did not automatically publish a numeric ID and temporary password")
        first_code = code
        if not rename and not device_link:
            enter_code(code)
            wrong = "000000000001" if temporary != "000000000001" else "000000000002"
            android.fill("设备连接密码", wrong)
            android.button("连接")
            android.find(lambda node: "Windows 拒绝了密码连接" in node.get("text", ""), "invalid automatic-device password")
            event("online", forbid="request")
        if device_link:
            link = "remote://connect/" + code
            direct_home()
            android.run("shell", "am", "start", "-W", "-a", "android.intent.action.VIEW",
                        "-c", "android.intent.category.BROWSABLE", "-d", link, "-p", PACKAGE)
            android.find(lambda node: node.get("class") == "android.widget.EditText" and node.get("text") == code,
                         "device ID filled by an opened link")
            android.button("设置")
            android.button("使用邀请")
            android.fill("粘贴邀请", link)
            android.button("连接")
            android.find(lambda node: node.get("class") == "android.widget.EditText" and node.get("text") == code,
                         "device ID filled by the invitation screen")
            enter_code(link)
        else:
            enter_code(code)
        android.fill("设备连接密码", temporary)
        android.button("连接")
        if not event("connecting", forbid="request").get("password"):
            raise RuntimeError("The first authenticated connection did not verify the temporary password")
        event("sharing", forbid="request")
        android.visible_video()
        if rename or device_link:
            android.run("shell", "input", "keyevent", "KEYCODE_HOME")
        else:
            android.button("断开")
        current = event("online", forbid="request")
        if temporary == current.get("temporary"):
            raise RuntimeError("Windows reused a consumed temporary password")
        print("Windows enrolled automatically; Android used the numeric ID and password without logging in.", flush=True)
        if device_link:
            print("Opened and pasted links used the existing password-authenticated device flow.", flush=True)
            if not rename:
                return

        if rename:
            direct_home()
            _, actions = device_actions(code)
            original = actions["content-desc"].removeprefix("设备操作 · ")
            alias = "RenameQA-" + code[-4:]
            android.tap(actions)
            android.button("重命名")
            field = android.find(lambda node: node.get("class") == "android.widget.EditText"
                                 and node.get("text") == original, "device name field")
            android.tap(field)
            android.run("shell", "input", "keycombination", "KEYCODE_CTRL_LEFT", "KEYCODE_A")
            android.run("shell", "input", "text", alias)
            android.button("保存")
            device_actions(code, alias)
            direct_home()
            saved, _ = device_actions(code, alias)
            android.tap(saved)
            android.find(lambda node: alias in node.get("text", ""), "renamed device connection prompt")
            android.fill("设备连接密码", current["temporary"])
            android.button("连接")
            event("connecting", forbid="request")
            event("sharing", forbid="request")
            android.visible_video()
            android.run("shell", "input", "keyevent", "KEYCODE_HOME")
            event("online")
            direct_home()
            _, actions = device_actions(code, alias)
            android.tap(actions)
            android.button("重命名")
            android.button("恢复默认")
            direct_home()
            device_actions(code, original)
            print("Device rename survived a restart, connected by the unchanged ID, and restored the original name.", flush=True)
            return

        if relay_port is not None:
            enter_code(code)
            android.fill("设备连接密码", current["temporary"])
            with android.relay_only(relay_port) as path:
                android.button("连接")
                event("connecting", forbid="request")
                event("sharing", forbid="request")
                android.visible_video(path)
                android.button("断开")
            event("online")
            print("The automatic device also connected through TURN UDP.", flush=True)

        enter_code(code)
        android.button("申请连接")
        pending = event("request", forbid="connecting")
        android.find(lambda node: pending["code"] in node.get("text", ""), "automatic-device approval code")
        send("allow " + pending["code"])
        if event("sharing").get("control"):
            raise RuntimeError("A view-only approval granted control")
        android.visible_video()
        android.button("断开")
        event("online")
        print("The passwordless request required matching local approval.", flush=True)

        if remembered:
            enter_code(code)
            android.fill("设备连接密码", options["newDevicePassword"])
            android.button("连接")
            event("connecting", forbid="request")
            event("sharing", forbid="request")
            android.visible_video()
            android.button("断开")
            event("online")
            del options["newDevicePassword"]

    with desktop(host_path, environment, options) as (_, event):
        if event("online").get("dashboard", {}).get("code") != first_code:
            raise RuntimeError("Automatic registration changed after a host restart")
        direct_home()
        saved = android.find(lambda node: node.get("text") == first_code, "locally saved automatic device ID")
        if remembered:
            android.tap(saved)
            event("connecting", forbid="request")
            event("sharing", forbid="request")
            android.visible_video()
            android.button("断开")
            event("online")
    print("Restarting Windows preserved its ID and Android displayed the saved device.", flush=True)

    if remembered:
        rotated = "Remote-fixed-test-rotated"
        with desktop(host_path, environment, dict(options, newDevicePassword=rotated)) as (_, event):
            event("online")
            enter_code(first_code)
            android.find(lambda node: "已保存的授权失效" in node.get("text", ""), "expired saved access prompt")
            android.fill("设备连接密码", rotated)
            android.button("连接")
            event("connecting", forbid="request")
            event("sharing", forbid="request")
            android.visible_video()
            android.button("断开")
            event("online")
            enter_code(first_code)
            event("connecting", forbid="request")
            event("sharing", forbid="request")
            android.visible_video()
            android.button("断开")
        print("Fixed-password access survived both restarts, expired after rotation, and renewed after re-entry.", flush=True)


def main():
    parser = argparse.ArgumentParser(description="Verify saved-device passwords on the isolated Android emulator")
    parser.add_argument("--signal", required=True)
    parser.add_argument("--signal-ca", required=True)
    parser.add_argument("--host", default="out/windows/Release/remote-lan-host.exe")
    parser.add_argument("--adb", default="adb")
    parser.add_argument("--serial", default="emulator-5586")
    parser.add_argument("--upgrade-apk", type=Path, help="install a rebuilt APK after the first saved-device login")
    parser.add_argument("--relay-udp-port", type=int, help="during password connection block emulator UDP except the test TURN port")
    parser.add_argument("--simplified", action="store_true", help="verify the numeric ID and first-launch device list")
    parser.add_argument("--preconfigured", action="store_true", help="use the installed APK's signal settings")
    parser.add_argument("--automatic", action="store_true", help="verify account-free registration and connection by device ID")
    parser.add_argument("--remembered", action="store_true", help="verify saved fixed-password access and revocation on rotation")
    parser.add_argument("--rename", action="store_true", help="verify renaming and restoring a saved direct device")
    parser.add_argument("--device-link", action="store_true", help="verify opening and pasting a device invitation link")
    args = parser.parse_args()
    if args.remembered and not args.automatic:
        parser.error("--remembered requires --automatic")
    if (args.rename or args.device_link) and (not args.automatic or args.remembered or args.relay_udp_port is not None):
        parser.error("--rename and --device-link require --automatic without --remembered or --relay-udp-port")
    if args.relay_udp_port is not None and not 1 <= args.relay_udp_port <= 65535:
        parser.error("--relay-udp-port must be a valid UDP port")
    origin = args.signal.rstrip("/")
    cert = Path(args.signal_ca).resolve()
    if args.automatic:
        with tempfile.TemporaryDirectory(prefix="remote-automatic-", dir="out") as folder:
            options = dict(signal=origin, certificate=str(cert), deviceDir=str(Path(folder).resolve()))
            verify_automatic(Emulator(args.adb, args.serial), str(Path(args.host).resolve()), options,
                             args.relay_udp_port, args.remembered, args.rename, args.device_link)
        return
    signup = os.environ.get("REMOTE_SIGNUP_TOKEN")
    if not signup:
        parser.error("set REMOTE_SIGNUP_TOKEN for the dedicated test account service")
    cafile = ssl.create_default_context(cafile=str(cert))
    pin = hashlib.sha256(ssl.PEM_cert_to_DER_cert(cert.read_text(encoding="ascii"))).hexdigest()

    def post(path, bearer, payload):
        request = urllib.request.Request(origin + path, data=json.dumps(payload).encode(), method="POST",
                                         headers={"Content-Type": "application/json",
                                                  "Authorization": "Bearer " + bearer})
        with urllib.request.urlopen(request, context=cafile, timeout=10) as response:
            return json.load(response)["token"]

    test_id = secrets.token_hex(4)
    username = "saved-" + test_id
    account_password = "account-" + secrets.token_hex(10)
    correct = "device-" + secrets.token_hex(10)
    wrong = "incorrect-" + secrets.token_hex(10)
    name = "Remote-" + test_id
    operator = post("/v1/accounts/signup", signup, {"user": username, "password": account_password})
    environment = os.environ.copy()
    environment["REMOTE_DEVICE_TOKEN"] = post("/v1/devices", operator, {"name": name})
    android = Emulator(args.adb, args.serial)
    host_path = str(Path(args.host).resolve())
    with tempfile.TemporaryDirectory(prefix="remote-password-", dir="out") as folder:
        settings = dict(signal=origin, certificate=str(cert), deviceDir=str(Path(folder).resolve()))
        if args.simplified:
            android.restart_app()
            android.sign_in(username, account_password, origin, pin, args.preconfigured)
            verify_simplified(android, host_path, environment, settings, name, correct, wrong, args.relay_udp_port)
            return
        android.restart_app(invitation=True)
        with desktop(host_path, environment, dict(settings, pairDevice=True)) as (send, event):
            invitation = event("invitation")["text"]
            android.fill("粘贴邀请", invitation)
            android.button("连接")
            pending = event("request")
            android.find(lambda node: pending["code"] in node.get("text", ""), "matching binding code")
            send("allow " + pending["code"])
            event("sharing")
            android.visible_video()
            android.button("断开")
            event("closed")
        print("First-time pairing still required local Windows approval.", flush=True)

        with desktop(host_path, environment, dict(settings, directory=True, control=True, passwordAccess=True,
                                                  newDevicePassword=correct)) as (send, event):
            if not event("online").get("password"):
                raise RuntimeError("Windows did not enable password connections")
            android.restart_app()
            android.sign_in(username, account_password, origin, pin, args.preconfigured)
            android.find(lambda node: node.get("text") == name + " · 在线", "online saved device")
            if args.upgrade_apk:
                android.run("install", "-r", str(args.upgrade_apk.resolve(strict=True)))
            android.restart_app()
            android.device_home()
            android.button(name + " · 在线")
            if args.upgrade_apk:
                print("The rebuilt APK kept the signed-in account and saved device.", flush=True)
            android.fill("设备连接密码", wrong)
            android.button("连接")
            android.find(lambda node: "Windows 拒绝了密码连接" in node.get("text", ""), "device password rejection")
            event("online", forbid="request")
            print("The saved account reopened without re-entry. An incorrect device password was refused.", flush=True)

            ports = [None] if args.relay_udp_port is None else [None, args.relay_udp_port]
            for turn_port in ports:
                android.button(name + " · 在线")
                android.fill("设备连接密码", correct)
                with android.relay_only(turn_port) as path:
                    android.button("连接")
                    if not event("connecting", forbid="request").get("password"):
                        raise RuntimeError("Windows did not authenticate the device password")
                    if not event("sharing", forbid="request").get("control"):
                        raise RuntimeError("the pre-approved keyboard and mouse permission was not granted")
                    android.visible_video(path)
                    android.button("断开")
                event("online", forbid="request")
                selected = "TURN UDP" if turn_port is not None else "a direct path"
                print(f"The bound device connected with the correct password and selected {selected}.", flush=True)

            android.button(name + " · 在线")
            android.button("申请连接")
            pending = event("request", forbid="connecting")
            android.find(lambda node: pending["code"] in node.get("text", ""), "attended confirmation")
            send("control " + pending["code"])
            if not event("sharing").get("control"):
                raise RuntimeError("the attended request did not grant locally approved control")
            android.visible_video()
            android.button("断开")
            event("online")
            print("While passwords were enabled, a request without a password still connected after local approval.", flush=True)

        with desktop(host_path, environment, dict(settings, directory=True)) as (send, event):
            if event("online").get("password", False):
                raise RuntimeError("Windows accepted passwords after the setting was disabled")
            android.restart_app()
            android.device_home()
            android.button(name + " · 在线")
            if android.find(lambda node: node.get("text") in ("申请连接", "正在请求 Windows…") or
                            "核对码" in node.get("text", ""), "passwordless approval")["text"] == "申请连接":
                android.button("申请连接")
            pending = event("request", forbid="connecting")
            android.find(lambda node: pending["code"] in node.get("text", ""), "attended confirmation")
            send("deny")
            android.find(lambda node: "连接失败" in node.get("text", ""), "local denial")
            print("After Windows disabled passwords, the same device needed local approval again.", flush=True)


if __name__ == "__main__":
    main()
