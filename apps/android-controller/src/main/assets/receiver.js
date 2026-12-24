const screenVideo = document.querySelector('video');
let session;
const clipboardLimit = 1000;
const clipboardEpochLength = 16;
const heartbeatDeadline = 3200;
const restartAfterOutage = 1500;

window.stopReceiver = function () {
    const previous = session;
    session = null;
    if (previous) {
        previous.gathering?.abort();
        clearTimeout(previous.relayTimer);
        clearDisplayBoundary(previous);
        cancelFrameSample(previous);
        previous.input.close();
        previous.files.close();
        clearInterval(previous.metrics);
        clearInterval(previous.monitor);
        if (previous.control.readyState === 'open') {
            // 允许可靠通道发送停止消息。视频立即从页面移除。
            sendSession(previous.control, 'stop');
            setTimeout(() => previous.peer.close(), 100);
        } else {
            previous.peer.close();
        }
    }
    screenVideo.muted = true;
    screenVideo.srcObject = null;
};

window.receiverFileCommand = function (id, message) {
    return session?.id === id && session.files.command(message);
};

window.receiverFilePicker = function (id, open) {
    const receiver = session;
    if (receiver?.id !== id || !receiver.files.epoch || receiver.recovering) return false;
    const command = open ? 'file-picker' : 'file-picker-end';
    if (!sendSession(receiver.control, command)) return false;
    receiver.files.picking = open;
    receiver.lastProbe = performance.now();
    return true;
};

window.setReceiverAudio = function (id, enabled) {
    const receiver = session;
    if (receiver?.id !== id || !receiver.audioReady) return;
    receiver.autoRouteAudio = false;
    if (receiver.playAudio === enabled) return;
    receiver.playAudio = enabled;
    updatePlayout(receiver);
    receiver.audioLogged = false;
    screenVideo.muted = !enabled || Boolean(receiver.recovering);
    if (receiver.audioOnDemand) {
        receiver.audioSequence++;
        sendAudioRequest(receiver);
    }
};

window.receiverPhysicalMouse = function (id) {
    if (session?.id === id) session.input.physicalMouse();
};

window.receiverMouseHover = function (id, x, y) {
    if (session?.id === id) session.input.mouseHover(x, y);
};

window.setReceiverLocalControl = function (id, enabled, directTouch) {
    if (session?.id !== id || typeof enabled !== 'boolean') return;
    session.input.useLocalControl(enabled, directTouch);
    updatePlayout(session);
};

window.setReceiverPrivacy = function (id, enabled) {
    const receiver = session;
    return receiver?.id === id && !receiver.recovering && !receiver.displayWaiting &&
        receiver.input.setPrivacy(enabled);
};

function updatePlayout(receiver) {
    const sample = receiver.playoutSample;
    // Distance alone need not add a second, receiver-side delay. On a longer
    // direct route retain up to 100 ms for playout, only with clean delivery.
    const measured = Number.isFinite(sample?.rttMs) && Number.isFinite(sample.jitterMs);
    // Do not refill the jitter buffer when a single clean sample straddles
    // the threshold. A path change also clears the recent minimum.
    const retain = receiver.playoutMode === 'av' && Number.isFinite(sample?.recentMinRttMs) &&
        sample.recentMinRttMs <= 250;
    const bounded = measured && sample.rttMs <= (retain ? 320 : 250) && sample.lossPercent === 0 &&
        Number.isFinite(sample.nacksPerSecond) && sample.nacksPerSecond <= 2 &&
        Number.isFinite(sample.bufferMs) && sample.jitterMs <= 70;
    const fast = measured && sample.rttMs <= 80 && sample.jitterMs <= 20;
    const healthy = sample?.path === 'direct' && sample.protocol === 'udp' && sample.decodedFps > 0 &&
        (fast || bounded) &&
        sample.lossPercent !== null && sample.lossPercent <= 0.5 &&
        !(sample.nacksPerSecond >= 20 && sample.bufferMs >= 30 ||
            sample.nacksPerSecond >= 40 && sample.bufferMs >= 15);
    // Keep fast startup on a clean LAN. After pressure, require two fresh healthy
    // samples. Audio and input callbacks may revisit the same stats object.
    if (!healthy && (sample?.decodedFps != null || receiver.playoutRecoveryWindows)) {
        receiver.playoutRecoveryWindows = 2;
    } else if (healthy && receiver.playoutRecoveryWindows && sample !== receiver.lastPlayoutSample) {
        receiver.playoutRecoveryWindows--;
    }
    receiver.lastPlayoutSample = sample;
    let mode = 'auto';
    if (healthy && !receiver.playoutRecoveryWindows && receiver.input.active && !receiver.recovering)
        mode = receiver.playAudio || !fast ? 'av' : 'fast';
    const target = mode === 'auto' ? null : 0;
    for (const track of receiver.peer.getReceivers()) {
        // Older Chromium versions expose the preference in seconds. Both accept zero and null.
        const property = 'jitterBufferTarget' in track ? 'jitterBufferTarget' : 'playoutDelayHint';
        try {
            if (property in track && track[property] !== target) track[property] = target;
        } catch {
            // A partially implemented hint must not block ontrack, input or telemetry.
        }
    }
    if (mode !== (receiver.playoutMode ?? 'auto') && sendSession(receiver.control, 'playout/' + mode)) {
        receiver.playoutMode = mode;
    }
}

window.setReceiverMouseMapping = function (id, swapped) {
    if (session?.id === id && typeof swapped === 'boolean') session.input.mapButtons(swapped);
};

window.receiverInputTool = function (id, tool) {
    return session?.id === id && session.input.useTool(tool);
};

window.setReceiverQuality = function (id, mode) {
    const receiver = session;
    if (receiver?.id !== id || !receiver.qualityMode || mode.length !== 1 ||
        !('a012' + receiver.qualityTiers).includes(mode)) return;
    if (receiver.qualityMode === mode && !receiver.pendingQuality) return;
    receiver.pendingQuality = { mode, sentAt: -Infinity };
    sendQualityRequest(receiver);
};

window.setReceiverVideoSetting = function (id, setting, value) {
    const receiver = session;
    if (receiver?.id !== id || !receiver.videoSettings || !['rate', 'fps'].includes(setting) ||
        typeof value !== 'string' || value.length !== 1 || !('a012' + receiver.qualityTiers).includes(value)) return;
    const selected = receiver.pendingQuality ?? receiver.videoSettings;
    if (selected[setting] === value) return;
    receiver.pendingQuality = { rate: selected.rate, fps: selected.fps, [setting]: value, sentAt: -Infinity };
    sendQualityRequest(receiver);
};

