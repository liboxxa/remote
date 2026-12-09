import argparse
import queue
import re
import subprocess
import threading
import time
import xml.etree.ElementTree as ET

ACTIVITY = "org.romate.probe/.ControllerActivity"
WINDOW_XML = "/sdcard/romate-verification.xml"


def main():
    parser = argparse.ArgumentParser(description="Verify LAN video using the isolated Romate emulator")
    parser.add_argument("--adb", default="adb")
    parser.add_argument("--serial", default="emulator-5586")
    parser.add_argument("--listen", required=True)
    parser.add_argument("--host", default="out/windows/Release/romate-lan-host.exe")
    parser.add_argument("--encoder", default="out/windows/Release/romate-nvenc-probe.exe")
    parser.add_argument("--desktop", action="store_true", help="verify the actual supervised desktop")
    args = parser.parse_args()

    def adb(*command):
        return subprocess.check_output(
            [args.adb, "-s", args.serial, *command], text=True, encoding="utf-8", timeout=15
        )

    if adb("emu", "avd", "name").splitlines()[0] != "RomateLanApi35":
        raise RuntimeError("select the isolated RomateLanApi35 emulator")
    adb("shell", "am", "force-stop", "org.romate.probe")
    adb("shell", "am", "start", "-W", "-n", ACTIVITY)

    def nodes():
        adb("shell", "uiautomator", "dump", "--compressed", WINDOW_XML)
        return list(ET.fromstring(adb("exec-out", "cat", WINDOW_XML)).iter("node"))

    def find_node(predicate, timeout=30):
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            for node in nodes():
                if predicate(node.attrib):
                    return node.attrib
            time.sleep(0.3)
        raise RuntimeError("expected Romate screen state did not appear")

    def tap(node):
        x1, y1, x2, y2 = map(int, re.findall(r"\d+", node["bounds"]))
        adb("shell", "input", "tap", str((x1 + x2) // 2), str((y1 + y2) // 2))

    def paste(invitation):
        tap(find_node(lambda n: n.get("class") == "android.widget.EditText", 12))
        adb("shell", "input", "text", invitation.replace(" ", "%s"))
        adb("shell", "input", "keyevent", "KEYCODE_BACK")
        tap(find_node(lambda n: n.get("text") == "连接" and n.get("enabled") == "true", 12))

    command = [args.host, "-listen", args.listen, "-encoder", args.encoder]
    if not args.desktop:
        command.append("-test-pattern")
    with subprocess.Popen(command, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                          stderr=subprocess.STDOUT, text=True, encoding="utf-8") as host:
        messages = queue.Queue()

        def collect():
            for line in host.stdout:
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
                if match(line):
                    return line
            raise RuntimeError("Windows host did not reach the expected state")

        def host_command(text):
            host.stdin.write(text + "\n")
            host.stdin.flush()

        try:
            invitation = host_line(lambda line: line.startswith("romate1 "))
            wrong_pin = invitation[:-1] + ("0" if invitation[-1] != "0" else "1")
            paste(wrong_pin)
            failure = find_node(lambda n: n.get("text", "").startswith("连接失败"), 20)
            if not any(term in failure["text"].lower() for term in ("fingerprint", "certificate", "证书")):
                raise RuntimeError("a mismatched certificate pin did not cause a TLS error")
            print("Android rejected the incorrect TLS certificate pin.", flush=True)

            paste(invitation)
            awaiting = find_node(lambda n: n.get("text", "").startswith("等待主机确认"), 15)
            request = host_line(lambda line: line.startswith("Incoming view-only request"))
            code = re.search(r"Compare code ([a-f0-9]{8})", request)
            if not code or code[1] not in awaiting["text"]:
                raise RuntimeError("Android and Windows displayed different confirmation codes")
            print("Both endpoints displayed the same approval code.", flush=True)
            host_command("allow " + code[1])
            host_line(lambda line: "Screen sharing is active" in line)
            video = find_node(lambda n: re.search(r"已解码 [1-9][0-9]* 帧", n.get("text", "")), 25)
            stats = re.search(r"H\.264 (\d+)×(\d+) · 已解码 (\d+) 帧", video["text"])
            if not stats:
                raise RuntimeError("Android reported malformed decoded video statistics")
            print(f"Android decoded H.264 {stats[1]}x{stats[2]}, frames={stats[3]}.", flush=True)
            tap(find_node(lambda n: n.get("text") == "断开" and n.get("enabled") == "true"))
            find_node(lambda n: n.get("text") == "已断开。", 12)
            if host.wait(timeout=12) != 0:
                raise RuntimeError("Windows host did not exit cleanly")
            print("Android disconnect stopped the Windows session.", flush=True)
        finally:
            if host.poll() is None:
                try:
                    host_command("stop")
                    host.wait(timeout=6)
                except (OSError, subprocess.TimeoutExpired):
                    host.terminate()


if __name__ == "__main__":
    main()
