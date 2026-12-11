"""Compare text in encoded frames against a static patch on the physical primary display."""
import argparse
import ctypes
import math
import os
from pathlib import Path
import struct
import subprocess
import threading
import tkinter as tk

from PIL import Image, ImageDraw, ImageFont, ImageGrab, ImageTk


def sample(encoder, ffmpeg, screen, box):
    env = {k: v for k, v in os.environ.items() if not k.startswith("ROMATE_VIDEO_")}
    env.update(ROMATE_VIDEO_SETTINGS="1", ROMATE_VIDEO_QHD="1", ROMATE_VIDEO_QHD1600="1")
    with subprocess.Popen([encoder, "--stream"], env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        watchdog = threading.Timer(15, child.kill)
        watchdog.start()
        try:
            magic, w, h, modes = struct.unpack("<4sIII", child.stdout.read(16))
            if magic != b"RMA6" or modes != 32:
                raise RuntimeError("expected the independent QHD NVENC path")
            data = bytearray()
            for _ in range(30):
                length, fps, _, rate = struct.unpack("<4I", child.stdout.read(16))
                if (fps, rate) != (2, 2) or not 0 < length <= 1024 * 1024:
                    raise RuntimeError("unexpected frame size or encoder settings")
                data.extend(child.stdout.read(length))
        finally:
            watchdog.cancel()
            child.terminate()
    x, y, width, height = box
    # Compare both outputs at the same desktop coordinates and display size.
    filters = (f"select=eq(n\\,29),scale={screen[0]}:{screen[1]}:flags=bilinear,"
               f"crop={width}:{height}:{x}:{y},format=gray")
    decoded = subprocess.run([ffmpeg, "-v", "error", "-f", "h264", "-i", "pipe:0", "-vf", filters,
                              "-frames:v", "1", "-f", "rawvideo", "pipe:1"],
                             input=data, capture_output=True, check=True, timeout=20).stdout
    if len(decoded) != width * height:
        raise RuntimeError("missing decoded text patch")
    return (w, h), decoded


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("baseline", type=Path)
    parser.add_argument("candidate", type=Path)
    parser.add_argument("--ffmpeg", type=Path, required=True)
    args = parser.parse_args()
    win = ctypes.windll.user32
    win.SetProcessDpiAwarenessContext(ctypes.c_void_p(-4))
    screen = win.GetSystemMetrics(0), win.GetSystemMetrics(1)
    if screen != (2560, 1600):
        raise RuntimeError("this comparison requires a 2560x1600 primary display")

    width, height = 608, 256
    patch = Image.new("L", (width, height), 246)
    draw = ImageDraw.Draw(patch)
    for row in range(11):
        font = ImageFont.truetype(str(Path(os.environ["WINDIR"], "Fonts", "consola.ttf")), 11 + row % 5)
        draw.text((10, 8 + row * 22), "Remote desktop  AaBb 0123456789   x <= y   1.00 / 0.98", font=font, fill=28)
    window = tk.Tk()
    try:
        window.overrideredirect(True)
        window.attributes("-topmost", True)
        window.geometry(f"{width}x{height}+64+96")
        image = ImageTk.PhotoImage(patch)
        tk.Label(window, image=image, borderwidth=0, highlightthickness=0).pack()
        window.update()
        x, y = window.winfo_rootx(), window.winfo_rooty()
        ctypes.windll.dwmapi.DwmFlush()
        # Exclude the rounded window corners and keep the measured interior even-sized.
        inset = 8
        expected = patch.crop((inset, inset, width - inset, height - inset)).tobytes()
        x, y = x + inset, y + inset
        width, height = width - 2 * inset, height - 2 * inset
        scores = []
        for encoder in (args.baseline, args.candidate):
            reference = ImageGrab.grab((x, y, x + width, y + height)).convert("L").tobytes()
            if reference != expected:
                raise RuntimeError("the fixture is obscured or scaled on the host display")
            size, decoded = sample(encoder.resolve(), args.ffmpeg.resolve(), screen, (x, y, width, height))
            mse = sum((a - b) ** 2 for a, b in zip(reference, decoded, strict=True)) / len(reference)
            score = 10 * math.log10(255 ** 2 / mse) if mse else math.inf
            print(f"{encoder.name}: {size[0]}x{size[1]}, 22 Mbps target, frame 29 text PSNR {score:.2f} dB")
            scores.append((size, score))
        if scores[1][0] != screen or scores[1][1] <= scores[0][1]:
            raise RuntimeError("candidate did not improve the measured text patch at native resolution")
    finally:
        window.destroy()


if __name__ == "__main__":
    main()