window.setReceiverVideoPreset = function (id, maximum) {
    const receiver = session;
    if (receiver?.id !== id || !receiver.videoSettings || receiver.recovering ||
        receiver.displayWaiting || typeof maximum !== 'boolean') return;
    // Tier 3 is 120 fps; tier 4 is 60 fps. Set both in one acknowledged
    // settings request so a late response cannot undo half of a preset.
    const tier = !maximum ? 'a' : receiver.qualityTiers.includes('3') ? '3' :
        receiver.qualityTiers.includes('4') ? '4' : '2';
    receiver.pendingQuality = { rate: tier, fps: tier, sentAt: -Infinity };
    if (receiver.resolutionMode) {
        receiver.pendingResolution = { value: maximum ? '2' : 'a', sentAt: -Infinity };
    }
    sendQualityRequest(receiver);
};

window.setReceiverResolution = function (id, value) {
    const receiver = session;
    if (receiver?.id !== id || !receiver.resolutionMode || !/^[a012]$/.test(value) ||
        (receiver.pendingResolution?.value ?? receiver.resolutionMode) === value) return;
    receiver.pendingResolution = { value, sentAt: -Infinity };
    sendQualityRequest(receiver);
};

window.selectReceiverDisplay = function (id, name) {
    const receiver = session;
    if (receiver?.id === id && receiver.displays.includes(name) &&
        !receiver.displayWaiting && !receiver.recovering && receiver.displayActive !== name) {
        sendSession(receiver.control, 'display/set/' + name);
    }
};

function retryDisplaySeen(receiver) {
    if (receiver.presentedBoundary && sendSession(receiver.control, 'display/seen/' + receiver.presentedBoundary)) {
        receiver.presentedBoundary = null;
    }
}

function clearDisplayBoundary(receiver) {
    if (receiver.frameCallback != null) screenVideo.cancelVideoFrameCallback(receiver.frameCallback);
    receiver.frameCallback = null;
    receiver.displayBoundary = null;
    receiver.presentedBoundary = null;
}

function handleDisplayMessage(receiver, data) {
    if (['display/wait', 'display/recover', 'display/resize'].includes(data)) {
        clearDisplayBoundary(receiver);
        receiver.displayWaiting = true;
        receiver.input.display(false);
        RomateLink.switchingDisplay(receiver.id, data.slice('display/'.length));
        return;
    }
    if (data.startsWith('display/list/')) {
        const [, , active, ...rows] = data.split('/');
        if (rows.length === 0 || rows.length > 16 ||
            rows.some(row => !/^DISPLAY[0-9]{1,4},[0-9]{1,5},[0-9]{1,5},(?:true|false)$/.test(row))) return;
        const devices = rows.map(row => row.split(',')[0]);
        if (!devices.includes(active)) return;
        clearDisplayBoundary(receiver);
        receiver.displays = devices;
        receiver.displayActive = active;
        receiver.displayWaiting = false;
        receiver.input.display(true);
        RomateLink.updateDisplays(receiver.id, active, rows.join('/'));
        return;
    }
    const frame = /^display\/frame\/([a-f0-9]{8})$/.exec(data);
    if (!frame || !receiver.displayWaiting) return;
    clearDisplayBoundary(receiver);
    receiver.displayBoundary = frame[1];
    const boundary = Number.parseInt(frame[1], 16);
    const waitForFrame = (_, metadata) => {
        if (session !== receiver || receiver.displayBoundary !== frame[1]) return;
        const timestamp = metadata.rtpTimestamp;
        if (Number.isInteger(timestamp) && ((timestamp - boundary) >>> 0) < 0x80000000) {
            receiver.frameCallback = null;
            receiver.presentedBoundary = frame[1];
            retryDisplaySeen(receiver);
            return;
        }
        receiver.frameCallback = screenVideo.requestVideoFrameCallback(waitForFrame);
    };
    receiver.frameCallback = screenVideo.requestVideoFrameCallback(waitForFrame);
}

function sendQualityRequest(receiver) {
    if (receiver.recovering || receiver.peer.connectionState !== 'connected') return;
    const now = performance.now();
    const resolution = receiver.pendingResolution;
    if (resolution && !receiver.displayWaiting && now - resolution.sentAt >= 1000 &&
        sendSession(receiver.control, 'quality/resolution/' + resolution.value)) {
        resolution.sentAt = now;
    }
    const pending = receiver.pendingQuality;
    if (!pending) return;
    const command = receiver.videoSettings ? 'quality/settings/' + pending.rate + '/' + pending.fps : 'quality/set/' + pending.mode;
    if (now - pending.sentAt >= 1000 && sendSession(receiver.control, command)) {
        pending.sentAt = now;
    }
}

window.sendReceiverClipboard = function (id, epoch, text) {
    const receiver = session;
    if (receiver?.id !== id || receiver.clipboardEpoch !== epoch || !epoch ||
        receiver.recovering || receiver.peer.connectionState !== 'connected' ||
        text.includes('\0') || receiver.clipboard.readyState !== 'open' ||
        receiver.clipboard.bufferedAmount > clipboardLimit + clipboardEpochLength ||
        performance.now() - receiver.lastClipboardSend < 250) return false;
    const payload = new TextEncoder().encode(epoch + text);
    if (payload.length <= clipboardEpochLength || payload.length > clipboardLimit + clipboardEpochLength) return false;
    try {
        receiver.clipboard.send(payload);
        receiver.lastClipboardSend = performance.now();
        return true;
    } catch {
        return false;
    }
};

window.setReceiverClipboardPreference = function (id, enabled) {
    if (session?.id !== id || typeof enabled !== 'boolean') return;
    session.clipboardWanted = enabled;
    announceClipboardPreference(session);
};

function announceClipboardPreference(receiver) {
    if (!receiver.clipboardEpoch || receiver.recovering || receiver.clipboardWanted === undefined) return;
    const mode = 'sync/' + receiver.clipboardEpoch + '/' + (receiver.clipboardWanted ? '1' : '0');
    if (receiver.clipboardSent !== mode && sendSession(receiver.clipboard, mode)) receiver.clipboardSent = mode;
}

function clearReceiverClipboard(receiver) {
    if (receiver.clipboardEpoch) receiver.previousClipboardEpoch = receiver.clipboardEpoch;
    receiver.clipboardEpoch = '';
    receiver.clipboardSent = '';
    RomateLink.clipboardState(receiver.id, '');
}

