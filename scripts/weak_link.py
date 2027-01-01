"""Synthetic, approved H.264 session fixture for Test-LanEmulator.py."""

import json
import math
import mmap
import os
from pathlib import Path
import re
import secrets
import shutil
import subprocess
import tempfile
import threading
import time


REPAIR_PROFILES = ("parity", "tail", "tail16")

# Unconstrained rate, constrained rate (Kbit/s), added outbound delay, queue cap (ms).
PROFILES = {
    "lan": (55000, 55000, 7, 110),
    "slowstart": (8000, 8000, 39, 1200),
    "startgap": (8000, 8000, 39, 1200),
    "cliff": (15000, 650, 120, 360),
    "deep": (15000, 550, 110, 3900),
    "scale": (15000, 650, 120, 1200),
    "edge": (15000, 550, 110, 3900),
    "wideedge": (55000, 550, 65, 3900),
    "fastedge": (55000, 550, 39, 3900),
    "slow": (650, 650, 115, 230),
    "wifi": (1800, 1800, 68, 560),
    "long": (8000, 8000, 180, 600),
    "random": (8000, 8000, 55, 420),
    "loss1": (15000, 1000, 42, 1200),
    "loss8": (15000, 8000, 42, 1200),
    "bucket": (8000, 1050, 39, 1200),
    "cleanbucket": (8000, 1200, 39, 1200),
    "sparse": (14000, 14000, 105, 420),
    **dict.fromkeys(REPAIR_PROFILES, (14000, 14000, 75, 420)),
    "burst": (8000, 8000, 55, 420),
    "jitter": (8000, 8000, 55, 420),
    "outage": (8000, 8000, 55, 420),
    "blackout": (8000, 8000, 55, 420),
    "return": (8000, 8000, 35, 280),
    "ackgap": (8000, 8000, 55, 420),
    "cursorloss": (8000, 8000, 39, 420),
    "duplex": (10000, 1250, 57, 380),
    "roam": (10000, 850, 48, 450),
}


def percentiles(samples):
    if not samples:
        return None
    ordered = sorted(samples)
    return [ordered[math.ceil(len(ordered) * p / 100) - 1] for p in (50, 95, 99)]


def cursor_ages(events, writes, replies):
    """Age of the latest acknowledged input, sampled every ms after warm-up."""
    # Use only the viewer clock. Report latency alone would give the same
    # score to a cursor reported once per second as one updated every frame.
    returned = iter(replies.items())
    reply = next(returned, None)
    active = None
    ages = []
    for ms in range(500, math.floor(events[-1] - events[0]) + 1):
        at = events[0] + ms
        while reply is not None and reply[1] <= at:
            active = events[writes[reply[0]][1]]
            reply = next(returned, None)
        if active is not None:
            ages.append(round(at - active, 2))
    return ages


def marker_start_ready(stream, output):
    # No cached marker from another session or before an input pause can
    # start the run. The normal local grant and TLS checks still apply.
    enabled, sent = False, set()
    for row in stream:
        if row[0] in ("lab-pause", "lab-gate", "interrupted"):
            enabled = False
            sent.clear()
        elif row[0] == "lab-enabled":
            enabled = True
        elif row[0] == "lab-stamp":
            sent.add(row[1])
    seen = {row.split()[1] for row in output if re.fullmatch(r"4 \d{1,10} \d{1,15}", row)}
    return enabled and len(sent & seen) >= 2


def presentation_window(stream, events, begin, end, *, include_previous=False):
    # Select frames with the host clock. Compute each inter-frame gap
    # entirely in WebView time. The two clocks need not be synchronized.
    widths = {int(row[1]): int(row[4]) for row in stream
              if row[0] == "lab-stamp" and len(row) >= 5 and begin <= int(row[3]) < end}
    sent = len(widths)
    counts, shown = {}, []
    # A cliff can start inside one large frame. The first post-cliff
    # callback may end the longest freeze. Count only the gap from the
    # last distinct presented frame, never that frame in the new window.
    earlier = {int(row[1]) for row in stream
               if row[0] == "lab-stamp" and len(row) >= 5 and int(row[3]) < begin} if include_previous else set()
    previous = None
    for kind, stamp, at in events:
        if kind == 4 and not shown and stamp in earlier:
            previous = at
            earlier.remove(stamp)
        if kind == 4 and stamp in widths:
            width = widths.pop(stamp)
            counts[width] = counts.get(width, 0) + 1
            shown.append(at)
    if previous is not None:
        shown.insert(0, previous)
    return sent, counts, [b - a for a, b in zip(shown, shown[1:])]


def repair_results(trace, sent, presented, disabled):
    # An inbound repair counter alone cannot tell us whether the picture
    # was shown. Match distinct callbacks to the five selected timestamps.
    targets = [int(row[1]) for row in trace if row[0] == "lab-withheld"]
    missed = set(targets)
    if len(targets) != 5 or len(missed) != 5 or not missed.issubset(sent):
        raise RuntimeError("the controlled loss points were not reached")
    packets = [int(row[2]) for row in trace if row[0] == "lab-parity"]
    if len(packets) != (0 if disabled else 5) or any(not 0 < n <= 1232 for n in packets):
        raise RuntimeError("the controlled repair count or packet size was incorrect")
    retries = sum(row[0] == "lab-withheld-again" for row in trace)
    return len(missed.intersection(presented)), len(missed), retries


def match_host_taps(tapped, downs, ups, markers):
    # The test pattern cycles through 14 positions, separated by at least
    # 650 ms. Do not attribute a later press to a missing earlier tap.
    indices = {}
    for i, when in enumerate(tapped):
        indices.setdefault(1 + (5 * i % 14), []).append(i)
    matched = {}
    for code, down, up in zip(markers, downs, ups):
        hits = [i for i in indices.get(code, ()) if 0 <= down - tapped[i] < 8000]
        if len(hits) == 1 and hits[0] not in matched:
            matched[hits[0]] = down, up
    return matched


