// The UI and input handlers keep one logical set of channels. Each raw
// message is delivered only if its connection is still the active one.
class ReceiverChannels {
    constructor(peer) {
        this.peer = peer;
        this.bindings = [];
    }

    createDataChannel(label, options) {
        const stream = new EventTarget();
        const binding = { label, options, stream, raw: null };
        this.bindings.push(binding);
        Object.defineProperties(stream, {
            readyState: { get: () => binding.raw.readyState },
            bufferedAmount: { get: () => binding.raw.bufferedAmount },
            binaryType: { get: () => binding.raw.binaryType, set: value => binding.raw.binaryType = value }
        });
        stream.send = value => binding.raw.send(value);
        this.attach(binding, this.peer.createDataChannel(label, options));
        return stream;
    }

    attach(binding, raw) {
        const { stream } = binding;
        binding.raw = raw;
        // A coalesced move can be the last packet of a gesture. Its flush
        // must follow the active connection even if no more input arrives.
        const events = ['open', 'message', 'close'];
        if (binding.label === 'romate-motion/1') events.push('bufferedamountlow');
        for (const type of events) {
            raw['on' + type] = event => {
                if (raw !== binding.raw) return;
                const copy = type === 'message' ? new MessageEvent(type, { data: event.data }) : new Event(type);
                stream['on' + type]?.(copy);
                stream.dispatchEvent(copy);
            };
        }
    }

    prepare(peer) {
        const streams = new Map();
        for (const binding of this.bindings) {
            const raw = peer.createDataChannel(binding.label, binding.options);
            raw.binaryType = binding.raw.binaryType;
            streams.set(binding.label, raw);
        }
        return streams;
    }

    promote(peer, streams) {
        this.peer = peer;
        for (const binding of this.bindings) this.attach(binding, streams.get(binding.label));
    }
}

// A persistently long route can benefit from a different ISP path through
// TURN. Exclude queue growth, decoder stalls and large streams where
// duplicating media during a trial could make the original path worse.
function slowDirect(sample) {
    return sample?.path === 'direct' && Number.isFinite(sample.rttMs) && sample.rttMs >= 180 &&
        Number.isFinite(sample.recentMinRttMs) && sample.recentMinRttMs >= 160 &&
        sample.decodedFps > 0 && sample.videoKbps > 0 && sample.videoKbps <= 10000 &&
        Number.isFinite(sample.jitterMs) && sample.jitterMs <= 50 &&
        Number.isFinite(sample.lossPercent) && sample.lossPercent <= 2 &&
        Number.isFinite(sample.nacksPerSecond) && sample.nacksPerSecond <= 6 &&
        Number.isFinite(sample.bufferMs) && sample.bufferMs <= 150;
}

function compareRelay(receiver, sample, now) {
    if (!receiver.routes || receiver.preferredRoute !== 'auto' || !receiver.canRestart ||
        receiver.recovering || receiver.restartRound || receiver.displayWaiting ||
        receiver.files.picking || receiver.files.transfer || receiver.input.holding ||
        !receiver.input.active || !receiver.input.recentOperation || now - receiver.lastProbe > 1500 ||
        now < receiver.changedUntil || now < receiver.relayRetryAfter ||
        receiver.relayTries >= 2 || !slowDirect(sample)) {
        receiver.slowRoute = null;
        return;
    }
    const prior = receiver.slowRoute;
    if (!prior || now - prior.last > 2200) receiver.slowRoute = { start: now, last: now, count: 1 };
    else if (now - prior.last >= 800) {
        prior.count++;
        prior.last = now;
        if (prior.count >= 6 && now - prior.start >= 5000 && warmReceiverPath(receiver, 'relay')) {
            receiver.slowRoute = null;
            receiver.relayTries = (receiver.relayTries || 0) + 1;
            receiver.relayRetryAfter = now + 120000;
        }
    }
}

// Only run a finite number of STUN-only trials. Do not insist on a nearly
// perfect incumbent forever: it may be the relay that is losing packets.
const directDelays = [4000, 16000, 45000, 120000];