function handleClipboardMessage(receiver, data) {
    if (session !== receiver) return;
    if (typeof data === 'string') {
        const ready = /^ready\/([a-f0-9]{16})$/.exec(data);
        if (ready && ready[1] !== receiver.previousClipboardEpoch) {
            receiver.clipboardEpoch = ready[1];
            receiver.lastClipboardReceive = receiver.lastClipboardSend = -Infinity;
            if (!receiver.recovering) RomateLink.clipboardState(receiver.id, ready[1]);
            announceClipboardPreference(receiver);
        } else if (receiver.clipboardEpoch && data === 'sync/' + receiver.clipboardEpoch + '/1') {
            RomateLink.clipboardSyncFromPeer(receiver.id, receiver.clipboardEpoch, true);
        } else if (receiver.clipboardEpoch && data === 'sync/' + receiver.clipboardEpoch + '/0') {
            RomateLink.clipboardSyncFromPeer(receiver.id, receiver.clipboardEpoch, false);
        } else if (data === 'paused/' + receiver.clipboardEpoch) {
            clearReceiverClipboard(receiver);
        }
        return;
    }
    const now = performance.now();
    if (!receiver.clipboardEpoch || receiver.recovering || receiver.peer.connectionState !== 'connected' ||
        !(data instanceof ArrayBuffer) || data.byteLength <= clipboardEpochLength ||
        data.byteLength > clipboardLimit + clipboardEpochLength || now - receiver.lastClipboardReceive < 250) return;
    const decode = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true });
    try {
        if (decode.decode(data.slice(0, clipboardEpochLength)) !== receiver.clipboardEpoch) return;
        const text = decode.decode(data.slice(clipboardEpochLength));
        if (text.includes('\0')) return;
        receiver.lastClipboardReceive = now;
        RomateLink.clipboardText(receiver.id, receiver.clipboardEpoch, text);
    } catch {
        // The peer sent an invalid UTF-8 text frame.
    }
}

function sendAudioRequest(receiver) {
    if (receiver.audioSequence === receiver.sentAudioSequence) return;
    const action = receiver.playAudio ? 'on' : 'off';
    if (sendSession(receiver.control, `audio/${action}/${receiver.audioSequence}`)) {
        receiver.sentAudioSequence = receiver.audioSequence;
    }
}

function handleAudioMessage(receiver, message) {
    if (message === 'audio/route/1' && receiver.audioOnDemand && receiver.autoRouteAudio) {
        receiver.autoRouteAudio = false;
        window.setReceiverAudio(receiver.id, true);
        RomateLink.report(receiver.id, 'audio-enabled');
        return;
    }
    if (message === 'audio/1') {
        receiver.audioOnDemand = true;
        receiver.audioReady = true;
        RomateLink.report(receiver.id, 'audio-ready');
        return;
    }
    const response = /^audio\/(stopped|failed)\/([1-9]\d{0,9})$/.exec(message);
    if (!receiver.audioOnDemand || !response || Number(response[2]) !== receiver.audioSequence) return;
    if (response[1] === 'stopped' && !receiver.playAudio) {
        RomateLink.report(receiver.id, 'audio-stopped');
    } else if (response[1] === 'failed' && receiver.playAudio) {
        receiver.playAudio = false;
        screenVideo.muted = true;
        RomateLink.report(receiver.id, 'audio-failed');
    }
}

function reportAudio(receiver, inbound) {
    if (!(inbound?.totalSamplesReceived > 0)) return;
    if (!receiver.audioReady) {
        receiver.audioReady = true;
        RomateLink.report(receiver.id, 'audio-ready');
    }
    const energy = inbound.totalAudioEnergy ?? 0;
    if (!receiver.audioLogged && !screenVideo.muted && !screenVideo.paused &&
        screenVideo.currentTime > 0 && energy - receiver.audioEnergy > 0.0001) {
        receiver.audioLogged = true;
        RomateLink.report(receiver.id, 'audio-playback');
    }
    receiver.audioEnergy = energy;
}

class NoCandidatesError extends Error {}

function localOffer(peer, deadlineMs, signal) {
    return new Promise((resolve, reject) => {
        const configuration = peer.getConfiguration();
        const relayOnly = configuration.iceTransportPolicy === 'relay';
        const urls = configuration.iceServers.flatMap(server => server.urls);
        const wantsRelay = urls.some(url => /^turns?:/i.test(url));
        const wantsReflexive = urls.some(url => /^stuns?:/i.test(url));
        const start = performance.now();
        let finishAt = start + deadlineMs;
        let settle;
        function cleanup() {
            clearTimeout(timer);
            clearTimeout(settle);
            signal?.removeEventListener('abort', cancel);
            peer.removeEventListener('icegatheringstatechange', gathered);
            peer.removeEventListener('icecandidate', gathered);
        }
        function cancel() {
            cleanup();
            reject(new Error('ICE gathering canceled'));
        }
        function candidates() {
            // Pion uses UDP candidates. TURN over TCP/TLS still yields a UDP relay candidate.
            const sdp = peer.localDescription?.sdp ?? '';
            const kinds = new Set(Array.from(sdp.matchAll(
                /^a=candidate:\S+ 1 udp \d+ \S+ \d+ typ (host|srflx|prflx|relay)\b/gim), m => m[1].toLowerCase()));
            const mapped = kinds.has('srflx') || kinds.has('prflx');
            const relay = kinds.has('relay');
            return { mapped, relay, usable: relayOnly ? relay : kinds.size > 0,
                ready: relayOnly ? relay : (mapped || (!wantsReflexive && kinds.has('host'))) && (!wantsRelay || relay) };
        }
        function useCandidates() {
            cleanup();
            if (!candidates().usable) {
                const reason = peer.iceGatheringState === 'complete' ? '不可用' : '收集超时';
                reject(new NoCandidatesError((relayOnly ? '中继' : '网络') + '候选地址' + reason));
                return;
            }
            resolve(peer.localDescription);
        }
        function gathered() {
            if (peer.iceGatheringState === 'complete') {
                useCandidates();
                return;
            }
            const { usable, mapped, relay, ready } = candidates();
            if (!usable) return;
            // A broken optional server must not use all the time reserved for
            // signaling and connectivity checks. Never extend an earlier deadline.
            const now = performance.now();
            const until = ready ? now + 350 : start + (mapped || (relay && !wantsReflexive) ? 3000 : 4500);
            if (until >= finishAt) return;
            finishAt = until;
            clearTimeout(settle);
            settle = setTimeout(useCandidates, Math.max(0, until - now));
        }
        const timer = setTimeout(useCandidates, deadlineMs);
        if (signal?.aborted) return cancel();
        signal?.addEventListener('abort', cancel);
        peer.addEventListener('icegatheringstatechange', gathered);
        peer.addEventListener('icecandidate', gathered);
        // Chromium may still expose the previous generation's "complete"
        // immediately after setLocalDescription({iceRestart:true}). Wait for
        // a new event when the pending description has no candidates yet.
        if (!peer.currentLocalDescription || peer.iceGatheringState !== 'complete' || candidates().usable) gathered();
    });
}

function requestStallRescue(receiver, now) {
    // Older hosts only understand the second request. New hosts coalesce both.
    if (now < receiver.nextRescueAt) return;
    const sent = sendSession(receiver.control, 'quality/stalled/1');
    if (sendSession(receiver.control, 'quality/stalled') || sent) receiver.nextRescueAt = now + 5000;
}