class WeakLink:
    def __init__(self, profile, feedback=False, without_repair=False):
        self.profile = profile
        self.without_repair = without_repair
        self.trace = []
        self.folder = tempfile.TemporaryDirectory(prefix="remote-weak-link-")
        self.environment = os.environ.copy()
        self.environment.pop("REMOTE_TEST_MARKER", None)
        self.environment.pop("REMOTE_TEST_PLAYOUT", None)
        self.environment.pop("REMOTE_TEST_FRAME_TRACE", None)
        self.environment.pop("REMOTE_TEST_HOVER", None)
        self.environment.pop("REMOTE_TEST_MOTION", None)
        self.marker = None
        if feedback:
            tag = "Local\\RemoteTest-" + secrets.token_hex(16)
            self.marker = mmap.mmap(-1, 1, tagname=tag)
            self.environment["REMOTE_TEST_MARKER"] = tag
        self.environment["REMOTE_TEST_CONDITION"] = "wideedge" if profile == "fastedge" else profile
        for name, value in zip(("NORMAL", "LIMIT", "DELAY", "QUEUE"), PROFILES[profile]):
            self.environment["REMOTE_TEST_" + name] = str(value)

    def build(self, desktop_encoder=None, shape_desktop=False):
        scripts = Path(__file__).resolve().parent
        source = scripts.parent / "apps/windows-host/lan"
        folder = Path(self.folder.name)
        transport = scripts / "fixtures/weak-link/testdata/transport.go"
        if "func (m *deliveryMeter) pacingRate(" not in (source / "delivery.go").read_text(encoding="utf-8"):
            # 0.1.53 uses only the smoothed delivery estimate.
            baseline = folder / "transport.go"
            baseline.write_text(transport.read_text(encoding="utf-8").replace(
                "q.delivery.pacingRate(now)", "q.delivery.estimate(now)").replace(
                "m.pacingSample(now)", "m.estimate(now), now, now").replace(
                "m.sentBytes - m.seenBytes", "uint64(0)"), encoding="utf-8")
            transport = baseline
        overlay = {str(source / "lab_link.go"): str(transport)}

        def replace(name, *changes):
            src = source / name
            # Some test cases add extra checks to the same Go source. Keep
            # the earlier instrumentation in the overlay when extending it.
            content = Path(overlay.get(str(src), src)).read_text(encoding="utf-8")
            for old, new in changes:
                if content.count(old) != 1:
                    raise RuntimeError(f"review the synthetic test overlay in {name}")
                content = content.replace(old, new)
            target = folder / name
            target.write_text(content, encoding="utf-8")
            overlay[str(src)] = str(target)

        # Require the normal TLS invitation, code comparison and local approval.
        # Substitute only the capture source, event sink and outgoing test transport.
        changes = [('option := "--stream"', 'option := "--stream-test-motion-text"'),
                   ('approval.input = openDesktopInput', 'approval.input = labInput'),
                   ('return enumerateDisplays(ctx, executable)', 'return labDisplays()'),
                   ('processEncoder(executable, os.Stderr, option, name)', 'processEncoder(executable, os.Stderr, option)')]
        main_source = (source / "main.go").read_text(encoding="utf-8")
        if "approval.adminCode = confirmation" in main_source:
            # Synthetic control never requests UAC or opens a real input device.
            changes.append(("approval.adminCode = confirmation", "return sessionApproval{}, false"))
        if "sources.preview = previewScreen" in main_source:
            changes.append(("sources.preview = previewScreen", "sources.preview = labPreview"))
        replace("directory.go", ("preapproved.input = openDesktopInput", "preapproved.input = labInput"))
        # Keep cursor feedback synthetic too. Use the real input version and
        # transport, without reading a host pointer or any system bitmaps.
        if (source / "cursor.go").exists():
            replace("cursor.go", ("physicalCursor()", "labCursor()"))
            if self.environment.get("REMOTE_TEST_MOTION") == "1":
                replace("input.go", ("r.motionSequence = sequence",
                                     "r.motionSequence = sequence; r.device.(*inertInput).noteMove(sequence)"))
            if self.environment.get("REMOTE_TEST_HOVER") == "1":
                # Four repeating cases. Drop only the first datagram of
                # each selected move or report, preserving all later copies.
                replace("input.go", ("func (r *remoteInput) motion(data []byte) error {", """
                var labLastOmitted atomic.Uint32
                func (r *remoteInput) motion(data []byte) error {
                    if len(data) == 12 {
                        n := binary.LittleEndian.Uint32(data[4:8])
                        if n != 0 && (n-1)&1 != 0 && labLastOmitted.Swap(n) != n {
                            labRoute("lostMove", n)
                            return nil
                        }
                    }"""), ("r.motionSequence = sequence", 'r.motionSequence = sequence; labRoute("move", sequence)'))
                replace("cursor.go", ("if channel.Send(sample.packet(sequence+1)) == nil {", """
                    omit := sample.versioned && sample.motion != 0 && sample.motion != previous.motion && (sample.motion-1)&2 != 0
                    if omit { labRoute("lostCursor", sample.motion) }
                    if omit || channel.Send(sample.packet(sequence+1)) == nil {"""))
            if self.profile == "cursorloss":
                # Complete the write as normal but omit one unordered
                # position. Input, shape, video and heartbeats are untouched.
                send = "channel.Send(sample.packet(sequence+1)) == nil"
                replace("cursor.go", (send, "(sample.versioned && previous.versioned && "
                                      "sample.epoch != previous.epoch && labDropCursor()) || " + send))
        if desktop_encoder:
            shutil.copyfile(desktop_encoder, folder / "remote-nvenc-probe.exe")
            if self.environment.get("REMOTE_TEST_PLAYOUT") == "1":
                if self.marker is not None:
                    replace("media.go", ("size := binary.LittleEndian.Uint32(fields[:4])",
                                         "size := binary.LittleEndian.Uint32(fields[:4]); frameCode.Store(size>>28); size &= 0x0fffffff"))
                if self.environment.get("REMOTE_TEST_FRAME_TRACE"):
                    overlay[str(source / "lab_frames.go")] = str(transport.with_name("frames.go"))
                    replace("session.go", ("stamp, err := track.write(sample)", """
                        began, tick := time.Now(), localInputTick()
                        stamp, err := track.write(sample)
                        if err == nil {
                            frame, _ := sample.Metadata.(videoFrameInfo)
                            labSentFrame(track, frame, stamp, len(sample.Data), began, tick)
                        }"""))
                # Keep the synthetic source fixed at Full HD on machines
                # that advertise larger displays. Never change OS resolution.
                replace("media.go", ("input, err = process.StdinPipe()", """
                    process.Env = append(process.Env, "REMOTE_VIDEO_UHD=0", "REMOTE_VIDEO_UHD60=0",
                        "REMOTE_VIDEO_UHD120=0", "REMOTE_VIDEO_QHD=0", "REMOTE_VIDEO_QHD120=0",
                        "REMOTE_VIDEO_QHD1600=0", "REMOTE_VIDEO_QHD1600_120=0")
                    input, err = process.StdinPipe()"""))
            if shape_desktop:
                replace("peer.go", ("settings.SetRemoteIPFilter(peer.allowRemote)",
                        "labTransport(&settings)\n settings.SetRemoteIPFilter(peer.allowRemote)"))
                replace("files.go", ('t.progress = time.Now()', '''t.progress = time.Now()
                if q := f.quality; q != nil && t.state == "sending" {
                    q.mu.Lock()
                    labRoute("pacing", t.acked, q.budget.kbps, time.Since(q.budget.measured).Milliseconds(),
                        q.stableWindows, q.delay.rtt, q.delay.buffer, time.Since(t.backOff).Milliseconds())
                    q.mu.Unlock()
                }'''))
            replace("handoff.go", ("s.challengeHandoff(time.Now())", 'labRoute("commit-probe")\n s.challengeHandoff(time.Now())'),
                    ("r.awaiting = \"\"", 'labRoute("commit-ack")\n r.awaiting = ""'))
            replace("recovery.go", ("s.resume(probe.value)", 'labRoute("reply", s.connected, s.videoBlocked.Load(), s.restarting)\n s.resume(probe.value)'),
                    ('s.pause(time.Now(), "ice-restart")', 'labRoute("restart")\n s.pause(time.Now(), "ice-restart")'),
                    ('s.restarting = false', 's.restarting = false\n labRoute("answer")'),
                    ('s.send(s.controls, s.pendingSync)', 'labRoute("sync")\n s.send(s.controls, s.pendingSync)'),
                    ('s.send(s.controls, "enabled")', 'labRoute("enabled")\n s.send(s.controls, "enabled")'),
                    ('log.Print("Network recovered; sharing continues.")', 'labRoute("resumed")\n log.Print("Network recovered; sharing continues.")'),
                    ('s.suspended = now', 'labRoute("paused",reason)\n s.suspended = now'))
            if "s.lastDrain = time.Now()" in (source / "recovery.go").read_text(encoding="utf-8"):
                replace("recovery.go", ("s.lastDrain = time.Now()", '''s.lastDrain = time.Now()
                    if omitDrain.Swap(false) { labRoute("drain-lost"); return }
                    labRoute("drain")'''))
            replace("displays.go", ("d.clearScale()\n\tif s.input.suspend()", 'labRoute("gate",message)\n d.clearScale()\n\tif s.input.suspend()'),
                    ('d.presented = true', 'labRoute("presented")\n d.presented = true'))
        else:
            changes.append(('func main() {', 'func main() {\n fmt.Println("Remote synthetic link fixture")'))
            changes.append(('allowed := approval.sources(sources)',
                            'labStart("approved")\n allowed := approval.sources(sources)'))
            replace("peer.go", ('settings.SetIncludeLoopbackCandidate', 'labTransport(&settings)\n settings.SetIncludeLoopbackCandidate'))
            replace("media.go", ('\t\t\t\tif err := write(sample); err != nil {',
                                 '\t\t\t\tlabFrame(len(sample.Data),sample.Metadata)\n\t\t\t\tif err := write(sample); err != nil {'),
                    ('if err := process.Start(); err != nil {',
                     'if commands { labStart("encoder-launch") }\n if err := process.Start(); err != nil {'),
                    ('deliver := write', 'if commands { labStart("stream-open") }\n deliver := write'),
                    ('if len(command) > 0 {', 'labQuality(quality,command)\n if len(command) > 0 {'),
                    ('size := binary.LittleEndian.Uint32(fields[:4])',
                     'size := binary.LittleEndian.Uint32(fields[:4]); frameCode.Store(size>>28); size &= 0x0fffffff'))
            steps = [('stamp, err := track.write(sample)',
                      'stamp, err := track.write(sample); if err == nil { labStamp(stamp, sample.Metadata) }')]
            content = (source / "session.go").read_text(encoding="utf-8")
            for line, label in [('negotiated = true', 'answer'), ('case session = <-ready:', 'session-open'),
                                ('case channel = <-controls:', 'input-open'), ('input.start(device)', 'input-start')]:
                if content.count(line) == 1:
                    mark = f'\n labStart("{label}")'
                    if self.profile in ("slowstart", "startgap") and label == "input-start":
                        # Only the synthetic source waits. Heartbeats and the
                        # normal first-frame authorization gate stay live.
                        mark += '\n select {case <-lifetime.Done(): return; case <-time.After(4500*time.Millisecond):}'
                    steps.append((line, line + mark))
            replace("session.go", *steps)
            if (source / "prepare_video.go").exists():
                replace("media.go", ('return child, nil', 'if commands { labStart("encoder-started") }\n return child, nil'))
                replace("prepare_video.go", ('q.prepared = &preparedVideo{', 'labStart("device-ready")\n q.prepared = &preparedVideo{'),
                        ('n, err := p.input.Write(', 'labStart("stream-release")\n n, err := p.input.Write('))
            timing = [("n := len(fb.RecvDeltas)",
                       "n := len(fb.RecvDeltas)\n defer labTrain(m,now,n,int(fb.PacketStatusCount))")]
            if "repair := negotiatedRepair(info)" in (source / "delivery.go").read_text(encoding="utf-8"):
                timing.append(("repair := negotiatedRepair(info)",
                               "repair := negotiatedRepair(info)\n labProtection(info.ClockRate, uint32(info.PayloadType), repair != nil)"
                               + ("\n repair = nil" if self.without_repair and self.profile not in REPAIR_PROFILES else "")))
                timing.append(("_, _ = writer.Write(&p.Header, p.Payload, attrs)",
                               "if _, err := writer.Write(&p.Header, p.Payload, attrs); err == nil {labParity(p.MarshalSize())}"))
            retire = "v.omitted += uint16(remaining)"
            video_steps = []
            if retire in (source / "video_track.go").read_text(encoding="utf-8"):
                video_steps.append((retire, retire + '\n println("lab-retired", now.UnixMilli(), frame.width, remaining)'))
            if self.profile == "scale":
                # Suppress only the first reduced picture, including its
                # retries. Leave the scale notice and return flow intact.
                video_steps.append(("for index, packet := range packets {",
                                    "labScale(frame.width, packets[0].Timestamp)\n for index, packet := range packets {"))
                timing.append(("n, err := writer.Write(h, payload, attrs)",
                               "if labOmitScale(info.ClockRate, h.Timestamp) {return len(payload), nil}\n"
                               "n, err := writer.Write(h, payload, attrs)"))
            if video_steps:
                replace("video_track.go", *video_steps)
            replace("delivery.go", *timing)
            # Keep 0.1.54 baselines measurable across the new load argument.
            quality = (source / "quality.go").read_text(encoding="utf-8")
            feedback = "func (q *videoQuality) adjustIndependent(loss, rtt, buffer, nacks, dropped, load int, automaticResolution, light bool) {"
            if feedback not in quality:
                feedback = feedback.replace("automaticResolution, light", "automaticResolution")
            if feedback in quality:
                replace("quality.go", (feedback, feedback + "\n defer labReceiver(q,loss,rtt,buffer,nacks,dropped,load)"),
                        ("q.lastKeyframe = now", 'q.lastKeyframe = now\n labRefresh(now)'))
            replace("recovery.go", ('s.probes[index] = heartbeatProbe{}',
                                    'fmt.Println("lab-heartbeat", now.UnixMilli(), now.Sub(probe.sent).Milliseconds())\n s.probes[index] = heartbeatProbe{}'),
                    ('s.suspended = now', 's.suspended = now\n fmt.Println("lab-pause", now.UnixMilli(), reason)'),
                    ('s.suspended = time.Time{}', 's.suspended = time.Time{}\n fmt.Println("lab-resume", s.lastReply.UnixMilli())'),
                    ('s.controls = channel', 's.controls = channel\n fmt.Println("lab-grant", time.Now().UnixMilli())'),
                    ('s.healthControl = channel', 's.healthControl = channel\n fmt.Println("lab-hello", now.UnixMilli())'),
                    ('s.send(s.controls, "enabled")',
                     'fmt.Println("lab-enabled", time.Now().UnixMilli())\n s.send(s.controls, "enabled")'),
                    ('func (s *sessionRecovery) challenge(now time.Time) {', '''func (s *sessionRecovery) challenge(now time.Time) {
                        if s.sequence < 10 {
                            fmt.Println("lab-probe", now.UnixMilli(), time.Since(now).Milliseconds(), now.Sub(s.lastReply).Milliseconds())
                        }'''))
            if "case <-tick.C:" in (source / "recovery.go").read_text(encoding="utf-8"):
                replace("recovery.go", ("case <-tick.C:", """case scheduled := <-tick.C:
                        fmt.Println("lab-tick", scheduled.UnixMilli(), time.Since(scheduled).Milliseconds())"""))
            if self.profile == "startgap":
                # Discard the first three heartbeat replies, including
                # duplicates on the reliable channel. Keep ICE available.
                replace("recovery.go", ('for index, probe := range s.probes {', '''
                    if message == "probe/1" || message == "probe/2" || message == "probe/3" {
                        fmt.Println("lab-missed", now.UnixMilli(), message[len(message)-1:])
                        return
                    }
                    for index, probe := range s.probes {'''))
            pause = 'func (s *sessionRecovery) pauseDisplay(message string, now time.Time) bool {'
            display = [(pause, pause + '\n fmt.Println("lab-gate", time.Now().UnixMilli(), message)')]
            if 'func (d *displayState) trackScale(' in (source / "displays.go").read_text(encoding="utf-8"):
                display.extend([('d.scaleMarker = fmt.Sprintf("%08x", stamp)',
                                 'd.scaleMarker = fmt.Sprintf("%08x", stamp)\n fmt.Println("lab-scale", now.UnixMilli(), "sent", d.scaleMarker)'),
                                ('d.confirmScale(marker)',
                                 'fmt.Println("lab-scale", time.Now().UnixMilli(), "seen", marker)\n d.confirmScale(marker)')])
            replace("displays.go", *display)
        if self.profile in REPAIR_PROFILES:
            # Force identical grouping and packet selection for Android,
            # WebView2 and their controls. Only the control omits parity.
            target = "!h.Marker" if self.profile == "parity" else "h.Marker && len(payload) < 960"
            group = "p := repair.packet(h, payload, now, epoch)"
            if self.profile == "tail16":
                # Activate repair for the last 16 real fragments. Only
                # select a marker actually protected by the second mask.
                group = """
                    m.mu.Lock()
                    remaining := m.protection.lastSeq - h.SequenceNumber
                    m.mu.Unlock()
                    var p *rtp.Packet
                    if remaining < 16 {
                        p = repair.packet(h, payload, now, epoch)
                    }"""
                target += " && p.Payload[18]&128 == 0"
            replace("delivery.go", ("n, err := writer.Write(h, payload, attrs)", """
                if repair != nil {
                    """ + group + """
                    blocked := labWithhold(h.Timestamp, h.SequenceNumber, p != nil && """ + target + """)
                    n, err := len(payload), error(nil)
                    if !blocked { n, err = writer.Write(h, payload, attrs) }
                    if p != nil && blocked && """ + ("false" if self.without_repair else "true") + """ {
                        if _, e := writer.Write(&p.Header, p.Payload, attrs); e == nil { labParity(p.MarshalSize()) }
                    }
                    return n,err
                }
                n, err := writer.Write(h, payload, attrs)"""))
        replace("main.go", *changes)
        config = folder / "overlay.json"
        config.write_text(json.dumps({"Replace": overlay}), encoding="utf-8")
        host = folder / "synthetic-host.exe"
        subprocess.run(["go", "build", "-overlay", str(config), "-o", str(host), "./apps/windows-host/lan"],
                       cwd=scripts.parent, timeout=180, check=True)
        return str(host)

    def collect(self, line):
        if line.startswith("lab-"):
            if self.marker is not None and line.startswith("lab-marker "):
                self.marker[0] = int(line.split()[1])
            self.trace.append(line.strip().split())
            return True
        if "Network interrupted" in line or "recovery window expired" in line:
            match = re.search(r"Reason: (heartbeat-timeout|receiver-paused|ice-restart|ice-disconnected|"
                              r"video-transport|route-handoff)\s*$", line)
            reason = match[1] if match else "expired" if "recovery window expired" in line else "unknown"
            self.trace.append(["interrupted", time.time_ns() // 1000000, reason])
        if "Network recovered" in line:
            self.trace.append(["resumed", time.time_ns() // 1000000])
        return False

    def report_repairs(self, sent, presented):
        shown, count, retries = repair_results(self.trace.copy(), sent, presented, self.without_repair)
        print(f"Protected frames presented: {shown}/{count}, retransmissions suppressed: {retries}", flush=True)
        return dict(targets=count, shown=shown, retries=retries, disabled=self.without_repair)

    def await_markers(self, adb, host):
        pid = adb("shell", "pidof", "org.romate.probe").strip()
        if not pid.isdecimal() or self.marker is None:
            raise RuntimeError("Expected one isolated timestamp process")
        deadline = time.monotonic() + 25
        while host.poll() is None and time.monotonic() < deadline:
            start = next((int(row[1]) for row in self.trace if row[0] == "lab-frame"), None)
            if start is not None and time.time_ns() // 1000000 >= start + 3500:
                lines = adb("logcat", "-d", "-b", "main", "--pid=" + pid, "-v", "raw",
                            "RemoteMarker:I", "*:S").splitlines()
                if marker_start_ready(self.trace.copy(), lines):
                    print("Verified two current video callbacks and host input grant.", flush=True)
                    return
            time.sleep(.12)
        raise RuntimeError("input was never granted or decoded RTP timestamps were missing")

    def feedback(self, adb, pid, tapped, start, trace, captured=None):
        if captured is None:
            output = adb("logcat", "-d", "-b", "main", "--pid=" + pid, "-v", "raw", "RemoteMarker:I", "*:S")
            captured = output.splitlines()
        events = [tuple(map(int, row.split())) for row in captured if re.fullmatch(r"[01234567] \d+ \d+", row)]
        startup = [ms for kind, _, ms in events if kind == 5]
        if len(startup) == 1:
            print(f"Answer to first video callback: {startup[0]} ms.", flush=True)
        cursor = [ms for kind, _, ms in events if kind == 6]
        if self.profile == "cursorloss":
            lost = [int(row[1]) for row in self.trace if row[0] == "lab-cursor-lost"]
            print("Isolated cursor drops (elapsed ms):", lost, flush=True)
            if len(lost) != 12 or [(at - 14000) // 4000 for at in lost] != list(range(12)):
                raise RuntimeError("expected exactly one new position omitted per cursor slot")
            if not cursor or len(cursor) > len(tapped):
                raise RuntimeError("invalid cursor sample count")
        if cursor:
            print(f"Click send to cursor acknowledgment: {len(cursor)}/{len(tapped)} matched, "
                  f"P50/P95/P99 {percentiles(cursor)} ms, excluding video.", flush=True)
        pictures = [ms for kind, _, ms in events if kind == 7]
        if pictures:
            exact = sum(code == 1 for kind, code, _ in events if kind == 7)
            print(f"Click send to post-input capture callback: {len(pictures)}/{len(tapped)} matched, "
                  f"{exact} exact, P50/P95/P99 {percentiles(pictures)} ms.", flush=True)
        protection = adb("logcat", "-d", "-b", "main", "--pid=" + pid, "-v", "raw", "RemoteRepair:I", "*:S")
        repairs = [row for row in protection.splitlines() if re.fullmatch(r"\d+ -?\d+ -?\d+ -?\d+", row)]
        if repairs:
            # Some WebView versions return a byte count in the discarded
            # field. Preserve the raw value without interpreting it as loss.
            print("Repair (mask: 1 FEC-FR, 2 SDP, 4 capable; received, raw fecPacketsDiscarded, NACK):",
                  repairs[-1], flush=True)
        stamps = {int(row[1]): int(row[2]) for row in self.trace if row[0] == "lab-stamp"}
        mapped = [stamp in stamps for kind, stamp, _ in events if kind == 4]
        if mapped:
            print(f"WebView presentation timestamps matched {sum(mapped)}/{len(mapped)}.", flush=True)
            for a, b in ((4, 16), (20, 42), (44, 66)):
                sent, widths, gaps = presentation_window(self.trace.copy(), events, start + a*1000, start + b*1000)
                print(f"Video callbacks seconds {a}-{b}: {sum(widths.values())}/{sent} sent, "
                      f"by width {widths}, gaps P50/P95/P99 {percentiles(gaps)} ms, "
                      f"max {max(gaps, default=0)} ms, above 100 ms {sum(g > 100 for g in gaps)}.", flush=True)
            for row in self.trace.copy():
                if row[0] == "lab-collapse":
                    begin = int(row[1])
                    sent, widths, gaps = presentation_window(self.trace.copy(), events, begin, begin + 4000,
                                                             include_previous=True)
                    print(f"Video callbacks first 4 s after cliff: {sum(widths.values())}/{sent} sent, "
                          f"by width {widths}, largest gap including transition {max(gaps, default=None)} ms.", flush=True)
        if self.profile == "scale":
            stamps_lost = {int(row[1]) for row in self.trace if row[0] == "lab-scale-lost"}
            marked = {int(row[3], 16) for row in self.trace if row[0] == "lab-scale" and row[2] == "sent"}
            seen_stamps = {stamp for kind, stamp, _ in events if kind == 4}
            if len(stamps_lost) != 1 or not stamps_lost.issubset(marked) or stamps_lost.intersection(seen_stamps):
                raise RuntimeError("expected one missing, marked automatic scale picture")
            print("Omitted first scale picture packets including retries:",
                  sum(row[0] == "lab-scale-lost" for row in self.trace), flush=True)
        if self.profile in REPAIR_PROFILES:
            self.report_repairs(stamps, (stamp for kind, stamp, _ in events if kind == 4))
        overhead = [round(us / 1000, 2) for kind, _, us in events if kind == 3]
        if overhead:
            print("Cumulative sampling cost per response P50/P95/P99", percentiles(overhead), "ms.", flush=True)
        down, seen, replies, constrained, pending = [], False, [], [], {}
        details = []
        last = None
        for kind, code, sample in events:
            if kind == 4:
                if code not in stamps:
                    continue
                seen = True
                code = stamps[code]
                if code == last:
                    continue
                last = code
                if code not in pending:
                    continue
                kind, sample = 1, sample - pending[code][1]
                if sample < 0 or sample >= 8000:
                    continue
            if kind == 0:
                pending[code] = len(down), sample
                down.append(code)
            elif kind == 1 and code in pending:
                i, _ = pending.pop(code)
                replies.append(sample)
                if (trace or self.profile == "roam") and i < len(tapped):
                    details.append((tapped[i] - start, sample))
                if i < len(tapped) and start + 16000 <= tapped[i] < start + 42000:
                    constrained.append(sample)
            elif kind == 2:
                seen = True
        print(f"Touch to decoded marker: {len(replies)}/{len(down)} responses, "
              f"P50/P95/P99 {percentiles(replies)} ms, seconds 16-42 n={len(constrained)} "
              f"{percentiles(constrained)} ms.", flush=True)
        if trace:
            print("Matched taps (elapsed ms, feedback ms):", details, flush=True)
        if self.profile == "roam":
            # Separate the repeated constrained periods from the uncongested
            # intervals. The last cycle can be incomplete in a soak run.
            for lower, upper, name in ((16000, 42000, "slow"), (58000, 68000, "burst")):
                sent = sum(lower <= (at - start) % 90000 < upper for at in tapped)
                received = [delay for at, delay in details if lower <= at % 90000 < upper]
                print(f"All roam {name} windows: {len(received)}/{sent} replies, "
                      f"feedback P50/P95/P99 {percentiles(received)} ms.", flush=True)
        expected = [1 + (5 * i % 14) for i in range(len(tapped))]
        if not seen or down != expected or not replies:
            raise RuntimeError(f"invalid feedback marker sequence: {len(down)} pointers for {len(tapped)} taps, "
                               f"first codes={down[:8]}, marker detected={seen}")
        if len(replies) < .90 * len(tapped):
            raise RuntimeError("fewer than 90 percent of taps had a distinct decoded marker")

    def exercise(self, adb, host, nodes, pattern, seconds=70, trace=False, adb_device=None):
        pid = adb("shell", "pidof", "org.romate.probe").strip() if self.marker is not None else ""
        if self.marker is not None and not pid.isdecimal():
            raise RuntimeError("Expected a single isolated feedback process")
        sizes = re.findall(r"(\d+)x(\d+)", adb("shell", "wm", "size"))
        width, height = map(int, sizes[-1])
        start = int(next(row[1] for row in self.trace if row[0] == "lab-frame"))
        tapped, decoded = [], []
        done = threading.Event()

        def watch():
            # The marker verifies decoder progress. Avoid accessibility sweeps
            # while collecting touch-to-frame latency.
            if self.marker is not None:
                return
            while not done.is_set():
                try:
                    for node in nodes():
                        match = pattern.search(node.get("text", ""))
                        if match:
                            decoded.append((time.time_ns() // 1000000, *map(int, match.groups())))
                            break
                except Exception:
                    # The emulator can return an incomplete accessibility tree during resize.
                    pass
                done.wait(1)

        # A long session can overwrite the first markers in logcat. Drain
        # only this disposable process's numeric marker tag while it runs.
        capture, captured = None, None
        if self.marker is not None and seconds > 150:
            if not adb_device or not pid.isdecimal():
                raise RuntimeError("Expected a single isolated feedback process")
            captured = []
            capture = subprocess.Popen([*adb_device, "logcat", "-b", "main", "--pid=" + pid,
                                        "-v", "raw", "RemoteMarker:I", "*:S"], stdout=subprocess.PIPE,
                                       encoding="utf8", errors="replace")

            def collect_markers():
                for row in capture.stdout:
                    if len(captured) < 200000 and re.fullmatch(r"[01234567] \d{1,10} \d{1,15}\s*", row):
                        captured.append(row.strip())

            reader = threading.Thread(target=collect_markers, daemon=True)
            reader.start()
        watcher = threading.Thread(target=watch, daemon=True)
        watcher.start()
        try:
            while time.time_ns() // 1000000 - start < seconds * 1000 and host.poll() is None:
                # Never ask for stale actions to be replayed during a deliberate outage.
                if self.profile in ("outage", "blackout") and time.time_ns() // 1000000 - start >= 20200 and (
                        not any(x[0] == "resumed" for x in self.trace)
                        or time.time_ns() // 1000000 - next(x[1] for x in self.trace if x[0] == "resumed") < 2000):
                    time.sleep(.1)
                    continue
                x = width // 2
                if self.marker is not None:
                    x = width * (3 + 2 * (5 * len(tapped) % 14)) // 32
                tapped.append(time.time_ns() // 1000000)
                adb("shell", "input", "tap", str(x), str(height // 2))
                time.sleep(0.65)
            if self.marker is not None:
                time.sleep(1.5)
        finally:
            done.set()
            watcher.join(32)
            if capture is not None:
                stopped = capture.poll() is not None
                if not stopped:
                    capture.terminate()
                capture.wait(timeout=6)
                reader.join(6)
                capture.stdout.close()
                if stopped or reader.is_alive() or not captured or len(captured) >= 200000:
                    raise RuntimeError("Incomplete long-session marker capture")
        if watcher.is_alive():
            raise RuntimeError("accessibility polling did not finish")
        events = self.trace.copy()
        rows = lambda key: [row for row in events if row[0] == key]
        downs = [int(row[1]) for row in rows("lab-button") if row[2:] == ["0", "true"]]
        ups = [int(row[1]) for row in rows("lab-button") if row[2:] == ["0", "false"]]
        queue = [int(row[2]) for row in rows("lab-queue") if start + 16000 <= int(row[1]) < start + 42000]
        drops = max(int(row[4]) for row in rows("lab-queue"))
        rtt = [int(row[2]) for row in rows("lab-heartbeat")]
        during = [row for row in decoded if start + 16000 <= row[0] < start + 42000]
        after = [row for row in decoded if row[0] >= start + 42000]
        interruptions = len(rows("interrupted"))
        heartbeats = sorted(int(row[1]) - start for row in rows("lab-heartbeat"))
        if trace or interruptions:
            print("Host recovery events (elapsed ms, reason):",
                  [(row[0], int(row[1]) - start, *row[2:]) for row in events if row[0] in
                   ("lab-hello", "lab-grant", "lab-enabled", "lab-pause", "lab-resume", "interrupted", "resumed")], flush=True)
            print("Host timer ticks (scheduled ms, wakeup delay):",
                  [(int(row[1]) - start, int(row[2])) for row in rows("lab-tick")[:10]], flush=True)
            print("Host probes (ms, delay to challenge, time since reply):",
                  [(int(row[1]) - start, int(row[2]), int(row[3])) for row in rows("lab-probe")], flush=True)
            print("Host early heartbeat replies (ms), gaps > 1500 ms (from, to):",
                  [ms for ms in heartbeats if ms < 3500],
                  [(a, b) for a, b in zip(heartbeats, heartbeats[1:]) if b - a > 1500], flush=True)
        if self.profile in ("slowstart", "startgap"):
            began = [int(row[2]) - start for row in rows("lab-start") if row[1] == "input-start"]
            grants, enabled = rows("lab-grant"), rows("lab-enabled")
            if (len(began) != 1 or began[0] > -4450 or len(grants) != 1 or len(enabled) != 1
                    or not start <= int(grants[0][1]) <= int(enabled[0][1])):
                raise RuntimeError("missing startup delay or first-frame grant")
            steps = [row[1] for row in rows("lab-start")]
            if steps != ["approved", "encoder-launch", "encoder-started", "device-ready", "answer",
                         "session-open", "input-open", "input-start", "stream-release", "stream-open"]:
                raise RuntimeError("expected a single prepared device, released only after the channels opened")
            if self.profile == "slowstart" and sum(ms < 0 for ms in heartbeats) < 3:
                raise RuntimeError("missing early heartbeats")
        if self.profile in ("bucket", "cleanbucket"):
            exhausted = rows("lab-bucket")
            if not exhausted or not drops:
                raise RuntimeError("the synthetic burst allowance was never exhausted")
            print(f"Policer dropped media during {len(exhausted)} one-second windows.", flush=True)
        if self.profile in ("loss1", "loss8"):
            losses = {int(r[1]): int(r[2]) for r in rows("lab-loss")}
            peaks = sorted(s for s, loss in losses.items() if loss == 179)
            print("Random drops in seconds:", sorted(losses), "peak seconds:", peaks, flush=True)
            if peaks != [24, 36] or 40 not in losses.values():
                raise RuntimeError("missing random or peak loss evidence")
        if self.profile == "ackgap":
            gaps = [int(row[1]) for row in rows("lab-gap")]
            print("Isolated return drops (elapsed ms):", gaps, flush=True)
            if len(gaps) != 12:
                raise RuntimeError("missing isolated return-path drops")
        if self.profile in ("blackout", "duplex", "return", "roam", "ackgap"):
            upstream = rows("lab-return")
            if not upstream or max(int(row[3]) for row in upstream) < 100:
                raise RuntimeError("Missing return-path evidence")
            waits = [int(row[2]) for row in upstream if start + 16000 <= int(row[1]) < start + 42000]
            print(f"Return path: {max(int(r[3]) for r in upstream)} delivered, "
                  f"{max(int(r[4]) for r in upstream)} dropped, "
                  f"seconds 16-42 queue P50/P95/P99 {percentiles(waits)} ms.", flush=True)
        parity = rows("lab-parity")
        protection = "forced" if self.profile in REPAIR_PROFILES else "automatic"
        print("FlexFEC: negotiated", any(row[1] == "true" for row in rows("lab-protection")),
              "disabled" if self.without_repair else protection, "packets", len(parity),
              "RTP bytes", sum(int(p[2]) for p in parity), flush=True)
        if self.profile in ("edge", "wideedge", "fastedge"):
            trigger = rows("lab-collapse")
            if len(trigger) != 1:
                raise RuntimeError("No large picture available to trigger the configured mid-frame cliff")
            began = int(trigger[0][1])
            waits = [int(row[2]) for row in rows("lab-queue") if began <= int(row[1]) < began + 4000]
            if not waits or not start + 16000 <= began <= start + 38000:
                raise RuntimeError("No full four-second sample after the mid-frame cliff")
            print(f"Mid-frame cliff at {(began - start) / 1000:.3f}s, "
                  f"source bytes {trigger[0][2]}, prefix {trigger[0][3]} bytes, "
                  f"first 4 s queue P50/P95/P99 {percentiles(waits)} ms, peak {max(waits)} ms.", flush=True)
        if trace:
            print("Host startup relative to first encoded frame (ms):",
                  [(row[1], int(row[2]) - start) for row in rows("lab-start")])
            print("Scale events (elapsed ms, event, RTP):", [(int(row[1]) - start, *row[2:]) for row in rows("lab-scale")])
            print("Refresh requested (elapsed ms):", [int(row[1]) - start for row in rows("lab-refresh")])
            print("Retired pictures (elapsed ms, width, remaining packets):",
                  [(int(row[1]) - start, int(row[2]), int(row[3])) for row in rows("lab-retired")])
            print("Decoder: second loss rttMs bufferMs nacks dropped load encoderLimited rate fps resolution")
            for row in rows("lab-receiver"):
                print("Decoder:", (int(row[1]) - start) // 1000, *row[2:])
            print("Feedback (elapsed ms, received, reported, estimate, pace, age, train age, in-flight bytes):",
                  [tuple(map(int, row[1:])) for row in rows("lab-train")])
            print("Trace: second frames totalBytes maxFrame width peakQueueMs cumulativeDrops "
                  "estKbps paceKbps capKbps commandHex")
            bins = {}
            for row in events:
                if row[0] in ("lab-frame", "lab-queue", "lab-quality"):
                    bins.setdefault((int(row[1])-start)//1000, []).append(row)
            for second, samples in sorted(bins.items()):
                frames = [row for row in samples if row[0] == "lab-frame"]
                sizes = [int(row[4]) for row in frames]
                queues = [row for row in samples if row[0] == "lab-queue"]
                quality = [row for row in samples if row[0] == "lab-quality"]
                print("Trace:", second, len(frames), sum(sizes), max(sizes, default=0), frames[-1][2] if frames else "-",
                      max((int(row[2]) for row in queues), default=0), queues[-1][4] if queues else "-",
                      " ".join(quality[-1][2:5]) if quality else "- - -",
                      ",".join(row[5] for row in quality if len(row) > 5))
        full = max(int(row[2]) for row in rows("lab-frame"))
        resumed = next(((int(row[1]) - start - 42000) / 1000 for row in rows("lab-frame")
                        if int(row[1]) >= start + 42000 and int(row[2]) == full), None)
        if resumed is not None:
            print(f"First source frame at max observed width {full} after second 42: {resumed:.2f} s.", flush=True)
        print(f"Profile {self.profile}: {len(tapped)} taps, {len(downs)} downs, {len(ups)} ups, "
              f"{interruptions} interruptions, {drops} emulated UDP drops, "
              f"P50/P95/P99 outbound queue {percentiles(queue)} ms, heartbeat RTT {percentiles(rtt)} ms.", flush=True)
        print("Display gates (seconds):", [(round((int(x[1])-start)/1000, 3), x[2]) for x in rows("lab-gate")])
        print("Source size changes (seconds, width):", [(round((int(b[1])-start)/1000, 3), int(b[2]))
              for a, b in zip(rows("lab-frame"), rows("lab-frame")[1:]) if a[2] != b[2]])
        print("Decoded [seconds, width, height, frames]:", [(round((t-start)/1000, 1), w, h, n)
                                                            for t, w, h, n in decoded], flush=True)
        if trace:
            if self.marker is not None:
                codes = [int(row[1]) for row in rows("lab-marker")]
                matched = match_host_taps(tapped, downs, ups, codes)
                print("Unmatched host taps (elapsed ms):", [t - start for i, t in enumerate(tapped) if i not in matched])
            else:
                matched = dict(enumerate(zip(downs, ups)))
            print("Input at host (tap elapsed ms, ADB to down ms, ADB to up ms):",
                  [(tapped[i] - start, down - tapped[i], up - tapped[i]) for i, (down, up) in matched.items() if i < len(tapped)],
                  flush=True)
        if self.marker is not None:
            self.feedback(adb, pid, tapped, start, trace, captured)
        if not queue or not rtt or (self.marker is None and (
                len(during) < 2 or during[-1][3] <= during[0][3] or not after or after[-1][3] <= during[-1][3])):
            raise RuntimeError("no continuous decoder, transport or heartbeat evidence")
        if self.profile in ("outage", "blackout"):
            if interruptions != 1 or len(rows("resumed")) != 1:
                raise RuntimeError("did not recover once from the deliberate interruption")
            recovery = rows("resumed")[0][1] - start - 25500
            print(f"Host recovery after the simulated outage: {recovery} ms.", flush=True)
            if recovery < 0 or recovery > 10000 or not downs or downs[-1] < start + 42000:
                raise RuntimeError("input failed to resume on the recovered path")
        elif self.profile == "startgap":
            pauses, resumes = rows("lab-pause"), rows("lab-resume")
            if (interruptions != 1 or len(rows("resumed")) != 1 or len(pauses) != 1 or len(resumes) != 1
                    or pauses[0][2] != "heartbeat-timeout" or {row[2] for row in rows("lab-missed")} != {"1", "2", "3"}
                    or not int(pauses[0][1]) < int(resumes[0][1]) < start
                    or not heartbeats or heartbeats[0] != int(resumes[0][1]) - start):
                raise RuntimeError("expected one startup timeout and a fresh reply before the first frame")
        elif interruptions:
            raise RuntimeError("input or weak transport interrupted sharing")
        if host.poll() is not None:
            raise RuntimeError("host stopped sharing")
        if len(downs) != len(tapped) or len(downs) != len(ups) or len(tapped) < 32:
            raise RuntimeError("missing or repeated click in the simulated input sink")
        if self.marker is not None and [int(row[1]) for row in rows("lab-marker")] != [
                1 + (5 * i % 14) for i in range(len(tapped))]:
            raise RuntimeError("the input sink received the wrong tap coordinates")
        latencies = [down - tap for tap, down, up in zip(tapped, downs, ups) if tap <= down <= up]
        ordered = [row[2:] for row in rows("lab-button")]
        if len(latencies) != len(tapped) or ordered != [["0", "true"], ["0", "false"]] * len(tapped):
            raise RuntimeError("out-of-order press/release")
        held = [up - down for down, up in zip(downs, ups)]
        print(f"Mock button held P50/P95/P99 {percentiles(held)} ms, max {max(held)} ms.", flush=True)
        print(f"ADB dispatch to mock press including ADB overhead P50/P95/P99 {percentiles(latencies)} ms.", flush=True)
        print("ADB dispatch to mock release including ADB overhead P50/P95/P99",
              percentiles([up - tap for up, tap in zip(ups, tapped)]), "ms.", flush=True)
