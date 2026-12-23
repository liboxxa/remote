import argparse
from contextlib import contextmanager, ExitStack
import ctypes as c
import ipaddress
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
        until = time.monotonic() + 15
        while True:
            try:
                fixture.cleanup()
                break
            except OSError as exc:
                # WebView2 may still be releasing handles or writing Crashpad
                # data after the last controller process has exited.
                if getattr(exc, "winerror", None) not in (5, 32, 145) or time.monotonic() >= until:
                    raise
                time.sleep(.25)


def start_receiver(binary, host, options):
    receiver = subprocess.Popen([str(binary), str(host), "--controller-session"], stdin=subprocess.PIPE,
                                text=True, encoding="utf-8")
    receiver.stdin.write(json.dumps(options, ensure_ascii=True) + "\n")
    receiver.stdin.close()
    return receiver


def check_receiver(receiver, observe=0):
    try:
        result = receiver.wait(timeout=55 + observe)
    except subprocess.TimeoutExpired:
        receiver.terminate()
        receiver.wait(timeout=8)
        raise
    if result != 0:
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
    parser.add_argument("--measure", action="store_true", help="measure input, decoded cursor return and five seconds of motion")
    parser.add_argument("--privacy", action="store_true", help="briefly enable and disable privacy on the supervised Windows desktop")
    parser.add_argument("--observe", type=int, default=0, help="monitor uninterrupted view-only decode for this many seconds (0-600)")
    parser.add_argument("--uhd120", action="store_true", help="measure a view-only session on a 4K120-capable source")
    parser.add_argument("--freeze-after-first", action="store_true", help="use the test-only stream fixture to stall the first capture process")
    parser.add_argument("--fail-encoders", action="store_true", help="simulate both hardware encoder failures in the controlled session")
    parser.add_argument("--restart", action="store_true", help="withhold receiver heartbeats and verify an in-session ICE restart")
    parser.add_argument("--turn", choices=("udp", "tcp"), help="require a direct to TURN switch on restart")
    parser.add_argument("--address", type=ipaddress.IPv4Address, help="private interface for the restricted TURN fixture")
    parser.add_argument("--relay", type=Path, default=ROOT / "out/windows/Release/romate-test-turn.exe")
    args = parser.parse_args()
    if not 0 <= args.observe <= 600:
        parser.error("--observe must be between 0 and 600 seconds")
    if args.turn and (not args.restart or not args.address or not any(args.address in ipaddress.ip_network(net)
            for net in ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"))):
        parser.error("--turn requires --restart and a local private IPv4 --address")
    if (args.fail_encoders or args.restart) and (args.uhd120 or args.freeze_after_first):
        parser.error("--fail-encoders and --restart require a controlled session")
    native = args.native.resolve()
    host = native / "romate-lan-host.exe"
    receiver = native / "Romate.DesktopSmoke.exe"
    out = ROOT / "out"
    out.mkdir(exist_ok=True)
    with workspace(out) as folder, ExitStack() as fixtures:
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
        for key in ("ROMATE_ENROLLMENT_TOKEN_FILE", "ROMATE_TURN_SECRET_FILE", "ROMATE_SIGNUP_TOKEN_FILE"):
            env.pop(key, None)
        if args.turn:
            ice = runpy.run_path(str(ROOT / "scripts/Test-IceRecovery.py"))
            endpoint = f"{args.address}:{ice['available_port'](str(args.address))}"
            env.update(ROMATE_TURN_URLS=f"turn:{endpoint}?transport={args.turn}", ROMATE_TURN_SECRET=secrets.token_urlsafe(32))
            relay = fixtures.enter_context(ice["fixture"](args.relay, env, "-listen", endpoint))
        if args.uhd120:
            env["ROMATE_TEST_4K_PATTERN"] = "1"
        if args.freeze_after_first:
            env["ROMATE_TEST_FREEZE_MARKER"] = str(work / "capture-stalled")
        faults = work / "encoder-faults"
        if args.fail_encoders:
            env["ROMATE_TEST_ENCODER_FAULTS"] = str(faults)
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
                with start_receiver(receiver, host, dict(options, approval=True, viewOnly=True, observe=args.observe,
                                                         uhd120=args.uhd120, freeze=args.freeze_after_first)) as viewing:
                    pending = event("request")
                    send("allow " + pending["code"])
                    if event("sharing").get("control"):
                        raise RuntimeError("a viewing approval granted input")
                    check_receiver(viewing, args.observe)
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
                    if args.turn and relay.poll() is not None:
                        raise RuntimeError("The restricted TURN fixture exited before testing")
                    if args.fail_encoders:
                        faults.touch()
                    with start_receiver(receiver, host, dict(options, password=test_pass, measure=args.measure, restart=args.restart, privacy=args.privacy,
                                                              turn=args.turn or "",
                                                              faults=str(faults) if args.fail_encoders else "", **geometry)) as controlling:
                        if not event("connecting", forbid="request").get("password") or not event("sharing").get("control"):
                            raise RuntimeError("the valid password did not authorize the controlled Windows session")
                        check_receiver(controlling)
                    if args.fail_encoders:
                        if faults.read_bytes() != b"NMC":
                            raise RuntimeError("Expected two hardware failures and one CPU recovery")
                        faults.unlink()
                        print("Same approved Windows control session recovered after both hardware failures.", flush=True)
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