function watchDecodedFrames(receiver, inbound, now) {
    if (receiver.peer.connectionState !== 'connected' || (receiver.recovering &&
        (receiver.restartRound || receiver.lastProbe < receiver.recovering || now - receiver.lastProbe > heartbeatDeadline))) {
        receiver.decodeWatch = null;
        return;
    }
    if (screenVideo.paused && screenVideo.srcObject === receiver.remoteMedia && now >= (receiver.retryPlay ?? 0)) {
        receiver.retryPlay = now + 3000;
        screenVideo.play().catch(() => {});
    }
    const previous = receiver.decodeWatch;
    if (!previous || previous.id !== inbound.id || previous.frames !== inbound.framesDecoded) {
        receiver.decodeWatch = { id: inbound.id, frames: inbound.framesDecoded, since: now, retry: now + 2500 };
        return;
    }
    if (now < previous.retry) return;
    previous.retry = now + 3000;
    if (now - previous.since < 5500) {
        sendSession(receiver.control, 'quality/keyframe');
    } else {
        requestStallRescue(receiver, now);
    }
}

function cancelFrameSample(receiver) {
    if (receiver.sampleFrame != null) screenVideo.cancelVideoFrameCallback(receiver.sampleFrame);
    receiver.sampleFrame = null;
}

// Only wake on the first frame or a recovery boundary. Sampling every rendered
// frame on a 120 Hz display would compete with input and decoding on the UI thread.
function sampleNextFrame(receiver) {
    if (receiver.sampleFrame != null || typeof screenVideo.requestVideoFrameCallback !== 'function') return;
    receiver.sampleFrame = screenVideo.requestVideoFrameCallback(() => {
        receiver.sampleFrame = null;
        reportStats(receiver);
    });
}

async function reportStats(receiver) {
    if (session !== receiver || receiver.readingStats) return;
    receiver.readingStats = true;
    const epoch = receiver.statsEpoch;
    try {
        const stats = await receiver.peer.getStats();
        if (session !== receiver || epoch !== receiver.statsEpoch) return;
        if (receiver.traffic.sample(stats)) {
            RomateLink.updateTraffic(receiver.id, receiver.traffic.total, receiver.traffic.relay);
        }
        if (receiver.traffic.relay > receiver.reportedRelayBytes &&
            sendSession(receiver.control, 'traffic/relay/' + receiver.traffic.relay)) {
            receiver.reportedRelayBytes = receiver.traffic.relay;
        }
        const reports = [...stats.values()];
        const inbound = reports.find(report =>
            report.type === 'inbound-rtp' && report.kind === 'video' &&
            report.framesDecoded > 0);
        if (!inbound && !receiver.seenVideo && receiver.videoSettings && receiver.peer.connectionState === 'connected') {
            // Quality feedback normally needs a decoded picture. Recover when the first IDR is too large to arrive.
            receiver.waitingForFirstFrame ??= performance.now();
            if (!receiver.requestedSmallStart && performance.now() - receiver.waitingForFirstFrame >= 2700)
                receiver.requestedSmallStart = sendSession(receiver.control, 'quality/startup');
        }
        if (inbound) {
            receiver.seenVideo = true;
            watchDecodedFrames(receiver, inbound, performance.now());
        }
        if (inbound && session === receiver && screenVideo.videoWidth && screenVideo.videoHeight) {
            if (receiver.recovering) {
                if ((receiver.restartRound && !receiver.restartPreparing) || receiver.pendingPause ||
                    receiver.peer.connectionState !== 'connected' ||
                    receiver.lastProbe < receiver.recovering ||
                    performance.now() - receiver.lastProbe > heartbeatDeadline) return;
                if (receiver.resumeFrames === null || receiver.resumeStream !== inbound.id ||
                    inbound.framesDecoded < receiver.resumeFrames) {
                    receiver.resumeStream = inbound.id;
                    receiver.resumeFrames = inbound.framesDecoded;
                    sampleNextFrame(receiver);
                    return;
                }
                if (inbound.framesDecoded <= receiver.resumeFrames) return;
                // Until we change the local description, a working path with
                // fresh heartbeats and frames makes the pending restart redundant.
                receiver.restartRound = 0;
                receiver.restartPreparing = false;
                receiver.retriedDirect = false;
                receiver.recovering = 0;
                screenVideo.muted = !receiver.playAudio;
                RomateLink.report(receiver.id, 'connected');
                if (receiver.clipboardEpoch) RomateLink.clipboardState(receiver.id, receiver.clipboardEpoch);
                receiver.files.ready();
                receiver.input.transport(true);
            } else if (receiver.peer.connectionState !== 'connected') {
                return;
            }
            cancelFrameSample(receiver);
            const transport = stats.get(inbound.transportId) ?? reports.find(report =>
                report.type === 'transport' && report.dtlsState === 'connected' &&
                report.selectedCandidatePairId);
            const pair = stats.get(transport?.selectedCandidatePairId);
            const local = stats.get(pair?.localCandidateId);
            const remote = stats.get(pair?.remoteCandidateId);
            const audio = reports.find(report => report.type === 'inbound-rtp' && report.kind === 'audio' &&
                report.totalSamplesReceived > 0);
            const sample = receiver.stats.sample(inbound, audio, transport, pair, local, remote);
            receiver.playoutSample = sample;
            updatePlayout(receiver);
            announceClipboardPreference(receiver);
            RomateLink.updateVideo(receiver.id, inbound.framesDecoded,
                screenVideo.videoWidth, screenVideo.videoHeight, sample.path, sample.protocol,
                sample.rttMs === null ? -1 : Math.round(sample.rttMs),
                sample.decodedFps === null ? -1 : Math.round(sample.decodedFps), JSON.stringify(sample));
            reportQuality(receiver, inbound, pair?.id, pair?.currentRoundTripTime);
            reportAudio(receiver, audio);
        }
    } catch {
        // 统计读取可与关闭并发，连接状态负责发送断开事件。
    } finally {
        receiver.readingStats = false;
    }
}

