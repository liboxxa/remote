import argparse
import re
import struct
import subprocess
import threading
import time
from pathlib import Path


def verify(encoder):
    with subprocess.Popen([str(encoder), "--stream-test-pattern"],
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


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description="Verify requested H.264 keyframes on Windows NVENC hardware")
    parser.add_argument("--encoder", type=Path, default=Path("out/windows/Release/romate-nvenc-probe.exe"))
    verify(parser.parse_args().encoder.resolve(strict=True))
