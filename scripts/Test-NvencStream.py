import argparse
import os
import re
import struct
import subprocess
import threading
import time
from pathlib import Path


def verify(encoder):
    with subprocess.Popen([str(encoder), "--stream-test-pattern"], env={**os.environ, "ROMATE_VIDEO_HFR": "0"},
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


def verify_high_refresh(encoder):
    with subprocess.Popen([str(encoder), "--stream-test-pattern"], env={**os.environ, "ROMATE_VIDEO_HFR": "1"},
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        watchdog = threading.Timer(15, child.terminate)
        watchdog.start()
        try:
            def frame():
                header = child.stdout.read(8)
                if len(header) != 8:
                    raise RuntimeError("NVENC stream ended while reading a frame header")
                length, tier = struct.unpack("<II", header)
                if not 0 < length <= 1024 * 1024:
                    raise RuntimeError("Invalid high-refresh access unit length")
                return tier, child.stdout.read(length)

            if child.stdout.read(12) != struct.pack("<4sII", b"RMA3", 1920, 1080):
                raise RuntimeError("The hardware did not provide the 1920x1080 high-refresh stream")
            tier, data = frame()
            sps = re.search(rb"\x00\x00(?:\x00)?\x01\x67\x42(.)(.)", data, re.S)
            if tier != 2 or sps is None or sps[2] != b"\x33":
                raise RuntimeError("The initial high-refresh stream did not use H.264 Baseline Level 5.1")
            child.stdin.write(b"3")
            child.stdin.flush()
            for _ in range(8):
                if frame()[0] == 3:
                    break
            else:
                raise RuntimeError("The encoder did not apply 120 FPS")
            started = time.monotonic()
            for _ in range(360):
                if frame()[0] != 3:
                    raise RuntimeError("The encoder dropped the 120 FPS setting")
            fps = 360 / (time.monotonic() - started)
            print(f"1920x1080 NVENC high-refresh pattern paced at {fps:.1f} FPS.")
            if not 110 <= fps <= 123:
                raise RuntimeError(f"High-refresh output fell outside the expected range: {fps:.1f} FPS")
            child.stdin.write(b"2")
            child.stdin.flush()
            for _ in range(8):
                if frame()[0] == 2:
                    return
            raise RuntimeError("The encoder did not return to 30 FPS in the same stream")
        finally:
            watchdog.cancel()
            child.terminate()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description="Verify requested H.264 keyframes on Windows NVENC hardware")
    parser.add_argument("--encoder", type=Path, default=Path("out/windows/Release/romate-nvenc-probe.exe"))
    parser.add_argument("--high-refresh", action="store_true", help="also verify live 1920x1080 switching to 120 FPS")
    args = parser.parse_args()
    encoder = args.encoder.resolve(strict=True)
    verify(encoder)
    if args.high_refresh:
        verify_high_refresh(encoder)