function reportQuality(receiver, inbound, pair, rtt) {
    if (!receiver.videoSettings && receiver.qualityMode !== 'a') {
        receiver.qualitySample = null;
        return;
    }
    const previous = receiver.qualitySample;
    if (previous && previous.id === inbound.id && (inbound.timestamp <= previous.timestamp ||
        (previous.pair === pair && inbound.timestamp - previous.timestamp < 800))) return;
    receiver.qualitySample = {
        id: inbound.id, pair, timestamp: inbound.timestamp, received: inbound.packetsReceived,
        lost: inbound.packetsLost, delay: inbound.jitterBufferDelay, emitted: inbound.jitterBufferEmittedCount,
        nacks: inbound.nackCount, decoded: inbound.framesDecoded, dropped: inbound.framesDropped,
        pictures: inbound.framesReceived, decodeTime: inbound.totalDecodeTime
    };
    if (!previous || previous.id !== inbound.id || previous.pair !== pair ||
        inbound.timestamp - previous.timestamp > 3000) return;
    const received = inbound.packetsReceived - previous.received;
    const lost = Math.max(0, inbound.packetsLost - previous.lost);
    if (!Number.isFinite(received + lost) || received < 0 || received + lost === 0) return;
    const emitted = inbound.jitterBufferEmittedCount - previous.emitted;
    const delay = inbound.jitterBufferDelay - previous.delay;
    const nacks = (inbound.nackCount - previous.nacks) * 1000 / (inbound.timestamp - previous.timestamp);
    const milliseconds = value => Number.isFinite(value) && value >= 0
        ? Math.min(5000, Math.round(value * 1000)) : -1;
    const decoded = inbound.framesDecoded - previous.decoded;
    const loss = Math.round(1000 * lost / (received + lost));
    const elapsed = inbound.timestamp - previous.timestamp;
    const dropped = inbound.framesDropped - previous.dropped;
    const pictures = inbound.framesReceived - previous.pictures;
    const seconds = inbound.totalDecodeTime - previous.decodeTime;
    const load = Number.isFinite(seconds) && seconds >= 0 ? Math.min(1000, Math.round(1e6 * seconds / elapsed)) : -1;
    // A decoder may fall far behind even with a clean transport. Require
    // sustained complete-frame arrivals or actual drops, never just low FPS.
    const arrivals = Math.max(Number.isFinite(pictures) ? pictures : 0,
        Number.isFinite(dropped) ? decoded + dropped : 0);
    const saturated = load >= 900 && decoded * 4 < arrivals * 3;
    const trickling = decoded * 3 < arrivals && (load >= 800 || dropped >= decoded * 2 || decoded * 1000 < 4 * elapsed);
    if (receiver.videoSettings && decoded > 0 && arrivals * 1000 >= 8 * elapsed &&
        (saturated || trickling)) {
        const backlog = (previous.backlogMs ?? 0) + elapsed;
        if (backlog >= 3200) requestStallRescue(receiver, performance.now());
        else receiver.qualitySample.backlogMs = backlog;
    }
    // A trickle of frames keeps resetting the no-frame watchdog. Require
    // sustained packet loss as well as a rate below the idle desktop cadence.
    if (receiver.videoSettings && decoded >= 0 && 1000 * decoded < 2 * elapsed && loss >= 55) {
        const slow = (previous.slowMs ?? 0) + elapsed;
        if (slow >= 5000) requestStallRescue(receiver, performance.now());
        else receiver.qualitySample.slowMs = slow;
    }
    if (!(decoded > 0)) {
        // Missing complete frames also means no new jitter-buffer average.
        // Report actual congestion rather than waiting for the 5.5 s watchdog,
        // but never count a still desktop or a counter reset as a loss event.
        if (receiver.videoSettings && !receiver.displayWaiting && !receiver.recovering &&
            decoded === 0 && previous.decoded > 0 && received + lost >= 32 &&
            loss >= 100 && Number.isFinite(nacks) && nacks >= 20) {
            sendSession(receiver.control, 'quality/net/' + loss + '/' + milliseconds(rtt)
                + '/-1/' + Math.min(999, Math.round(nacks)) + '/-1');
            const frozen = (previous.frozenLossMs ?? 0) + elapsed;
            receiver.qualitySample.frozenLossMs = frozen;
            if (frozen >= 2500) requestStallRescue(receiver, performance.now());
        }
        return;
    }
    const droppedFrames = Number.isFinite(decoded + dropped) && decoded >= 0 && dropped >= 0 && decoded + dropped > 0
        ? Math.round(1000 * dropped / (decoded + dropped)) : -1;
    const decoderFeedback = receiver.decoderLoad && receiver.videoSettings ? '/' + droppedFrames + '/' + load :
        receiver.qualityTiers.includes('4') || receiver.resolutionMode ? '/' + droppedFrames : '';
    sendSession(receiver.control, 'quality/net/' + loss +
        '/' + milliseconds(rtt) + '/' + milliseconds(emitted > 0 ? delay / emitted : NaN) +
        '/' + (Number.isFinite(nacks) && nacks >= 0 ? Math.min(999, Math.round(nacks)) : -1) + decoderFeedback);
}

function sendSession(channel, value) {
    if (channel.readyState !== 'open' || channel.bufferedAmount > 256) return false;
    try {
        channel.send(value);
        return true;
    } catch {
        // SCTP 关闭和恢复时限负责结束会话。
        return false;
    }
}

function receiveProbe(receiver, channel, message) {
    if (session !== receiver || !receiver.supported || typeof message !== 'string' ||
        !/^probe\/[a-f0-9]{1,16}$/.test(message)) return false;
    sendSession(channel, message);
    // An ordered fallback can repeat an old unreliable challenge. Echo both,
    // but never let the duplicate count as a fresh recovery heartbeat.
    const sequence = message.slice(6);
    if (receiver.probeSequence && sequence.padStart(16, '0') <= receiver.probeSequence.padStart(16, '0')) return true;
    receiver.probeSequence = sequence;
    receiver.lastProbe = performance.now();
    if (receiver.recovering && (!receiver.restartRound || receiver.restartPreparing) && receiver.resumeFrames === null &&
        receiver.peer.connectionState === 'connected') reportStats(receiver);
    return true;
}

function holdReceiver(receiver) {
    if (receiver.recovering) return;
    receiver.recovering = performance.now();
    receiver.statsEpoch++;
    cancelFrameSample(receiver);
    receiver.resumeFrames = null;
    receiver.decodeWatch = null;
    receiver.playoutSample = null;
    receiver.qualitySample = null;
    receiver.stats.reset();
    screenVideo.muted = true;
    receiver.input.transport(false);
    clearReceiverClipboard(receiver);
    receiver.files.pause();
    RomateLink.report(receiver.id, 'recovering');
    if (receiver.reliablePause) {
        const pause = 'pause/' + (receiver.probeSequence ?? '0');
        receiver.pendingPause = sendSession(receiver.control, pause) ? null : pause;
    } else sendSession(receiver.pulse, 'pause');
}

function requestRestart(receiver) {
    if (!receiver.canRestart || !receiver.metrics || receiver.restartRound ||
        performance.now() < receiver.tryRestartAfter) return;
    holdReceiver(receiver);
    receiver.restartRound = receiver.nextRound;
    receiver.restartPreparing = true;
    RomateLink.report(receiver.id, 'restart-pending');
    RomateLink.restartCandidates(receiver.id, receiver.restartRound);
}

