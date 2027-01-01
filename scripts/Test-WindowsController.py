import argparse
import base64
from contextlib import contextmanager, ExitStack
import ctypes as c
import hashlib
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
import zipfile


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


def verify_playout(work, profile):
    sent = json.loads((work / "viewer/playout.json").read_text(encoding="utf-8-sig"))["taps"]
    rows = [row.split(" ", 2) for row in (work / "playout.log").read_text(encoding="utf-8").splitlines()]
    origin, = [int(t) for t, kind, _ in rows if kind == "file-scene"]
    edges = [(int(t) - origin, value) for t, kind, value in rows if kind == "tap"]
    if not 40 <= sent <= 43 or [v for _, v in edges] != ["[0 true]", "[0 false]"] * sent:
        raise RuntimeError("incomplete synthetic mouse input during playout test")
    if not 28500 <= edges[0][0] < edges[-1][0] < 64500:
        raise RuntimeError("clicks did not fall within the shaped interval")
    drops = [kind for _, kind, _ in rows if kind in ("random", "policed")]
    if profile in ("clear", "parity", "tail", "tail16"):
        if drops:
            raise RuntimeError("unexpected injected loss in control")
    elif ("random" if profile == "loss8" else "policed") not in drops:
        raise RuntimeError("test did not exercise the selected network impairment")
    if profile in ("parity", "tail", "tail16"):
        print(f"Inert host confirmed {len(edges) // 2} ordered down/up pairs during controlled packet loss.", flush=True)
    else:
        print(f"Inert host confirmed {len(edges) // 2} ordered down/up pairs, {len(drops)} affected seconds.", flush=True)
    return rows


def verify_motion(work):
    from weak_link import cursor_ages, percentiles
    data = json.loads((work / "viewer/motion.json").read_text(encoding="utf-8-sig"))
    rows = [row.split(" ", 2) for row in (work / "playout.log").read_text(encoding="utf-8").splitlines()]
    applied = [tuple(map(int, value.strip("[]").split())) for _, kind, value in rows if kind == "motion"]
    numbers = [n for n, _ in applied]
    if (not data["done"] or [r["hz"] for r in data["runs"]] != [60, 120, 144, 240] or
            any(kind in ("tap", "paused", "key") for _, kind, _ in rows) or numbers != sorted(set(numbers))):
        raise RuntimeError("motion test interrupted, duplicate delivery or non-motion input")
    host = {n: us / 1000 - data["origin"] for n, us in applied}
    last = 0
    for run in data["runs"]:
        events, hz = run["events"], run["hz"]
        writes = {}
        for n, at, index in run["writes"]:
            if not 0 <= index < len(events) or events[index] > at or (n in writes and writes[n][1] != index):
                raise RuntimeError("invalid motion sample or replayed move")
            writes.setdefault(n, (at, index))
        if not events or not writes or list(writes) != list(range(last + 1, last + 1 + len(writes))):
            raise RuntimeError("unexpected motion sequence")
        last = max(writes)
        acks = {}
        for n, at in run["acks"]:
            # The viewer ignores duplicates and late, unordered reports.
            if n in writes and (not acks or n > next(reversed(acks))):
                acks[n] = at
        wire = [round(at - events[i], 2) for at, i in writes.values()]
        seen = [round(host[n] - events[i], 2) for n, (_, i) in writes.items() if n in host]
        cursor = [round(at - events[writes[n][1]], 2) for n, at in acks.items()]
        print(f"Motion {hz} Hz: {len(events)} samples, {len(writes)} unique writes, {len(seen)} applied, "
              f"{len(cursor)} cursor replies, P50/P95/P99 ms write {percentiles(wire)}, "
              f"host {percentiles(seen)}, cursor {percentiles(cursor)}", flush=True)
        arrivals = [events[0], *(at for at in acks.values() if at < events[-1]), events[-1]]
        gaps = [round(b - a, 2) for a, b in zip(arrivals, arrivals[1:])]
        print(f"Cursor gaps at {hz} Hz during motion P50/P95/P99 ms {percentiles(gaps)}, max {max(gaps)}", flush=True)
        ages = cursor_ages(events, writes, acks)
        frames = [(t, w) for t, w in data["frames"] if events[0] < t < events[-1]]
        points = [events[0], *(t for t, _ in frames), events[-1]]
        video = [round(b - a, 2) for a, b in zip(points, points[1:])]
        print(f"Motion video at {hz} Hz {len(frames)} frames, gaps P50/P95/P99 ms {percentiles(video)}, "
              f"max {max(video)} ms, widths {sorted(set(w for _, w in frames))}", flush=True)
        print(f"Cursor age at {hz} Hz from 500 ms P50/P95/P99 ms {percentiles(ages)}, "
              f"coverage {len(ages)} ms, first reply {round(gaps[0], 1)} ms", flush=True)
        if (len(events) < hz * 3 or len(writes) < min(hz, 120) * 3 or len(writes) > 482 or
                writes[last][1] != len(events) - 1 or len(seen) < len(writes) * .95 or
                not cursor or not ages or last not in acks or last not in host):
            raise RuntimeError("missing, excessive or stale synthetic motion")
    if not numbers or numbers[-1] != last:
        raise RuntimeError("unexpected trailing motion")