function resetDirectChecks(receiver) {
    receiver.nextDirectCheck = receiver.directTries = 0;
    receiver.moderateRelayAt = undefined;
    receiver.directOutcome = '';
}

function canCheckDirect(receiver, sample, now) {
    const last = receiver.moderateRelayAt;
    const missing = sample.nacksPerSecond == null;
    const sameMetric = missing === receiver.missingNacks;
    receiver.missingNacks = missing;
    receiver.moderateRelayAt = undefined;
    if (now - receiver.lastProbe > 1500 || receiver.input.holding || receiver.files.transfer ||
        receiver.files.picking || receiver.displayWaiting || !(sample.decodedFps > 0) ||
        !Number.isFinite(sample.rttMs) || !Number.isFinite(sample.lossPercent) ||
        !Number.isFinite(sample.bufferMs)) return false;
    // Some WebViews omit nackCount. Require clean progress on two
    // distinct, low-rate samples in place of treating it as zero.
    if (!missing && !Number.isFinite(sample.nacksPerSecond)) return false;
    if (!missing && sample.lossPercent <= 1 && sample.bufferMs <= 150 && sample.nacksPerSecond <= 6) return true;
    // The preview briefly shares the uplink. Limit it to smaller streams
    // with recent decoder progress, never a backlog of seconds or a freeze.
    if (!(sample.videoKbps > 0 && sample.videoKbps <= 3500) || sample.decodedFps < 3) return false;
    if (missing) {
        if (sample.lossPercent !== 0 || sample.bufferMs > 100) return false;
    } else if (now < receiver.nextDirectCheck + 6000 || sample.lossPercent > 4 || sample.bufferMs > 350 ||
        sample.nacksPerSecond > 18) return false;
    receiver.moderateRelayAt = now;
    return sameMetric && now - last >= 800 && now - last <= 2200;
}

function observeRelay(receiver, sample, now) {
    if (sample.path === 'direct') {
        resetDirectChecks(receiver);
        compareRelay(receiver, sample, now);
        return;
    }
    receiver.slowRoute = null;
    if (sample.path !== 'relay' || receiver.preferredRoute !== 'auto' || !receiver.canRestart ||
        receiver.directTries >= directDelays.length || receiver.recovering || receiver.restartRound ||
        (receiver.networkDue && now < receiver.changedUntil)) return;
    if (!receiver.nextDirectCheck) receiver.nextDirectCheck = now + directDelays[receiver.directTries];
    if (now < receiver.nextDirectCheck || !canCheckDirect(receiver, sample, now)) return;
    if (warmReceiverPath(receiver, 'direct')) {
        receiver.directTries++;
        receiver.nextDirectCheck = 0;
        receiver.directOutcome = 'negotiating';
    }
}

function directConfiguration(previous, servers) {
    const iceServers = servers.map(server => ({
        urls: [].concat(server.urls).filter(url => /^stuns?:/i.test(url))
    })).filter(server => server.urls.length);
    // A UDP TURN endpoint can also answer STUN Binding requests. A network
    // change must not leave a TURN-only installation probing private IPs
    // alone. Do not allocate a relay or send the issuer's TURN credentials.
    if (!iceServers.length) {
        const fallback = new Set(servers.flatMap(server => server.urls).map(udpBindingURL).filter(Boolean));
        if (fallback.size) iceServers.push({ urls: [...fallback] });
    }
    return { ...previous, iceServers, iceTransportPolicy: 'all' };
}

function acceptableDirect(previous, path, rttMs) {
    // A direct path can save relay traffic. Only take it if bidirectional
    // delay is comparable or better than the path the user is using.
    return previous?.path === 'relay' && path === 'direct' &&
        Number.isFinite(previous.rttMs) && Number.isFinite(rttMs) && rttMs >= 0 &&
        rttMs <= Math.min(600, previous.rttMs + 10);
}

function acceptableRelay(previous, path, rttMs, echoMs) {
    if (path !== 'relay' || !slowDirect(previous) || !Number.isFinite(rttMs) || rttMs < 0 ||
        !Number.isFinite(echoMs) || echoMs < 0) return false;
    const baseline = Math.min(previous.rttMs, previous.recentMinRttMs);
    return Math.max(rttMs, echoMs) <= Math.min(400, baseline - 50, baseline * 0.75);
}