function descriptionScope(sdp) {
    const stable = [];
    const usernames = [];
    const passwords = [];
    for (const raw of sdp.split('\n')) {
        const line = raw.trim();
        if (line.startsWith('m=')) {
            const fields = line.split(/\s+/);
            if (fields.length >= 4 && fields[1] !== '0') fields[1] = '*';
            stable.push(fields.join(' '));
        } else if (line.startsWith('a=ice-ufrag:')) {
            usernames.push(line.slice('a=ice-ufrag:'.length));
        } else if (line.startsWith('a=ice-pwd:')) {
            passwords.push(line.slice('a=ice-pwd:'.length));
        } else if (/^a=(fingerprint:|mid:|setup:|group:|sctp-port:|(?:ice-lite|sendonly|recvonly|sendrecv|inactive)$)/.test(line)) {
            stable.push(line);
        }
    }
    return { stable, usernames, passwords };
}

function sameSessionRestart(before, after) {
    const a = descriptionScope(before);
    const b = descriptionScope(after);
    return a.stable.length > 0 && a.stable.length === b.stable.length &&
        a.stable.every((line, index) => line === b.stable[index]) &&
        [ [a.usernames, b.usernames], [a.passwords, b.passwords] ].every(([previous, next]) =>
            previous.length > 0 && previous.length === next.length &&
            next.every(value => value && !previous.includes(value)));
}

function describeReceiver(sdp, { highRefresh, fullHD, ultraHD, quadHD, ultraHD60, ultraHD120, quadHD120Height }) {
    const receiveLevel = ultraHD120 ? 'e03c' : ultraHD60 || quadHD120Height ? 'e034' :
        highRefresh || ultraHD || quadHD ? 'e033' : fullHD ? 'e02a' : '';
    if (!receiveLevel) return sdp;
    return sdp.replace(/^a=fmtp:\d+ [^\r\n]+/gm, line => {
        const parameters = line.slice(line.indexOf(' ') + 1).toLowerCase().split(';').map(value => value.trim());
        return parameters.includes('profile-level-id=42e01f') &&
            parameters.includes('packetization-mode=1') && parameters.includes('level-asymmetry-allowed=1')
            ? line + ';max-recv-level=' + receiveLevel : line;
    });
}