def verify_hover(work):
    trial = json.loads((work / "viewer/hover.json").read_text(encoding="utf-8-sig"))
    rows = [row.split(" ", 2) for row in (work / "playout.log").read_text(encoding="utf-8").splitlines()]

    def labels(label):
        return [int(v.strip("[]")) for _, kind, v in rows if label == kind]

    applied, upstream, downstream = labels("move"), labels("lostMove"), labels("lostCursor")
    replies = trial["replies"]
    print("Hover accepted", len(applied), "uplink lost", len(upstream), "return lost", len(downstream), flush=True)
    for i, label in enumerate(("clean", "up", "down", "both")):
        times = [v for v in replies[i::4] if v is not None]
        print("Hover returns", label, len(times), times, flush=True)
    if (not trial["ready"] or len(trial["starts"]) != 24 or len(replies) != 24 or
            applied != list(range(1, 25)) or any(x is None or x < 0 or x > 400 for x in replies) or
            upstream != list(range(2, 25, 2)) or downstream != [n for n in range(1, 25) if (n - 1) & 2] or
            any(kind in ("tap", "paused", "key") for _, kind, _ in rows)):
        raise RuntimeError("missing, repeated or stale synthetic mouse hover")


def verify_switches(work):
    trial = json.loads((work / "viewer/switches.json").read_text(encoding="utf-8-sig"))
    rows = [row.split(" ", 2) for row in (work / "playout.log").read_text(encoding="utf-8").splitlines()]
    keys = [(int(t), value) for t, kind, value in rows if kind == "key"]
    gates = [value for t, kind, value in rows if kind == "gate" and keys and int(t) >= keys[0][0]]
    clicks = [(int(t), value) for t, kind, value in rows if kind == "tap"]
    print(f"Switches: {len(gates)} input fences, {len(clicks) // 2} click pairs, "
          f"{keys[-1][0] - keys[0][0] if keys else 0} ms held.", flush=True)
    if (not trial["ready"] or not trial["settled"] or trial["missing"] or trial["skipped"] or trial["released"] or
            trial["taps"] < 120 or trial["gap"] > 1500 or len(trial["switches"]) != 11 or
            any(s["delay"] is None or not s["applied"] or s.get("appliedDelay") is None or s["appliedDelay"] < 0
                for s in trial["switches"])):
        raise RuntimeError("interrupted controls or unapplied video settings")
    print("Selection to matching video callback with applied settings (ms):",
          [s["appliedDelay"] for s in trial["switches"]], flush=True)
    if (gates or [value for _, value in keys] != ["[65 true]", "[65 false]"] or
            [value for _, value in clicks] != ["[0 true]", "[0 false]"] * trial["taps"] or
            not keys[0][0] <= clicks[0][0] < clicks[-1][0] <= keys[1][0]):
        raise RuntimeError("host did not preserve the held key and all ordered presses")
    return rows


