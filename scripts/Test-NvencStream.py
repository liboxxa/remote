import argparse
import ctypes
import os
import re
import statistics
import struct
import subprocess
import threading
import time
from pathlib import Path


def valid_pattern_gap(tier, gap):
    # Non-idle RMA6 streams only report accumulated lateness beyond two frame intervals.
    fps = (15, 24, 30, 120, 60)
    return tier < len(fps) and (gap == 0 or 2_000_000 // fps[tier] <= gap <= 10_000_000)


def verify_preparation(encoder):
    """A pending graphics device emits a greeting only. Use synthetic text."""
    import msvcrt
    from ctypes import wintypes

    peek = ctypes.WinDLL("kernel32", use_last_error=True).PeekNamedPipe
    peek.argtypes = [wintypes.HANDLE, wintypes.LPVOID, wintypes.DWORD, wintypes.LPVOID,
                     ctypes.POINTER(wintypes.DWORD), wintypes.LPVOID]
    peek.restype = wintypes.BOOL
    env = {k: v for k, v in os.environ.items() if not k.startswith("REMOTE_VIDEO_")}
    env.update(REMOTE_VIDEO_FHD="1", REMOTE_VIDEO_SETTINGS="1", REMOTE_VIDEO_RESOLUTION="1",
               REMOTE_VIDEO_AV1_CAP="1", REMOTE_VIDEO_HEVC_CAP="1")
    for command in (None, b"RMxx\x00", b"RMG1\x10", b"RMG1\x00", b"RMG1\x0f"):
        with subprocess.Popen([str(encoder), "--stream-test-motion-text", "--prepare"], env=env,
                              stdin=subprocess.PIPE, stdout=subprocess.PIPE, bufsize=0) as child:
            watchdog = threading.Timer(16, child.kill)
            watchdog.start()
            try:
                before = time.monotonic()
                if child.stdout.read(4) != b"RDP1":
                    raise RuntimeError("No device greeting")
                ready = time.monotonic()
                available = wintypes.DWORD()
                for _ in range(5):
                    time.sleep(.05)
                    if (not peek(msvcrt.get_osfhandle(child.stdout.fileno()), None, 0, None,
                                 ctypes.byref(available), None) or available.value):
                        raise RuntimeError("Prepared device exited or started streaming before release")
                released = time.monotonic()
                if command is None:
                    child.stdin.close()
                else:
                    child.stdin.write(command)
                if command in (None, b"RMxx\x00", b"RMG1\x10"):
                    if child.wait(timeout=4) != 42 or child.stdout.read(1):
                        raise RuntimeError("Cancelled or invalid preparation produced output")
                else:
                    version, width, height, flags = struct.unpack("<4sIII", child.stdout.read(16))
                    if (version, width, height) != (b"RMA7", 1920, 1080) or not child.stdout.read(1):
                        raise RuntimeError("Missing released 1080p stream")
                    if command[-1] == 0 and flags & ((1 << 20) | (1 << 23)):
                        raise RuntimeError("Device advertised a codec removed during negotiation")
                print(f"Device ready {(ready-before)*1000:.0f} ms, command {command!r}, "
                      f"first stream data or cancellation {(time.monotonic()-released)*1000:.0f} ms.")
            finally:
                watchdog.cancel()
                if child.poll() is None:
                    child.kill()


def verify(encoder):
    with subprocess.Popen([str(encoder), "--stream-test-pattern"],
                          env={**os.environ, "REMOTE_VIDEO_HFR": "0", "REMOTE_VIDEO_FHD": "0"},
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        watchdog = threading.Timer(15, child.terminate)
        watchdog.start()
        try:
            def read_bytes(size):
                data = child.stdout.read(size)
                if len(data) != size:
                    raise RuntimeError("NVENC stream ended while reading an access unit")
                return data

            def nal_types():
                size, tier = struct.unpack("<II", read_bytes(8))
                if not 0 < size <= 1024 * 1024 or tier != 2:
                    raise RuntimeError("Invalid RMA2 access unit at the default quality")
                return {match[1][0] & 31 for match in re.finditer(rb"\x00\x00(?:\x00)?\x01(.)", read_bytes(size), re.S)}

            if read_bytes(12) != struct.pack("<4sII", b"RMA2", 320, 180):
                raise RuntimeError("Unexpected NVENC stream header")
            if not {5, 7, 8} <= nal_types():
                raise RuntimeError("The initial frame did not contain IDR, SPS and PPS")
            for _ in range(8):
                if 5 in nal_types():
                    raise RuntimeError("Received an unexpected IDR during the initial GOP")
            requested = time.monotonic()
            child.stdin.write(b"i")
            child.stdin.flush()
            for offset in range(1, 6):
                types = nal_types()
                if 5 in types:
                    if not {7, 8} <= types:
                        raise RuntimeError("Requested IDR is missing SPS or PPS")
                    print(f"Requested NVENC IDR arrived after {offset} frame(s) "
                          f"and {(time.monotonic() - requested) * 1000:.1f} ms.")
                    return
            raise RuntimeError("NVENC did not deliver a requested IDR before the periodic GOP")
        finally:
            watchdog.cancel()
            child.terminate()


def text_frame(child):
    size, fps, _, rate = struct.unpack("<4I", child.stdout.read(16))
    if not 0 < size <= 1024 * 1024 or fps != 2 or rate != 2:
        raise RuntimeError("Invalid 1080p30 text frame or unrequested quality change")
    data = child.stdout.read(size)
    if len(data) != size:
        raise RuntimeError("Truncated text fixture")
    return size, {m[1][0] & 31 for m in re.finditer(rb"\x00\x00\x01(.)", data, re.S)}


def verify_network_budget(encoder):
    env = {k: v for k, v in os.environ.items() if not k.startswith("REMOTE_VIDEO_")}
    env.update(REMOTE_VIDEO_SETTINGS="1", REMOTE_VIDEO_FHD="1")
    with subprocess.Popen([str(encoder), "--stream-test-motion-text"], env=env,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        watchdog = threading.Timer(15, child.kill)
        watchdog.start()
        try:
            if child.stdout.read(16) != struct.pack("<4sIII", b"RMA6", 1920, 1080, 1):
                raise RuntimeError("Expected independent 1080p motion fixture")
            lengths = []
            for index in range(160):
                if index in (0, 44, 104):
                    child.stdin.write({0: b"g", 44: b"\x84", 104: b"\x80"}[index])
                    child.stdin.flush()
                size, types = text_frame(child)
                if index > 0 and 5 in types:
                    raise RuntimeError("Changing only the network ceiling forced an IDR")
                lengths.append(size)
            # Count complete motion cycles after each transition, not the first IDR.
            before, limited, after = [sum(lengths[i:i+30]) * 8 / 1000 for i in (10, 60, 120)]
            print(f"1080p30 motion before / 1 Mbps limit / restored: {before:.0f}/{limited:.0f}/{after:.0f} kbps.")
            if not 0 < limited <= 2000 or min(before, after) < 2 * limited:
                raise RuntimeError("The live bitrate ceiling did not take effect or did not clear")
        finally:
            watchdog.cancel()
            child.terminate()


def verify_stable_gop(encoder):
    env = {k: v for k, v in os.environ.items() if not k.startswith("REMOTE_VIDEO_")}
    env.update(REMOTE_VIDEO_SETTINGS="1", REMOTE_VIDEO_FHD="1")
    for stable in (False, True):
        with subprocess.Popen([str(encoder), "--stream-test-motion-text"], env=env,
                              stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
            watchdog = threading.Timer(16, child.kill)
            watchdog.start()
            try:
                if struct.unpack("<4sIII", child.stdout.read(16)) != (b"RMA6", 1920, 1080, 1):
                    raise RuntimeError("Unexpected 1080p motion fixture header")

                if stable:
                    child.stdin.write(b"g")
                    child.stdin.flush()
                keys = []
                total = 0
                for i in range(195):
                    size, types = text_frame(child)
                    if 5 in types:
                        if not {7, 8} <= types:
                            raise RuntimeError("Missing parameter sets on periodic IDR")
                        keys.append(i)
                    total += size
                print(f"1080p30 stable={stable}, IDR frames={keys}, 195 frames={total} bytes.", flush=True)
                if not keys or keys[0] != 0 or len(keys) != (2 if stable else 4):
                    raise RuntimeError("Incorrect periodic keyframe cadence")
                if stable:
                    child.stdin.write(b"i")
                    child.stdin.flush()
                    if not any({5, 7, 8} <= text_frame(child)[1] for _ in range(5)):
                        raise RuntimeError("Stable cadence delayed the explicit recovery IDR")
                    child.stdin.write(b"r")
                    child.stdin.flush()
                    if not any({5, 7, 8} <= text_frame(child)[1] for _ in range(66)):
                        raise RuntimeError("Encoder did not return to the short recovery cadence")
            finally:
                watchdog.cancel()
                child.terminate()

    env["REMOTE_VIDEO_IDLE"] = "1"
    with subprocess.Popen([str(encoder), "--stream-test-text"], env=env,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        watchdog = threading.Timer(26, child.kill)
        watchdog.start()
        try:
            if child.stdout.read(16) != struct.pack("<4sIII", b"RMA6", 1920, 1080, 1):
                raise RuntimeError("Expected a static 1080p fixture")
            child.stdin.write(b"g")
            child.stdin.flush()
            if not {5, 7, 8} <= text_frame(child)[1]:
                raise RuntimeError("Missing initial IDR")
            start = time.monotonic()
            while 5 not in text_frame(child)[1]:
                pass
            interval = time.monotonic() - start
            if not 17 <= interval <= 20:
                raise RuntimeError(f"Unexpected quiet refresh interval: {interval:.2f}s")
            print(f"Stable idle refresh after {interval:.2f}s.")
            child.stdin.write(b"i")
            child.stdin.flush()
            if not any({5, 7, 8} <= text_frame(child)[1] for _ in range(3)):
                raise RuntimeError("Quiet mode delayed the requested IDR")
        finally:
            watchdog.cancel()
            child.terminate()


def verify_rate_change(encoder):
    env = {**os.environ, "REMOTE_VIDEO_FHD": "1", "REMOTE_VIDEO_HFR": "0", "REMOTE_VIDEO_SETTINGS": "1",
           "REMOTE_VIDEO_RESOLUTION": "0", "REMOTE_VIDEO_UHD": "0", "REMOTE_VIDEO_QHD": "0"}
    with subprocess.Popen([str(encoder), "--stream-test-text"], env=env,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        watchdog = threading.Timer(12, child.terminate)
        watchdog.start()
        try:
            if child.stdout.read(16) != struct.pack("<4sIII", b"RMA6", 1920, 1080, 1):
                raise RuntimeError("Expected the independent 1080p stream")
            observed = {}
            for i in range(22):
                if i in (8, 15):
                    child.stdin.write(b"B" if i == 8 else b"G")
                    child.stdin.flush()
                length, fps, _, rate = struct.unpack("<4I", child.stdout.read(16))
                frame = child.stdout.read(length)
                if (rate, fps) in ((1, 2), (1, 1)) and (rate, fps) not in observed:
                    observed[rate, fps] = length
                    if any(nal[0] & 31 == 5 for nal in re.split(rb"\x00\x00(?:\x00)?\x01", frame) if nal):
                        raise RuntimeError(f"Rate-only or FPS-only change forced a {length}-byte IDR")
            if len(observed) != 2:
                raise RuntimeError("Both rate and FPS changes must take effect")
            print(f"First frames after bitrate and FPS changes: {list(observed.values())} bytes, both inter-coded.")
        finally:
            watchdog.cancel()
            child.terminate()


def verify_software(encoder):
    environment = {**os.environ, "REMOTE_VIDEO_SOFTWARE": "1", "REMOTE_VIDEO_FHD": "1",
                   "REMOTE_VIDEO_SETTINGS": "1", "REMOTE_VIDEO_RESOLUTION": "0"}
    with subprocess.Popen([str(encoder), "--stream-test-pattern"], env=environment,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        watchdog = threading.Timer(15, child.terminate)
        watchdog.start()
        try:
            if child.stdout.read(16) != struct.pack("<4sIII", b"RMA6", 1920, 1080, 1):
                raise RuntimeError("The software encoder did not negotiate Full HD")

            def read_frame():
                header = child.stdout.read(16)
                if len(header) != 16:
                    raise RuntimeError("The software encoder stopped before the frame header")
                length, fps, gap, rate = struct.unpack("<4I", header)
                if not 0 < length <= 1024 * 1024 or not valid_pattern_gap(fps, gap):
                    raise RuntimeError("Invalid software H.264 frame")
                data = child.stdout.read(length)
                if len(data) != length:
                    raise RuntimeError("Truncated software H.264 access unit")
                return fps, rate, data

            def keyframe(data):
                nals = {match[1][0] & 31 for match in re.finditer(rb"\x00\x00(?:\x00)?\x01(.)", data, re.S)}
                return {5, 7, 8} <= nals and baseline_h264_size(data, level=42) == (1920, 1080)

            fps, rate, data = read_frame()
            if (fps, rate) != (2, 2) or not keyframe(data):
                raise RuntimeError("The initial software frame did not contain the expected H.264 picture and parameter sets")
            for _ in range(4):
                read_frame()
            child.stdin.write(b"AFi")
            child.stdin.flush()
            for _ in range(8):
                fps, rate, data = read_frame()
                if (fps, rate) == (0, 0) and keyframe(data):
                    print("Software H.264 delivered 1080p with SPS/PPS and changed to 15 FPS and 1 Mbps on the same stream.")
                    return
            raise RuntimeError("Software H.264 did not acknowledge the requested quality with an IDR")
        finally:
            watchdog.cancel()
            child.terminate()


def verify_full_resolution(encoder, high_refresh, independent=False, software=False, shared_cpu=False):
    fps = 120 if high_refresh else 60
    selected = 3 if high_refresh else 4
    level = 0x33 if high_refresh else 0x2a
    magic = b"RMA6" if independent else b"RMA3" if high_refresh else b"RMA4"
    environment = {**os.environ, "REMOTE_VIDEO_HFR": str(int(high_refresh)),
                   "REMOTE_VIDEO_FHD": str(int(not high_refresh)),
                   "REMOTE_VIDEO_QHD": str(int(high_refresh and independent)),
                   "REMOTE_VIDEO_RESOLUTION": "0",
                   "REMOTE_VIDEO_SETTINGS": str(int(independent)), "REMOTE_VIDEO_SOFTWARE": str(int(software))}
    with subprocess.Popen([str(encoder), "--stream-test-pattern"], env=environment,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        watchdog = threading.Timer(30 if shared_cpu else 15, child.terminate)
        watchdog.start()
        try:
            def frame():
                header_size = 16 if independent else 8
                header = child.stdout.read(header_size)
                if len(header) != header_size:
                    raise RuntimeError("Full HD stream ended while reading a frame header")
                length, tier = struct.unpack_from("<II", header)
                rate = struct.unpack_from("<I", header, 12)[0] if independent else tier
                if not 0 < length <= 1024 * 1024:
                    raise RuntimeError("Invalid full-resolution access unit length")
                data = child.stdout.read(length)
                if len(data) != length:
                    raise RuntimeError("Truncated full-resolution access unit")
                return tier, rate, data

            header = struct.pack("<4sII", magic, 1920, 1080)
            if independent or not high_refresh:
                header += struct.pack("<I", 2 if high_refresh else 1)
            if child.stdout.read(len(header)) != header:
                raise RuntimeError(f"The hardware did not provide a 1920x1080 stream with {fps} FPS support")
            tier, _, data = frame()
            if tier != 2 or baseline_h264_size(data, level) != (1920, 1080):
                raise RuntimeError("The encoder did not start with a full-resolution H.264 Baseline frame")
            rate_tier = 4 if software else 0
            child.stdin.write(bytes((ord('A') + rate_tier, ord('F') + selected)) if independent else str(selected).encode("ascii"))
            child.stdin.flush()
            for _ in range(8):
                applied, rate, _ = frame()
                if applied == selected and (not independent or rate == rate_tier):
                    break
            else:
                raise RuntimeError(f"The encoder did not apply {fps} FPS")

            def measure(expected_tier, target_fps):
                sample_count = target_fps * 3
                started = time.monotonic()
                for _ in range(sample_count):
                    applied, rate, _ = frame()
                    if applied != expected_tier or (independent and rate != rate_tier):
                        raise RuntimeError(f"The encoder dropped the {target_fps} FPS setting")
                measured = sample_count / (time.monotonic() - started)
                settings = f", bitrate tier {rate_tier}" if independent else ""
                print(f"1920x1080 {'software' if software else 'NVENC'} test pattern paced at {measured:.1f} FPS (requested {target_fps}{settings}).")
                if measured > target_fps * 1.04:
                    raise RuntimeError(f"Output exceeded the requested {target_fps} FPS: {measured:.1f} FPS")
                return measured

            measured = measure(selected, fps)
            if not shared_cpu and measured < fps * 0.92:
                raise RuntimeError(f"Full-resolution output fell below the expected range: {measured:.1f} FPS")
            child.stdin.write(b"H" if independent else b"2")
            child.stdin.flush()
            for _ in range(8):
                applied, rate, _ = frame()
                if applied == 2 and (not independent or rate == rate_tier):
                    if shared_cpu:
                        # A shared CPU may be throughput-limited. The high tier must still
                        # exceed the 30 FPS cap and switching back must slow the actual stream.
                        normal = measure(2, 30)
                        if measured <= 30 * 1.04 or measured <= normal:
                            raise RuntimeError(f"60 FPS tier ({measured:.1f}) did not exceed the 30 FPS tier ({normal:.1f})")
                    return
            raise RuntimeError("The encoder did not return to 30 FPS in the same stream")
        finally:
            watchdog.cancel()
            child.terminate()


def verify_pipe_jitter(encoder):
    """Compare the RTP source clock to the capture counter, not pipe read time."""
    frequency = ctypes.c_longlong()
    if not ctypes.windll.kernel32.QueryPerformanceFrequency(ctypes.byref(frequency)) or frequency.value <= 0:
        raise RuntimeError("No performance counter frequency")
    environment = {**os.environ, "REMOTE_VIDEO_SETTINGS": "1", "REMOTE_VIDEO_RESOLUTION": "1",
                   "REMOTE_VIDEO_UHD": "1", "REMOTE_VIDEO_UHD60": "1", "REMOTE_VIDEO_CAPTURE_CLOCK": "1"}
    stalls = {30: 53, 80: 57, 125: 52, 165: 64, 210: 110, 270: 88, 330: 55, 370: 52}
    with subprocess.Popen([str(encoder), "--stream-test-pattern"], env=environment,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        watchdog = threading.Timer(25, child.kill)
        watchdog.start()
        try:
            version, width, height, modes = struct.unpack("<4sIII", child.stdout.read(16))
            if (version, width, height) != (b"RMA7", 3840, 2160) or not (modes & (1 << 26)):
                raise RuntimeError("Expected a 4K capture clock")
            child.stdin.write(b"Jig")
            child.stdin.flush()
            first = last = elapsed = duration = 0
            errors = []
            for index in range(-10, 421):
                size, tier, gap, _, _, w, h, tick = struct.unpack("<7IQ", child.stdout.read(36))
                if (not 0 < size <= 1024 * 1024 or tier not in (2, 4) or not valid_pattern_gap(tier, gap)
                        or tick <= last or (w, h) != (width, height) or (index >= 0 and tier != 4)):
                    raise RuntimeError("Unexpected 4K frame in pipe jitter test")
                if index in stalls:
                    time.sleep(stalls[index] / 1000)
                if len(child.stdout.read(size)) != size:
                    raise RuntimeError("Truncated 4K picture")
                first = first or tick
                last = tick
                # A picture advances the *next* RTP timestamp by its duration.
                elapsed += duration + gap / 1_000_000
                duration = 1 / (60 if tier == 4 else 30)
                if index > 0:
                    errors.append(1000 * (elapsed - (tick - first) / frequency.value))
            settled = [abs(errors[i + 16]) for i in stalls]
            print(f"4K60 media minus capture time: {min(errors):.2f} to {max(errors):.2f} ms. "
                  f"Median absolute offset 17 frames after a stall: {statistics.median(settled):.2f} ms.")
            # Allow half a frame of rounding plus 4 ms of capture jitter.
            if max(errors) > 1000 / 120 + 4 or min(errors) < -3 * 1000 / 60 - 4:
                raise RuntimeError("Video clock exceeded the bounded correction window")
        finally:
            watchdog.cancel()
            child.terminate()


def verify_slow_pipe(encoder, software):
    environment = {**os.environ, "REMOTE_VIDEO_SOFTWARE": str(int(software)), "REMOTE_VIDEO_FHD": "1",
                   "REMOTE_VIDEO_HFR": "0", "REMOTE_VIDEO_SETTINGS": "1", "REMOTE_VIDEO_RESOLUTION": "0",
                   "REMOTE_VIDEO_UHD": "0", "REMOTE_VIDEO_QHD": "0"}
    with subprocess.Popen([str(encoder), "--stream-test-pattern"], env=environment,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        watchdog = threading.Timer(20, child.kill)
        watchdog.start()
        try:
            if child.stdout.read(16) != struct.pack("<4sIII", b"RMA6", 1920, 1080, 1):
                raise RuntimeError("Expected a 1080p stream with independent rate and cadence")

            def frame():
                length, tier, gap, rate = struct.unpack("<4I", child.stdout.read(16))
                if not 0 < length <= 1024 * 1024 or not valid_pattern_gap(tier, gap) or len(child.stdout.read(length)) != length:
                    raise RuntimeError("Invalid frame on slow encoder pipe")
                return tier, rate, gap

            for tier, fps in ((2, 30), (4, 60)):
                child.stdin.write(bytes((ord('E'), ord('F') + tier)))
                child.stdin.flush()
                for _ in range(12):
                    if frame()[:2] == (tier, 4):
                        break
                else:
                    raise RuntimeError(f"Slow pipe did not reach the requested {fps} FPS tier")
                # Repeated short delays fill the pipe without a single long freeze.
                for index in range(34):
                    time.sleep(1 / fps + 0.025)
                    actual, rate, gap = frame()
                    if (actual, rate) != (tier, 4):
                        raise RuntimeError("Encoder switched settings during the slow pipe test")
                    if index == 5:
                        started, media_time = time.monotonic(), 0
                    elif index > 5:
                        media_time += 1 / fps + gap / 1_000_000
                elapsed = time.monotonic() - started
                print(f"Slow pipe at {fps} FPS target: elapsed {elapsed:.3f}s, media clock {media_time:.3f}s.")
                if abs(media_time - elapsed) > 0.15:
                    raise RuntimeError("Video timestamps drifted away from the slow pipe")
        finally:
            watchdog.cancel()
            child.terminate()


def verify_idle(encoder):
    environment = {**os.environ, "REMOTE_VIDEO_IDLE": "1", "REMOTE_VIDEO_HFR": "0", "REMOTE_VIDEO_FHD": "0"}
    with subprocess.Popen([str(encoder), "--stream-test-idle"], env=environment,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        watchdog = threading.Timer(15, child.terminate)
        watchdog.start()
        try:
            if child.stdout.read(16) != struct.pack("<4sIII", b"RMA5", 320, 180, 0):
                raise RuntimeError("The encoder did not open an idle-aware stream")

            def frame():
                header = child.stdout.read(12)
                if len(header) != 12:
                    raise RuntimeError("The idle test stream ended before the frame header")
                size, tier, gap = struct.unpack("<III", header)
                if not 0 < size <= 1024 * 1024 or tier != 2:
                    raise RuntimeError("The idle test changed the selected 30 FPS quality")
                data = child.stdout.read(size)
                if len(data) != size:
                    raise RuntimeError("The idle test stream ended before the frame payload")
                return gap, data

            def send(command):
                child.stdin.write(command)
                child.stdin.flush()

            frame()
            started = time.monotonic()

            def observe(until):
                sample_start = time.monotonic()
                count = timed = size = 0
                while time.monotonic() - started < until:
                    gap, data = frame()
                    count += 1
                    timed += gap > 0
                    size += len(data)
                elapsed = time.monotonic() - sample_start
                return count / elapsed, timed, 8 * size / elapsed / 1000

            observe(1.15)
            quiet, timed, quiet_kbps = observe(2.25)
            if not 3 <= quiet <= 5.5 or timed < 3:
                raise RuntimeError(f"Quiet capture did not use timed gaps: {quiet:.1f} FPS, {timed} gaps")

            requested = time.monotonic()
            send(b"i")
            while time.monotonic() - requested < 0.4:
                _, data = frame()
                nals = {match[1][0] & 31 for match in re.finditer(rb"\x00\x00(?:\x00)?\x01(.)", data, re.S)}
                if {5, 7, 8} <= nals:
                    break
            else:
                raise RuntimeError("Idle capture did not deliver a requested IDR")
            keyframe_ms = (time.monotonic() - requested) * 1000
            if keyframe_ms > 400:
                raise RuntimeError(f"Idle capture delayed the requested IDR by {keyframe_ms:.1f} ms")

            send(b"v")
            observe(2.9)
            manual, timed, manual_kbps = observe(3.75)
            if not 26 <= manual <= 33 or timed:
                raise RuntimeError(f"Manual quality did not restore normal pacing: {manual:.1f} FPS, {timed} gaps")

            send(b"s")
            observe(4.15)
            quiet_again, _, _ = observe(4.65)
            observe(5.25)
            resumed, timed, _ = observe(6.5)
            if not 2.5 <= quiet_again <= 6 or not 26 <= resumed <= 33 or timed:
                raise RuntimeError(f"Automatic quality did not react to desktop changes: {quiet_again:.1f}/{resumed:.1f} FPS")
            print(f"NVENC idle {quiet:.1f} FPS ({quiet_kbps:.1f} kbit/s), manual {manual:.1f} FPS "
                  f"({manual_kbps:.1f} kbit/s), animation resumed at {resumed:.1f} FPS, "
                  f"idle keyframe {keyframe_ms:.1f} ms.")
        finally:
            watchdog.cancel()
            child.terminate()


def verify_idle_profiles(encoder, software=False):
    """A profile edit can request one frame without taking the stream out of idle mode."""
    env = {k: v for k, v in os.environ.items() if not k.startswith(("REMOTE_TEST_", "REMOTE_VIDEO_"))}
    env.update(REMOTE_VIDEO_SETTINGS="1", REMOTE_VIDEO_RESOLUTION="1", REMOTE_VIDEO_IDLE="1")
    if software:
        env["REMOTE_VIDEO_SOFTWARE"] = "1"
    with subprocess.Popen([str(encoder), "--stream-test-idle"], env=env,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        watchdog = threading.Timer(12, child.terminate)
        watchdog.start()
        try:
            index = -1

            def send(value):
                child.stdin.write(value)
                child.stdin.flush()

            def frame():
                nonlocal index
                size, fps, gap, rate, tier, width, height = struct.unpack("<7I", child.stdout.read(28))
                if not 0 < size <= 1024 * 1024 or (fps, tier, width, height) != (2, 2, 1280, 720):
                    raise RuntimeError("unexpected idle profile frame")
                data = child.stdout.read(size)
                if len(data) != size:
                    raise RuntimeError("incomplete idle profile picture")
                index += 1
                return rate, gap, any(nal and nal[0] & 31 == 5 for nal in re.split(rb"\x00\x00(?:\x00)?\x01", data))

            send(b"g")
            magic, width, height, _ = struct.unpack("<4sIII", child.stdout.read(16))
            if (magic, width, height) != (b"RMA7", 1280, 720):
                raise RuntimeError("expected independently adjustable idle capture")
            first = time.monotonic()
            delays = []
            applied = 2
            for target in (1, 2, 1, 2, 1):
                # The software transform independently emits an IDR at
                # index 30 even on a quiet desktop. Start *after* it so
                # every tested wake must still yield an inter picture.
                while frame()[1] < 150000 or (software and index < 30):
                    if time.monotonic() - first > 4.8:
                        raise RuntimeError("did not return to timed idle pacing")
                start = time.monotonic()
                send(b"w")
                rate, _, idr = frame()
                woke = time.monotonic()
                if rate != applied or idr:
                    raise RuntimeError(f"idle wake at {index} returned rate {rate}, expected {applied}, IDR {idr}")
                send(bytes([ord("A") + target]))
                applied, _, _ = frame()
                if applied != target:
                    raise RuntimeError("idle profile update not applied to the next frame")
                delays.append((round((woke-start)*1000), round((time.monotonic()-start)*1000)))
            print("Idle profile wake / applied (ms):", delays, flush=True)
            if sorted(total for _, total in delays)[2] >= 160:
                raise RuntimeError("idle profile changes still wait for a full idle frame interval")
        finally:
            watchdog.cancel()
            child.terminate()


def baseline_h264_size(access_unit, level=51):
    sps = next((nal for nal in re.split(rb"\x00\x00(?:\x00)?\x01", access_unit) if nal and nal[0] & 31 == 7), b"")
    if len(sps) < 4 or sps[1] != 66 or sps[3] != level:
        raise RuntimeError(f"The keyframe did not include a Baseline Level {level / 10:.1f} SPS")
    bits = iter("".join(f"{byte:08b}" for byte in sps[4:].replace(b"\x00\x00\x03", b"\x00\x00")))

    def ue():
        leading = 0
        while next(bits) == "0":
            leading += 1
        return int("1" + "".join(next(bits) for _ in range(leading)), 2) - 1

    ue()  # SPS ID.
    ue()  # Frame number size.
    order = ue()
    if order == 0:
        ue()
    elif order == 1:
        next(bits)
        ue()
        ue()
        for _ in range(ue()):
            ue()
    ue()
    next(bits)
    width = (ue() + 1) * 16
    map_height = (ue() + 1) * 16
    frame_only = next(bits) == "1"
    height = map_height if frame_only else 2 * map_height
    if not frame_only:
        next(bits)
    next(bits)
    if next(bits) == "1":
        width -= (ue() + ue()) * 2
        height -= (ue() + ue()) * (2 if frame_only else 4)
    return width, height


def verify_uhd(encoder):
    environment = {**os.environ, "REMOTE_VIDEO_SETTINGS": "1", "REMOTE_VIDEO_UHD": "1",
                   "REMOTE_VIDEO_HFR": "1", "REMOTE_VIDEO_FHD": "1"}
    with subprocess.Popen([str(encoder), "--stream-test-pattern"], env=environment,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        watchdog = threading.Timer(20, child.terminate)
        watchdog.start()
        try:
            if child.stdout.read(16) != struct.pack("<4sIII", b"RMA6", 3840, 2160, 8):
                raise RuntimeError("The NVIDIA encoder did not select the negotiated 4K stream")

            def frame():
                length, fps, gap, rate = struct.unpack("<IIII", child.stdout.read(16))
                if not 0 < length <= 1024 * 1024 or fps != 2 or not valid_pattern_gap(fps, gap) or rate != 2:
                    raise RuntimeError("The UHD stream exceeded the negotiated 30 FPS mode")
                return child.stdout.read(length)

            if baseline_h264_size(frame()) != (3840, 2160):
                raise RuntimeError("The H.264 stream did not encode at the declared UHD dimensions")
            child.stdin.write(b"IJ")  # Unsupported high-refresh requests must leave UHD at 30 FPS.
            child.stdin.flush()
            started = time.monotonic()
            for _ in range(90):
                frame()
            actual = 90 / (time.monotonic() - started)
            if not 27 <= actual <= 32:
                raise RuntimeError(f"4K encoder output paced at {actual:.1f} FPS")
            print(f"NVENC encoded a 3840x2160 Constrained Baseline Level 5.1 stream at {actual:.1f} FPS.")
        finally:
            watchdog.cancel()
            child.terminate()


def verify_resolution_switch(encoder, software=False, full_hd=False, compact=False):
    environment = {**os.environ, "REMOTE_VIDEO_SETTINGS": "1", "REMOTE_VIDEO_RESOLUTION": "1",
                   "REMOTE_VIDEO_COMPACT": str(int(compact)), "REMOTE_VIDEO_UHD": str(int(not software and not full_hd)),
                   "REMOTE_VIDEO_SOFTWARE": str(int(software)), "REMOTE_VIDEO_FHD": str(int(full_hd))}
    with subprocess.Popen([str(encoder), "--stream-test-pattern"], env=environment,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        watchdog = threading.Timer(15, child.terminate)
        watchdog.start()
        try:
            if full_hd:
                sizes, level, flags = [(960, 540), (1280, 720), (1920, 1080)], 42, 1
            elif software:
                sizes, level, flags = [(640, 360), (852, 480), (1280, 720)], 31, 0
            else:
                sizes, level, flags = [(1920, 1080), (2560, 1440), (3840, 2160)], 51, 8
            if compact and full_hd:
                sizes.append((640, 360))
                flags |= 4096
            if child.stdout.read(16) != struct.pack("<4sIII", b"RMA7", *sizes[2], flags):
                raise RuntimeError("The encoder did not advertise the expected live resolution tiers")

            def await_tier(wanted, expected_rate):
                for _ in range(15):
                    length, fps, _, rate, tier, width, height = struct.unpack("<7I", child.stdout.read(28))
                    if not 0 < length <= 1024 * 1024 or fps != 2:
                        raise RuntimeError("The resolution switch produced invalid frame metadata")
                    frame = child.stdout.read(length)
                    if (tier, rate) != (wanted, expected_rate):
                        continue
                    if (width, height) != sizes[tier] or baseline_h264_size(frame, level) != sizes[tier]:
                        raise RuntimeError("The first frame at the selected resolution has incorrect dimensions")
                    nals = {nal[0] & 31 for nal in re.split(rb"\x00\x00(?:\x00)?\x01", frame) if nal}
                    if not {5, 7, 8} <= nals:
                        raise RuntimeError("The first frame at the selected resolution is missing IDR, SPS or PPS")
                    return
                raise RuntimeError(f"The encoder did not reach {sizes[wanted]}")

            await_tier(2, 2)
            longest = 0
            for tier in ((0, 3, 2, 3, 0, 1, 2) if len(sizes) == 4 else (0, 1, 2)):
                started = time.monotonic()
                child.stdin.write(bytes((ord('A'), ord('K') + tier)))
                child.stdin.flush()
                await_tier(tier, 0)
                longest = max(longest, time.monotonic() - started)
            print(f"{'Software H.264' if software else 'NVENC'} switched through {sizes} at 30 FPS, "
                  f"retaining the selected bitrate tier. Slowest first IDR: {longest * 1000:.1f} ms.")
        finally:
            watchdog.cancel()
            child.terminate()


def verify_large_60(encoder, uhd, tall=False):
    width, height = (3840, 2160) if uhd else (2560, 1600 if tall else 1440)
    flag, level = (8 | 64, 52) if uhd else (32, 51)
    environment = {**os.environ, "REMOTE_VIDEO_SETTINGS": "1", "REMOTE_VIDEO_RESOLUTION": "0",
                   "REMOTE_VIDEO_QHD1600": str(int(tall)),
                   "REMOTE_VIDEO_QHD": str(int(not uhd)), "REMOTE_VIDEO_UHD": str(int(uhd)),
                   "REMOTE_VIDEO_UHD60": str(int(uhd))}
    with subprocess.Popen([str(encoder), "--stream-test-pattern"], env=environment,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        watchdog = threading.Timer(20, child.terminate)
        watchdog.start()
        try:
            if child.stdout.read(16) != struct.pack("<4sIII", b"RMA6", width, height, flag):
                raise RuntimeError(f"NVENC did not select the negotiated {width}x{height} 60 FPS mode")

            def frame():
                length, fps, gap, rate = struct.unpack("<4I", child.stdout.read(16))
                if not 0 < length <= 1024 * 1024 or not valid_pattern_gap(fps, gap) or rate != 2:
                    raise RuntimeError("The 60 FPS stream did not keep its independent bitrate tier")
                return fps, child.stdout.read(length)

            initial, data = frame()
            if initial != 2 or baseline_h264_size(data, level) != (width, height):
                raise RuntimeError("Initial H.264 dimensions or level did not match the negotiated profile")
            child.stdin.write(b"JIi")  # Request 60 FPS, attempt unsupported 120 FPS, then request an IDR.
            child.stdin.flush()
            for _ in range(12):
                applied, data = frame()
                if applied == 4:
                    if baseline_h264_size(data, level) != (width, height):
                        raise RuntimeError("The requested 60 FPS keyframe changed dimensions")
                    break
            else:
                raise RuntimeError("The requested 60 FPS did not take effect")
            started = time.monotonic()
            for _ in range(180):
                if frame()[0] != 4:
                    raise RuntimeError("The selected 60 FPS did not remain active")
            actual = 180 / (time.monotonic() - started)
            if not 55 <= actual <= 63:
                raise RuntimeError(f"The {width}x{height} stream encoded at {actual:.1f} FPS instead of 60 FPS")
            print(f"NVENC encoded {width}x{height} H.264 Level {level / 10:.1f} at {actual:.1f} FPS.")
        finally:
            watchdog.cancel()
            child.terminate()


def verify_large_120(encoder, software, height):
    uhd = height == 2160
    width, level, flags = (3840, 60, 8 | 64 | 512) if uhd else (2560, 52, 32 | 1024)
    size = f"{width}x{height}"
    environment = {**os.environ, "REMOTE_VIDEO_SETTINGS": "1", "REMOTE_VIDEO_HFR": "1",
                   "REMOTE_VIDEO_QHD": "1", "REMOTE_VIDEO_QHD120": "1",
                   "REMOTE_VIDEO_QHD1600": str(int(height == 1600)), "REMOTE_VIDEO_QHD1600_120": str(int(height == 1600)),
                   "REMOTE_VIDEO_UHD": str(int(uhd)), "REMOTE_VIDEO_UHD60": str(int(uhd)), "REMOTE_VIDEO_UHD120": str(int(uhd)),
                   "REMOTE_VIDEO_RESOLUTION": "0", "REMOTE_VIDEO_SOFTWARE": str(int(software))}
    with subprocess.Popen([str(encoder), "--stream-test-pattern"], env=environment,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        watchdog = threading.Timer(30, child.kill)
        watchdog.start()
        try:
            header = struct.unpack("<4sIII", child.stdout.read(16))
            if header != (b"RMA6", width, height, flags):
                raise RuntimeError(f"{size} at 120 FPS not negotiated: {header}")
            child.stdin.write(b"DIi")  # Select the highest bitrate, 120 FPS and a keyframe.
            child.stdin.flush()
            count = 0
            started = None
            while count < 240:
                length, fps, gap, rate = struct.unpack("<4I", child.stdout.read(16))
                if not 0 < length <= 1024 * 1024 or gap > 10_000_000:
                    raise RuntimeError(f"Invalid {size} access unit")
                data = child.stdout.read(length)
                if len(data) != length:
                    raise RuntimeError("Incomplete access unit")
                if fps != 3 or rate != 3:
                    if started is not None:
                        raise RuntimeError(f"{size} 120 FPS selection changed during the test")
                    continue
                if started is None:
                    if baseline_h264_size(data, level) != (width, height):
                        raise RuntimeError(f"Keyframe did not match {size} at Level {level / 10:.1f}")
                    started = time.monotonic()
                else:
                    count += 1
            actual = count / (time.monotonic() - started)
            print(f"{size} Level {level / 10:.1f}, 120 FPS selected, {actual:.1f} frames/s encoded", flush=True)
            if not software and actual < 110:
                raise RuntimeError("Hardware did not sustain the requested cadence")
        finally:
            watchdog.cancel()
            child.terminate()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description="Verify requested H.264 keyframes on Windows NVENC hardware")
    parser.add_argument("--encoder", type=Path, default=Path("out/windows/Release/remote-nvenc-probe.exe"))
    parser.add_argument("--prepare", action="store_true", help="verify device preparation, cancellation and explicit release")
    parser.add_argument("--high-refresh", action="store_true", help="also verify live 1920x1080 switching to 120 FPS")
    parser.add_argument("--full-hd60", action="store_true", help="also verify live 1920x1080 switching to 60 FPS")
    parser.add_argument("--idle", action="store_true", help="verify static, moving and manual pacing with timestamps")
    parser.add_argument("--idle-profile", action="store_true", help="check one-shot wake and idle profile updates")
    parser.add_argument("--independent", action="store_true", help="verify 120 FPS with an independent fixed bitrate")
    parser.add_argument("--stable-gop", action="store_true", help="check periodic and on-demand IDRs on stable and recovering paths")
    parser.add_argument("--slow-pipe", action="store_true", help="check 30/60 FPS media timestamps during sustained slow reads")
    parser.add_argument("--pipe-jitter", action="store_true", help="compare 4K60 timestamps to capture time across eight stalls")
    parser.add_argument("--uhd", action="store_true", help="verify the actual 4K 30 FPS H.264 picture dimensions")
    parser.add_argument("--resolution", action="store_true", help="verify live H.264 resolution changes and keyframes")
    parser.add_argument("--qhd60", action="store_true", help="verify native 1440p encoding at 60 FPS")
    parser.add_argument("--qhd120", action="store_true", help="verify negotiated 1440p120 and 1600p120 modes")
    parser.add_argument("--uhd60", action="store_true", help="verify native 4K encoding at 60 FPS")
    parser.add_argument("--software", action="store_true", help="verify the Windows Media Foundation software path")
    parser.add_argument("--shared-cpu", action="store_true", help="compare actual 1080p software throughput at 60 and 30 FPS on a shared CPU")
    parser.add_argument("--uhd120", action="store_true", help="verify negotiated 4K120 and measure encoding throughput")
    args = parser.parse_args()
    if args.shared_cpu and (not args.software or args.uhd120 or args.qhd120):
        parser.error("--shared-cpu requires the --software 1080p check")
    encoder = args.encoder.resolve(strict=True)
    if args.prepare:
        verify_preparation(encoder)
    if args.pipe_jitter:
        if args.software:
            parser.error("--pipe-jitter requires hardware 4K60")
        verify_pipe_jitter(encoder)
    if args.slow_pipe:
        verify_slow_pipe(encoder, args.software)
    if args.qhd120 or args.uhd120:
        if args.qhd120:
            for height in (1440, 1600):
                verify_large_120(encoder, args.software, height)
        if args.uhd120:
            verify_large_120(encoder, args.software, 2160)
    elif args.software:
        verify_software(encoder)
        verify_full_resolution(encoder, high_refresh=False, independent=True, software=True, shared_cpu=args.shared_cpu)
        verify_resolution_switch(encoder, software=True, full_hd=True)
        verify_resolution_switch(encoder, software=True, full_hd=True, compact=True)
        verify_resolution_switch(encoder, software=True)
    else:
        verify(encoder)
    if args.full_hd60:
        verify_full_resolution(encoder, high_refresh=False)
    if args.high_refresh:
        verify_full_resolution(encoder, high_refresh=True)
    if args.idle:
        verify_idle(encoder)
    if args.idle_profile:
        verify_idle_profiles(encoder, args.software)
    if args.independent:
        verify_rate_change(encoder)
        verify_network_budget(encoder)
        verify_full_resolution(encoder, high_refresh=True, independent=True)
    if args.stable_gop:
        verify_stable_gop(encoder)
    if args.uhd:
        verify_uhd(encoder)
    if args.resolution:
        verify_resolution_switch(encoder)
        verify_resolution_switch(encoder, full_hd=True)
        verify_resolution_switch(encoder, full_hd=True, compact=True)
    if args.qhd60:
        verify_large_60(encoder, uhd=False)
        verify_large_60(encoder, uhd=False, tall=True)
    if args.uhd60:
        verify_large_60(encoder, uhd=True)
