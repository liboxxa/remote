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
FPS_TIERS = {30: 2, 60: 4, 120: 3, 144: 5}


def reference(height, phase, shift=0):
    for screen_y in range(TOP, TOP + BLOCK):
        band = screen_y * 3 // height
        top, end = (band * height + 2) // 3, ((band + 1) * height + 2) // 3
        y = top + (screen_y - top + shift) % (end - top)
        scale = 1 + y * 3 // height
        row, glyph_y = y // (10 * scale), y // scale % 10
        for x in range(LEFT, LEFT + BLOCK):
            column, glyph_x = x // (7 * scale), x // scale % 7
            glyph = GLYPHS[(column * 13 + row * 7 + column * row + phase) % len(GLYPHS)]
            ink = glyph_x < 5 and glyph_y < 7 and glyph[glyph_y] & (16 >> glyph_x)
            yield 15 + (column * 19 + row * 23) % 68 if ink else 228 + row % 21


def color_reference(height, phase):
    for gray in reference(height, phase):
        yield from ((235, 42, 34) if gray < 127 else (17, 106, 218))


def capture(encoder, uhd, motion, frames_to_capture, rate, color=None, av1=None, ceiling=0, viewport=0, hevc=None,
            cadence=30, scroll=False):
    env = {key: value for key, value in os.environ.items()
           if not key.startswith("REMOTE_VIDEO_") and key != "REMOTE_TEST_MARKER"}
    env.update(REMOTE_VIDEO_SETTINGS="1", REMOTE_VIDEO_FHD="1", REMOTE_VIDEO_UHD=str(int(uhd)))
    if viewport or scroll:
        env.update(REMOTE_VIDEO_COMPACT="1", REMOTE_VIDEO_RESOLUTION="1")
    if color is not None:
        env.update(REMOTE_VIDEO_RESOLUTION="1", REMOTE_VIDEO_COLOR_CAP="1", REMOTE_VIDEO_COLOR=str(int(color)))
    if av1 is not None:
        env.update(REMOTE_VIDEO_RESOLUTION="1", REMOTE_VIDEO_AV1_CAP="1", REMOTE_VIDEO_AV1_LARGE="1",
                   REMOTE_VIDEO_AV1=str(int(av1)))
    if hevc is not None:
        env.update(REMOTE_VIDEO_RESOLUTION="1", REMOTE_VIDEO_HEVC_CAP="1", REMOTE_VIDEO_HEVC_LARGE="1",
                   REMOTE_VIDEO_HEVC=str(int(hevc)))
    if rate == 3 or cadence >= 120:
        env["REMOTE_VIDEO_HFR"] = "1"
    if uhd and (rate == 4 or cadence >= 60):
        env["REMOTE_VIDEO_UHD60"] = "1"
    if uhd and cadence >= 120:
        env["REMOTE_VIDEO_UHD120"] = "1"
    if cadence == 144:
        env.update(REMOTE_VIDEO_HFR144="1", REMOTE_VIDEO_UHD144=str(int(uhd)))
    wanted = (3840, 2160) if uhd else (1920, 1080)
    mode = "--stream-test-motion-text" if motion or scroll else "--stream-test-text"
    with subprocess.Popen([str(encoder), mode], env=env,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        watchdog = threading.Timer(15 + frames_to_capture / cadence, child.terminate)
        watchdog.start()
        try:
            if rate != 2 or ceiling or viewport or cadence != 30:
                controls = bytes([ord('A') + rate])
                if cadence != 30:
                    controls += b"P" if cadence == 144 else bytes([ord("F") + FPS_TIERS[cadence]])
                if ceiling:
                    controls += bytes([128 + ceiling // 250])
                if viewport:
                    controls += b"K" if viewport == 1080 else b"N"
                child.stdin.write(controls)
                child.stdin.flush()
            magic, width, height, modes = struct.unpack("<4sIII", child.stdout.read(16))
            resize = color is not None or av1 is not None or hevc is not None or bool(viewport) or scroll
            if magic != (b"RMS7" if scroll else b"RMA7" if resize else b"RMA6") or (width, height) != wanted:
                raise RuntimeError("NVENC did not produce the requested text fixture")
            if av1 is not None and (not modes & (1 << 20) or bool(modes & (1 << 21)) != av1):
                raise RuntimeError("NVENC did not negotiate the requested codec")
            if hevc is not None and (not modes & (1 << 23) or bool(modes & (1 << 24)) != hevc):
                raise RuntimeError("NVENC did not negotiate HEVC Main")
            if color is not None and (not modes & (1 << 17) or bool(modes & (1 << 18)) != color):
                raise RuntimeError("NVENC did not negotiate the requested chroma format")
            frames = []
            delivered = []
            for _ in range(frames_to_capture):
                length, fps, _, applied_rate = struct.unpack("<4I", child.stdout.read(16))
                target = (0, 1920, 1080) if viewport == 1080 else (3, 960, 540) if viewport else (2, width, height)
                if resize and struct.unpack("<3I", child.stdout.read(12)) != target:
                    raise RuntimeError("The encoder changed resolution during the comparison")
                if not 0 < length <= 1024 * 1024 or (fps, applied_rate) != (FPS_TIERS[cadence], rate):
                    raise RuntimeError("Unexpected frame length or quality tier")
                frame = child.stdout.read(length)
                if len(frame) != length:
                    raise RuntimeError("Truncated text fixture frame")
                frames.append(frame)
                delivered.append(time.perf_counter())
            actual = (len(frames) - 1) / (delivered[-1] - delivered[0])
            gap_ms = 1000 * max(end - start for start, end in zip(delivered, delivered[1:]))
            return b"".join(frames), len(frames[0]), actual, max(map(len, frames)), gap_ms
        finally:
            watchdog.cancel()
            child.terminate()


def sample(ffmpeg, encoded, sample_frames, color=False, av1=False, hevc=False):
    selected = "+".join(f"eq(n\\,{index})" for index in sample_frames)
    pixel_format = "rgb24" if color else "gray"
    filters = f"select={selected},crop={BLOCK}:{BLOCK}:{LEFT}:{TOP},format={pixel_format}"
    codec = "obu" if av1 else "hevc" if hevc else "h264"
    result = subprocess.run([str(ffmpeg), "-v", "error", "-xerror", "-f", codec, "-i", "pipe:0",
                             "-vf", filters, "-fps_mode", "passthrough", "-f", "rawvideo", "pipe:1"],
                            input=encoded, capture_output=True, check=True, timeout=20)
    if len(result.stdout) != BLOCK * BLOCK * len(sample_frames) * (3 if color else 1):
        raise RuntimeError("Unexpected decoded text samples")
    return result.stdout


def psnr(actual, expected):
    mse = sum((a - b) ** 2 for a, b in zip(actual, expected, strict=True)) / len(expected)
    return 10 * math.log10(255 ** 2 / mse) if mse else math.inf


def rate_recovery(encoder, ffmpeg, codec):
    """Request 4K refreshes under a tight budget, then verify text detail returns."""
    env = {key: value for key, value in os.environ.items()
           if not key.startswith("REMOTE_VIDEO_") and key != "REMOTE_TEST_MARKER"}
    env.update(REMOTE_VIDEO_SETTINGS="1", REMOTE_VIDEO_FHD="1", REMOTE_VIDEO_UHD="1",
               REMOTE_VIDEO_RESOLUTION="1")
    flag = {"av1": 21, "hevc": 24}[codec]
    for suffix in ("", "_CAP", "_LARGE"):
        env["REMOTE_VIDEO_" + codec.upper() + suffix] = "1"
    frames = []
    with subprocess.Popen([str(encoder), "--stream-test-motion-text"], env=env,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        watchdog = threading.Timer(24, child.terminate)
        watchdog.start()
        try:
            magic, width, height, modes = struct.unpack("<4sIII", child.stdout.read(16))
            if magic != b"RMA7" or (width, height) != (3840, 2160) or not (modes & (1 << flag)):
                raise RuntimeError("The requested 4K codec was not active")
            commands = {20: b"\x86", 36: b"i", 50: b"\x81i", 70: b"\x80i"}
            for index in range(100):
                if index in commands:
                    child.stdin.write(commands[index])
                    child.stdin.flush()
                header = child.stdout.read(28)
                if len(header) != 28:
                    raise RuntimeError(f"{codec} stopped during constrained refresh at frame {index}")
                size, fps, _, tier, scale, w, h = struct.unpack("<7I", header)
                if not 0 < size <= 1024 * 1024 or (fps, tier, scale, w, h) != (2, 2, 2, width, height):
                    raise RuntimeError("Unexpected quality, dimensions or length during refresh")
                data = child.stdout.read(size)
                if len(data) != size:
                    raise RuntimeError("Truncated refresh")
                frames.append(data)
        finally:
            watchdog.cancel()
            child.terminate()
    indices = (19, 49, 69, 99)
    raw = sample(ffmpeg, b"".join(frames), indices, av1=codec == "av1", hevc=codec == "hevc")
    count = BLOCK * BLOCK
    scores = [psnr(raw[i * count:(i+1) * count], bytes(reference(height, 3))) for i in range(len(indices))]
    if min(scores[0], scores[-1]) < 25 or scores[-1] < scores[0] - 5:
        raise RuntimeError(f"{codec} text stayed blurry after removing the ceiling: {scores}")
    print(f"4K {codec} continuous 100 frames, max during 1500/250 kbps request "
          f"{max(map(len, frames[20:70]))} bytes, text PSNR at {indices}: "
          f"{[round(value, 2) for value in scores]} dB")


def main():
    parser = argparse.ArgumentParser(description="Compare NVENC text detail at the same resolution, bitrate tier and FPS")
    parser.add_argument("baseline", type=Path)
    parser.add_argument("candidate", type=Path)
    parser.add_argument("--ffmpeg", type=Path, required=True)
    movement = parser.add_mutually_exclusive_group()
    movement.add_argument("--motion", action="store_true", help="compare the first frames after a text scene change")
    movement.add_argument("--scroll", action="store_true",
                          help="compare two isolated -ScrollText test builds on continuous GPU scrolling")
    parser.add_argument("--fps", type=int, choices=FPS_TIERS, default=30)
    parser.add_argument("--frames", type=int, help="number of scrolling frames (30-600, default 120)")
    parser.add_argument("--recovery", action="store_true", help="also check constrained AV1 or HEVC refresh and recovery")
    parser.add_argument("--ceiling-kbps", default=0, type=int, help="same network ceiling on both encoders")
    parser.add_argument("--viewport", choices=(1080, 540), type=int, default=0,
                        help="scale a 4K synthetic text source to the indicated height")
    features = parser.add_mutually_exclusive_group()
    features.add_argument("--av1", action="store_true", help="use the same encoder twice, H.264 then AV1 Main")
    features.add_argument("--hevc", action="store_true", help="use the same encoder twice, H.264 then HEVC Main")
    features.add_argument("--color", action="store_true",
                        help="use the -Scene Native -ColorPatch fixture twice, first 4:2:0 then 4:4:4")
    parser.add_argument("--rate", type=int, choices=(2, 3, 4), default=2,
                        help="bitrate tier: clear (2), ultra (3, 1080p), or high (4)")
    args = parser.parse_args()
    if args.frames is not None and (not args.scroll or not 30 <= args.frames <= 600):
        parser.error("--frames requires --scroll and a count between 30 and 600")
    if (args.scroll or args.fps != 30) and (args.av1 or args.hevc or args.color):
        parser.error("scrolling and high cadence comparisons use H.264 4:2:0")
    if not 0 <= args.ceiling_kbps <= 16000 or args.ceiling_kbps % 250:
        parser.error("the comparison ceiling must be in steps of 250 Kbps, up to 16000")
    if args.viewport and (args.color or args.av1 or args.hevc or args.rate != 2):
        parser.error("--viewport tests the H.264 clear tier at a reduced resolution")
    if (args.av1 or args.hevc) and args.rate == 3:
        parser.error("AV1 and HEVC use the standard tiers up to 60 Hz")
    if args.recovery and not (args.av1 or args.hevc):
        parser.error("--recovery requires --av1 or --hevc")
    sample_frames = (0, 10, 11, 19, 20, 21, 29) if args.motion else SAMPLE_FRAMES
    if args.scroll:
        # Include both endpoints and sample across several row wraps.
        sample_frames = tuple(round(i * ((args.frames or 120) - 1) / 20) for i in range(21))
    if args.motion or args.scroll:
        print(f"Sample frames: {sample_frames}", flush=True)
    for uhd in ((True,) if args.viewport else (False,) if args.rate == 3 else (False, True)):
        height = args.viewport or (2160 if uhd else 1080)
        source = color_reference if args.color else reference
        expected = [bytes(reference(height, 0, i * 13) if args.scroll else
                          source(height, (i // 10 % 2) * 3 if args.motion else 0)) for i in sample_frames]
        for candidate, executable in ((False, args.baseline), (True, args.candidate)):
            name = ("candidate" if candidate else "baseline") if not args.color else ("4:4:4" if candidate else "4:2:0")
            if args.av1:
                name = "AV1" if candidate else "H.264"
            if args.hevc:
                name = "HEVC" if candidate else "H.264"
            raw, first_bytes, fps, peak, gap_ms = capture(
                executable, uhd, args.motion, sample_frames[-1] + 1, args.rate,
                candidate if args.color else None, candidate if args.av1 else None,
                args.ceiling_kbps, args.viewport, candidate if args.hevc else None, args.fps, args.scroll)
            decoded = sample(args.ffmpeg, raw, sample_frames, args.color, args.av1 and candidate, args.hevc and candidate)
            count = len(expected[0])
            if args.color and max(abs(r-b) for r, b in zip(decoded[0::3], decoded[2::3], strict=True)) < 45:
                raise RuntimeError("The decoded fixture has no colored text")
            scores = [psnr(decoded[i * count:(i + 1) * count], frame) for i, frame in enumerate(expected)]
            print(f"{'4K' if height == 2160 else str(height)+'p'} {name}: text PSNR "
                  f"{', '.join(f'{score:.2f}' for score in scores)} dB; "
                  f"sample mean {sum(scores)/len(scores):.2f} dB; first refresh {first_bytes} bytes; "
                  f"peak {peak} bytes; total {len(raw)} bytes; {fps:.1f} FPS; max pipe gap {gap_ms:.1f} ms", flush=True)
    if args.recovery:
        rate_recovery(args.candidate, args.ffmpeg, "av1" if args.av1 else "hevc")


if __name__ == "__main__":
    main()
