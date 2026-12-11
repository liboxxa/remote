import argparse
from contextlib import contextmanager
import ctypes as c
import json
import os
from pathlib import Path
import runpy
import secrets
import socket
import subprocess
import tempfile
import time


ROOT = Path(__file__).resolve().parent.parent
DESKTOP = runpy.run_path(str(ROOT / "scripts/Test-SavedDeviceEmulator.py"))["desktop"]


@contextmanager
def workspace(out):
    fixture = tempfile.TemporaryDirectory(prefix="windows-controller-", dir=out)
    if Path(fixture.name).resolve().parent != out.resolve():
        raise RuntimeError("unexpected Windows controller fixture path")
    try:
        yield fixture.name
    finally:
        until = time.monotonic() + 8
        while True:
            try:
                fixture.cleanup()
                break
            except PermissionError:
                if time.monotonic() >= until:
                    raise
                time.sleep(.25)


def start_receiver(binary, host, options):
    receiver = subprocess.Popen([str(binary), str(host), "--controller-session"], stdin=subprocess.PIPE,
                                text=True, encoding="utf-8")
    receiver.stdin.write(json.dumps(options, ensure_ascii=True) + "\n")
    receiver.stdin.close()
    return receiver


def check_receiver(receiver):
    if receiver.wait(timeout=55) != 0:
        raise RuntimeError("the Windows receive window did not pass its session checks")


def editor_geometry(events):
    class Point(c.Structure):
        _fields_ = [("x", c.c_long), ("y", c.c_long)]

    class Rect(c.Structure):
        _fields_ = [(name, c.c_long) for name in ("left", "top", "right", "bottom")]

    win = c.windll.user32
    win.SetProcessDpiAwarenessContext(c.c_void_p(-4))
    win.GetAncestor.restype = win.WindowFromPoint.restype = c.c_void_p
    win.WindowFromPoint.argtypes = [Point]
    until = time.monotonic() + 10
    while time.monotonic() < until:
        if events.exists():
            handle = next((int(line.split()[1]) for line in events.read_text().splitlines()
                           if line.startswith("window ")), None)
            if handle:
                width, height = win.GetSystemMetrics(0), win.GetSystemMetrics(1)
                hwnd = c.c_void_p(handle)
                win.SetWindowPos(hwnd, c.c_void_p(-1), width // 2, height // 3, 0, 0, 0x0011)
                rect = Rect()
                if not win.GetWindowRect(hwnd, c.byref(rect)):
                    break
                point = Point((rect.left + rect.right) // 2, (rect.top + rect.bottom) // 2)
                if win.GetAncestor(c.c_void_p(win.WindowFromPoint(point)), 2) != handle:
                    time.sleep(.1)
                    continue
                return dict(x=point.x, y=point.y, width=width, height=height, events=str(events))
        time.sleep(.1)
    raise RuntimeError("the dedicated Windows input editor did not open")


def main():
    parser = argparse.ArgumentParser(description="Verify Windows-to-Windows control with isolated profiles and signaling")
    parser.add_argument("--native", required=True, type=Path)
    parser.add_argument("--signaling", required=True, type=Path)
    parser.add_argument("--audio", action="store_true", help="verify routed playback and the automatic playback preference")
    parser.add_argument("--uhd120", action="store_true", help="measure a view-only session on a 4K120-capable source")
    parser.add_argument("--freeze-after-first", action="store_true", help="use the test-only stream fixture to stall the first capture process")
    args = parser.parse_args()
    native = args.native.resolve()
    host = native / "romate-lan-host.exe"
    receiver = native / "Romate.DesktopSmoke.exe"
    out = ROOT / "out"
    out.mkdir(exist_ok=True)
    with workspace(out) as folder:
        work = Path(folder)
        with socket.socket() as reservation:
            reservation.bind(("127.0.0.1", 0))
            port = reservation.getsockname()[1]
        keywords = dict(text=True, encoding="utf-8", creationflags=subprocess.CREATE_NO_WINDOW)
        certificate = subprocess.check_output(["pwsh", "-NoProfile", "-File",
            str(ROOT / "scripts/New-SignalingTestCertificate.ps1"), "-Address", "127.0.0.1", "-Directory", folder], **keywords).strip()
        signal = f"https://127.0.0.1:{port}"
        env = dict(os.environ, ROMATE_AUTO_REGISTER="1", ROMATE_ENROLLMENT_TOKEN=secrets.token_urlsafe(32),
                   ROMATE_TURN_URLS="", ROMATE_STUN_URLS="", ROMATE_TURN_SECRET="", ROMATE_SIGNUP_TOKEN="")
        if args.uhd120:
            env["ROMATE_TEST_4K_PATTERN"] = "1"
        if args.freeze_after_first:
            env["ROMATE_TEST_FREEZE_MARKER"] = str(work / "capture-stalled")
        service = subprocess.Popen([str(args.signaling.resolve()), "-listen", f"127.0.0.1:{port}", "-cert", certificate,
                                    "-key", str(work / "server-key.pem"), "-accounts-db", str(work / "accounts.db")],
                                   env=env, **keywords)
        test_pass = "fixture-" + secrets.token_hex(12)
        try:
            until = time.monotonic() + 8
            while True:
                try:
                    with socket.create_connection(("127.0.0.1", port), timeout=.3):
                        break
                except OSError:
                    if service.poll() is not None or time.monotonic() > until:
                        raise RuntimeError("the isolated signaling service did not start")
                    time.sleep(.1)
            settings = dict(signal=signal, certificate=certificate, deviceDir=str(work / "target-identity"), directory=True,
                            automatic=True, temporaryAccess=True, passwordAccess=True, newDevicePassword=test_pass,
                            control=True, audio=args.audio)
            with DESKTOP(str(host), env, settings) as (send, event):
                first = event("online")
                options = dict(signal=signal, certificate=certificate, profile=str(work / "viewer"),
                               code=first["dashboard"]["code"], route="直连", audio=args.audio)
                with start_receiver(receiver, host, dict(options, approval=True, viewOnly=True, uhd120=args.uhd120, freeze=args.freeze_after_first)) as viewing:
                    pending = event("request")
                    send("allow " + pending["code"])
                    if event("sharing").get("control"):
                        raise RuntimeError("a viewing approval granted input")
                    check_receiver(viewing)
                event("online")
                if args.freeze_after_first and not (work / "capture-stalled").exists():
                    raise RuntimeError("The required first-frame stall fixture did not run")
                if args.uhd120 or args.freeze_after_first:
                    return
                events = work / "editor.txt"
                target = subprocess.Popen(["powershell.exe", "-NoProfile", "-STA", "-File",
                    str(ROOT / "scripts/Start-WindowsInputTarget.ps1"), "-EventLog", str(events)], **keywords)
                try:
                    geometry = editor_geometry(events)
                    with start_receiver(receiver, host, dict(options, password=test_pass, **geometry)) as controlling:
                        if not event("connecting", forbid="request").get("password") or not event("sharing").get("control"):
                            raise RuntimeError("the valid password did not authorize the controlled Windows session")
                        check_receiver(controlling)
                finally:
                    target.terminate()
                    target.wait(timeout=8)
                event("online")
                with start_receiver(receiver, host, dict(options, automatic=True, mute=True)) as remembered:
                    if not event("connecting", forbid="request").get("password"):
                        raise RuntimeError("Windows did not reuse the saved credential")
                    event("sharing")
                    check_receiver(remembered)
                event("online")
                print("Windows approval, view-only scope, password control, saved access and disconnect verified.", flush=True)
        finally:
            service.terminate()
            service.wait(timeout=8)


if __name__ == "__main__":
    main()