window.connectReceiver = async function (id, iceServers = [], signalRestart = false, highRefresh = false,
                                         fullHD = false, ultraHD = false, quadHD = false, ultraHD60 = false,
                                         localControl = true, qhd1600 = false, autoRouteAudio = true, ultraHD120 = false,
                                         directTouch = false, quadHD120Height = 0) {
    window.stopReceiver();
    let receiver;
    let peer;
    try {
        peer = new RTCPeerConnection({ iceServers });
        const control = peer.createDataChannel('romate-session/1');
        const pulse = peer.createDataChannel('romate-health/1', { ordered: false, maxRetransmits: 0 });
        const clipboard = peer.createDataChannel('romate-clipboard/1');
        clipboard.binaryType = 'arraybuffer';
        function reportControl(state) {
            updatePlayout(receiver);
            RomateLink.report(id, state);
        }
        const input = openDesktopInput(peer, () => reportControl('control'),
            () => reportControl('control-paused'),
            () => RomateLink.report(id, 'ended'), () => RomateLink.keyboardRequested(id), localControl, directTouch,
            state => RomateLink.privacyState(id, state));
        receiver = {
            id, peer, control, pulse, input, clipboard, metrics: null, monitor: null, statsEpoch: 0,
            gathering: new AbortController(),
            clipboardEpoch: '', previousClipboardEpoch: '', lastClipboardReceive: -Infinity, lastClipboardSend: -Infinity,
            supported: false, lastProbe: 0, recovering: 0, resumeFrames: null,
            canRestart: false, restartRound: 0, nextRound: 1, tryRestartAfter: 0, remoteSDP: null,
            remoteMedia: new MediaStream(), audioReady: false, playAudio: false, audioLogged: false, audioEnergy: 0,
            autoRouteAudio, audioOnDemand: false, audioSequence: 0, sentAudioSequence: 0,
            qualityMode: '', qualityTiers: '', qualitySample: null, pendingQuality: null, videoSettings: null,
            stats: new ReceiverStats(),
            traffic: new ReceiverTraffic(),
            reportedRelayBytes: 0,
            resolutionMode: '', pendingResolution: null,
            displays: [], displayActive: '', displayWaiting: false,
            highRefresh, fullHD, ultraHD, quadHD, ultraHD60, ultraHD120, quadHD120Height
        };
        const canReceive60 = fullHD || quadHD || ultraHD60;
        receiver.files = new ReceiverFiles(id, peer, () => session === receiver && !receiver.recovering &&
            peer.connectionState === 'connected');
        session = receiver;
        clipboard.onmessage = ({ data }) => handleClipboardMessage(receiver, data);
        clipboard.onclose = () => {
            if (session === receiver) clearReceiverClipboard(receiver);
        };
        control.onopen = () => {
            if (session !== receiver) return;
            sendSession(control, 'recover/1');
            sendSession(control, 'cursor/2');
            if (typeof screenVideo.requestVideoFrameCallback === 'function') sendSession(control, 'display/1');
            if (signalRestart) sendSession(control, 'restart/1');
        };
        control.onclose = () => {
            if (session === receiver) RomateLink.report(id, 'ended');
        };
        control.onmessage = ({ data }) => {
            if (session !== receiver || typeof data !== 'string') return;
            if (receiveProbe(receiver, control, data)) return;
            if (data === 'recover/1') {
                receiver.supported = true;
                receiver.lastProbe = performance.now();
            } else if (data === 'recover/pause') {
                receiver.reliablePause = true;
            } else if (data === 'quality/decode/1') {
                receiver.decoderLoad = true;
            } else if (/^remember\/rg1-[A-Za-z0-9_-]{43}$/.test(data)) {
                RomateLink.rememberWindows(id, data.slice('remember/'.length));
            } else if (signalRestart && /^restart-key\/[A-Za-z0-9_-]{43}$/.test(data)) {
                RomateLink.enableRestart(id, data.slice('restart-key/'.length));
            } else if (data.startsWith('audio/')) {
                handleAudioMessage(receiver, data);
            } else if (data.startsWith('display/')) {
                handleDisplayMessage(receiver, data);
            } else if (data === 'quality/resolution/off') {
                receiver.resolutionMode = '';
                receiver.appliedResolution = null;
                receiver.pendingResolution = null;
                RomateLink.updateResolution(id, '', 0, 0);
            } else if (/^quality\/resolution\/[a012]\/[012]\/[0-9]{1,4}\/[0-9]{1,4}$/.test(data)) {
                const [, , selection, applied, width, height] = data.split('/');
                if (receiver.resolutionMode !== selection) receiver.qualitySample = null;
                receiver.resolutionMode = selection;
                receiver.appliedResolution = { tier: applied, width: Number(width), height: Number(height) };
                if (receiver.pendingResolution?.value === selection) receiver.pendingResolution = null;
                RomateLink.updateResolution(id, selection, Number(width), Number(height));
            } else if (/^quality\/settings\/[a01234]\/[a01234]\/[01234]\/[01234]\/3?4?$/.test(data)) {
                const [, , rate, fps, appliedRate, appliedFps, advertised] = data.split('/');
                const tiers = advertised.replace('3', highRefresh ? '3' : '').replace('4', canReceive60 ? '4' : '');
                const options = 'a012' + tiers;
                if (![rate, fps, appliedRate, appliedFps].every(option => options.includes(option))) return;
                if (receiver.videoSettings?.rate !== rate || receiver.videoSettings?.fps !== fps) receiver.qualitySample = null;
                receiver.videoSettings = { rate, fps };
                receiver.qualityTiers = tiers;
                const pending = receiver.pendingQuality;
                if (pending && ((pending.rate === rate && pending.fps === fps) ||
                    !options.includes(pending.rate) || !options.includes(pending.fps))) receiver.pendingQuality = null;
                RomateLink.updateVideoSettings(id, rate, fps, Number(appliedRate), Number(appliedFps), tiers);
            } else if (/^quality\/[a01234]\/[01234](?:\/(?:3|4|34))?$/.test(data)) {
                const [, mode, applied, advertised = ''] = data.split('/');
                const tiers = advertised.replace('3', highRefresh ? '3' : '').replace('4', fullHD ? '4' : '');
                if (!('a012' + tiers).includes(mode) || !('012' + tiers).includes(applied)) return;
                if (receiver.qualityMode !== mode) receiver.qualitySample = null;
                receiver.qualityMode = mode;
                receiver.qualityTiers = tiers;
                if (receiver.pendingQuality && (receiver.pendingQuality.mode === mode ||
                    !('a012' + tiers).includes(receiver.pendingQuality.mode))) receiver.pendingQuality = null;
                RomateLink.updateQuality(id, mode, Number(applied), tiers);
            }
        };
        pulse.onmessage = ({ data }) => receiveProbe(receiver, pulse, data);
        receiver.monitor = setInterval(() => {
            if (session !== receiver) return;
            if (receiver.audioOnDemand) sendAudioRequest(receiver);
            announceClipboardPreference(receiver);
            retryDisplaySeen(receiver);
            sendQualityRequest(receiver);
            if (!receiver.supported) return;
            if (receiver.pendingPause && sendSession(receiver.control, receiver.pendingPause)) receiver.pendingPause = null;
            const now = performance.now();
            if (receiver.recovering && now - receiver.recovering >= 20000) {
                RomateLink.report(id, 'recovery-expired');
            } else if (!receiver.files.picking && now - receiver.lastProbe > heartbeatDeadline) {
                holdReceiver(receiver);
                if (now - receiver.recovering >= restartAfterOutage) requestRestart(receiver);
            }
        }, 500);
        const transceiver = peer.addTransceiver('video', { direction: 'recvonly' });
        const h264 = RTCRtpReceiver.getCapabilities('video')?.codecs.filter(codec =>
            codec.mimeType.toLowerCase() === 'video/h264' &&
            codec.sdpFmtpLine?.includes('packetization-mode=1'));
        if (!h264?.length) {
            throw new Error('此设备的 WebView 未公开兼容的 H.264 解码能力');
        }
        transceiver.setCodecPreferences(h264);
        const opus = RTCRtpReceiver.getCapabilities('audio')?.codecs.filter(codec =>
            codec.mimeType.toLowerCase() === 'audio/opus');
        if (opus?.length) {
            peer.addTransceiver('audio', { direction: 'recvonly' }).setCodecPreferences(opus);
        }
        peer.ontrack = event => {
            if (session === receiver) {
                receiver.remoteMedia.addTrack(event.track);
                updatePlayout(receiver);
                if (!screenVideo.srcObject) screenVideo.srcObject = receiver.remoteMedia;
            }
        };
        peer.onconnectionstatechange = () => {
            if (session !== receiver) return;
            if (peer.connectionState === 'connected') {
                if (!receiver.recovering) RomateLink.report(id, 'connected');
                receiver.files.ready();
                if (!receiver.metrics) {
                    receiver.waitingForFirstFrame = performance.now();
                    receiver.metrics = setInterval(() => reportStats(receiver), 1100);
                    sampleNextFrame(receiver);
                } else if (receiver.recovering && !receiver.restartRound) {
                    reportStats(receiver);
                }
            } else if (peer.connectionState === 'disconnected' && receiver.supported) {
                holdReceiver(receiver);
            } else if (peer.connectionState === 'failed' && receiver.canRestart && receiver.metrics) {
                requestRestart(receiver);
            } else if (['disconnected', 'failed', 'closed'].includes(peer.connectionState)) {
                RomateLink.report(id, 'ended');
            }
        };
        await peer.setLocalDescription(await peer.createOffer());
        const offer = await localOffer(peer, iceServers.length ? 15000 : 8000, receiver.gathering.signal);
        if (session === receiver) {
            const description = describeReceiver(offer.sdp, receiver)
                .replace(/^m=/m, 'a=x-romate-video-cursor:1\r\na=x-romate-audio-control:1\r\na=x-romate-audio-route:1\r\na=x-romate-video-settings:1\r\na=x-romate-saved-access:1\r\n' +
                    (typeof screenVideo.requestVideoFrameCallback === 'function' ? 'a=x-romate-resolution:1\r\n' : '') +
                    (ultraHD ? 'a=x-romate-uhd:1\r\n' : '') +
                    (ultraHD60 ? 'a=x-romate-uhd60:1\r\n' : '') +
                    (ultraHD120 ? 'a=x-romate-uhd120:1\r\n' : '') +
                    (quadHD ? 'a=x-romate-qhd:1\r\n' : '') +
                    (quadHD && qhd1600 ? 'a=x-romate-qhd1600:1\r\n' : '') +
                    (quadHD && highRefresh && (quadHD120Height === 1440 || (qhd1600 && quadHD120Height === 1600))
                        ? 'a=x-romate-qhd120:' + quadHD120Height + '\r\n' : '') +
                    (highRefresh ? 'a=x-romate-high-refresh:1\r\n' : '') +
                    (fullHD ? 'a=x-romate-quality:4\r\n' : '') + 'm=');
            RomateLink.sendOffer(id, description);
        }
    } catch (error) {
        if (receiver?.files && session !== receiver) return;
        if (session === receiver && receiver) window.stopReceiver();
        else peer?.close();
        RomateLink.report(id, error.message);
    }
};

window.armReceiverRestart = function (id) {
    if (session?.id === id) session.canRestart = true;
};

window.receiverPathChanged = function (id) {
    const receiver = session;
    if (receiver?.id !== id || receiver.files.picking) return;
    // The OS can announce a new route before the old ICE pair stops responding.
    receiver.changedUntil = performance.now() + 8000;
    if (receiver.peer.connectionState !== 'connected' || performance.now() - receiver.lastProbe > heartbeatDeadline) {
        requestRestart(receiver);
    }
};