def save_frame_trace(work, profile, output, markers, rows, lab=None):
    # Both processes run on this machine. The encoder and host use Windows
    # QPC, WebView2 provides a time origin and high-resolution offsets.
    from weak_link import percentiles
    frequency = c.c_int64()
    if not c.windll.kernel32.QueryPerformanceFrequency(c.byref(frequency)) or frequency.value <= 0:
        raise RuntimeError("missing Windows performance counter frequency")
    video = json.loads((work / "viewer/frames.json").read_text(encoding="utf-8-sig"))
    events = [(round(int(t) - video["start"], 2), kind) for t, kind, _ in rows
              if kind in ("tap", "gate", "presented", "sync", "enabled", "paused", "resumed")]
    edges = [t for t, kind in events if kind == "tap"]
    taps = len(edges) // 2
    if len(video["clicks"]) != taps or (markers and any(right - left < 8000 for left, right in
                                                        zip(video["clicks"], video["clicks"][14:]))):
        raise RuntimeError("missing clicks or overlapping marker windows")
    sent = {}
    for line in (work / "sent-frames.txt").read_text(encoding="ascii").splitlines():
        stamp, us, tick, capture, write, gap, width, size, rate, ceiling, flight, window, age, code = map(int, line.split())
        if stamp in sent:
            raise RuntimeError("duplicate frame timestamp")
        sent[stamp] = dict(start=round(us / 1000 - video["start"], 2), width=width, size=size, rate=rate, code=code,
                           ceiling=ceiling, flight=flight, window=window, ackAge=age, gap=gap / 1000,
                           write=write / 1000, pipe=round((tick - capture) * 1000 / frequency.value, 2) if capture else None)
    columns = "stamp at width received decode buffer rtt kbps mode nacks fps loss jitter pps".split()
    matched = []
    for row in video["frames"]:
        frame = dict(zip(columns, row, strict=True))
        host = sent.get(frame["stamp"])
        if not host or host["width"] != frame["width"]:
            continue
        frame.update(host)
        frame["afterWrite"] = round(frame["at"] - frame["start"] - frame["write"], 2)
        if frame["received"] is not None:
            frame["network"] = round(frame["received"] - frame["start"] - frame["write"], 2)
            frame["playout"] = frame["at"] - frame["received"]
        if frame["pipe"] is not None:
            frame["total"] = round(frame["at"] - frame["start"] + frame["pipe"], 2)
        matched.append(frame)
    inputs = [round(down - click, 1) for down, click in zip(edges[::2], video["clicks"], strict=True)]
    print(f"Click to inert host P50/95/99 ms {percentiles(inputs)}", flush=True)
    observations = []
    if markers:
        for index, click in enumerate(video["clicks"]):
            code = 1 + 5 * index % 14
            observations.append(next((round(f["at"] - click, 1) for f in matched
                                      if f["code"] == code and 0 <= f["at"] - click < 8000), None))
        times = [value for value in observations if value is not None]
        print(f"Independent markers {len(times)}/{len(observations)}, P50/95/99 ms {percentiles(times)}", flush=True)
    extra = {}
    if profile in ("parity", "tail", "tail16"):
        extra["repair"] = lab.report_repairs(sent, (frame["stamp"] for frame in matched))
    with output.open("x", encoding="utf-8") as dest:
        json.dump(dict(profile=profile, frames=matched, sent=len(sent), callbacks=len(video["frames"]),
                       clicks=video["clicks"], events=events, switches=video.get("switches"), feedback=observations, **extra),
                  dest, separators=(",", ":"), allow_nan=False)
    if markers and len(times) < taps * .8:
        raise RuntimeError("less than 80% of feedback markers visible")
    if len(matched) < len(video["frames"]) * .99:
        raise RuntimeError("less than 99% of video callbacks matched")
    period = matched if profile == "switches" else [f for f in matched if 30000 <= f["at"] < 61000]
    if not period or not any("total" in f for f in period):
        raise RuntimeError("no matched time-stamped frames during the test window")
    print(f"Matched {len(matched)}/{len(video['frames'])} callbacks, {len(sent)} frames sent. "
          f"Window n={len(period)}, P50/95/99 ms:", flush=True)
    for key in ("pipe", "write", "afterWrite", "network", "playout", "decode", "buffer", "total"):
        print(key, percentiles([f[key] for f in period if f.get(key) is not None]), flush=True)


