"""Measure an isolated emulator's video feedback using a synthetic desktop marker."""
import math
import queue
import statistics
import subprocess
import threading
import time
import tkinter as tk


def describe(samples):
    ordered = sorted(samples)
    return f"median={statistics.median(ordered):.1f}ms, p95={ordered[math.ceil(len(ordered) * .95) - 1]:.1f}ms"


def measure_feedback(adb, send, position):
    marker = tk.Tk()
    marker.overrideredirect(True)
    marker.attributes("-topmost", True)
    x, y = marker.winfo_screenwidth() // 2, marker.winfo_screenheight() // 2
    marker.geometry(f"320x180+{x - 160}+{y - 90}")
    marker.configure(bg="#ff00ff")
    marker.update()
    width, height = 64, 128
    command = f"echo $$; exec screenrecord --output-format=raw-frames --size {width}x{height} --time-limit 180 -"
    capture = subprocess.Popen([*adb, "exec-out", "sh", "-c", command], stdout=subprocess.PIPE)
    pid = None
    recorder_pid = queue.Queue(maxsize=1)
    colors = queue.Queue()

    def read_frames():
        header = capture.stdout.readline(32).strip()
        recorder_pid.put(header)
        if not header.isdigit():
            return
        size = width * height * 3
        offset = (height // 2 * width + width // 2 - 1) * 3
        while len(frame := capture.stdout.read(size)) == size:
            r, g, b = frame[offset:offset + 3]
            if g > max(r, b) + 55:
                colors.put((True, time.perf_counter()))
            elif min(r, b) > g + 55:
                colors.put((False, time.perf_counter()))

    def wait_color(green, since):
        until = time.perf_counter() + 4
        while time.perf_counter() < until:
            try:
                color, stamp = colors.get(timeout=max(.001, until - time.perf_counter()))
            except queue.Empty:
                break
            if stamp >= since and color == green:
                return stamp
        raise RuntimeError("The emulator did not display the expected desktop marker")

    try:
        threading.Thread(target=read_frames, daemon=True).start()
        try:
            header = recorder_pid.get(timeout=5)
        except queue.Empty:
            raise RuntimeError("Timed out starting the emulator's RGB frame probe") from None
        if not header.isdigit():
            raise RuntimeError("Cannot start the isolated emulator's RGB frame probe")
        pid = header.decode("ascii")
        wait_color(False, 0)
        # Opening the marker can change foreground focus. Establish the remote pointer position again.
        for direction in (1, -1):
            send({"id": 1, "command": "inject", "events": [2, 0, 5 * direction, 0, 0, 0]})
            time.sleep(.25)
        input_ms, feedback_ms = [], []
        for index in range(24):
            direction = 1 if index % 2 == 0 else -1
            x, y = position()
            start = time.perf_counter()
            send({"id": 1, "command": "inject", "events": [2, 0, 5 * direction, 0, 0, 0]})
            while True:
                cx, cy = position()
                observed = time.perf_counter()
                if cy == y and (cx - x) * direction > 2:
                    break
                if observed - start > 1:
                    raise RuntimeError(f"Mouse report {index} did not reach Windows: {(x, y)} to {(cx, cy)}")
                time.sleep(.001)
            marker.configure(bg="#00ff00" if direction > 0 else "#ff00ff")
            marker.update()
            shown = wait_color(direction > 0, observed)
            input_ms.append((observed - start) * 1000)
            feedback_ms.append((shown - start) * 1000)
            time.sleep(.04 + (index % 5) * .003)
        print(f"Bluetooth report to Windows cursor ({len(input_ms)} moves): {describe(input_ms)}", flush=True)
        print(f"Report to returned Android video marker including ADB readback: {describe(feedback_ms)}", flush=True)
    finally:
        try:
            if pid:
                subprocess.run([*adb, "shell", "kill", "-15", pid], timeout=5, capture_output=True)
        finally:
            capture.terminate()
            capture.wait(timeout=5)
            marker.destroy()