window.deferReceiverRestart = function (id, round, permanent = false) {
    if (session?.id !== id || session.restartRound !== round) return;
    session.restartRound = 0;
    session.restartPreparing = false;
    if (permanent) session.canRestart = false;
    session.tryRestartAfter = performance.now() + 1500;
};

function recoveryIceConfiguration(previous, iceServers, networkChanged = false, retriedDirect = false) {
    const automatic = { ...previous, iceServers, iceTransportPolicy: 'all' };
    if (networkChanged || !retriedDirect) return automatic;
    const isTurn = url => /^turns?:/i.test(url);
    const isTurnTcp = url => /^turns:/i.test(url) || /[?&]transport=tcp(?:&|$)/i.test(url);
    const wasRelay = previous.iceTransportPolicy === 'relay';
    const hasUdpRelay = previous.iceServers.some(server => [].concat(server.urls).some(url =>
        isTurn(url) && !isTurnTcp(url)));
    if (wasRelay && !hasUdpRelay) return automatic;
    const relay = iceServers.map(server => ({ ...server, urls: [].concat(server.urls).filter(url =>
        isTurn(url) && (!wasRelay || isTurnTcp(url))) })).filter(server => server.urls.length > 0);
    return relay.length ? { ...previous, iceServers: relay, iceTransportPolicy: 'relay' } : automatic;
}

async function gatherRestartOffer(receiver, previous, configuration) {
    const peer = receiver.peer;
    peer.setConfiguration(configuration);
    const offer = await peer.createOffer({ iceRestart: true });
    if (!sameSessionRestart(previous, offer.sdp)) {
        throw new Error('ICE 重启无法保留原来的会话身份');
    }
    await peer.setLocalDescription(offer);
    return await localOffer(peer, configuration.iceTransportPolicy === 'relay' ? 3500 : 5000, receiver.gathering?.signal);
}

window.createReceiverRestart = async function (id, round, iceServers) {
    const receiver = session;
    if (receiver?.id !== id || receiver.restartRound !== round || !receiver.restartPreparing) return;
    const peer = receiver.peer;
    receiver.restartPreparing = false;
    clearTimeout(receiver.relayTimer);
    const original = peer.getConfiguration();
    try {
        const previous = peer.currentLocalDescription.sdp;
        const configuration = recoveryIceConfiguration(original, iceServers, performance.now() < receiver.changedUntil,
            receiver.retriedDirect);
        receiver.changedUntil = 0;
        if (configuration.iceTransportPolicy === 'relay') RomateLink.report(id, 'restart-relay');
        let complete;
        try {
            complete = await gatherRestartOffer(receiver, previous, configuration);
        } catch (error) {
            if (session !== receiver) return;
            if (!(error instanceof NoCandidatesError) || configuration.iceTransportPolicy !== 'relay') throw error;
            await peer.setLocalDescription({ type: 'rollback' });
            if (session !== receiver) return;
            complete = await gatherRestartOffer(receiver, previous, { ...configuration, iceServers, iceTransportPolicy: 'all' });
        }
        if (session === receiver) RomateLink.sendRestart(id, round,
            describeReceiver(complete.sdp, receiver));
    } catch (error) {
        // No offer has been sent yet. Retry the local gather within the original
        // 20 s window; never retry an identity or direction mismatch.
        if (session === receiver && error instanceof NoCandidatesError && peer.signalingState === 'have-local-offer') {
            try {
                await peer.setLocalDescription({ type: 'rollback' });
                if (session !== receiver) return;
                peer.setConfiguration(original);
                window.deferReceiverRestart(id, round);
                return;
            } catch {
                // An unstable description cannot be safely reused.
            }
        }
        if (session === receiver) RomateLink.report(id, error.message);
    }
};

// The browser normally nominates the pair. Pion’s relay acceptance wait
// alone cannot give a slow direct check a head start in this role. Keep
// signaling non-trickle and feed the host's relay alternatives locally.
async function installAnswer(receiver, sdp) {
    const peer = receiver.peer;
    clearTimeout(receiver.relayTimer);
    const direct = /^a=candidate:\S+ 1 udp \d+ \S+ \d+ typ (host|srflx|prflx)\b/im;
    if (typeof peer.addIceCandidate !== 'function' || !direct.test(sdp) || !direct.test(peer.localDescription?.sdp ?? '') ||
        peer.getConfiguration().iceTransportPolicy === 'relay' || !/^a=candidate:.* typ relay\b/im.test(sdp)) {
        return peer.setRemoteDescription({ type: 'answer', sdp });
    }
    const later = [];
    let index = -1;
    const early = sdp.split('\n').filter(line => {
        if (line.startsWith('m=')) index++;
        if (/^a=candidate:\S+ [12] udp \d+ \S+ \d+ typ relay\b/i.test(line)) {
            later.push({ candidate: line.slice(2).trim(), sdpMLineIndex: index });
            return false;
        }
        return !/^a=end-of-candidates\s*$/.test(line);
    }).join('\n');
    if (!later.length || later.length > 32 || later.some(item => item.sdpMLineIndex < 0 || item.sdpMLineIndex > 65535)) {
        return peer.setRemoteDescription({ type: 'answer', sdp });
    }
    await peer.setRemoteDescription({ type: 'answer', sdp: early });
    if (session !== receiver) return;
    receiver.relayTimer = setTimeout(async () => {
        for (const item of [...later, null]) {
            if (session !== receiver || receiver.remoteSDP !== sdp || peer.signalingState !== 'stable') return;
            try {
                await peer.addIceCandidate(item);
            } catch {
                // An unsupported optional candidate must not lose other transports.
            }
        }
    }, 1200);
}

window.acceptReceiverRestart = async function (id, round, sdp) {
    const receiver = session;
    if (receiver?.id !== id || receiver.restartRound !== round) return;
    try {
        // Chrome serializes the installed answer with its own attribute ordering.
        if (!receiver.remoteSDP || !sameSessionRestart(receiver.remoteSDP, sdp)) {
            throw new Error('ICE 重启应答与原会话身份不一致');
        }
        await installAnswer(receiver, sdp);
        if (session !== receiver) return;
        receiver.retriedDirect = true;
        receiver.remoteSDP = sdp;
        receiver.restartRound = 0;
        receiver.nextRound++;
        receiver.tryRestartAfter = performance.now() + 3200;
        receiver.lastProbe = 0;
        receiver.statsEpoch++;
        receiver.resumeFrames = null;
        receiver.decodeWatch = null;
        RomateLink.report(id, 'restart-accepted');
    } catch (error) {
        if (session === receiver) RomateLink.report(id, error.message);
    }
};

window.acceptReceiverAnswer = async function (id, sdp) {
    const receiver = session;
    if (receiver?.id !== id) {
        return;
    }
    try {
        await installAnswer(receiver, sdp);
        if (session === receiver) receiver.remoteSDP = sdp;
    } catch (error) {
        if (session === receiver) RomateLink.report(id, error.message);
    }
};