async function verifyAlternative(receiver, path) {
    path.measuring = true;
    try {
        const stats = await path.peer.getStats();
        if (session !== receiver || receiver.standby !== path) return;
        const transport = [...stats.values()].find(report =>
            report.type === 'transport' && report.dtlsState === 'connected' && report.selectedCandidatePairId);
        const pair = stats.get(transport?.selectedCandidatePairId);
        const local = stats.get(pair?.localCandidateId), remote = stats.get(pair?.remoteCandidateId);
        const direct = candidate => candidate?.protocol === 'udp' &&
            ['host', 'srflx', 'prflx'].includes(candidate.candidateType);
        const kind = direct(local) && direct(remote) ? 'direct' : local?.candidateType === 'relay' ? 'relay' : '';
        // A new transport sometimes lacks its first ICE RTT. The channel
        // challenge still measures a full round trip, including dispatch.
        const delay = Number.isFinite(pair?.currentRoundTripTime) ? 1000 * pair.currentRoundTripTime : null;
        const directTrial = receiver.warming === 'direct';
        const better = receiver.warming === 'relay'
            ? acceptableRelay(receiver.playoutSample, kind, delay, path.echoMs)
            : acceptableDirect(receiver.playoutSample, kind, delay ?? path.echoMs);
        if (pair?.state !== 'succeeded' || !better) {
            // WebView can present the first picture before publishing its
            // transport stats. A single noisy first RTT is also inconclusive.
            // Retry within the same timeout, never on another connection.
            if (directTrial && receiver.playoutSample?.path === 'relay' &&
                (path.rechecks || 0) < 3 && (!kind || kind === 'direct')) {
                path.rechecks = (path.rechecks || 0) + 1;
                path.measureTimer = setTimeout(() => {
                    if (session !== receiver || receiver.standby !== path || path.committing) return;
                    path.measuring = false;
                    tryStandbyCommit(receiver, path);
                }, 250);
                return;
            }
            rejectStandby(receiver, path, kind === 'direct' && pair?.state === 'succeeded' ? 'slower' : 'unverified');
            return;
        }
        if (directTrial) {
            path.directRtt = delay ?? path.echoMs;
            path.measuredAt = performance.now();
        }
        path.measuring = false;
        path.verified = true;
        tryStandbyCommit(receiver, path);
    } catch {
        rejectStandby(receiver, path);
    }
}

function releasePreview(path) {
    clearTimeout(path.timeout);
    clearTimeout(path.relayTimer);
    clearTimeout(path.inputTimer);
    clearTimeout(path.measureTimer);
    if (path.frame != null) path.preview.cancelVideoFrameCallback(path.frame);
    path.preview.srcObject = null;
    path.preview.remove();
}

function disposeStandby(receiver) {
    const path = receiver.standby;
    if (!path) return;
    receiver.standby = null;
    if (!path.committing && path.token) sendSession(path.control, 'path/cancel/' + path.token);
    // The standby may have no transport yet, or close before flushing
    // cancel. Its signaling round is unique on the authenticated incumbent.
    if (!path.committing && path.sent && path.answered && path.remoteSDP)
        sendSession(receiver.control, 'path/drop/' + path.round);
    releasePreview(path);
    path.peer.close();
}

function rejectStandby(receiver, path, outcome = 'unverified') {
    if (session !== receiver || receiver.standby !== path) return;
    if (path.committing) {
        // A lost commit reply cannot safely be interpreted as a rollback.
        RemoteLink.report(receiver.id, 'ended');
        return;
    }
    if (receiver.warming === 'direct') receiver.directOutcome = outcome;
    disposeStandby(receiver);
    receiver.skipStandby = !!receiver.recovering;
    if (receiver.recovering && path.remoteSDP && !path.ready) receiver.retriedDirect = true;
    window.deferReceiverRestart(receiver.id, path.round);
    if (receiver.recovering) receiver.tryRestartAfter = 0;
}

