"""Exercise the private ceiling extension with synthetic moving text. Never capture the desktop."""
import argparse
import os
from pathlib import Path
import struct
import subprocess
import threading
import time


def measure(exe, color, maximum):
    env = {key: value for key, value in os.environ.items()
           if not key.startswith("ROMATE_VIDEO_") and key != "ROMATE_TEST_MARKER"}
    for name in ("FHD", "HFR", "UHD", "UHD60", "UHD120", "RESOLUTION", "SETTINGS", "COLOR_CAP", "WIDE_RATE"):
        env["ROMATE_VIDEO_" + name] = "1"
    env["ROMATE_VIDEO_COLOR"] = str(int(color))
    with subprocess.Popen([str(exe), "--stream-test-motion-text"], env=env,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        watchdog = threading.Timer(30, child.terminate)
        watchdog.start()
        try:
            magic, width, height, flags = struct.unpack("<4sIII", child.stdout.read(16))
            if (magic, width, height) != (b"RMA7", 3840, 2160) or (flags & 0x80200) != 0x80200:
                raise RuntimeError("NVENC 4K120 with the extended rate flag is required")
            if bool(flags & (1 << 18)) != color:
                raise RuntimeError("unexpected color format")

            def send(data):
                child.stdin.write(data)
                child.stdin.flush()

            def read():
                size, fps, gap, rate, scale, w, h = struct.unpack("<7I", child.stdout.read(28))
                if not 0 < size <= 1024 * 1024 or scale != 2 or (w, h) != (3840, 2160):
                    raise RuntimeError("excessive frame size or unexpected resize")
                if len(child.stdout.read(size)) != size:
                    raise RuntimeError("truncated access unit")
                return size, fps, rate

            send(b"DI")
            for _ in range(20):
                _, fps, rate = read()
                if fps == rate == 3:
                    break
            else:
                raise RuntimeError("120 FPS and highest quality were not applied")
            for requested in (80, maximum, 80):
                if requested == 80:
                    send(bytes([128]))
                else:
                    send(bytes([1 + requested // 128]))
                    for _ in range(4):
                        read()  # force a split command over separate encoder frames
                    send(bytes([128 | (requested % 128)]))
                for _ in range(20):
                    read()
                start = time.monotonic()
                sizes = []
                for _ in range(160):
                    size, fps, rate = read()
                    if fps != 3 or rate != 3:
                        raise RuntimeError("unexpected tier change")
                    sizes.append(size)
                elapsed = time.monotonic() - start
                print(f"{'4:4:4' if color else '4:2:0'} target {requested} Mbps, "
                      f"payload {sum(sizes) * 8 / elapsed / 1e6:.2f} Mbps, "
                      f"{len(sizes) / elapsed:.2f} FPS, largest frame {max(sizes)} B", flush=True)
                yield sum(sizes)
        finally:
            watchdog.cancel()
            child.terminate()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("encoder", type=Path)
    args = parser.parse_args()
    for color, maximum in ((False, 240), (True, 500)):
        before, extended, after = measure(args.encoder, color, maximum)
        if extended < 1.20 * max(before, after):
            raise RuntimeError("did not observe a reversible change in output size")


if __name__ == "__main__":
    main()
