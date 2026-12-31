let screenVideo = document.querySelector('video');
let session;
let receiverGeneration = 0;
const clipboardLimit = 1000;
const clipboardEpochLength = 16;
const heartbeatDeadline = 3200;
const restartAfterOutage = 900;

window.stopReceiver = function () {
    receiverGeneration++;
    const previous = session;
    session = null;
    if (previous) {
        previous.pointer?.close();
        if (previous.standby) disposeStandby(previous);
        previous.retiring?.close();
        clearTimeout(previous.pathTimer);
        previous.gathering?.abort();
        clearTimeout(previous.relayTimer);
        clearTimeout(previous.profileTimer);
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
    const fast = measured && sample.rttMs <= 80 && sample.jitterMs <= 20 &&
        !(sample.nacksPerSecond > 4);
    const clean = sample?.path === 'direct' && sample.protocol === 'udp' && sample.decodedFps > 0 &&
        (fast || bounded) &&
        sample.lossPercent !== null && sample.lossPercent <= 0.5 &&
        !(sample.nacksPerSecond >= 20 && sample.bufferMs >= 30 ||
            sample.nacksPerSecond >= 40 && sample.bufferMs >= 15);
    // A short path can repair a missing packet within one playout window.
    // Keep some repair time instead of toggling between zero and unbounded
    // buffering. Require real progress and the same pair's recent baseline.
    const repairable = measured && (sample.path === 'direct' || sample.path === 'relay') &&
        sample.protocol === 'udp' && sample.decodedFps >= 5 &&
        Number.isFinite(sample.recentMinRttMs) && sample.rttMs <= 135 && sample.rttMs <= sample.recentMinRttMs + 45 &&
        sample.jitterMs <= 40 && Number.isFinite(sample.bufferMs) && sample.bufferMs <= 400 &&
        Number.isFinite(sample.lossPercent) && sample.lossPercent <= 1.5 &&
        Number.isFinite(sample.nacksPerSecond) && sample.nacksPerSecond <= 16;
    const healthy = clean || repairable;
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
        mode = receiver.playAudio || !clean || !fast ? 'av' : 'fast';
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

// Estimate how many physical pixels the full desktop spans at the current
// zoom. The video itself is object-fit:contain. Send only a rounded long
// edge, without display identifiers, coordinates or the contents of the view.
function visibleDesktopEdge(width, height, box, ratio) {
    if (![width, height, box?.width, box?.height, ratio].every(n => Number.isFinite(n) && n > 0)) return 0;
    const edge = Math.max(width, height) * Math.min(box.width / width, box.height / height) * ratio;
    return Math.min(8192, Math.max(64, Math.ceil(edge / 64) * 64));
}

function updateDesktopEdge(receiver) {
    if (!receiver.viewportSupported || !receiver.seenVideo || receiver.recovering || receiver.displayWaiting) return;
    const edge = visibleDesktopEdge(screenVideo.videoWidth, screenVideo.videoHeight,
        screenVideo.getBoundingClientRect(), window.devicePixelRatio);
    if (!edge || receiver.viewportEdge === edge) {
        receiver.nextEdge = null;
        return;
    }
    const now = performance.now();
    if (receiver.viewportEdge && receiver.nextEdge?.value !== edge) {
        receiver.nextEdge = { value: edge, since: now };
        return;
    }
    // Ignore a keyboard or drawer appearing briefly and avoid reconfiguring
    // the encoder for intermediate positions in a two-finger gesture.
    if (receiver.nextEdge && now - receiver.nextEdge.since < (edge > receiver.viewportEdge ? 400 : 1600)) return;
    if (sendSession(receiver.control, 'quality/viewport/' + edge)) {
        receiver.viewportEdge = edge;
        receiver.nextEdge = null;
    }
}

window.setReceiverMouseMapping = function (id, swapped) {
    if (session?.id === id && typeof swapped === 'boolean') session.input.mapButtons(swapped);
};

window.receiverInputTool = function (id, tool) {
    return session?.id === id && session.input.useTool(tool);
};

window.setReceiverMappedKeys = function (id, keys) {
    return session?.id === id && !session.recovering && !session.displayWaiting && session.input.setMappedKeys(keys);
};

window.releaseReceiverInput = function (id) {
    if (session?.id === id) session.input.release();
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
        typeof value !== 'string' || value.length !== 1 || !('a012' + receiver.qualityTiers).includes(value) ||
        (setting === 'rate' && value === '5')) return;
    const selected = receiver.pendingQuality ?? receiver.videoSettings;
    if (selected[setting] === value) return;
    receiver.pendingQuality = { rate: selected.rate, fps: selected.fps, [setting]: value, sentAt: -Infinity };
    queueVideoProfile(receiver);
};

function validVideoLimit(value, maximum) {
    return Number.isInteger(value) && value >= 0 && value <= maximum &&
        value % (value > 16000 ? 1000 : 250) === 0;
}

window.setReceiverLimit = function (id, value) {
    const receiver = session;
    if (receiver?.id !== id || !receiver.maximumKbps || !validVideoLimit(value, receiver.maximumKbps) ||
        receiver.recovering || receiver.displayWaiting) return false;
    if ((receiver.pendingLimit?.value ?? receiver.limitKbps) !== value) {
        receiver.pendingLimit = { value, sentAt: -Infinity };
        sendQualityRequest(receiver);
    }
    return true;
};

window.setReceiverVideoPreset = function (id, maximum) {
    const receiver = session;
    if (receiver?.id !== id || !receiver.videoSettings || receiver.recovering ||
        receiver.displayWaiting || typeof maximum !== 'boolean') return;
    // Tier 3 is 120 fps; tier 4 is 60 fps. Set both in one acknowledged
    // settings request so a late response cannot undo half of a preset.
    const tier = !maximum ? 'a' : receiver.qualityTiers.includes('3') ? '3' :
        receiver.qualityTiers.includes('4') ? '4' : '2';
    const fps = maximum && receiver.qualityTiers.includes('5') ? '5' : tier;
    receiver.pendingQuality = { rate: tier, fps, sentAt: -Infinity };
    if (receiver.resolutionMode) {
        receiver.pendingResolution = { value: maximum ? '2' : 'a', sentAt: -Infinity };
    }
    queueVideoProfile(receiver);
};

window.setReceiverResolution = function (id, value) {
    const receiver = session;
    if (receiver?.id !== id || !receiver.resolutionMode || !/^[a012]$/.test(value) ||
        (receiver.pendingResolution?.value ?? receiver.resolutionMode) === value) return;
    receiver.pendingResolution = { value, sentAt: -Infinity };
    queueVideoProfile(receiver);
};

window.selectReceiverDisplay = function (id, name) {
    const receiver = session;
    if (receiver?.id === id && receiver.displays.includes(name) &&
        !receiver.displayWaiting && !receiver.recovering && !receiver.standby && receiver.displayActive !== name) {
        return sendSession(receiver.control, 'display/set/' + name);
    }
    return false;
};

// Only the Windows controller asks for a detached view. Each request can
// return at most four ordered, bounded blocks from one approved monitor.
// No input events are accepted on this channel.
function attachPreview(receiver) {
    if (typeof RemoteLink.previewState !== 'function') return;
    const channel = receiver.channels.createDataChannel('romate-preview/1');
    const view = receiver.secondView = { channel, available: false, pending: null };
    channel.binaryType = 'arraybuffer';
    channel.onclose = () => {
        if (session !== receiver) return;
        view.pending = null;
        if (view.available) RemoteLink.previewState(receiver.id, false);
        view.available = false;
    };
    channel.onmessage = ({ data }) => {
        if (session !== receiver) return;
        if (data === 'ready/1' && !view.available) {
            view.available = true;
            RemoteLink.previewState(receiver.id, true);
            return;
        }
        const part = view.pending;
        if (!part || !(data instanceof ArrayBuffer) || data.byteLength <= 6 || data.byteLength > 12294 ||
            receiver.recovering || receiver.displayWaiting || receiver.standby ||
            part.name === receiver.displayActive || performance.now() - part.start > 1500) return;
        const header = new DataView(data);
        const index = header.getUint8(4), total = header.getUint8(5);
        if (header.getUint32(0) !== part.token || index !== part.index || !total || total > 4 ||
            index >= total || (index && total !== part.total)) return;
        part.total = total;
        part.bytes += String.fromCharCode(...new Uint8Array(data, 6));
        if (++part.index !== total) return;
        view.pending = null;
        RemoteLink.previewFrame(receiver.id, part.name, part.token, btoa(part.bytes));
    };
}

window.requestReceiverPreview = function (id, name, token) {
    const r = session, view = r?.secondView;
    if (r?.id !== id || !view?.available || r.displayWaiting || r.recovering || r.standby ||
        !r.seenVideo || r.files?.transfer || !r.displays.includes(name) || r.displayActive === name ||
        !Number.isInteger(token) || token <= 0 || token > 0x7fffffff) return false;
    if (!sendSession(view.channel, 'get/' + token.toString(16).padStart(8,'0') + '/' + name)) return false;
    view.pending = { name, token, index: 0, start: performance.now(), bytes: '' };
    return true;
};

function retryDisplaySeen(receiver) {
    if (receiver.presentedBoundary && sendSession(receiver.control, 'display/seen/' + receiver.presentedBoundary)) {
        receiver.presentedBoundary = null;
    }
}

window.setReceiverColor = function (id, enabled) {
    const r = session;
    if (r?.id !== id || !r.colorOffered || typeof enabled !== 'boolean' ||
        !['420', '444'].includes(r.color) || r.displayWaiting || r.recovering || r.standby ||
        r.files.picking || r.files.transfer || (enabled === (r.color === '444'))) return false;
    return sendSession(r.control, 'display/color/' + (enabled ? '444' : '420'));
};

function setMainCodec(id, enabled, codec) {
    const r = session;
    if (r?.id !== id || !r[codec + 'Level'] || typeof enabled !== 'boolean' ||
        !['ready', 'active'].includes(r[codec]) || r.displayWaiting || r.recovering || r.standby ||
        r.files.picking || r.files.transfer || enabled === (r[codec] === 'active')) return false;
    return sendSession(r.control, 'display/' + codec + (enabled ? '/on' : '/off'));
}

window.setReceiverAV1 = (id, enabled) => setMainCodec(id, enabled, 'av1');
window.setReceiverHEVC = (id, enabled) => setMainCodec(id, enabled, 'hevc');

function cancelScaleRefresh(receiver) {
    if (receiver.scaleRefresh != null) clearTimeout(receiver.scaleRefresh);
    receiver.scaleRefresh = null;
}

// A scale notice follows the video but can overtake it in the decoder.
// The host reports the new dimensions on the ordered channel after the
// notice. Give a larger refresh extra time rather than queueing a second
// large picture on a link that has only just regained capacity.
function watchScaleRefresh(receiver, stamp) {
    const rtt = receiver.playoutSample?.rttMs ?? 150;
    const timeout = Math.max(500, Math.min(1000, 2 * rtt + 180));
    const width = receiver.appliedResolution?.width || screenVideo.videoWidth;
    const schedule = (delay, first) => {
        const timer = receiver.scaleRefresh = setTimeout(() => {
            if (session !== receiver || receiver.scaleRefresh !== timer) return;
            receiver.scaleRefresh = null;
            if (receiver.recovering || receiver.displayWaiting || receiver.displayBoundary !== stamp ||
                receiver.peer.connectionState !== 'connected') return;
            if (first && width > 0 && receiver.appliedResolution?.width > width) {
                schedule(1100 - timeout, false);
                return;
            }
            // Request at most one fresh picture. Only the renderer can
            // acknowledge the boundary, including after a refresh.
            sendSession(receiver.control, 'quality/keyframe');
        }, delay);
    };
    schedule(timeout, true);
}

function clearDisplayBoundary(receiver) {
    cancelScaleRefresh(receiver);
    if (receiver.frameCallback != null) screenVideo.cancelVideoFrameCallback(receiver.frameCallback);
    receiver.frameCallback = null;
    receiver.displayBoundary = null;
    receiver.presentedBoundary = null;
}

function handleDisplayMessage(receiver, data) {
    if (receiver.hevcLevel && /^display\/hevc\/(ready|active|fallback|off)$/.test(data)) {
        receiver.hevc = data.slice('display/hevc/'.length);
        RemoteLink.updateHEVC(receiver.id, receiver.hevc);
        return;
    }
    if (receiver.av1Level && /^display\/av1\/(ready|active|fallback|off)$/.test(data)) {
        receiver.av1 = data.slice('display/av1/'.length);
        RemoteLink.updateAV1(receiver.id, receiver.av1);
        return;
    }
    if (receiver.colorOffered && /^display\/color\/(420|444|fallback|off)$/.test(data)) {
        receiver.color = data.slice('display/color/'.length);
        RemoteLink.updateColor(receiver.id, receiver.color);
        return;
    }
    if (['display/wait', 'display/recover', 'display/resize'].includes(data)) {
        clearDisplayBoundary(receiver);
        receiver.profileResize = null;
        receiver.displayWaiting = true;
        if (receiver.secondView) receiver.secondView.pending = null;
        receiver.input.display(false);
        RemoteLink.switchingDisplay(receiver.id, data.slice('display/'.length));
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
        RemoteLink.updateDisplays(receiver.id, active, rows.join('/'));
        return;
    }
    // A scale marker belongs to a single unchanged monitor. A real switch
    // or a late presentation always needs the blocking frame handshake.
    const marker = receiver.displayWaiting ? /^display\/frame\/([a-f0-9]{8})$/ : /^display\/scale\/([a-f0-9]{8})$/;
    const frame = marker.exec(data);
    if (!frame || typeof screenVideo.requestVideoFrameCallback !== 'function') return;
    clearDisplayBoundary(receiver);
    receiver.displayBoundary = frame[1];
    const boundary = Number.parseInt(frame[1], 16);
    if (!receiver.displayWaiting && !receiver.recovering) watchScaleRefresh(receiver, frame[1]);
    const waitForFrame = (_, metadata) => {
        if (session !== receiver || receiver.displayBoundary !== frame[1]) return;
        const timestamp = metadata.rtpTimestamp;
        if (Number.isInteger(timestamp) && ((timestamp - boundary) >>> 0) < 0x80000000) {
            cancelScaleRefresh(receiver);
            receiver.frameCallback = null;
            receiver.presentedBoundary = frame[1];
            retryDisplaySeen(receiver);
            return;
        }
        receiver.frameCallback = screenVideo.requestVideoFrameCallback(waitForFrame);
    };
    receiver.frameCallback = screenVideo.requestVideoFrameCallback(waitForFrame);
}

function canSendProfile(receiver) {
    return receiver.videoProfiles && receiver.resolutionMode && receiver.videoSettings;
}

function queueVideoProfile(receiver) {
    if (!canSendProfile(receiver)) return sendQualityRequest(receiver);
    const now = performance.now();
    const scrolling = receiver.profileEditAt != null && now - receiver.profileEditAt < 90;
    receiver.profileEditAt = now;
    if (receiver.profileTimer != null) return;
    // A single edit and cadence-only changes keep the short coalescing
    // interval. While scrolling sizes, skip intermediate IDRs even when
    // the previous encoder acknowledgment arrives between two edits.
    function flush() {
        if (session !== receiver) return;
        if (scrolling && receiver.pendingResolution?.sentAt === -Infinity && !receiver.displayWaiting) {
            const wait = Math.min(now + 240, receiver.profileEditAt + 64) - performance.now();
            if (wait > 0) {
                receiver.profileTimer = setTimeout(flush, wait);
                return;
            }
        }
        receiver.profileTimer = null;
        sendQualityRequest(receiver);
    }
    receiver.profileTimer = setTimeout(flush, 8);
}

function profileSizeApplied(receiver, selection, applied) {
    if (receiver.profileResize?.value !== selection || (applied !== selection && !receiver.guard?.constrained)) return;
    receiver.profileResize = null;
    // An applied RMA7 tier retires the encoder command. This is never an
    // acknowledgment of presentation: only the frame callback sends seen.
    sendQualityRequest(receiver);
}

function sendQualityRequest(receiver) {
    if (receiver.recovering || receiver.peer.connectionState !== 'connected') return;
    const now = performance.now();
    const limit = receiver.pendingLimit;
    if (limit && !receiver.displayWaiting && now - limit.sentAt >= 1000 &&
        sendSession(receiver.control, 'quality/limit/' + limit.value)) limit.sentAt = now;
    const resolution = receiver.pendingResolution;
    const pending = receiver.pendingQuality;
    if (canSendProfile(receiver)) {
        if (receiver.profileTimer != null || receiver.displayWaiting ||
            !(resolution && now - resolution.sentAt >= 1000 || pending && now - pending.sentAt >= 1000)) return;
        const { rate, fps } = pending ?? receiver.videoSettings;
        const size = resolution?.value ?? receiver.resolutionMode;
        // Sending another resize before the encoder sees the first one
        // would invalidate the exact same-screen transition. Remember only
        // the latest edit and keep the normal retry as a bounded fallback.
        if (receiver.profileResize && receiver.profileResize.value !== size &&
            now < receiver.profileResize.until) return;
        if (sendSession(receiver.control, 'quality/profile/' + rate + '/' + fps + '/' + size)) {
            if (resolution && size !== 'a' && size !== receiver.resolutionMode) {
                receiver.profileResize = { value: size, until: now + 750 };
            }
            if (pending) pending.sentAt = now;
            if (resolution) resolution.sentAt = now;
        }
        return;
    }
    if (resolution && !receiver.displayWaiting && now - resolution.sentAt >= 1000 &&
        sendSession(receiver.control, 'quality/resolution/' + resolution.value)) {
        resolution.sentAt = now;
    }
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
    RemoteLink.clipboardState(receiver.id, '');
}

function handleClipboardMessage(receiver, data) {
    if (session !== receiver) return;
    if (typeof data === 'string') {
        const ready = /^ready\/([a-f0-9]{16})$/.exec(data);
        if (ready && ready[1] !== receiver.previousClipboardEpoch) {
            receiver.clipboardEpoch = ready[1];
            receiver.lastClipboardReceive = receiver.lastClipboardSend = -Infinity;
            if (!receiver.recovering) RemoteLink.clipboardState(receiver.id, ready[1]);
            announceClipboardPreference(receiver);
        } else if (receiver.clipboardEpoch && data === 'sync/' + receiver.clipboardEpoch + '/1') {
            RemoteLink.clipboardSyncFromPeer(receiver.id, receiver.clipboardEpoch, true);
        } else if (receiver.clipboardEpoch && data === 'sync/' + receiver.clipboardEpoch + '/0') {
            RemoteLink.clipboardSyncFromPeer(receiver.id, receiver.clipboardEpoch, false);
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
        RemoteLink.clipboardText(receiver.id, receiver.clipboardEpoch, text);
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
        RemoteLink.report(receiver.id, 'audio-enabled');
        return;
    }
    if (message === 'audio/1') {
        receiver.audioOnDemand = true;
        receiver.audioReady = true;
        RemoteLink.report(receiver.id, 'audio-ready');
        return;
    }
    const response = /^audio\/(stopped|failed)\/([1-9]\d{0,9})$/.exec(message);
    if (!receiver.audioOnDemand || !response || Number(response[2]) !== receiver.audioSequence) return;
    if (response[1] === 'stopped' && !receiver.playAudio) {
        RemoteLink.report(receiver.id, 'audio-stopped');
    } else if (response[1] === 'failed' && receiver.playAudio) {
        receiver.playAudio = false;
        screenVideo.muted = true;
        RemoteLink.report(receiver.id, 'audio-failed');
    }
}

function reportAudio(receiver, inbound) {
    if (receiver.phone && !receiver.audioOnDemand) return;
    if (!(inbound?.totalSamplesReceived > 0)) return;
    if (!receiver.audioReady) {
        receiver.audioReady = true;
        RemoteLink.report(receiver.id, 'audio-ready');
    }
    const energy = inbound.totalAudioEnergy ?? 0;
    if (!receiver.audioLogged && !screenVideo.muted && !screenVideo.paused &&
        screenVideo.currentTime > 0 && energy - receiver.audioEnergy > 0.0001) {
        receiver.audioLogged = true;
        RemoteLink.report(receiver.id, 'audio-playback');
    }
    receiver.audioEnergy = energy;
}

class NoCandidatesError extends Error {}

// Only use explicitly visible IPv4 addresses from our own local offer.
// An mDNS name or a hidden raddr is not evidence of a missing mapping.
function missingIPv4Mapping(sdp) {
    const hosts = new Set();
    const mapped = new Set();
    for (const line of sdp.matchAll(/^a=candidate:\S+ 1 udp \d+ (\S+) \d+ typ (host|srflx)\b(?: raddr (\S+))?/gim)) {
        if (line[2].toLowerCase() === 'srflx') {
            if (line[3]) mapped.add(line[3]);
        } else if (/^\d{1,3}(?:\.\d{1,3}){3}$/.test(line[1]) && !/^(?:0\.|127\.|169\.254\.)/.test(line[1])) {
            hosts.add(line[1]);
        }
    }
    let matches = 0;
    for (const address of hosts) if (mapped.has(address)) matches++;
    return matches > 0 && matches < hosts.size;
}

function localOffer(peer, deadlineMs, signal, restarting = false) {
    return new Promise((resolve, reject) => {
        const configuration = peer.getConfiguration();
        const relayOnly = configuration.iceTransportPolicy === 'relay';
        const urls = configuration.iceServers.flatMap(server => server.urls);
        const wantsRelay = urls.some(url => /^turns?:/i.test(url));
        const udpTURN = urls.some(url => /^turn:/i.test(url) && udpBindingURL(url));
        const wantsReflexive = udpTURN || urls.some(url => /^stuns?:/i.test(url));
        const start = performance.now();
        let finishAt = start + deadlineMs;
        let mappingRetry;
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
            // A relay allocation is already a usable fallback even if
            // STUN over UDP is silent. Allow time for direct candidates
            // to arrive, but avoid paying the host-only wait twice.
            // Keep one bounded reply interval after the 1500 ms retry
            // on a distant UDP service. Never grow an existing deadline.
            const relayWait = udpTURN ? 1500 + Math.max(100, Math.min(400, now - start)) : 1600;
            const remaining = restarting ? (relay ? 950 : mapped ? 1400 : 1900)
                : (relay ? relayWait : mapped ? 2500 : 3500);
            // A second interface may need 500 ms plus one trip to STUN
            // and back. Use the first mapping to estimate that trip.
            if (mapped && wantsReflexive && !restarting && !relayOnly) {
                mappingRetry ??= start + Math.max(700, Math.min(1000, now - start + 550));
            }
            let until = ready ? now + (restarting ? 180 : 300) : start + remaining;
            if (ready && mappingRetry !== undefined && until < mappingRetry && missingIPv4Mapping(peer.localDescription.sdp)) {
                until = mappingRetry;
            }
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

// An in-place ICE offer owns the active peer until it is answered. A
// separate standby cannot own it before the (irreversible) commit.
function canResumeIncumbent(receiver) {
    if (receiver.standby) return !receiver.standby.committing;
    return !receiver.restartRound || (receiver.restartPreparing && !receiver.manualRoute);
}

function watchDecodedFrames(receiver, inbound, now) {
    if (receiver.peer.connectionState !== 'connected' || (receiver.recovering &&
        (!canResumeIncumbent(receiver) || receiver.lastProbe < receiver.recovering || now - receiver.lastProbe > heartbeatDeadline))) {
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
    const peer = receiver.peer;
    receiver.sampleFrame = screenVideo.requestVideoFrameCallback((now, metadata) => {
        if (session !== receiver || receiver.peer !== peer) return;
        receiver.sampleFrame = null;
        if (receiver.answerAt !== undefined && !receiver.recovering) {
            const elapsed = now - receiver.answerAt;
            if (elapsed >= 0 && elapsed <= 60000) receiver.firstFrameMs = Math.round(elapsed);
            receiver.answerAt = undefined;
        }
        const pending = receiver.warmFrame;
        if (pending) {
            if (Number.isInteger(metadata?.rtpTimestamp)) {
                const delta = (metadata.rtpTimestamp - pending.stamp) >>> 0;
                if (delta > 0 && delta < 0x80000000) pending.visible = true;
                if (pending.visible) resumeReceiver(receiver);
                else sampleNextFrame(receiver);
            } else {
                // Engines omitting RTP metadata must prove decoder progress.
                receiver.warmFrame = null;
            }
        }
        if (receiver.readingStats && receiver.recovering) {
            sampleNextFrame(receiver);
            return;
        }
        reportStats(receiver);
    });
}

// On a promoted surface the first advancing frame callback is stronger
// evidence than decoder statistics. Either it or the heartbeat may arrive
// last. Both gates still apply, and the input channel separately checks sync.
function resumeReceiver(receiver, inbound) {
    if (session !== receiver || !receiver.recovering || !screenVideo.videoWidth || !screenVideo.videoHeight ||
        !canResumeIncumbent(receiver) || receiver.pendingPause ||
        receiver.peer.connectionState !== 'connected' || receiver.lastProbe < receiver.recovering ||
        performance.now() - receiver.lastProbe > heartbeatDeadline) return false;
    if (receiver.warmFrame) {
        if (!receiver.warmFrame.visible) {
            sampleNextFrame(receiver);
            return false;
        }
    } else {
        if (!inbound) return false;
        if (receiver.resumeFrames === null || receiver.resumeStream !== inbound.id ||
            inbound.framesDecoded < receiver.resumeFrames) {
            receiver.resumeStream = inbound.id;
            receiver.resumeFrames = inbound.framesDecoded;
        }
        if (inbound.framesDecoded <= receiver.resumeFrames) {
            // Chromium can publish before flushing decoder counters.
            sampleNextFrame(receiver);
            return false;
        }
    }
    receiver.warmFrame = null;
    receiver.retriedDirect = false;
    receiver.recovering = 0;
    // A failed standby only forces the next attempt in that outage to
    // restart in place. A recovered incumbent can try a new path again.
    receiver.skipStandby = false;
    const path = receiver.standby;
    if (!path) {
        receiver.restartRound = 0;
        receiver.restartPreparing = false;
        receiver.warming = '';
    } else if (!receiver.manualRoute && (!receiver.warming || receiver.warming === 'loss')) {
        // A late answer still consumes a signaling round. Finish it in
        // the background without replacing a recovered transport.
        if (path.sent && !path.answered) path.incumbentRecovered = true;
        else rejectStandby(receiver, path);
    }
    announceRoutes(receiver);
    screenVideo.muted = !receiver.playAudio;
    RemoteLink.report(receiver.id, 'connected');
    if (receiver.clipboardEpoch) RemoteLink.clipboardState(receiver.id, receiver.clipboardEpoch);
    receiver.files.ready();
    receiver.input.transport(true);
    return true;
}

// These are observations from the current authenticated negotiation. A
// missing srflx record is not a NAT classification (a public host or an
// mDNS-only interface may have none). Never forward addresses or ICE IDs.
function hasMappedUDP(sdp) {
    return /^a=candidate:\S+ 1 udp \d+ \S+ \d+ typ srflx\b/im.test(sdp || '');
}

function directEvidence(receiver, sample, stats) {
    if (sample.path === 'direct') {
        if (receiver.relayEvidence) {
            const { mapped, succeeded, tries } = receiver.relayEvidence;
            sample.probe = { state: 'restored', mapped, succeeded, tries };
            receiver.relayEvidence.restored = true;
        }
        return;
    }
    if (sample.path !== 'relay') return;
    let evidence = receiver.relayEvidence;
    if (!evidence || evidence.restored || evidence.epoch !== receiver.statsEpoch) {
        evidence = receiver.relayEvidence = {
            epoch: receiver.statsEpoch,
            mapped: Number(hasMappedUDP(receiver.peer.localDescription?.sdp)) +
                2 * Number(hasMappedUDP(receiver.remoteSDP)),
            succeeded: false
        };
    }
    if (!evidence.succeeded) {
        for (const pair of stats.values()) {
            if (pair.type !== 'candidate-pair' || pair.state !== 'succeeded') continue;
            if ([pair.localCandidateId, pair.remoteCandidateId].every(id => {
                const c = stats.get(id);
                return c?.protocol === 'udp' && ['host', 'srflx', 'prflx'].includes(c.candidateType);
            })) {
                evidence.succeeded = true;
                break;
            }
        }
    }
    evidence.tries = receiver.directTries || 0;
    const state = receiver.preferredRoute !== 'auto' ? 'pinned' :
        !receiver.handoff || !receiver.canRestart ? 'unavailable' :
        receiver.warming === 'direct' ? 'checking' : receiver.directOutcome ||
        (receiver.nextDirectCheck && performance.now() >= receiver.nextDirectCheck ? 'deferred' : 'waiting');
    sample.probe = { state, mapped: evidence.mapped, succeeded: evidence.succeeded, tries: evidence.tries };
}

async function reportStats(receiver) {
    if (session !== receiver || receiver.readingStats) return;
    receiver.readingStats = true;
    const epoch = receiver.statsEpoch;
    try {
        let stats = await receiver.peer.getStats();
        if (session !== receiver || epoch !== receiver.statsEpoch) return;
        if (receiver.hostLeg) stats = confirmedHostLeg(stats, receiver, performance.now());
        if (receiver.traffic.sample(stats)) {
            RemoteLink.updateTraffic(receiver.id, receiver.traffic.total, receiver.traffic.relay);
        }
        if (!receiver.phone && receiver.traffic.relay > receiver.reportedRelayBytes &&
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
            if (receiver.peer.connectionState !== 'connected' ||
                (receiver.recovering && !resumeReceiver(receiver, inbound))) return;
            // A stats interval can see decoded frames before the renderer
            // calls back. Do not substitute a poll time for presentation.
            if (receiver.answerAt === undefined) cancelFrameSample(receiver);
            const transport = stats.get(inbound.transportId) ?? reports.find(report =>
                report.type === 'transport' && report.dtlsState === 'connected' &&
                report.selectedCandidatePairId);
            const pair = stats.get(transport?.selectedCandidatePairId);
            const local = stats.get(pair?.localCandidateId);
            const remote = stats.get(pair?.remoteCandidateId);
            const audio = reports.find(report => report.type === 'inbound-rtp' && report.kind === 'audio' &&
                report.totalSamplesReceived > 0);
            const sample = receiver.stats.sample(inbound, audio, transport, pair, local, remote);
            if (receiver.firstFrameMs !== undefined) sample.firstFrameMs = receiver.firstFrameMs;
            Object.assign(sample, receiver.input.clickStats?.());
            const format = stats.get(inbound.codecId)?.mimeType?.toLowerCase();
            if (format === 'video/h264') sample.codec = 'H.264';
            if (format === 'video/av1') sample.codec = 'AV1';
            if (format === 'video/h265') sample.codec = 'H.265';
            receiver.playoutSample = sample;
            updatePlayout(receiver);
            if (receiver.handoff) observeRelay(receiver, sample, performance.now());
            if (!receiver.phone) directEvidence(receiver, sample, stats);
            if (receiver.guard) Object.assign(sample, receiver.guard);
            if (receiver.appliedVideo) Object.assign(sample, receiver.appliedVideo);
            if (receiver.videoPolicy === 'h264' || receiver.videoPolicy === 'native')
                sample.videoPolicy = receiver.videoPolicy;
            announceClipboardPreference(receiver);
            receiver.reportedFrames = (receiver.frameOffset || 0) + inbound.framesDecoded;
            RemoteLink.updateVideo(receiver.id, receiver.reportedFrames,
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
    const streamLeg = receiver.repairFeedback && receiver.decoderLoad && receiver.videoSettings &&
        receiver.playoutSample?.path === 'relay' && ['tcp','tls'].includes(receiver.playoutSample.protocol);
    sendSession(receiver.control, 'quality/net/' + loss +
        '/' + milliseconds(rtt) + '/' + milliseconds(emitted > 0 ? delay / emitted : NaN) +
        '/' + (Number.isFinite(nacks) && nacks >= 0 ? Math.min(999, Math.round(nacks)) : -1) +
        decoderFeedback + (streamLeg ? '/s' : ''));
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
    receiver.pointer?.pulse();
    if (receiver.warmFrame?.visible) resumeReceiver(receiver);
    if (receiver.recovering && canResumeIncumbent(receiver) && receiver.resumeFrames === null &&
        receiver.peer.connectionState === 'connected') reportStats(receiver);
    return true;
}

function holdReceiver(receiver, notify = true) {
    receiver.networkDue = 0;
    if (receiver.recovering) return;
    receiver.pointer?.pause();
    receiver.recovering = performance.now();
    receiver.answerAt = undefined;
    receiver.warmFrame = null;
    receiver.profileResize = null;
    cancelScaleRefresh(receiver);
    announceRoutes(receiver);
    receiver.statsEpoch++;
    cancelFrameSample(receiver);
    receiver.resumeFrames = null;
    receiver.decodeWatch = null;
    receiver.playoutSample = null;
    receiver.qualitySample = null;
    receiver.viewportEdge = 0;
    receiver.nextEdge = null;
    receiver.stats.reset();
    screenVideo.muted = true;
    receiver.input.transport(false);
    clearReceiverClipboard(receiver);
    receiver.files.pause();
    RemoteLink.report(receiver.id, receiver.standby?.committing && !notify ? 'route-changing' : 'recovering');
    if (!notify) return;
    requestHostPause(receiver);
}

function requestHostPause(receiver) {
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
    RemoteLink.report(receiver.id, 'restart-pending');
    RemoteLink.restartCandidates(receiver.id, receiver.restartRound);
}

// Only preflight while no other route or display request owns the session.
// A short loss must not eagerly pause a working connection.
function warmReceiverPath(receiver, reason) {
    const now = performance.now();
    if (session !== receiver || !receiver.handoff || !receiver.canRestart || !receiver.seenVideo ||
        receiver.restartRound || receiver.recovering || receiver.skipStandby || receiver.displayWaiting ||
        receiver.files.picking || receiver.files.transfer || now < receiver.tryRestartAfter ||
        (reason === 'loss' && now < (receiver.warmAfter || 0))) return false;
    receiver.warmAfter = now + 6000;
    receiver.warming = reason;
    receiver.restartRound = receiver.nextRound;
    receiver.restartPreparing = true;
    announceRoutes(receiver);
    RemoteLink.restartCandidates(receiver.id, receiver.restartRound);
    return true;
}

// Match icegather.UDPBindingURL. Only a configured plain UDP endpoint can
// provide this fallback. Never redirect TURN/TCP, TLS or DTLS traffic.
function udpBindingURL(url) {
    const match = /^(?:turn|stun):([a-z0-9.-]+|\[[0-9a-f:.]+\])(?::(\d{1,5}))?(?:\?transport=udp)?$/i.exec(url);
    if (!match) return '';
    const port = Number(match[2] ?? 3478);
    return port > 0 && port <= 65535 ? 'stun:' + match[1].toLowerCase() + ':' + port : '';
}

function relayTransport(url) {
    if (typeof url !== 'string' || !/^turns?:/i.test(url)) return '';
    return /^turns:/i.test(url) || /[?&]transport=tcp(?:&|$)/i.test(url) ? 'tcp' : 'udp';
}

function routeOptions(iceServers) {
    const types = new Set(iceServers.flatMap(server => [].concat(server.urls).map(relayTransport)));
    return (types.has('udp') ? 'u' : '') + (types.has('tcp') ? 't' : '');
}

function manualIceConfiguration(previous, iceServers, route) {
    if (route === 'auto') return { ...previous, iceServers, iceTransportPolicy: 'all' };
    if (route !== 'udp' && route !== 'tcp') return null;
    const selected = iceServers.map(server => ({ ...server,
        urls: [].concat(server.urls).filter(url => relayTransport(url) === route) })).filter(server => server.urls.length);
    return selected.length ? { ...previous, iceServers: selected, iceTransportPolicy: 'relay' } : null;
}

function announceRoutes(receiver) {
    if (typeof RemoteLink.routeOptions !== 'function') return;
    const routes = receiver.canRestart && receiver.seenVideo && !receiver.recovering && !receiver.restartRound &&
        !receiver.displayWaiting && !receiver.files.picking && !receiver.files.transfer &&
        performance.now() >= (receiver.manualAfter || 0)
        ? receiver.routes : '';
    if (receiver.announcedRoutes === routes) return;
    receiver.announcedRoutes = routes;
    RemoteLink.routeOptions(receiver.id, routes);
}

// Ask only for transports already provided by this session's signaling
// service. No credentials or user-entered addresses cross the UI bridge.
window.requestReceiverRoute = function (id, route) {
    const receiver = session;
    if (receiver?.id !== id || !receiver.supported || !receiver.canRestart || !receiver.routes ||
        !receiver.seenVideo || receiver.recovering || receiver.restartRound || receiver.files.picking ||
        receiver.files.transfer || receiver.displayWaiting || receiver.peer.connectionState !== 'connected' ||
        performance.now() < (receiver.manualAfter || 0) ||
        !(route === 'auto' || route === 'udp' && receiver.routes.includes('u') ||
          route === 'tcp' && receiver.routes.includes('t'))) return false;
    receiver.manualRoute = route;
    receiver.networkDue = 0;
    receiver.manualAfter = performance.now() + 5000;
    receiver.restartRound = receiver.nextRound;
    receiver.restartPreparing = true;
    announceRoutes(receiver);
    RemoteLink.restartCandidates(id, receiver.restartRound);
    return true;
};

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

function hevcReceiveLevel(fmtp) {
    const fields = new Map();
    for (const parameter of (fmtp || '').toLowerCase().split(';')) {
        const item = parameter.trim();
        const eq = item.indexOf('=');
        if (eq < 1 || fields.has(item.slice(0, eq))) return 0;
        fields.set(item.slice(0, eq), item.slice(eq + 1));
    }
    if (fields.get('profile-id') !== '1' || fields.get('tier-flag') !== '0' ||
        (fields.get('profile-space') ?? '0') !== '0' || (fields.get('tx-mode') ?? 'srst') !== 'srst' ||
        (fields.get('sprop-max-don-diff') ?? '0') !== '0') return 0;
    const level = fields.get('level-id');
    if (['153', '156', '180', '183', '186'].includes(level)) return 153;
    return ['123', '150'].includes(level) ? 123 : 0;
}

function mainProfileOffer(sdp, av1Level, hevcLevel) {
    const av1 = av1Level === 9 || av1Level === 14;
    const hevc = hevcLevel === 123 || hevcLevel === 153;
    if (!av1 && !hevc) return sdp;
    const main = new Map();
    for (const match of sdp.matchAll(/^a=rtpmap:(\d+) (AV1|H265)\/90000\r?$/gim)) main.set(match[1], match[2].toLowerCase());
    return sdp.replace(/^a=fmtp:\d+ [^\r\n]+/gm, line => {
        const codec = main.get(line.slice(7, line.indexOf(' ')));
        const fmtp = line.slice(line.indexOf(' ') + 1);
        if (hevc && codec === 'h265') {
            const level = Math.min(hevcReceiveLevel(fmtp), hevcLevel);
            return level ? line.replace(/\blevel-id=\d+/i, 'level-id=' + level) : line;
        }
        const parameters = fmtp.toLowerCase().split(';').map(value => value.trim());
        if (av1 && codec === 'av1' && parameters.includes('profile=0') &&
            parameters.includes('tier=0')) return line.replace(/\blevel-idx=\d+/i, 'level-idx=' + av1Level);
        return line;
    });
}

async function installReceiverOffer(peer, offer, receiver) {
    if (receiver.av1Level || receiver.hevcLevel) {
        const sdp = mainProfileOffer(offer.sdp, receiver.av1Level, receiver.hevcLevel);
        if (sdp !== offer.sdp) return peer.setLocalDescription({ type: offer.type, sdp });
    }
    return peer.setLocalDescription(offer);
}

// Some WebViews accept setCodecPreferences and createOffer but reject
// those same codecs while applying the local receive parameters. ERROR_CONTENT
// can be sticky on that peer even when signalingState still reads "stable".
function localMediaRejected(error) {
    if (!error || ['AbortError', 'SecurityError', 'NotAllowedError'].includes(error.name)) return false;
    return ['InvalidModificationError', 'InvalidAccessError', 'NotSupportedError', 'OperationError'].includes(error.name) ||
        /ERROR_CONTENT|video description recv parameters|setCodecPreferences|unsupported (?:codec|level)/i.test(error.message);
}

function basicH264(codecs) {
    // Prefer the exact baseline advertised by the host. Use a genuine
    // capability object returned by the engine, never invent a profile.
    const profile = codec => (codec.sdpFmtpLine || '').toLowerCase().split(';')
        .some(x => x.trim() === 'profile-level-id=42e01f');
    return codecs.find(profile) || codecs[0];
}

function describeReceiver(sdp, { highRefresh, fullHD, ultraHD, quadHD, ultraHD60, ultraHD120, quadHD120Height,
                                hz144, quadHD144Height, ultraHD144 }) {
    const receiveLevel = ultraHD144 ? 'e03d' : ultraHD120 || quadHD144Height === 1600 ? 'e03c' :
        ultraHD60 || quadHD120Height || hz144 ? 'e034' :
        highRefresh || ultraHD || quadHD ? 'e033' : fullHD ? 'e02a' : '';
    if (!receiveLevel) return sdp;
    return sdp.replace(/^a=fmtp:\d+ [^\r\n]+/gm, line => {
        const parameters = line.slice(line.indexOf(' ') + 1).toLowerCase().split(';').map(value => value.trim());
        return parameters.includes('profile-level-id=42e01f') &&
            parameters.includes('packetization-mode=1') && parameters.includes('level-asymmetry-allowed=1')
            ? line + ';max-recv-level=' + receiveLevel : line;
    });
}

// A phone invitation is receive-only for the lifetime of this peer. No
// desktop event listeners, media senders or file/clipboard channels exist.
// The phone can offer a temporary visual marker, never touch injection.
// The same page serves Android WebView and Windows WebView2.
function phonePoint(video, x, y) {
    if (!(video.videoWidth > 0 && video.videoHeight > 0)) return;
    const box = video.getBoundingClientRect();
    const scale = Math.min(box.width / video.videoWidth, box.height / video.videoHeight);
    const w = video.videoWidth * scale, h = video.videoHeight * scale;
    const u = (x - box.left - (box.width - w) / 2) / w;
    const v = (y - box.top - (box.height - h) / 2) / h;
    if (!(u >= 0 && u <= 1 && v >= 0 && v <= 1)) return;
    return [u, v].map(n => Math.round(n * 65535).toString(16).padStart(4, '0')).join('');
}

function attachPhonePointer(receiver) {
    const button = document.getElementById?.('phone-pointer');
    if (!receiver.phone || !button || receiver.pointer || receiver.pointerRevoked) return;
    const events = new AbortController();
    const video = screenVideo;
    let armed = false;
    function select(value) {
        armed = value;
        button.setAttribute('aria-pressed', String(armed));
        button.textContent = armed ? '点选画面标注 · 取消' : '标注位置';
        video.style.cursor = armed ? 'crosshair' : 'default';
    }
    const pause = () => { select(false); button.hidden = true; };
    pause();
    button.addEventListener('click', () => {
        if (session === receiver && !button.hidden && !receiver.recovering) select(!armed);
    }, { signal: events.signal });
    video.addEventListener('click', event => {
        if (!armed || session !== receiver || receiver.recovering || event.button !== 0) return;
        select(false);
        const xy = phonePoint(video, event.clientX, event.clientY);
        if (xy && receiver.probeSequence && performance.now() - receiver.lastProbe <= 1400 &&
            receiver.peer.connectionState === 'connected' && !receiver.control.bufferedAmount) {
            sendSession(receiver.control, 'point/' + receiver.probeSequence + '/' + xy);
        }
    }, { signal: events.signal });
    window.addEventListener('blur', () => select(false), { signal: events.signal });
    receiver.pointer = {
        pulse() { if (session === receiver && !receiver.recovering) button.hidden = false; },
        pause,
        close() {
            events.abort();
            pause();
            video.style.cursor = '';
            receiver.pointer = null;
        }
    };
}

function watchOnlyInput() {
    return {
        active: false, physicalMouse() {}, mouseHover() {}, useLocalControl() {}, mapButtons() {},
        useTool: () => false, setMappedKeys: () => false, setPrivacy: () => false,
        release() {}, transport() {}, close() {}
    };
}

window.watchPhone = (id, iceServers) => window.connectReceiver(id, iceServers, false, false, false, false,
    false, false, false, false, false, false, false, 0, { phone: true });

window.connectReceiver = (...args) => connectWithVideoPolicy('full', args);

async function connectWithVideoPolicy(videoPolicy, args) {
    const [id, iceServers = [], restart = false, highRefresh = false, fullHD = false, ultraHD = false,
        quadHD = false, ultraHD60 = false, localControl = true, qhd1600 = false, autoRouteAudio = true,
        ultraHD120 = false, directTouch = false, quadHD120Height = 0, highRate = {}] = args;
    const phone = highRate.phone === true;
    document.getElementById?.('desktop')?.setAttribute('aria-label', phone ? '手机屏幕 · 仅观看' : 'Windows 桌面');
    const signalRestart = !phone && restart;
    const hz144 = highRefresh && fullHD && highRate.full === true;
    const quadHD144Height = hz144 && quadHD && quadHD120Height >= highRate.quad &&
        (highRate.quad === 1440 || (qhd1600 && highRate.quad === 1600)) ? highRate.quad : 0;
    const ultraHD144 = hz144 && ultraHD120 && highRate.ultra === true;
    window.stopReceiver();
    let receiver;
    let peer;
    try {
        let certificate;
        if (signalRestart && typeof ReceiverChannels === 'function' &&
            typeof RTCPeerConnection.generateCertificate === 'function' &&
            typeof screenVideo.requestVideoFrameCallback === 'function') {
            const generation = receiverGeneration;
            try {
                certificate = await RTCPeerConnection.generateCertificate({ name: 'ECDSA', namedCurve: 'P-256' });
            } catch { /* Older webviews retain ordinary ICE restart. */ }
            if (generation !== receiverGeneration) return;
        }
        peer = new RTCPeerConnection(certificate ? { iceServers, certificates: [certificate] } : { iceServers });
        const channels = certificate ? new ReceiverChannels(peer) : peer;
        const control = channels.createDataChannel('romate-session/1');
        if (phone) peer.ondatachannel = event => event.channel.close();
        const pulse = phone ? { readyState: 'closed' } :
            channels.createDataChannel('romate-health/1', { ordered: false, maxRetransmits: 0 });
        const clipboard = phone ? { readyState: 'closed' } : channels.createDataChannel('romate-clipboard/1');
        clipboard.binaryType = 'arraybuffer';
        function reportControl(state) {
            // The handoff report below revokes control and privacy in the
            // same UI update. Avoid a synchronous round trip to the old
            // decoder and a transient view-only state during promotion.
            if (state === 'control-paused' && receiver.recovering && receiver.standby?.committing) return;
            updatePlayout(receiver);
            RemoteLink.report(id, state);
            if (state === 'control') receiver.retiring?.ready();
        }
        const input = phone ? watchOnlyInput() : openDesktopInput(channels, () => reportControl('control'),
            () => reportControl('control-paused'),
            () => RemoteLink.report(id, 'ended'), () => RemoteLink.keyboardRequested(id), localControl, directTouch,
            state => RemoteLink.privacyState(id, state), (syncExpired = false) => {
                if (session !== receiver) return;
                if (receiver.recovering) {
                    // A host may already be waiting for the sync echo while
                    // the decoder is still waiting for a recovery frame.
                    if (syncExpired && !receiver.pendingPause) requestHostPause(receiver);
                    return;
                }
                if (!syncExpired && receiver.supported && receiver.inputRecovery &&
                    sendSession(receiver.control, 'input/resync')) return;
                if (receiver.supported && receiver.reliablePause) holdReceiver(receiver);
                else RemoteLink.report(id, 'ended');
            }, () => reportControl('shortcuts'));
        receiver = {
            id, phone, videoPolicy, peer, certificate, channels, control, pulse, input, clipboard, metrics: null, monitor: null, statsEpoch: 0,
            gathering: new AbortController(),
            clipboardEpoch: '', previousClipboardEpoch: '', lastClipboardReceive: -Infinity, lastClipboardSend: -Infinity,
            supported: false, lastProbe: 0, recovering: 0, resumeFrames: null,
            canRestart: false, restartRound: 0, nextRound: 1, tryRestartAfter: 0, remoteSDP: null,
            routes: routeOptions(iceServers), manualRoute: '', manualAfter: 0, announcedRoutes: '',
            preferredRoute: 'auto', directTries: 0, nextDirectCheck: 0,
            slowRoute: null, relayTries: 0, relayRetryAfter: 0,
            remoteMedia: new MediaStream(), audioReady: false, playAudio: false, audioLogged: false, audioEnergy: 0,
            autoRouteAudio, audioOnDemand: false, audioSequence: 0, sentAudioSequence: 0,
            qualityMode: '', qualityTiers: '', qualitySample: null, pendingQuality: null, videoSettings: null,
            stats: new ReceiverStats(),
            traffic: new ReceiverTraffic(),
            reportedRelayBytes: 0,
            resolutionMode: '', pendingResolution: null,
            displays: [], displayActive: '', displayWaiting: false,
            highRefresh, fullHD, ultraHD, quadHD, ultraHD60, ultraHD120, quadHD120Height,
            hz144, quadHD144Height, ultraHD144
        };
        const canReceive60 = fullHD || quadHD || ultraHD60;
        receiver.files = phone ? { ready() {}, pause() {}, close() {}, command: () => false } :
            new ReceiverFiles(id, channels, () => session === receiver && !receiver.recovering &&
            receiver.peer.connectionState === 'connected', () => receiver.playoutSample, () => input.recentOperation);
        session = receiver;
        if (!phone) attachPreview(receiver);
        clipboard.onmessage = ({ data }) => handleClipboardMessage(receiver, data);
        clipboard.onclose = () => {
            if (session === receiver) clearReceiverClipboard(receiver);
        };
        control.onopen = () => {
            if (session !== receiver) return;
            sendSession(control, 'recover/1');
            if (phone) return;
            sendSession(control, 'cursor/2');
            if (typeof screenVideo.requestVideoFrameCallback === 'function' && sendSession(control, 'display/1')) {
                sendSession(control, 'display/scale/1');
            }
            if (certificate) sendSession(control, 'handoff/1');
            if (signalRestart) sendSession(control, 'restart/1');
        };
        control.onclose = () => {
            if (session === receiver) RemoteLink.report(id, 'ended');
        };
        control.onmessage = ({ data }) => {
            if (session !== receiver || typeof data !== 'string') return;
            if (receiveProbe(receiver, control, data)) return;
            if (phone && receiver.supported && data === 'point/1') {
                attachPhonePointer(receiver);
                return;
            }
            if (phone && receiver.supported && data === 'point/revoked') {
                receiver.pointerRevoked = true;
                receiver.pointer?.close();
                return;
            }
            if (phone && receiver.supported && receiver.phoneAudio && data === 'audio/revoked') {
                // Local withdrawal lasts for this invitation, including
                // after reconnect and any late capability announcement.
                receiver.phoneAudio = receiver.audioReady = receiver.audioOnDemand = receiver.playAudio = false;
                screenVideo.muted = true;
                updatePlayout(receiver);
                RemoteLink.report(id, 'audio-revoked');
                return;
            }
            if (phone && receiver.supported && receiver.phoneAudio &&
                (data === 'audio/1' && !receiver.audioOnDemand || /^audio\/(?:stopped|failed)\/[1-9]\d{0,9}$/.test(data))) {
                handleAudioMessage(receiver, data);
                return;
            }
            if (phone && (data !== 'recover/1' || receiver.supported)) return;
            if (data === 'recover/1') {
                receiver.supported = true;
                receiver.lastProbe = performance.now();
            } else if (data === 'recover/pause') {
                receiver.reliablePause = true;
            } else if (data === 'recover/input') {
                receiver.inputRecovery = true;
            } else if (certificate && data === 'handoff/1') {
                receiver.handoff = true;
            } else if (receiver.handoff && /^ice\/host\/(direct|relay|udp|tcp|tls)$/.test(data)) {
                const protocol = data.slice('ice/host/'.length);
                receiver.hostLeg = protocol === 'direct' ? null : { peer: receiver.peer, protocol, at: performance.now() };
            } else if (data === 'quality/decode/1') {
                receiver.decoderLoad = true;
            } else if (data === 'quality/viewport/1') {
                receiver.viewportSupported = true;
            } else if (data === 'quality/repair/1') {
                receiver.repairFeedback = true;
            } else if (data === 'quality/profile/1') {
                receiver.videoProfiles = true;
            } else if (/^remember\/rg1-[A-Za-z0-9_-]{43}$/.test(data)) {
                RemoteLink.rememberWindows(id, data.slice('remember/'.length));
            } else if (signalRestart && /^restart-key\/[A-Za-z0-9_-]{43}$/.test(data)) {
                RemoteLink.enableRestart(id, data.slice('restart-key/'.length));
            } else if (data.startsWith('audio/')) {
                handleAudioMessage(receiver, data);
            } else if (data.startsWith('display/')) {
                handleDisplayMessage(receiver, data);
            } else if (/^quality\/guard\/[012]\/(?:0|[1-9]\d{0,4})\/[01]$/.test(data)) {
                const [, , reason, limit, constrained] = data.split('/');
                const kbps = Number(limit);
                if (kbps >= 80000 || kbps % (kbps > 16000 ? 1000 : 250)) return;
                receiver.guard = { rescue: Number(reason), budgetKbps: kbps, constrained: constrained === '1' };
            } else if (/^quality\/limit\/(?:0|[1-9]\d{0,5})\/(?:0|[1-9]\d{0,5})$/.test(data)) {
                const [, , value, ceiling] = data.split('/');
                const kbps = Number(value), maximum = Number(ceiling);
                const allowed = highRate.wide === true ? (receiver.colorOffered ? 500000 : 240000) : 80000;
                if (maximum > allowed || maximum % 1000 || !validVideoLimit(kbps, maximum)) return;
                receiver.maximumKbps = maximum;
                receiver.limitKbps = kbps;
                if (receiver.pendingLimit?.value === kbps || receiver.pendingLimit?.value > maximum)
                    receiver.pendingLimit = null;
                RemoteLink.updateLimit?.(id, kbps, maximum);
            } else if (data === 'quality/resolution/off') {
                receiver.resolutionMode = '';
                receiver.profileResize = null;
                receiver.appliedResolution = null;
                receiver.pendingResolution = null;
                RemoteLink.updateResolution(id, '', 0, 0);
            } else if (/^quality\/resolution\/[a012]\/[012]\/[0-9]{1,4}\/[0-9]{1,4}$/.test(data)) {
                const [, , selection, applied, width, height] = data.split('/');
                if (receiver.resolutionMode !== selection) receiver.qualitySample = null;
                receiver.resolutionMode = selection;
                receiver.appliedResolution = { tier: applied, width: Number(width), height: Number(height) };
                if (receiver.pendingResolution?.value === selection && receiver.pendingResolution.sentAt !== -Infinity)
                    receiver.pendingResolution = null;
                RemoteLink.updateResolution(id, receiver.pendingResolution?.value ?? selection, Number(width), Number(height));
                profileSizeApplied(receiver, selection, applied);
            } else if (/^quality\/settings\/[a01234]\/[a012345]\/[01234]\/[012345]\/(?:3?4?|345)$/.test(data)) {
                const [, , rate, fps, appliedRate, appliedFps, advertised] = data.split('/');
                const tiers = advertised.replace('3', highRefresh ? '3' : '').replace('4', canReceive60 ? '4' : '')
                    .replace('5', hz144 ? '5' : '');
                const options = 'a012' + tiers;
                if (![rate, fps, appliedRate, appliedFps].every(option => options.includes(option))) return;
                if (receiver.videoSettings?.rate !== rate || receiver.videoSettings?.fps !== fps) receiver.qualitySample = null;
                receiver.videoSettings = { rate, fps };
                const cadence = [15, 24, 30, 120, 60, 144];
                receiver.appliedVideo = { rateRequest: rate, rateApplied: Number(appliedRate),
                    fpsRequest: cadence[fps] || 0, fpsApplied: cadence[appliedFps] };
                receiver.qualityTiers = tiers;
                const pending = receiver.pendingQuality;
                if (pending && ((pending.sentAt !== -Infinity && pending.rate === rate && pending.fps === fps) ||
                    !options.includes(pending.rate) || !options.includes(pending.fps))) receiver.pendingQuality = null;
                RemoteLink.updateVideoSettings(id, receiver.pendingQuality?.rate ?? rate, receiver.pendingQuality?.fps ?? fps,
                    Number(appliedRate), Number(appliedFps), tiers);
            } else if (/^quality\/[a01234]\/[01234](?:\/(?:3|4|34))?$/.test(data)) {
                const [, mode, applied, advertised = ''] = data.split('/');
                const tiers = advertised.replace('3', highRefresh ? '3' : '').replace('4', fullHD ? '4' : '');
                if (!('a012' + tiers).includes(mode) || !('012' + tiers).includes(applied)) return;
                if (receiver.qualityMode !== mode) receiver.qualitySample = null;
                receiver.qualityMode = mode;
                receiver.qualityTiers = tiers;
                if (receiver.pendingQuality && (receiver.pendingQuality.mode === mode ||
                    !('a012' + tiers).includes(receiver.pendingQuality.mode))) receiver.pendingQuality = null;
                RemoteLink.updateQuality(id, mode, Number(applied), tiers);
            }
        };
        pulse.onmessage = ({ data }) => {
            if (typeof data === 'string' && data.startsWith('picture/')) {
                if (session === receiver && receiver.input.active) receiver.input.picture?.(data);
                return;
            }
            receiveProbe(receiver, pulse, data);
        };
        receiver.monitor = setInterval(() => {
            if (session !== receiver) return;
            if (receiver.audioOnDemand) sendAudioRequest(receiver);
            announceClipboardPreference(receiver);
            retryDisplaySeen(receiver);
            sendQualityRequest(receiver);
            if (!receiver.supported) return;
            updateDesktopEdge(receiver);
            announceRoutes(receiver);
            if (receiver.pendingPause && sendSession(receiver.control, receiver.pendingPause)) receiver.pendingPause = null;
            const now = performance.now();
            if (receiver.networkDue && now >= receiver.changedUntil) receiver.networkDue = 0;
            if (receiver.recovering && now - receiver.recovering >= 20000) {
                RemoteLink.report(id, 'recovery-expired');
            } else if (!receiver.files.picking && (now - receiver.lastProbe > heartbeatDeadline ||
                (now < receiver.changedUntil && receiver.peer.connectionState === 'disconnected'))) {
                holdReceiver(receiver);
                // A second peer does not interrupt recovery of the old one.
                // The grace period is still needed for an in-place restart.
                if (now < receiver.changedUntil || canPrepareStandby(receiver) ||
                    now - receiver.recovering >= restartAfterOutage) requestRestart(receiver);
            } else if (receiver.networkDue) {
                tryNetworkWarmup(receiver, now);
            } else if (now - receiver.lastProbe >= 1750 && receiver.decodeWatch &&
                now - receiver.decodeWatch.since >= 1200) {
                warmReceiverPath(receiver, 'loss');
            }
        }, 500);
        receiver.addMedia = peer => {
            const transceiver = peer.addTransceiver('video', { direction: 'recvonly' });
            const available = RTCRtpReceiver.getCapabilities('video')?.codecs || [];
            const h264 = available.filter(codec =>
                codec.mimeType.toLowerCase() === 'video/h264' &&
                codec.sdpFmtpLine?.includes('packetization-mode=1'));
            if (!h264?.length) {
                throw new Error('此设备的 WebView 未公开兼容的 H.264 解码能力');
            }
            const opus = RTCRtpReceiver.getCapabilities('audio')?.codecs.filter(codec =>
                codec.mimeType.toLowerCase() === 'audio/opus');
            if (phone || videoPolicy !== 'full') {
                if (videoPolicy === 'h264') transceiver.setCodecPreferences([basicH264(h264)]);
                else if (videoPolicy === 'full') transceiver.setCodecPreferences(h264);
                if (opus?.length) {
                    const audio = peer.addTransceiver('audio', { direction: 'recvonly' });
                    if (videoPolicy !== 'native') audio.setCodecPreferences(opus);
                    if (phone) receiver.phoneAudio = true;
                }
                return;
            }
            const av1 = available.filter(codec => {
                const parameters = (codec.sdpFmtpLine || '').toLowerCase().split(';').map(x => x.trim());
                return codec.mimeType.toLowerCase() === 'video/av1' && codec.clockRate === 90000 &&
                    parameters.includes('profile=0') && parameters.includes('tier=0') &&
                    parameters.some(x => /^level-idx=\d+$/.test(x));
            });
            const hevc = available.filter(codec => codec.mimeType.toLowerCase() === 'video/h265' &&
                codec.clockRate === 90000 && hevcReceiveLevel(codec.sdpFmtpLine));
            if (peer === receiver.peer) {
                receiver.hevcLevel = fullHD && hevc.length && typeof RemoteLink.updateHEVC === 'function' &&
                    typeof screenVideo.requestVideoFrameCallback === 'function' &&
                    (highRate.hevc === 123 || highRate.hevc === 153) ? highRate.hevc : 0;
                receiver.av1Level = fullHD && av1.length && typeof RemoteLink.updateAV1 === 'function' &&
                    typeof screenVideo.requestVideoFrameCallback === 'function' &&
                    (highRate.av1 === 9 || highRate.av1 === 14) ? highRate.av1 : 0;
                receiver.colorOffered = typeof RemoteLink.updateColor === 'function' &&
                    typeof screenVideo.requestVideoFrameCallback === 'function' &&
                    ['42e01f', 'f4001f'].every(profile => h264.some(c =>
                        c.sdpFmtpLine.toLowerCase().split(';').some(x => x.trim() === 'profile-level-id=' + profile)));
            }
            const repair = available.filter(codec => codec.mimeType.toLowerCase() === 'video/flexfec-03' &&
                codec.clockRate === 90000 && codec.sdpFmtpLine?.includes('repair-window=10000000'));
            const formats = [...h264, ...(receiver.av1Level ? av1 : []), ...(receiver.hevcLevel ? hevc : [])];
            try {
                transceiver.setCodecPreferences([...formats, ...repair]);
            } catch {
                try {
                    transceiver.setCodecPreferences(formats);
                } catch (error) {
                    if ((!receiver.av1Level && !receiver.hevcLevel) || peer !== receiver.peer) throw error;
                    receiver.av1Level = receiver.hevcLevel = 0;
                    transceiver.setCodecPreferences(h264);
                }
            }
            if (opus?.length) {
                peer.addTransceiver('audio', { direction: 'recvonly' }).setCodecPreferences(opus);
            }
        };
        receiver.bindActivePeer = peer => {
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
                    if (!receiver.recovering) RemoteLink.report(id, 'connected');
                    receiver.files.ready();
                    if (!receiver.metrics) {
                        receiver.waitingForFirstFrame = performance.now();
                        receiver.metrics = setInterval(() => reportStats(receiver), 1100);
                        sampleNextFrame(receiver);
                    } else if (receiver.recovering && canResumeIncumbent(receiver)) {
                        reportStats(receiver);
                    }
                } else if (peer.connectionState === 'disconnected' && receiver.supported) {
                    holdReceiver(receiver);
                } else if (peer.connectionState === 'failed' && receiver.canRestart && receiver.metrics) {
                    requestRestart(receiver);
                } else if (['disconnected', 'failed', 'closed'].includes(peer.connectionState)) {
                    RemoteLink.report(id, 'ended');
                }
            };
        };
        try {
            receiver.addMedia(peer);
            const local = await peer.createOffer();
            if (session !== receiver) return;
            await installReceiverOffer(peer, local, receiver);
        } catch (error) {
            if (session !== receiver || !localMediaRejected(error)) throw error;
            // No signaling has left this device. Discard the failed peer
            // and every handler before trying a narrower receive policy.
            // Standbys and ICE restarts must keep the policy that succeeded.
            if (videoPolicy === 'native') {
                window.stopReceiver();
                RemoteLink.report(id, 'video-incompatible');
                return;
            }
            return connectWithVideoPolicy(videoPolicy === 'full' ? 'h264' : 'native', args);
        }
        if (session !== receiver) return;
        receiver.bindActivePeer(peer);
        const offer = await localOffer(peer, iceServers.length ? 15000 : 8000, receiver.gathering.signal);
        if (session === receiver) {
            const description = phone ? offer.sdp : describeReceiver(offer.sdp, receiver)
                .replace(/^m=/m, 'a=x-romate-video-cursor:1\r\na=x-romate-audio-control:1\r\na=x-romate-audio-route:1\r\na=x-romate-video-settings:1\r\na=x-romate-saved-access:1\r\n' +
                    (typeof screenVideo.requestVideoFrameCallback === 'function' ?
                        'a=x-romate-resolution:1\r\na=x-romate-click-frame:1\r\n' : '') +
                    (certificate ? 'a=x-romate-handoff:1\r\n' : '') +
                    (receiver.colorOffered ? 'a=x-romate-color:444\r\n' : '') +
                    (receiver.av1Level ? 'a=x-romate-av1:1\r\n' : '') +
                    (receiver.hevcLevel ? 'a=x-romate-hevc:1\r\n' : '') +
                    (highRate.wide === true ? 'a=x-romate-wide-rate:1\r\n' : '') +
                    (ultraHD ? 'a=x-romate-uhd:1\r\n' : '') +
                    (ultraHD60 ? 'a=x-romate-uhd60:1\r\n' : '') +
                    (ultraHD120 ? 'a=x-romate-uhd120:1\r\n' : '') +
                    (quadHD ? 'a=x-romate-qhd:1\r\n' : '') +
                    (quadHD && qhd1600 ? 'a=x-romate-qhd1600:1\r\n' : '') +
                    (quadHD && highRefresh && (quadHD120Height === 1440 || (qhd1600 && quadHD120Height === 1600))
                        ? 'a=x-romate-qhd120:' + quadHD120Height + '\r\n' : '') +
                    (highRefresh ? 'a=x-romate-high-refresh:1\r\n' : '') +
                    (hz144 ? 'a=x-romate-hz144:1\r\n' : '') +
                    (quadHD144Height ? 'a=x-romate-qhd144:' + quadHD144Height + '\r\n' : '') +
                    (ultraHD144 ? 'a=x-romate-uhd144:1\r\n' : '') +
                    (fullHD ? 'a=x-romate-quality:4\r\n' : '') + 'm=');
            RemoteLink.sendOffer(id, description);
        }
    } catch (error) {
        if (receiver?.files && session !== receiver) return;
        if (session === receiver && receiver) window.stopReceiver();
        else peer?.close();
        RemoteLink.report(id, error.message);
    }
}

window.armReceiverRestart = function (id) {
    if (session?.id === id) {
        session.canRestart = true;
        announceRoutes(session);
    }
};

// An address update may be the only notification when switching radios.
// During the existing change window the regular monitor can retry *starting*
// a preflight deferred by a picker, file receipt, display or cooldown.
// A started negotiation consumes the event even if the peer declines it.
function tryNetworkWarmup(receiver, now) {
    if (session !== receiver || !receiver.networkDue || now < receiver.networkDue) return;
    if (now >= receiver.changedUntil || receiver.restartRound || receiver.recovering ||
        !receiver.handoff || !receiver.canRestart || receiver.peer.connectionState !== 'connected') {
        receiver.networkDue = 0;
        return;
    }
    if (now - receiver.lastProbe <= heartbeatDeadline && warmReceiverPath(receiver, 'network')) {
        receiver.networkDue = 0;
    }
}

window.receiverPathChanged = function (id) {
    const receiver = session;
    if (receiver?.id !== id) return;
    // The OS can announce a new route before the old ICE pair stops responding.
    const now = performance.now();
    receiver.changedUntil = now + 8000;
    receiver.networkDue = 0;
    if (receiver.pathTimer != null) clearTimeout(receiver.pathTimer);
    if (!receiver.files.picking && (receiver.peer.connectionState !== 'connected' || now - receiver.lastProbe > heartbeatDeadline)) {
        requestRestart(receiver);
    } else if (receiver.handoff && receiver.canRestart && receiver.seenVideo && !receiver.restartRound && !receiver.recovering) {
        // A single Wi-Fi association can produce several address updates.
        // Start one new candidate set while the previous route still works.
        receiver.networkDue = now + 160;
        receiver.pathTimer = setTimeout(() => tryNetworkWarmup(receiver, performance.now()), 160);
    }
};

window.deferReceiverRestart = function (id, round, permanent = false) {
    if (session?.id !== id || session.restartRound !== round) return;
    if (session.warming === 'direct' && session.directOutcome === 'negotiating')
        session.directOutcome = 'unverified';
    if (session.standby) {
        if (session.standby.committing) return;
        disposeStandby(session);
    }
    session.warming = '';
    session.restartRound = 0;
    session.restartPreparing = false;
    if (permanent) session.canRestart = false;
    if (session.manualRoute) {
        session.manualRoute = '';
        RemoteLink.report(id, 'route-unavailable');
    }
    session.tryRestartAfter = performance.now() + 1500;
    announceRoutes(session);
};

function recoveryIceConfiguration(previous, iceServers, networkChanged = false, retriedDirect = false) {
    const automatic = { ...previous, iceServers, iceTransportPolicy: 'all' };
    if (networkChanged || !retriedDirect) return automatic;
    const wasRelay = previous.iceTransportPolicy === 'relay';
    const hasUdpRelay = routeOptions(previous.iceServers).includes('u');
    if (wasRelay && !hasUdpRelay) return automatic;
    const relay = iceServers.map(server => ({ ...server, urls: [].concat(server.urls).filter(url =>
        relayTransport(url) && (!wasRelay || relayTransport(url) === 'tcp')) })).filter(server => server.urls.length > 0);
    return relay.length ? { ...previous, iceServers: relay, iceTransportPolicy: 'relay' } : automatic;
}

async function gatherRestartOffer(receiver, previous, configuration) {
    const peer = receiver.peer;
    peer.setConfiguration(configuration);
    const offer = await peer.createOffer({ iceRestart: true });
    if (!sameSessionRestart(previous, offer.sdp)) {
        throw new Error('ICE 重启无法保留原来的会话身份');
    }
    await installReceiverOffer(peer, offer, receiver);
    return await localOffer(peer, configuration.iceTransportPolicy === 'relay' ? 3500 : 5000, receiver.gathering?.signal, true);
}

function canPrepareStandby(receiver) {
    return receiver.handoff && !receiver.skipStandby && !receiver.displayWaiting && !receiver.files.picking;
}

window.createReceiverRestart = async function (id, round, iceServers) {
    const receiver = session;
    if (receiver?.id !== id || receiver.restartRound !== round || !receiver.restartPreparing) return;
    const peer = receiver.peer;
    receiver.restartPreparing = false;
    const original = peer.getConfiguration();
    try {
        receiver.routes = routeOptions(iceServers);
        const manual = receiver.manualRoute;
        const pinned = receiver.warming === 'network' && receiver.preferredRoute && receiver.preferredRoute !== 'auto';
        const comparing = receiver.warming === 'relay';
        const choice = manual || (pinned ? receiver.preferredRoute :
            comparing ? (receiver.routes.includes('u') ? 'udp' : 'tcp') : '');
        const configuration = choice ? manualIceConfiguration(original, iceServers, choice) :
            receiver.warming === 'direct' ? directConfiguration(original, iceServers) :
                recoveryIceConfiguration(original, iceServers, performance.now() < receiver.changedUntil, receiver.retriedDirect);
        if (!configuration || (comparing && !receiver.recovering &&
                (!slowDirect(receiver.playoutSample) || receiver.input.holding || !receiver.input.active)) ||
            ((manual || receiver.warming) &&
                (receiver.files.picking || receiver.files.transfer || receiver.displayWaiting))) {
            window.deferReceiverRestart(id, round);
            return;
        }
        if (receiver.warming === 'loss' && !receiver.recovering && performance.now() - receiver.lastProbe < 1250) {
            window.deferReceiverRestart(id, round);
            return;
        }
        if (canPrepareStandby(receiver)) {
            RemoteLink.report(id, 'restart-pending');
            return prepareStandby(receiver, round, configuration);
        }
        receiver.skipStandby = false;
        if (manual) {
            holdReceiver(receiver);
            RemoteLink.report(id, 'restart-pending');
        }
        clearTimeout(receiver.relayTimer);
        const previous = peer.currentLocalDescription.sdp;
        receiver.changedUntil = 0;
        if (configuration.iceTransportPolicy === 'relay') RemoteLink.report(id, 'restart-relay');
        let complete;
        try {
            complete = await gatherRestartOffer(receiver, previous, configuration);
        } catch (error) {
            if (session !== receiver) return;
            if (manual || !(error instanceof NoCandidatesError) || configuration.iceTransportPolicy !== 'relay') throw error;
            await peer.setLocalDescription({ type: 'rollback' });
            if (session !== receiver) return;
            complete = await gatherRestartOffer(receiver, previous, { ...configuration, iceServers, iceTransportPolicy: 'all' });
        }
        if (session === receiver) RemoteLink.sendRestart(id, round,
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
        if (session === receiver) RemoteLink.report(id, error.message);
    }
};

// The browser normally nominates the pair. Pion’s relay acceptance wait
// alone cannot give a slow direct check a head start in this role. Keep
// signaling non-trickle and feed the host's relay alternatives locally.
async function installAnswer(receiver, sdp, target = receiver) {
    const peer = target.peer;
    clearTimeout(target.relayTimer);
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
    const wait = receiver.restartRound ? 700 :
        hasMappedUDP(early) && hasMappedUDP(peer.localDescription.sdp) ? 2400 : 1200;
    await peer.setRemoteDescription({ type: 'answer', sdp: early });
    if (session !== receiver) return;
    target.relayTimer = setTimeout(async () => {
        for (const item of [...later, null]) {
            if (session !== receiver || target.remoteSDP !== sdp || peer.signalingState !== 'stable' ||
                (target !== receiver && receiver.standby !== target)) return;
            try {
                await peer.addIceCandidate(item);
            } catch {
                // An unsupported optional candidate must not lose other transports.
            }
        }
    }, wait);
}

window.acceptReceiverRestart = async function (id, round, sdp) {
    const receiver = session;
    if (receiver?.id !== id || receiver.restartRound !== round) return;
    if (receiver.standby) return acceptStandby(receiver, receiver.standby, sdp);
    try {
        // Chrome serializes the installed answer with its own attribute ordering.
        if (!receiver.remoteSDP || !sameSessionRestart(receiver.remoteSDP, sdp)) {
            throw new Error('ICE 重启应答与原会话身份不一致');
        }
        await installAnswer(receiver, sdp);
        if (session !== receiver) return;
        receiver.retriedDirect = true;
        receiver.hostLeg = null;
        receiver.remoteSDP = sdp;
        if (receiver.manualRoute) receiver.preferredRoute = receiver.manualRoute;
        receiver.manualRoute = '';
        receiver.restartRound = 0;
        receiver.nextRound++;
        receiver.tryRestartAfter = performance.now() + 2400;
        receiver.lastProbe = 0;
        receiver.statsEpoch++;
        receiver.resumeFrames = null;
        receiver.decodeWatch = null;
        RemoteLink.report(id, 'restart-accepted');
    } catch (error) {
        if (session === receiver) RemoteLink.report(id, error.message);
    }
};

window.acceptReceiverAnswer = async function (id, sdp) {
    const receiver = session;
    if (receiver?.id !== id) {
        return;
    }
    try {
        if (typeof screenVideo.requestVideoFrameCallback === 'function' &&
            !receiver.remoteSDP && receiver.answerAt === undefined) receiver.answerAt = performance.now();
        await installAnswer(receiver, sdp);
        if (session === receiver) receiver.remoteSDP = sdp;
    } catch (error) {
        if (session === receiver) RemoteLink.report(id, error.message);
    }
};