// Closing an Android WebView peer can block the renderer for hundreds of
// milliseconds. Detach media and revoke every callback immediately, then
// give the new surface and ordered input sync a turn before freeing codecs.
// The host closes the old transport on ACK. Never retain a third peer.
function retirePrevious(receiver, previous) {
    receiver.retiring?.close();
    const retiring = receiver.retiring = {
        close() {
            if (receiver.retiring !== retiring) return;
            receiver.retiring = null;
            clearTimeout(retiring.limit);
            clearTimeout(retiring.settled);
            previous.close();
        },
        ready() {
            if (receiver.retiring === retiring && retiring.settled == null) {
                retiring.settled = setTimeout(retiring.close, 250);
            }
        }
    };
    retiring.limit = setTimeout(retiring.close, 1250);
}

function promoteStandby(receiver, path) {
    const previous = receiver.peer;
    previous.ontrack = previous.onconnectionstatechange = null;
    clearTimeout(receiver.relayTimer);
    receiver.channels.promote(path.peer, path.streams);
    if (path.inputSync) receiver.input.handoffSync(path.inputSync);
    receiver.peer = path.peer;
    receiver.hostLeg = null;
    receiver.frameOffset = receiver.reportedFrames || 0;
    receiver.standby = null;
    receiver.remoteMedia = path.media;
    receiver.remoteSDP = path.remoteSDP;
    receiver.statsEpoch++;
    receiver.stats.reset();
    receiver.lastProbe = 0;
    receiver.resumeFrames = null;
    receiver.decodeWatch = null;
    if (receiver.manualRoute || receiver.warming === 'network') resetDirectChecks(receiver);
    if (receiver.manualRoute) receiver.preferredRoute = receiver.manualRoute;
    receiver.manualRoute = '';
    receiver.warming = '';
    receiver.pendingPause = null;
    receiver.restartRound = 0;
    receiver.restartPreparing = false;
    receiver.tryRestartAfter = performance.now() + 1500;
    receiver.retriedDirect = true;
    receiver.changedUntil = 0;
    receiver.skipStandby = false;
    receiver.bindActivePeer(path.peer);
    // Keep the decoded surface alive. Attaching its MediaStream to the
    // old element creates a second startup buffer in Chromium.
    clearTimeout(path.timeout);
    clearTimeout(path.relayTimer);
    clearDisplayBoundary(receiver);
    cancelFrameSample(receiver);
    const oldVideo = screenVideo;
    screenVideo = path.preview;
    screenVideo.classList.remove('route-preview');
    screenVideo.removeAttribute('aria-hidden');
    oldVideo.remove();
    oldVideo.srcObject = null;
    if (Number.isInteger(path.stamp)) receiver.warmFrame = { stamp: path.stamp, visible: false };
    sampleNextFrame(receiver);
    updatePlayout(receiver);
    retirePrevious(receiver, previous);
    if (!sendSession(receiver.control, 'path/ack/' + path.token)) {
        RemoteLink.report(receiver.id, 'ended');
    } else {
        RemoteLink.report(receiver.id, 'restart-accepted');
    }
}

// At rest the desktop still emits one frame every 250 ms. A busy decoder
// can deliver one IDR and then stall. While the incumbent is usable, insist
// on progress within three idle intervals before relinquishing its input.
const previewInterval = 750;

function sampleStandbyFrame(receiver, path) {
    if (path.frame != null) return;
    path.decoded = false;
    path.frame = path.preview.requestVideoFrameCallback((_, metadata) => {
        path.frame = null;
        if (session !== receiver || receiver.standby !== path || path.committing) return;
        const stamp = metadata?.rtpTimestamp;
        if (Number.isInteger(stamp) && Number.isInteger(path.stamp)) {
            const delta = (stamp - path.stamp) >>> 0;
            if (delta === 0 || delta >= 0x80000000) {
                sampleStandbyFrame(receiver, path);
                return;
            }
        }
        // Engines without RTP metadata still need separate callbacks on
        // this surface. They must also show decoder progress after commit.
        const now = performance.now();
        path.advancing = now - path.previewAt <= previewInterval;
        path.previewAt = now;
        path.stamp = stamp;
        path.decoded = true;
        tryStandbyCommit(receiver, path);
    });
}

