import argparse
import math
import os
import struct
import subprocess
import threading
import time
from pathlib import Path


GLYPHS = (
    (30, 17, 17, 30, 20, 18, 17), (14, 17, 17, 17, 17, 17, 14), (17, 27, 21, 21, 17, 17, 17),
    (14, 17, 17, 31, 17, 17, 17), (31, 4, 4, 4, 4, 4, 4), (31, 16, 16, 30, 16, 16, 31),
)
BLOCK = 256
LEFT = 128
TOP = 96
SAMPLE_FRAMES = (0, 15, 29)


def reference(height, phase):
    for y in range(TOP, TOP + BLOCK):
        scale = 1 + y * 3 // height
        row, glyph_y = y // (10 * scale), y // scale % 10
        for x in range(LEFT, LEFT + BLOCK):
            column, glyph_x = x // (7 * scale), x // scale % 7
            glyph = GLYPHS[(column * 13 + row * 7 + column * row + phase) % len(GLYPHS)]
            ink = glyph_x < 5 and glyph_y < 7 and glyph[glyph_y] & (16 >> glyph_x)
            yield 15 + (column * 19 + row * 23) % 68 if ink else 228 + row % 21


def capture(encoder, uhd, motion, frames_to_capture, rate):
    env = {key: value for key, value in os.environ.items() if not key.startswith("ROMATE_VIDEO_")}
    env.update(ROMATE_VIDEO_SETTINGS="1", ROMATE_VIDEO_FHD="1", ROMATE_VIDEO_UHD=str(int(uhd)))
    if rate == 3:
        env["ROMATE_VIDEO_HFR"] = "1"
    if uhd and rate == 4:
        env["ROMATE_VIDEO_UHD60"] = "1"
    wanted = (3840, 2160) if uhd else (1920, 1080)
    mode = "--stream-test-motion-text" if motion else "--stream-test-text"
    with subprocess.Popen([str(encoder), mode], env=env,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        watchdog = threading.Timer(15, child.terminate)
        watchdog.start()
        try:
            if rate != 2:
                child.stdin.write(bytes([ord('A') + rate]))
                child.stdin.flush()
            magic, width, height, _ = struct.unpack("<4sIII", child.stdout.read(16))
            if magic != b"RMA6" or (width, height) != wanted:
                raise RuntimeError("NVENC did not produce the requested text fixture")
            frames = []
            started = time.monotonic()
            for _ in range(frames_to_capture):
                length, fps, _, applied_rate = struct.unpack("<4I", child.stdout.read(16))
                if not 0 < length <= 1024 * 1024 or (fps, applied_rate) != (2, rate):
                    raise RuntimeError("Unexpected frame length or quality tier")
                frame = child.stdout.read(length)
                if len(frame) != length:
                    raise RuntimeError("Truncated text fixture frame")
                frames.append(frame)
            return b"".join(frames), len(frames[0]), len(frames) / (time.monotonic() - started)
        finally:
            watchdog.cancel()
            child.terminate()


def sample(ffmpeg, encoded, sample_frames):
    selected = "+".join(f"eq(n\\,{index})" for index in sample_frames)
    filters = f"select={selected},crop={BLOCK}:{BLOCK}:{LEFT}:{TOP},format=gray"
    result = subprocess.run([str(ffmpeg), "-v", "error", "-f", "h264", "-i", "pipe:0",
                             "-vf", filters, "-fps_mode", "passthrough", "-f", "rawvideo", "pipe:1"],
                            input=encoded, capture_output=True, check=True, timeout=20)
    if len(result.stdout) != BLOCK * BLOCK * len(sample_frames):
        raise RuntimeError("Unexpected decoded text samples")
    return result.stdout


def psnr(actual, expected):
    mse = sum((a - b) ** 2 for a, b in zip(actual, expected, strict=True)) / len(expected)
    return 10 * math.log10(255 ** 2 / mse) if mse else math.inf


def main():
    parser = argparse.ArgumentParser(description="Compare NVENC text detail at the same resolution, bitrate tier and FPS")
    parser.add_argument("baseline", type=Path)
    parser.add_argument("candidate", type=Path)
    parser.add_argument("--ffmpeg", type=Path, required=True)
    parser.add_argument("--motion", action="store_true", help="compare the first frames after a text scene change")
    parser.add_argument("--rate", type=int, choices=(2, 3, 4), default=2,
                        help="bitrate tier: clear (2), ultra (3, 1080p), or high (4)")
    args = parser.parse_args()
    sample_frames = (0, 10, 11, 19, 20, 21, 29) if args.motion else SAMPLE_FRAMES
    if args.motion:
        print(f"Sample frames: {sample_frames}", flush=True)
    for uhd in ((False,) if args.rate == 3 else (False, True)):
        height = 2160 if uhd else 1080
        expected = [bytes(reference(height, (i // 10 % 2) * 3 if args.motion else 0)) for i in sample_frames]
        for name, executable in (("baseline", args.baseline), ("candidate", args.candidate)):
            raw, first_bytes, fps = capture(executable, uhd, args.motion, sample_frames[-1] + 1, args.rate)
            decoded = sample(args.ffmpeg, raw, sample_frames)
            count = BLOCK * BLOCK
            scores = [psnr(decoded[i * count:(i + 1) * count], frame) for i, frame in enumerate(expected)]
            print(f"{'4K' if uhd else '1080p'} {name}: text PSNR "
                  f"{', '.join(f'{score:.2f}' for score in scores)} dB; "
                  f"first IDR {first_bytes} bytes; {fps:.1f} FPS", flush=True)


if __name__ == "__main__":
    main()
