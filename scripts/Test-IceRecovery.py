"""Run the existing Android WAN recovery tests against ephemeral local fixtures."""
import argparse
from contextlib import ExitStack, contextmanager
import ipaddress
import os
from pathlib import Path
import secrets
import socket
import subprocess
import sys
import tempfile
import time


ROOT = Path(__file__).resolve().parents[1]


def available_port(address):
    with socket.socket() as sock:
        sock.bind((address, 0))
        return sock.getsockname()[1]


@contextmanager
def fixture(executable, env, *options):
    child = subprocess.Popen([str(executable.resolve()), *options], env=env, creationflags=subprocess.CREATE_NO_WINDOW)
    try:
        yield child
    finally:
        if child.poll() is None:
            child.terminate()
        child.wait(timeout=6)


def verify(args, route):
    address = str(args.address)
    env = dict(os.environ, ROMATE_ENROLLMENT_TOKEN=secrets.token_urlsafe(32), ROMATE_SIGNUP_TOKEN="",
               ROMATE_TURN_URLS="", ROMATE_STUN_URLS="", ROMATE_TURN_SECRET="")
    for name in ("ROMATE_ENROLLMENT_TOKEN_FILE", "ROMATE_SIGNUP_TOKEN_FILE", "ROMATE_TURN_SECRET_FILE"):
        env.pop(name, None)
    with tempfile.TemporaryDirectory(prefix="ice-recovery-", dir=ROOT / "out") as folder, ExitStack() as stack:
        certificate = subprocess.check_output(["pwsh", "-NoProfile", "-File",
            str(ROOT / "scripts/New-SignalingTestCertificate.ps1"), "-Address", address, "-Directory", folder],
            text=True, encoding="utf-8", creationflags=subprocess.CREATE_NO_WINDOW).strip()
        options = ["--wifi-roam" if args.wifi_roam else "--restart-ports"]
        if route != "direct":
            port = available_port(address)
            env.update(ROMATE_TURN_URLS=f"turn:{address}:{port}?transport={route}",
                       ROMATE_TURN_SECRET=secrets.token_urlsafe(32))
            relay = stack.enter_context(fixture(args.relay, env, "-listen", f"{address}:{port}"))
            if not args.wifi_roam:
                options = ["--select-relay" if args.manual_route else "--restart-relay", route]
            if args.manual_route:
                options += ["--route-rounds", str(args.route_rounds)]
            if route == "udp" and not (args.manual_route or args.wifi_roam):
                options += ["--turn-udp-port", str(port)]
        if args.synthetic:
            options += ["--synthetic-wan"]
        endpoint = f"{address}:{available_port(address)}"
        server = stack.enter_context(fixture(args.signaling, env, "-listen", endpoint,
            "-cert", certificate, "-key", str(Path(folder) / "server-key.pem")))
        until = time.monotonic() + 8
        while True:
            if server.poll() is not None or (route != "direct" and relay.poll() is not None):
                raise RuntimeError("A local signaling or TURN fixture exited early")
            try:
                with socket.create_connection((address, int(endpoint.split(":")[1])), timeout=.3):
                    break
            except OSError:
                if time.monotonic() > until:
                    raise RuntimeError("Signaling fixture did not start")
                time.sleep(.1)
        print(f"Testing {route} recovery on the isolated emulator", flush=True)
        subprocess.run([sys.executable, "-u", str(ROOT / "scripts/Test-LanEmulator.py"), "--serial", args.serial,
            "--desktop", "--signal", f"https://{endpoint}", "--signal-ca", certificate, "--expect-path", "direct",
            "--host", str(args.native / "romate-lan-host.exe"),
            "--encoder", str(args.native / "romate-nvenc-probe.exe"), *options], env=env, check=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--address", required=True, type=ipaddress.IPv4Address)
    parser.add_argument("--native", type=Path, default=ROOT / "out/windows/Release")
    parser.add_argument("--signaling", type=Path, default=ROOT / "out/windows/Release/romate-signaling.exe")
    parser.add_argument("--relay", type=Path, default=ROOT / "out/windows/Release/romate-test-turn.exe")
    parser.add_argument("--serial", default="emulator-5586")
    parser.add_argument("--route", choices=("direct", "udp", "tcp", "all"), default="all")
    parser.add_argument("--synthetic", action="store_true", help="use synthetic moving text and an inert input device")
    parser.add_argument("--manual-route", action="store_true", help="exercise both directions of the Android route picker")
    parser.add_argument("--wifi-roam", action="store_true", help="switch the API 35 test AVD from Wi-Fi to mobile and back")
    parser.add_argument("--route-rounds", type=int, choices=range(1, 11), default=1)
    args = parser.parse_args()
    if args.wifi_roam and (not args.synthetic or args.manual_route):
        parser.error("--wifi-roam requires --synthetic and automatic ICE")
    if args.route_rounds > 1 and not args.manual_route:
        parser.error("--route-rounds requires --manual-route")
    if args.manual_route and (not args.synthetic or args.route == "direct"):
        parser.error("--manual-route requires --synthetic and a TURN transport")
    if not any(args.address in ipaddress.ip_network(net) for net in ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16")):
        parser.error("Use a local private IPv4 address reachable from the test emulator")
    if not args.serial.startswith("emulator-") or subprocess.check_output(
            ["adb", "-s", args.serial, "emu", "avd", "name"], timeout=8, text=True).splitlines()[0] != "RomateLanApi35":
        parser.error("Use the dedicated RomateLanApi35 test AVD")
    routes = ("udp", "tcp") if args.manual_route else ("direct", "udp", "tcp")
    for route in (routes if args.route == "all" else (args.route,)):
        verify(args, route)


if __name__ == "__main__":
    main()