// A bidirectional challenge and one host acknowledgement precede the
// ordinary fresh heartbeat / visible-frame / input sync barrier.
function tryStandbyCommit(receiver, path) {
    if (session !== receiver || receiver.standby !== path || path.committing ||
        !path.decoded || !path.ready || !path.remoteSDP || path.peer.connectionState !== 'connected') return;
    if (receiver.files.picking || receiver.files.transfer || receiver.displayWaiting ||
        (receiver.warming === 'loss' && !receiver.recovering && performance.now() - receiver.lastProbe < 1250)) {
        rejectStandby(receiver, path);
        return;
    }
    if ((receiver.warming === 'direct' || receiver.warming === 'relay') && !receiver.recovering) {
        if (receiver.preferredRoute !== 'auto' ||
            (receiver.warming === 'relay' && (!receiver.input.active || receiver.input.holding))) {
            rejectStandby(receiver, path);
            return;
        }
        if (!path.verified) {
            if (!path.measuring) verifyAlternative(receiver, path);
            return;
        }
        if (receiver.warming === 'direct' && !acceptableDirect(receiver.playoutSample, 'direct', path.directRtt)) {
            rejectStandby(receiver, path, 'slower');
            return;
        }
    }
    // Finish gestures and confirm the last ordered input on a responsive
    // route. Older hosts get one RTT of grace. Neither wait extends the
    // original standby or recovery timer.
    clearTimeout(path.inputTimer);
    const now = performance.now();
    const usable = !receiver.recovering && receiver.peer.connectionState === 'connected' &&
        now - receiver.lastProbe < 1250;
    if (usable && receiver.input.active) {
        const grace = Math.max(45, Math.min(300, receiver.playoutSample?.rttMs ?? 120));
        if (receiver.input.holding || (receiver.input.pendingDelivery?.(now) ?? now - receiver.input.lastEdge < grace)) {
            path.inputTimer = setTimeout(() => tryStandbyCommit(receiver, path), 40);
            return;
        }
    }
    // Recheck after a long drag or a delayed echo. The deadline is fixed.
    // A broken incumbent can use the first available frame as before.
    if (usable && (!path.advancing || now - path.previewAt > previewInterval)) {
        sampleStandbyFrame(receiver, path);
        return;
    }
    // A drag can outlast the selected pair sample. Verify the transport
    // again after the release, with the original standby deadline intact.
    if (!receiver.recovering && receiver.warming === 'direct' && now - path.measuredAt > previewInterval) {
        path.verified = false;
        verifyAlternative(receiver, path);
        return;
    }
    if (receiver.input.active) receiver.input.release();
    if (!sendSession(path.control, 'path/commit/' + path.token)) {
        rejectStandby(receiver, path);
        return;
    }
    path.committing = true;
    holdReceiver(receiver, false);
    clearTimeout(path.timeout);
    path.timeout = setTimeout(() => rejectStandby(receiver, path), 4500);
}

