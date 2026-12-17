"""Check the actual desktop H.264 pixels while only the Windows pointer moves."""
import argparse
import ctypes
from ctypes import wintypes
import os
from pathlib import Path
import struct
import subprocess
import threading
import tkinter as tk


def capture(encoder, window, points, software, gdi):
    env = {k: v for k, v in os.environ.items() if not k.startswith("ROMATE_VIDEO_")}
    env.update(ROMATE_VIDEO_CURSOR="1", ROMATE_VIDEO_FHD="1", ROMATE_VIDEO_SETTINGS="1")
    if software:
        env["ROMATE_VIDEO_SOFTWARE"] = "1"
    if gdi:
        env["ROMATE_VIDEO_GDI"] = "1"
    if not ctypes.windll.user32.SetPhysicalCursorPos(*points[0]):
        raise RuntimeError("unable to place the native pointer before session startup")
    window.update()
    with subprocess.Popen([encoder, "--stream"], stdin=subprocess.PIPE, stdout=subprocess.PIPE, env=env) as child:
        watchdog = threading.Timer(12, child.kill)
        watchdog.start()
        try:
            magic, w, h, _ = struct.unpack("<4sIII", child.stdout.read(16))
            if magic != b"RMA6":
                raise RuntimeError("capture did not start with the expected settings")
            frames = []
            for index in range(45):
                if index == 22:
                    if not ctypes.windll.user32.SetPhysicalCursorPos(*points[1]):
                        raise RuntimeError("unable to move the native pointer")
                window.update()
                length, _, _, _ = struct.unpack("<4I", child.stdout.read(16))
                if not 0 < length <= 1024 * 1024:
                    raise RuntimeError("unexpected access unit length")
                frames.append(child.stdout.read(length))
            return w, h, b"".join(frames)
        finally:
            watchdog.cancel()
            child.terminate()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--encoder", type=Path, required=True)
    parser.add_argument("--ffmpeg", type=Path, required=True)
    parser.add_argument("--software", action="store_true", help="check the Media Foundation encoder")
    parser.add_argument("--gdi", action="store_true", help="force GDI capture and software H.264")
    parser.add_argument("--text-cursor", action="store_true", help="check the text pointer on a light background")
    args = parser.parse_args()
    win = ctypes.windll.user32
    win.SetProcessDpiAwarenessContext(ctypes.c_void_p(-4))
    previous = wintypes.POINT()
    if not win.GetPhysicalCursorPos(ctypes.byref(previous)):
        raise RuntimeError("interactive Windows desktop required")
    window = tk.Tk()
    try:
        window.overrideredirect(True)
        window.geometry("480x180+80+80")
        window.attributes("-topmost", True)
        window.configure(background="#ededed" if args.text_cursor else "#707070",
                         cursor="xterm" if args.text_cursor else "arrow")
        window.update()
        points = [(window.winfo_rootx() + x, window.winfo_rooty() + 65) for x in (64, 280)]
        w, h, stream = capture(args.encoder.resolve(), window, points, args.software, args.gdi)
        for index, (x, y) in enumerate(points):
            left = round(x * w / win.GetSystemMetrics(0)) - 5
            top = round(y * h / win.GetSystemMetrics(1)) - 5
            filters = f"select=eq(n\\,20)+eq(n\\,44),crop=48:48:{left}:{top},format=gray"
            decoded = subprocess.run([args.ffmpeg, "-v", "error", "-f", "h264", "-i", "pipe:0",
                                      "-vf", filters, "-fps_mode", "passthrough", "-f", "rawvideo", "pipe:1"],
                                     input=stream, capture_output=True, check=True, timeout=10).stdout
            if len(decoded) != 2 * 48 * 48:
                raise RuntimeError("expected two decoded pointer patches")
            patches = (decoded[:48*48], decoded[48*48:])
            contrast = [max(patch) - min(patch) for patch in patches]
            if contrast[index] < 80 or contrast[1-index] > 40:
                raise RuntimeError(f"missing or stale encoded pointer at {x},{y}: contrast {contrast}")
            print(f"Pointer region {index + 1}: decoded contrast {contrast}")
    finally:
        window.destroy()
        win.SetPhysicalCursorPos(previous.x, previous.y)


if __name__ == "__main__":
    main()
