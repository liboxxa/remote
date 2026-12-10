import argparse
import os
import re
import struct
import subprocess
import threading
import time
from pathlib import Path


def verify(encoder):
    with subprocess.Popen([str(encoder), "--stream-test-pattern"],
                          env={**os.environ, "ROMATE_VIDEO_HFR": "0", "ROMATE_VIDEO_FHD": "0"},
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


def verify_full_resolution(encoder, high_refresh):
    fps = 120 if high_refresh else 60
    selected = 3 if high_refresh else 4
    level = 0x33 if high_refresh else 0x2a
    magic = b"RMA3" if high_refresh else b"RMA4"
    environment = {**os.environ, "ROMATE_VIDEO_HFR": str(int(high_refresh)),
                   "ROMATE_VIDEO_FHD": str(int(not high_refresh))}
    with subprocess.Popen([str(encoder), "--stream-test-pattern"], env=environment,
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
                    raise RuntimeError("Invalid full-resolution access unit length")
                return tier, child.stdout.read(length)

            header = struct.pack("<4sII", magic, 1920, 1080)
            if not high_refresh:
                header += struct.pack("<I", 1)
            if child.stdout.read(len(header)) != header:
                raise RuntimeError(f"The hardware did not provide a 1920x1080 stream with {fps} FPS support")
            tier, data = frame()
            sps = re.search(rb"\x00\x00(?:\x00)?\x01\x67\x42(.)(.)", data, re.S)
            if tier != 2 or sps is None or sps[2][0] != level:
                raise RuntimeError("The full-resolution stream did not start at the expected H.264 Baseline level")
            child.stdin.write(str(selected).encode("ascii"))
            child.stdin.flush()
            for _ in range(8):
                if frame()[0] == selected:
                    break
            else:
                raise RuntimeError(f"The encoder did not apply {fps} FPS")
            started = time.monotonic()
            for _ in range(fps * 3):
                if frame()[0] != selected:
                    raise RuntimeError(f"The encoder dropped the {fps} FPS setting")
            measured = fps * 3 / (time.monotonic() - started)
            print(f"1920x1080 NVENC test pattern paced at {measured:.1f} FPS (requested {fps}).")
            if not fps * 0.92 <= measured <= fps * 1.04:
                raise RuntimeError(f"Full-resolution output fell outside the expected range: {measured:.1f} FPS")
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
    parser.add_argument("--full-hd60", action="store_true", help="also verify live 1920x1080 switching to 60 FPS")
    args = parser.parse_args()
    encoder = args.encoder.resolve(strict=True)
    verify(encoder)
    if args.full_hd60:
        verify_full_resolution(encoder, high_refresh=False)
    if args.high_refresh:
        verify_full_resolution(encoder, high_refresh=True)