def verify_files(folder, send, event, large=False, profile=None):
    def digest(path):
        with path.open("rb") as reader:
            result = hashlib.sha256()
            for chunk in iter(lambda: reader.read(1024 * 1024), b""):
                result.update(chunk)
            return result.digest()

    def finished(kind, source, start):
        size = source.stat().st_size
        event(kind, forbid=("file-error", "file-canceled", "online"), timeout=1200 if large else 420 if profile else 18)
        duration = max(time.monotonic() - start, .001)
        print(f"{source.name}: {size} bytes, {duration:.2f}s, {size / duration / 1048576:.2f} MiB/s", flush=True)

    def path_command(action, token, path):
        encoded = base64.b64encode(str(path.resolve()).encode("utf-8")).decode("ascii")
        send(f"file {action} {token} {encoded}")

    epoch = event("file-ready")["code"]
    if event("file-expanded")["code"] != epoch:
        raise RuntimeError("missing expanded file negotiation")
    if not large and not profile:
        for extension in (".zip", ".png"):
            request = event("file-request")
            if not request["text"].endswith(extension) or not 0 < request["size"] < 65536:
                raise RuntimeError("unexpected generated file offer")
            path_command("accept", request["code"], folder / ("accepted" + extension))
            event("file-saved")
        with zipfile.ZipFile(folder / "accepted.zip") as archive:
            if sorted(archive.namelist()) != ["子目录/", "子目录/说明.txt"] or archive.read("子目录/说明.txt") != b"hello":
                raise RuntimeError("ZIP tree or data changed")
        if (folder / "accepted.png").read_bytes()[:8] != b"\x89PNG\r\n\x1a\n":
            raise RuntimeError("missing clipboard PNG")
    for name in ("upload.bin", "second.bin", "decline.bin"):
        request = event("file-request")
        if request["text"] != name or request["size"] != (folder / name).stat().st_size:
            raise RuntimeError("invalid controller file offer")
        if name == "decline.bin":
            send("file cancel " + request["code"])
            event("file-canceled")
            time.sleep(1.6)
            break
        saved = folder / ("copy-" + name)
        start = time.monotonic()
        path_command("accept", request["code"], saved)
        finished("file-saved", folder / name, start)
        if digest(saved) != digest(folder / name):
            raise RuntimeError("controller upload differs")
    if not large and not profile:
        # A generic file held open for deletion must not gain broader
        # sharing just because its extension matches a generated snapshot.
        with tempfile.NamedTemporaryFile(suffix=".png", dir=folder) as image:
            image.write((folder / "accepted.png").read_bytes())
            image.flush()
            path_command("send", epoch, Path(image.name))
            event("file-error", forbid="file-offered")
        # Same private per-transfer layout as SessionPackage. Only handle
        # our own new empty directory, never enumerate or remove siblings.
        scratch = Path(os.environ["LOCALAPPDATA"]) / "Remote" / "Transfer" / secrets.token_hex(16)
        scratch.mkdir(parents=True, exist_ok=False)
        try:
            with tempfile.NamedTemporaryFile(suffix=".png", dir=scratch) as image:
                image.write((folder / "accepted.png").read_bytes())
                image.flush()
                path_command("send", epoch, Path(image.name))
                event("file-offered", forbid="file-error")
                event("file-sent", forbid="file-error")
        finally:
            scratch.rmdir()
        if digest(folder / "received.png") != digest(folder / "accepted.png"):
            raise RuntimeError("delete-on-close PNG transfer differs")
        print("ZIP preview, hidden-file exclusion and PNG round trip verified.", flush=True)
        time.sleep(1.2)
    for name in ("download.bin", "conflict.bin"):
        start = time.monotonic()
        path_command("send", epoch, folder / name)
        event("file-offered")
        if name == "download.bin":
            finished("file-sent", folder / name, start)
            time.sleep(1.2)
        else:
            event("file-canceled")
    if digest(folder / "received.bin") != digest(folder / "download.bin"):
        raise RuntimeError("controller download differs")
    if (folder / "existing.bin").read_bytes() != b"preserved" or list(folder.glob("*.part")):
        raise RuntimeError("controller overwrote an existing file or left a partial file")
    if large or profile:
        log = (folder / "file-input.log").read_text(encoding="utf-8").splitlines()
        sent = [int(v) for v in (folder / "key-times").read_text(encoding="utf-8-sig").splitlines()]
        count = len(sent)
        received = [line.split(" key ")[1] for line in log if " key " in line]
        if count < 2 or received != ["[65 true]", "[65 false]"] * count or any(" paused " in line for line in log):
            raise RuntimeError(f"file pressure caused interruption or lost inputs ({count} sent, {len(received)} events)")
        print(f"All {count} key pairs reached the inert host in order during transfer, no suspension.", flush=True)
        from weak_link import percentiles
        down = [int(line.split()[0]) for line in log if " key [65 true]" in line]
        print("Local WPF dispatch to inert key-down (ms, p50/p95/p99):",
              percentiles([b-a for a, b in zip(sent, down)]), flush=True)
        if profile:
            origin = int(next(line for line in log if " file-scene " in line).split()[0])
            # ICE may have sent a few STUN packets on several other sockets.
            # Keep the media-carrying socket rather than diluting its queue
            # with the idle sockets' zero values.
            queue = [int(line.split("[")[1].split()[0]) for line in log
                     if " queue " in line and int(line.split()[3]) > 100
                     and 16000 <= int(line.split()[0]) - origin < 42000]
            if len(queue) < 400 or not any(16000 <= ts-origin < 42000 for ts in down):
                raise RuntimeError("file test did not cover the constrained interval")
            print(f"{profile} queue delay during constraint (ms, p50/p95/p99): {percentiles(queue)}", flush=True)
    print("Windows batch, decline, bidirectional content and existing destination checks passed.", flush=True)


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
    parser.add_argument("--synthetic", action="store_true", help="use generated images and inert input to test the control center")
    parser.add_argument("--files", action="store_true", help="test file offers and received data in a temporary folder")
    parser.add_argument("--large-file", action="store_true", help="transfer more than 128 MiB in both directions with inert input")
    parser.add_argument("--file-network", choices=("deep", "cliff", "random", "wifi"), help="shape only the synthetic host's network")
    parser.add_argument("--playout-network", choices=("bucket", "cleanbucket", "loss8", "clear", "switches", "hover", "motion",
                                                    "parity", "tail", "tail16"),
                        help="synthetic 8 Mbps playout, 14 Mbps repair checks or 55 Mbps settings changes")
    parser.add_argument("--motion-kbps", type=int, help="synthetic motion return link (250-55000 kbps, default 8000)")
    parser.add_argument("--motion-delay", type=int, help="synthetic motion return delay in ms (0-150, default 39)")
    parser.add_argument("--without-repair", action="store_true", help="suppress repair writes in controlled repair trials")
    parser.add_argument("--frame-trace", type=Path, help="write matched synthetic playout timings to a new JSON file")
    parser.add_argument("--feedback-encoder", type=Path, help="isolated marker encoder built with -EncoderOnly -Scene Native")
    parser.add_argument("--wall", action="store_true", help="run two isolated hosts in the same WebView2 controller process")
    parser.add_argument("--preview", action="store_true", help="verify a detached, generated secondary monitor")
    parser.add_argument("--color", action="store_true", help="exercise negotiated NVENC and WebView2 High 4:4:4 color")
    parser.add_argument("--av1", action="store_true", help="verify AV1 Main, baseline restoration and presentation timeout")
    parser.add_argument("--signaling", required=True, type=Path)
    parser.add_argument("--audio", action="store_true", help="verify routed playback and the automatic playback preference")
    parser.add_argument("--measure", action="store_true", help="measure input, decoded cursor return and five seconds of motion")
    parser.add_argument("--privacy", action="store_true", help="briefly enable and disable privacy on the supervised Windows desktop")
    parser.add_argument("--observe", type=int, default=0, help="monitor uninterrupted view-only decode for this many seconds (0-600)")
    parser.add_argument("--uhd120", action="store_true", help="measure a view-only session on a 4K120-capable source")
    parser.add_argument("--freeze-after-first", action="store_true", help="use the test-only stream fixture to stall the first capture process")
    parser.add_argument("--fail-encoders", action="store_true", help="simulate both hardware encoder failures in the controlled session")
    parser.add_argument("--restart", action="store_true", help="withhold receiver heartbeats and verify an in-session ICE restart")
    parser.add_argument("--recover-incumbent", action="store_true", help="restore the original path before and after the standby answer")
    parser.add_argument("--manual-route", action="store_true", help="switch to a test relay, then back to automatic")
    parser.add_argument("--route-network", choices=("lan", "long", "wifi"),
                        help="shape the synthetic host's UDP output during the route verification")
    parser.add_argument("--sequential-sync", action="store_true",
                        help="omit the optional parallel input acknowledgment in a route comparison")
    parser.add_argument("--turn", choices=("udp", "tcp"), help="require a direct to TURN switch on restart")
    parser.add_argument("--address", type=ipaddress.IPv4Address, help="private interface for the restricted TURN fixture")
    parser.add_argument("--relay", type=Path, default=ROOT / "out/windows/Release/remote-test-turn.exe")
    args = parser.parse_args()
    if args.motion_kbps is not None and (args.playout_network != "motion" or not 250 <= args.motion_kbps <= 55000):
        parser.error("--motion-kbps requires --playout-network motion and 250-55000 kbps")
    if args.motion_delay is not None and (args.playout_network != "motion" or not 0 <= args.motion_delay <= 150):
        parser.error("--motion-delay requires --playout-network motion and 0-150 ms")
    repair_trial = args.playout_network in ("parity", "tail", "tail16")
    if repair_trial and not args.feedback_encoder:
        parser.error("controlled repair trials require --feedback-encoder and --frame-trace")
    if args.without_repair and not repair_trial:
        parser.error("--without-repair requires --playout-network parity, tail or tail16")
    if args.frame_trace and args.playout_network in ("hover", "motion"):
        parser.error("mouse trials measure cursor reports and do not produce a frame trace")
    if args.frame_trace and (not args.playout_network or args.frame_trace.exists()):
        parser.error("--frame-trace requires --playout-network and an unused output filename")
    if args.feedback_encoder and (not args.frame_trace or not args.feedback_encoder.is_file() or
                                  args.playout_network == "switches"):
        parser.error("--feedback-encoder requires --frame-trace and a test-only encoder")
    if args.playout_network and (not args.synthetic or args.wall or args.files or args.av1 or args.color or
                                 args.preview or args.restart or args.turn or args.observe or args.recover_incumbent):
        parser.error("--playout-network requires a standalone --synthetic session")
    if args.recover_incumbent and (not args.synthetic or args.wall or args.manual_route or args.restart):
        parser.error("--recover-incumbent requires a standalone --synthetic session")
    if args.preview and (not args.synthetic or args.wall):
        parser.error("--preview requires a single --synthetic session")
    if args.files and not args.synthetic:
        parser.error("--files requires --synthetic")
    if args.large_file and not args.files:
        parser.error("--large-file requires --synthetic --files")
    if args.file_network and (not args.files or args.large_file or args.restart or args.turn):
        parser.error("--file-network requires --synthetic --files on the isolated direct path")
    if args.color and (not args.synthetic or args.wall):
        parser.error("--color requires a single --synthetic session")
    if args.av1 and (not args.synthetic or args.wall or args.color):
        parser.error("--av1 requires a single --synthetic session without --color")
    if args.wall and (not args.synthetic or args.files or args.turn or args.restart or args.observe):
        parser.error("--wall requires --synthetic without additional session tests")
    if not 0 <= args.observe <= 600:
        parser.error("--observe must be between 0 and 600 seconds")
    if args.manual_route and (not args.synthetic or not args.turn or args.restart):
        parser.error("--manual-route requires --synthetic and --turn, without --restart")
    if args.route_network and (not args.manual_route or args.turn != "udp" or args.files or args.wall or args.preview):
        parser.error("--route-network requires a standalone --synthetic --manual-route --turn udp")
    if args.sequential_sync and not args.route_network:
        parser.error("--sequential-sync requires --route-network")
    if args.turn and (not (args.restart or args.manual_route) or not args.address or not any(args.address in ipaddress.ip_network(net)
            for net in ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"))):
        parser.error("--turn requires --restart or --manual-route and a local private IPv4 --address")
    if (args.fail_encoders or args.restart) and (args.uhd120 or args.freeze_after_first):
        parser.error("--fail-encoders and --restart require a controlled session")
    native = args.native.resolve()
    if args.synthetic and (args.privacy or args.audio or args.fail_encoders or args.freeze_after_first or args.uhd120 or args.measure):
        parser.error("synthetic mode cannot access the physical desktop, audio or fault-injection encoder")
    host = native / "remote-lan-host.exe"
    receiver = native / "Remote.DesktopSmoke.exe"
    out = ROOT / "out"
    out.mkdir(exist_ok=True)
    with workspace(out) as folder, ExitStack() as fixtures:
        # The build output may itself be a junction. Use the actual local
        # scratch path so the folder fixture exercises an ordinary tree.
        work = Path(folder).resolve()
        with socket.socket() as reservation:
            reservation.bind(("127.0.0.1", 0))
            port = reservation.getsockname()[1]
        keywords = dict(text=True, encoding="utf-8", creationflags=subprocess.CREATE_NO_WINDOW)
        certificate = subprocess.check_output(["pwsh", "-NoProfile", "-File",
            str(ROOT / "scripts/New-SignalingTestCertificate.ps1"), "-Address", "127.0.0.1", "-Directory", folder], **keywords).strip()
        signal = f"https://127.0.0.1:{port}"
        env = dict(os.environ, REMOTE_AUTO_REGISTER="1", REMOTE_ENROLLMENT_TOKEN=secrets.token_urlsafe(32),
                   REMOTE_TURN_URLS="", REMOTE_STUN_URLS="", REMOTE_TURN_SECRET="", REMOTE_SIGNUP_TOKEN="")
        for key in ("REMOTE_ENROLLMENT_TOKEN_FILE", "REMOTE_TURN_SECRET_FILE", "REMOTE_SIGNUP_TOKEN_FILE"):
            env.pop(key, None)
        if args.turn:
            ice = runpy.run_path(str(ROOT / "scripts/Test-IceRecovery.py"))
            endpoint = f"{args.address}:{ice['available_port'](str(args.address))}"
            env.update(REMOTE_TURN_URLS=f"turn:{endpoint}?transport={args.turn}", REMOTE_TURN_SECRET=secrets.token_urlsafe(32))
            relay = fixtures.enter_context(ice["fixture"](args.relay, env, "-listen", endpoint))
        if args.uhd120:
            env["REMOTE_TEST_4K_PATTERN"] = "1"
        if args.freeze_after_first:
            env["REMOTE_TEST_FREEZE_MARKER"] = str(work / "capture-stalled")
        faults = work / "encoder-faults"
        if args.fail_encoders:
            env["REMOTE_TEST_ENCODER_FAULTS"] = str(faults)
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
            if args.synthetic:
                probe = json.dumps({"Signal": signal, "Certificate": str(certificate), "Proxy": ""})
                result = json.loads(subprocess.check_output([str(host), "-network-check"],
                                    input=(probe + "\n").encode(), timeout=12))
                if not 0 <= result["TLSMS"] <= result["TotalMS"] <= 8000:
                    raise RuntimeError("invalid local signaling connection timing")
                print("Isolated HTTPS check completed without a session or device token.", flush=True)
            settings = dict(signal=signal, certificate=certificate, deviceDir=str(work / "target-identity"), directory=True,
                            automatic=True, temporaryAccess=True, passwordAccess=True, newDevicePassword=test_pass,
                            control=True, audio=args.audio, files=args.files)
            target_host = host
            if args.synthetic:
                from weak_link import WeakLink
                profile = args.file_network or args.route_network or args.playout_network
                if profile in ("clear", "switches", "hover", "motion"):
                    profile = "lan"
                lab = WeakLink(profile or "lan", feedback=bool(args.feedback_encoder), without_repair=args.without_repair)
                if args.playout_network:
                    if args.frame_trace:
                        lab.environment["REMOTE_TEST_FRAME_TRACE"] = str(work / "sent-frames.txt")
                    lab.environment.update(REMOTE_TEST_PLAYOUT="1",
                                           REMOTE_TEST_ROUTE_LOG=str(work / "playout.log"), REMOTE_TEST_FILE_SCENE="1")
                    if not repair_trial:
                        lab.environment.update(REMOTE_TEST_NORMAL="8000", REMOTE_TEST_DELAY="39", REMOTE_TEST_QUEUE="1200")
                    if args.playout_network == "hover":
                        lab.environment.update(REMOTE_TEST_HOVER="1", REMOTE_TEST_LIMIT="8000")
                    if args.playout_network == "motion":
                        rate = str(args.motion_kbps or 8000)
                        lab.environment.update(REMOTE_TEST_MOTION="1", REMOTE_TEST_LIMIT=rate, REMOTE_TEST_NORMAL=rate)
                        print("Synthetic host kbps:", rate, flush=True)
                        if args.motion_delay is not None:
                            lab.environment["REMOTE_TEST_DELAY"] = str(args.motion_delay)
                        print("Synthetic host return delay (ms):", lab.environment["REMOTE_TEST_DELAY"], flush=True)
                    if args.playout_network == "clear":
                        lab.environment["REMOTE_TEST_LIMIT"] = "8000"
                    if args.playout_network == "switches":
                        lab.environment.update(REMOTE_TEST_LIMIT="55000", REMOTE_TEST_NORMAL="55000")
                target_host = lab.build(args.feedback_encoder or native / "remote-nvenc-probe.exe", shape_desktop=bool(profile))
                env.update({key: value for key, value in lab.environment.items() if key.startswith("REMOTE_TEST_")})
                if args.file_network or args.large_file or args.manual_route:
                    env["REMOTE_TEST_ROUTE_LOG"] = str(work / "file-input.log")
                    env["REMOTE_TEST_FILE_SCENE"] = "1" if args.file_network else "0"
                    if args.manual_route:
                        env["REMOTE_TEST_DROP_DRAIN"] = "1"
            with DESKTOP(str(target_host), env, settings, on_log=lab.collect if args.feedback_encoder else None) as (send, event):
                first = event("online")
                options = dict(signal=signal, certificate=certificate, profile=str(work / "viewer"),
                               code=first["dashboard"]["code"], route="直连", audio=args.audio, synthetic=args.synthetic,
                               timingRoute=bool(args.route_network))
                if args.playout_network:
                    with start_receiver(receiver, host, dict(options, password=test_pass, playout=args.playout_network,
                                                             frameTrace=bool(args.frame_trace))) as viewer:
                        if not event("connecting", forbid="request").get("password") or not event("sharing").get("control"):
                            raise RuntimeError("the synthetic playout session was not authorized")
                        try:
                            check_receiver(viewer, 90)
                        finally:
                            # Preserve measurements even when a stall or input
                            # gate fails the smoke test. Never suppress the failure.
                            if args.frame_trace and (work / "viewer/playout.json").is_file():
                                rows = verify_playout(work, args.playout_network)
                                save_frame_trace(work, args.playout_network, args.frame_trace,
                                                 bool(args.feedback_encoder), rows, lab)
                    event("online")
                    if args.playout_network == "hover":
                        verify_hover(work)
                    elif args.playout_network == "motion":
                        verify_motion(work)
                    elif args.playout_network == "switches":
                        rows = verify_switches(work)
                        if args.frame_trace:
                            save_frame_trace(work, args.playout_network, args.frame_trace, False, rows)
                    elif not args.frame_trace:
                        verify_playout(work, args.playout_network)
                    elif not args.frame_trace.is_file():
                        raise RuntimeError("missing frame trace")
                    return
                if args.wall:
                    settings2 = dict(settings, deviceDir=str(work / "second-identity"), passwordAccess=False,
                                     newDevicePassword="", control=False)
                    with DESKTOP(str(target_host), env, settings2) as (send2, event2):
                        other = event2("online")["dashboard"]["code"]
                        if other == options["code"]:
                            raise RuntimeError("fixture device identities overlap")
                        with start_receiver(receiver, host, dict(options, password=test_pass, wallPeer=other)) as wall:
                            if not event("connecting", forbid="request").get("password") or not event("sharing").get("control"):
                                raise RuntimeError("primary target lacked control authorization")
                            pending = event2("request", timeout=30)
                            send2("allow " + pending["code"])
                            if event2("sharing").get("control"):
                                raise RuntimeError("secondary target granted control to a viewing request")
                            check_receiver(wall)
                        event2("online")
                        event("online")
                    print("Two independent Windows approvals, viewing wall and disconnection verified.", flush=True)
                    return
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
                if args.synthetic:
                    if args.files:
                        if not args.large_file and not args.file_network:
                            tree = work / "文件夹" / "子目录"
                            tree.mkdir(parents=True)
                            (tree / "说明.txt").write_bytes(b"hello")
                            (tree / ".excluded").write_bytes(b"excluded")
                        for name in ("upload.bin", "second.bin", "decline.bin", "discarded.bin", "download.bin", "conflict.bin"):
                            if args.large_file and name in ("upload.bin", "download.bin"):
                                with (work / name).open("wb") as output:
                                    for _ in range(128):
                                        output.write(secrets.token_bytes(1 << 20))
                                    output.write(secrets.token_bytes(17))
                            elif args.file_network and name == "download.bin":
                                (work / name).write_bytes(secrets.token_bytes(4 * 1024 * 1024 + 17))
                            else:
                                (work / name).write_bytes(secrets.token_bytes(187331))
                        (work / "existing.bin").write_bytes(b"preserved")
                    with start_receiver(receiver, host, dict(options, password=test_pass, restart=args.restart, manualRoute=args.manual_route,
                                                              sequentialSync=args.sequential_sync,
                                                              incumbent=args.recover_incumbent,
                                                              preview=args.preview, color=args.color, av1=args.av1,
                                                              largeFile=bool(args.large_file or args.file_network),
                                                              fileFolder=str(work) if args.files else "", turn=args.turn or "")) as controlling:
                        if not event("connecting", forbid="request").get("password") or not event("sharing").get("control"):
                            raise RuntimeError("the synthetic session was not authorized")
                        if args.files:
                            verify_files(work, send, event, args.large_file, args.file_network)
                        check_receiver(controlling, 65 if args.manual_route else 0)
                        if args.manual_route:
                            log = (work / "file-input.log").read_text(encoding="utf-8").splitlines()
                            held = [(i, row.split(" key ")[1]) for i, row in enumerate(log) if " key [66 " in row]
                            if [edge for _, edge in held] != ["[66 true]", "[66 false]"]:
                                raise RuntimeError("a key held through a live address change was lost or duplicated")
                            down, up = (i for i, _ in held)
                            if (int(log[up].split()[0]) - int(log[down].split()[0]) < 200 or
                                    any(" paused " in row for row in log[down:up]) or
                                    not any(" paused [route-handoff]" in row for row in log[up:])):
                                raise RuntimeError("the original route did not retain control until key-up")
                            paused = next(i for i in range(up + 1, len(log)) if " paused [route-handoff]" in log[i])
                            receipts = [row for row in log[up:paused] if " drain" in row]
                            if (len(receipts) < 2 or " drain-lost " not in receipts[0] or " drain " not in receipts[1]
                                    or int(receipts[1].split()[0]) - int(receipts[0].split()[0]) < 600):
                                raise RuntimeError("did not confirm the last input after withholding its first receipt")
                            print("Inert host received key-down, key-up and a retried ordered receipt before cutover.", flush=True)
                    event("online")
                    with start_receiver(receiver, host, dict(options, automatic=True)) as remembered:
                        if not event("connecting", forbid="request").get("password"):
                            raise RuntimeError("the synthetic controller did not reuse saved access")
                        event("sharing")
                        check_receiver(remembered)
                    event("online")
                    print("Synthetic Windows control center, remembered access and disconnect verified.", flush=True)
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
