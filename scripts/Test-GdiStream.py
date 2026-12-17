"""Exercise live Windows capture without a DXGI output, D3D device or hardware encoder."""
import argparse
import os
from pathlib import Path
import re
import struct
import subprocess
import threading
import time


def verify(encoder, motion=None):
    env = {key: value for key, value in os.environ.items() if not key.startswith("ROMATE_VIDEO_")}
    env.update(ROMATE_VIDEO_GDI="1", ROMATE_VIDEO_SETTINGS="1", ROMATE_VIDEO_RESOLUTION="1",
               ROMATE_VIDEO_CURSOR="1", ROMATE_VIDEO_FHD="1", ROMATE_VIDEO_HFR="1",
               ROMATE_VIDEO_QHD="1", ROMATE_VIDEO_UHD="1", ROMATE_VIDEO_UHD60="1", ROMATE_VIDEO_UHD120="1")
    displays = subprocess.check_output([encoder, "--list-displays"], env=env, timeout=5, text=True).splitlines()
    if not displays or not re.fullmatch(r"DISPLAY\d{1,4} -?\d+ -?\d+ \d+ \d+ 1", displays[0]):
        raise RuntimeError("Missing primary desktop in the Win32 display list")
    name, _, _, width, height, _ = displays[0].split()
    with subprocess.Popen([encoder, "--stream", name], env=env, stdin=subprocess.PIPE,
                          stdout=subprocess.PIPE, stderr=subprocess.PIPE) as child:
        timeout = threading.Timer(50 if motion else 24, child.kill)
        timeout.start()
        try:
            child.stdin.write(b"AFK")
            child.stdin.flush()
            magic, w, h, modes = struct.unpack("<4sIII", child.stdout.read(16))
            if (magic != b"RMA7" or w > min(1920, int(width)) or h > min(1080, int(height))
                    or modes not in (0, 1)):
                raise RuntimeError(f"Unexpected CPU stream {magic} {w}x{h} flags={modes}")
            last = None
            for choice, commands in ((0, b""), (1, b"BGL"), (2, b"CHM"), (0, b"AFK")):
                child.stdin.write(commands)
                child.stdin.flush()
                samples = []
                for i in range(240 if motion else 24):
                    if motion:
                        motion(i)
                    length, fps, gap, rate, tier, x, y = struct.unpack("<7I", child.stdout.read(28))
                    if not 0 < length <= 1024 * 1024 or gap > 10_000_000 or tier > 2:
                        raise RuntimeError("Invalid stream length or timing")
                    payload = child.stdout.read(length)
                    if len(payload) != length:
                        raise RuntimeError("Truncated picture")
                    if last != tier:
                        nal = {m[1][0] & 31 for m in re.finditer(rb"\x00\x00\x01(.)", payload, re.S)}
                        if not {5, 7, 8} <= nal:
                            raise RuntimeError("First frame after a size change was not independently decodable")
                        last = tier
                    if (fps, rate, tier) == (choice, choice, choice):
                        num, den = [(1, 2), (2, 3), (1, 1)][tier]
                        if (x, y) != (w * num // den & ~1, h * num // den & ~1):
                            raise RuntimeError("Unexpected frame size")
                        samples.append(time.monotonic())
                        elapsed = samples[-1] - samples[0]
                        if (motion and elapsed >= 5) or (not motion and len(samples) == 15):
                            print(f"GDI / CPU {x}x{y}: {(len(samples)-1) / elapsed:.1f} FPS over {elapsed:.2f}s", flush=True)
                            break
                else:
                    raise RuntimeError("Did not receive the requested CPU mode")
        finally:
            timeout.cancel()
            child.terminate()
            child.wait(timeout=4)
            diagnostics = child.stderr.read().decode(errors="replace")
            if "GDI" not in diagnostics or "software H.264" not in diagnostics:
                raise RuntimeError("GDI and CPU encoding were not both active: " + diagnostics)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--encoder", type=Path, default=Path("out/windows/Release/romate-nvenc-probe.exe"))
    parser.add_argument("--motion", action="store_true", help="measure each tier during five seconds of moving text")
    args = parser.parse_args()
    if args.motion:
        import tkinter as tk
        window = tk.Tk()
        try:
            window.title("Romate CPU capture test")
            window.attributes("-topmost", True)
            canvas = tk.Canvas(window, width=740, height=240, bg="white")
            canvas.pack()
            line = canvas.create_text(20, 120, anchor="w", text="Romate 0123456789 " * 24, font=("Consolas", 18))

            def animate(i):
                canvas.coords(line, -(i * 5) % 300 - 300, 120)
                window.update()

            verify(args.encoder, animate)
        finally:
            window.destroy()
    else:
        verify(args.encoder)