function watchStandby(receiver, path) {
    const current = () => session === receiver && receiver.standby === path;
    path.peer.ontrack = event => {
        if (!current()) return;
        path.media.addTrack(event.track);
        if (event.track.kind !== 'video') return;
        path.preview.srcObject = path.media;
        path.preview.play().catch(() => rejectStandby(receiver, path));
        sampleStandbyFrame(receiver, path);
    };
    path.peer.onconnectionstatechange = () => {
        if (!current()) return;
        if (path.peer.connectionState === 'failed' && path.remoteSDP) rejectStandby(receiver, path, 'failed');
        else tryStandbyCommit(receiver, path);
    };
    path.control.onmessage = ({ data }) => {
        if (!current() || typeof data !== 'string' || data.length > 48) return;
        const active = 'path/active/' + path.token;
        if (!path.token && /^path\/test\/[a-f0-9]{24}$/.test(data)) {
            path.token = data.slice(10);
            path.echoStart = performance.now();
            if (!sendSession(path.control, data)) rejectStandby(receiver, path);
        } else if (path.token && data === 'path/ready/' + path.token) {
            path.echoMs = performance.now() - path.echoStart;
            path.ready = true;
            tryStandbyCommit(receiver, path);
        } else if (path.committing && data === active) {
            promoteStandby(receiver, path);
        } else if (path.committing && path.parallelInput && data.startsWith(active + '/')) {
            const id = data.slice(active.length + 1);
            if (!/^[0-9a-f]{8}$/.test(id)) return;
            path.inputSync = id;
            promoteStandby(receiver, path);
        } else if (path.committing && data === 'path/declined/' + path.token) {
            path.committing = false;
            const pause = 'pause/' + (receiver.probeSequence ?? '0');
            receiver.pendingPause = sendSession(receiver.control, pause) ? null : pause;
            rejectStandby(receiver, path);
        }
    };
}

async function prepareStandby(receiver, round, configuration) {
    receiver.retiring?.close();
    const peer = new RTCPeerConnection({ ...configuration, certificates: [receiver.certificate] });
    const preview = document.createElement('video');
    preview.className = 'route-preview';
    preview.autoplay = preview.muted = preview.playsInline = true;
    preview.setAttribute('aria-hidden', 'true');
    const path = receiver.standby = { peer, preview, round, media: new MediaStream() };
    try {
        screenVideo.parentElement.appendChild(preview);
        path.streams = receiver.channels.prepare(peer);
        path.control = path.streams.get('romate-session/1');
        receiver.addMedia(peer);
        watchStandby(receiver, path);
        const offer = await peer.createOffer();
        if (session !== receiver || receiver.standby !== path) return;
        if (!sameSessionRestart(receiver.peer.currentLocalDescription.sdp, offer.sdp)) {
            throw new Error('备用连接身份不一致');
        }
        await installReceiverOffer(peer, offer, receiver);
        const complete = await localOffer(peer, 3000, receiver.gathering.signal, true);
        if (session !== receiver || receiver.standby !== path) return;
        const direct = receiver.warming === 'direct' ? 'a=x-romate-direct-probe:1\r\n' : '';
        path.parallelInput = typeof receiver.input.handoffSync === 'function' && path.streams.has('romate-input/1');
        const sync = path.parallelInput ? 'a=x-romate-path-sync:1\r\n' : '';
        const sdp = describeReceiver(complete.sdp, receiver).replace(/^m=/m, 'a=x-romate-standby:' + round + '\r\n' + direct + sync + 'm=');
        path.sent = true;
        RemoteLink.sendRestart(receiver.id, round, sdp);
    } catch {
        rejectStandby(receiver, path);
    }
}

async function acceptStandby(receiver, path, sdp) {
    if (path.answered || session !== receiver || receiver.standby !== path ||
        receiver.nextRound !== path.round) return;
    path.answered = true;
    receiver.nextRound++;
    if (sdp === 'handoff-unavailable/1') {
        rejectStandby(receiver, path, 'declined');
        return;
    }
    if (!receiver.remoteSDP || !sameSessionRestart(receiver.remoteSDP, sdp)) {
        disposeStandby(receiver);
        RemoteLink.report(receiver.id, '备用连接身份不一致');
        return;
    }
    path.remoteSDP = sdp;
    if (path.incumbentRecovered && !receiver.recovering) {
        rejectStandby(receiver, path);
        return;
    }
    try {
        // Fresh relay-only paths have no incumbent direct pair. In automatic
        // mode use the same short direct-first window as a restarted session.
        const timeout = receiver.warming === 'direct' ? 5000 : receiver.recovering ? 4200 : 6400;
        path.timeout = setTimeout(() => rejectStandby(receiver, path,
            path.verified ? 'busy' : path.peer.connectionState === 'connected' ? 'preview' : 'timeout'), timeout);
        await installAnswer(receiver, sdp, path);
        tryStandbyCommit(receiver, path);
    } catch {
        rejectStandby(receiver, path);
    }
}
