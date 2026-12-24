const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { resolve } = require('node:path');
const vm = require('node:vm');

const reports = [];
const window = {};
const context = vm.createContext({
    window,
    document: { querySelector: () => ({}) },
    performance: { now: () => 10_000 },
    RomateLink: {
        report: (id, state) => reports.push([id, state]),
        clipboardState: () => {},
        restartCandidates: (id, round) => reports.push([id, round])
    }
});
const script = readFileSync(resolve(__dirname, '../apps/android-controller/src/main/assets/receiver.js'), 'utf8');
vm.runInContext(script + `
session = { id: 7, canRestart: true, metrics: 1, recovering: 0, restartRound: 0, nextRound: 1,
    tryRestartAfter: 0, peer: { connectionState: 'connected' }, lastProbe: 9950,
    pulse: { readyState: 'open', bufferedAmount: 0, send() {} },
    files: { pause() {} }, input: { transport() {} }, stats: { reset() {} } };
`, context);

window.receiverPathChanged(7);
assert.deepEqual(reports, [], 'address changes alone must preserve a healthy session');

context.RomateLink.switchingDisplay = () => {};
context.displaySent = [];
vm.runInContext(`
    session.input.display = () => {};
    session.control = { readyState: 'open', bufferedAmount: 400, send: msg => displaySent.push(msg) };
    let scheduledFrame;
    screenVideo.requestVideoFrameCallback = callback => { scheduledFrame = callback; return 1; };
    screenVideo.cancelVideoFrameCallback = () => {};
    handleDisplayMessage(session, 'display/resize');
    handleDisplayMessage(session, 'display/frame/fffffffe');
    const staleFrame = scheduledFrame;
    handleDisplayMessage(session, 'display/resize');
    handleDisplayMessage(session, 'display/frame/ffffffff');
    staleFrame(0, {rtpTimestamp: 1});
    scheduledFrame(0, {rtpTimestamp: 0xfffffffe});
    retryDisplaySeen(session);
`, context);
assert.deepEqual(context.displaySent, [], 'superseded and older frames cannot acknowledge a resize');
vm.runInContext(`
    scheduledFrame(0, {rtpTimestamp: 1});
    session.control.bufferedAmount = 0;
    retryDisplaySeen(session);
    retryDisplaySeen(session);
`, context);
assert.deepEqual(context.displaySent, ['display/seen/ffffffff'], 'retry a rendered boundary once without needing another frame');

const receivers = [{ jitterBufferTarget: null }, { playoutDelayHint: null }, {}];
context.playoutSession = { peer: { getReceivers: () => receivers }, input: { active: true } };
vm.runInContext('updatePlayout(playoutSession)', context);
assert.deepEqual(receivers, [{ jitterBufferTarget: null }, { playoutDelayHint: null }, {}]);
context.playoutSession.input.active = false;
vm.runInContext('updatePlayout(playoutSession)', context);
assert.deepEqual(receivers, [{ jitterBufferTarget: null }, { playoutDelayHint: null }, {}]);

const delaySession = context.playoutSession;
const delayMessages = [];
delaySession.control = { readyState: 'open', bufferedAmount: 0, send: value => delayMessages.push(value) };
const good = { path: 'direct', protocol: 'udp', rttMs: 8, jitterMs: 3, lossPercent: 0, decodedFps: 60 };
delaySession.playoutSample = { ...good };
function updateDelay() { vm.runInContext('updatePlayout(playoutSession)', context); }
updateDelay();
assert.deepEqual(delayMessages, [], 'viewers retain adaptive playout');
delaySession.input.active = true;
delaySession.control.bufferedAmount = 512;
updateDelay();
assert.deepEqual(receivers, [{ jitterBufferTarget: 0 }, { playoutDelayHint: 0 }, {}]);
assert.deepEqual(delayMessages, [], 'retry after the reliable channel drains');
delaySession.control.bufferedAmount = 0;
updateDelay();
updateDelay();
delaySession.playAudio = true;
updateDelay();
delaySession.playoutSample.lossPercent = 2;
updateDelay();
assert.deepEqual(receivers, [{ jitterBufferTarget: null }, { playoutDelayHint: null }, {}]);
assert.deepEqual(delayMessages, ['playout/fast', 'playout/av', 'playout/auto']);
for (const patch of [{ path: 'relay' }, { protocol: 'tcp' }, { rttMs: null }, { jitterMs: 30 },
    { nacksPerSecond: 32, bufferMs: 60 }, { nacksPerSecond: 55, bufferMs: 18 }]) {
    delaySession.playoutSample = { ...good, ...patch };
    updateDelay();
}
assert.equal(delayMessages.length, 3, 'relay, TCP, unknown RTT and high jitter keep adaptive playout');

delaySession.playAudio = false;
delaySession.playoutSample = { ...good, decodedFps: 120 };
updateDelay();
updateDelay();
assert.equal(delayMessages.length, 3, 'a repeated control callback cannot count as a second healthy window');
delaySession.playoutSample = { ...good, decodedFps: 120 };
updateDelay();
assert.equal(delayMessages.at(-1), 'playout/fast', 'stable decoding restores low latency');
delaySession.playoutSample = { ...good, decodedFps: 0, nacksPerSecond: 25, bufferMs: null };
updateDelay();
assert.equal(delayMessages.at(-1), 'playout/auto', 'recovered packets do not imply progress at the decoder');
assert.deepEqual(receivers, [{ jitterBufferTarget: null }, { playoutDelayHint: null }, {}]);
for (const patch of [{}, { lossPercent: 1 }, {}, { decodedFps: null }, {}]) {
    delaySession.playoutSample = { ...good, ...patch };
    updateDelay();
}
assert.equal(delayMessages.length, 5, 'intermittent losses and missing samples interrupt playout recovery');
delaySession.playoutSample = { ...good, decodedFps: 4 };
updateDelay();
assert.equal(delayMessages.at(-1), 'playout/fast', 'a static desktop can still be healthy');
const distant = { ...good, rttMs: 170, decodedFps: 4, nacksPerSecond: 0, bufferMs: 98, jitterMs: 42 };
delaySession.playoutSample = distant;
updateDelay();
assert.equal(delayMessages.at(-1), 'playout/av', 'clean, higher RTT still permits bounded interactive playout');
delaySession.playoutSample = { ...distant, rttMs: 251, recentMinRttMs: 117 };
updateDelay();
assert.equal(delayMessages.at(-1), 'playout/av', 'a brief RTT spike should not refill the playout buffer');
for (const patch of [{ nacksPerSecond: 3 }, { lossPercent: 0.1 }, { nacksPerSecond: null },
    { rttMs: 251 }, { rttMs: 321, recentMinRttMs: 117 }, { rttMs: 280, recentMinRttMs: 265 },
    { path: 'relay' }, { protocol: 'tcp' }, { jitterMs: 71 }, { bufferMs: null }]) {
    delaySession.playoutSample = { ...distant, ...patch };
    updateDelay();
    assert.equal(delayMessages.at(-1), 'playout/auto');
    delaySession.playoutSample = { ...distant };
    updateDelay();
    assert.equal(delayMessages.at(-1), 'playout/auto');
    delaySession.playoutSample = { ...distant };
    updateDelay();
    assert.equal(delayMessages.at(-1), 'playout/av');
}
delaySession.input.active = false;
updateDelay();
assert.equal(delayMessages.at(-1), 'playout/auto', 'end the preference on loss of control');
delaySession.input.active = true;
updateDelay();
receivers.push({ get jitterBufferTarget() { return null; }, set jitterBufferTarget(value) { throw new TypeError('read-only'); } });
assert.doesNotThrow(updateDelay, 'an unsupported optional delay control must not block video reporting');

for (const [tiers, maximum] of [['34', '3'], ['3', '3'], ['4', '4'], ['', '2']]) {
    const commands = [];
    const state = { id: 51, qualityTiers: tiers, resolutionMode: 'a', videoSettings: { rate: 'a', fps: 'a' },
        peer: { connectionState: 'connected' },
        control: { readyState: 'open', bufferedAmount: 0, send(value) { commands.push(value); } } };
    const scope = vm.createContext({ state, document: { querySelector: () => ({}) }, window: {}, performance });
    vm.runInContext(script + '\nsession = state;', scope);
    scope.window.setReceiverVideoPreset(50, true);
    state.displayWaiting = true;
    scope.window.setReceiverVideoPreset(51, true);
    assert.deepEqual(commands, []);
    state.displayWaiting = false;
    scope.window.setReceiverVideoPreset(51, true);
    assert.deepEqual(commands, ['quality/resolution/2', 'quality/settings/' + maximum + '/' + maximum]);
    scope.window.setReceiverVideoPreset(51, false);
    assert.deepEqual(commands.slice(-2), ['quality/resolution/a', 'quality/settings/a/a']);
}

vm.runInContext(`(() => {
    const previous = session;
    try {
        session = { id: 11, audioReady: true, audioOnDemand: true, autoRouteAudio: true, playAudio: true,
            audioSequence: 0, peer: { getReceivers: () => [] }, control: { readyState: 'open', bufferedAmount: 0, send() {} } };
        window.setReceiverAudio(11, false);
        handleAudioMessage(session, 'audio/route/1');
        if (!screenVideo.muted || session.playAudio || session.audioSequence !== 1) {
            throw new Error('A delayed routing announcement overrode the sidebar mute');
        }
    } finally {
        session = previous;
    }
})()`, context);

vm.runInContext("session.peer.connectionState = 'disconnected'; session.lastProbe = 5000;", context);
window.receiverPathChanged(7);
assert.deepEqual(reports, [[7, 'recovering'], [7, 'restart-pending'], [7, 1]],
    'an actual outage still negotiates new ICE candidates in the same session');

const routes = vm.runInContext(`(() => {
    const iceServers = [
        { urls: ['stun:relay.example.com'] },
        { urls: ['turn:relay.example.com?transport=udp', 'turn:relay.example.com?transport=tcp'],
            username: 'fixture-user', credential: 'fixture-credential' }
    ];
    const ordinary = { iceTransportPolicy: 'all', iceServers };
    const retry = recoveryIceConfiguration(ordinary, iceServers);
    const relay = recoveryIceConfiguration(retry, iceServers, false, true);
    const tcp = recoveryIceConfiguration(relay, iceServers, false, true);
    return [recoveryIceConfiguration(ordinary, iceServers.slice(0, 1)), relay, tcp,
        recoveryIceConfiguration(tcp, iceServers, false, true), recoveryIceConfiguration(relay, iceServers, true, true), retry];
})()`, context);
const [noRelay, relay, tcp, fallback, newNetwork, retry] = JSON.parse(JSON.stringify(routes));
assert.equal(retry.iceTransportPolicy, 'all', 'a lost NAT mapping gets a fresh direct check before forcing TURN');
assert.deepEqual(retry.iceServers, newNetwork.iceServers);
assert.equal(noRelay.iceTransportPolicy, 'all', 'a local deployment with STUN only can still retry direct');
assert.equal(relay.iceTransportPolicy, 'relay', 'a failed direct path should retry through TURN');
assert.equal(relay.iceServers[0].urls.length, 2, 'normal relay can choose either transport');
assert.deepEqual(tcp.iceServers[0].urls, ['turn:relay.example.com?transport=tcp'],
    'failure on the first relay path should try TCP');
assert.equal(tcp.iceServers[0].credential, 'fixture-credential');
assert.equal(fallback.iceTransportPolicy, 'all', 'failure on TCP can try all paths again');
assert.equal(newNetwork.iceTransportPolicy, 'all', 'a new default network must get its own direct connectivity check');

async function verifyRelayDelay() {
    const direct = 'a=candidate:1 1 udp 100 192.0.2.1 5277 typ srflx\r\n';
    const relay = 'a=candidate:2 1 udp 10 192.0.2.3 5280 typ relay\r\n';
    const header = 'm=video 9 UDP/TLS/RTP/SAVPF 102\r\na=ice-ufrag:fixture\r\n';
    const sdp = header + direct + relay + 'a=end-of-candidates\r\n';
    const added = [];
    let answer, timer;
    const peer = {
        signalingState: 'stable', localDescription: { sdp: direct + relay },
        getConfiguration() { return { iceTransportPolicy: 'all' }; },
        setRemoteDescription(description) { answer = description.sdp; },
        addIceCandidate(item) { added.push(item); }
    };
    const runtime = vm.createContext({
        window: {}, document: { querySelector: () => ({}) }, peer,
        setTimeout(handler, ms) { assert.equal(ms, 1200); timer = handler; }, clearTimeout() {}
    });
    vm.runInContext(script + '\nsession = { id: 1, peer };', runtime);
    await runtime.window.acceptReceiverAnswer(1, sdp);
    assert.equal(answer, header + direct);
    assert.equal(added.length, 0);
    await timer();
    assert.deepEqual(JSON.parse(JSON.stringify(added)), [{ candidate: relay.slice(2).trim(), sdpMLineIndex: 0 }, null]);
    await runtime.window.acceptReceiverAnswer(1, sdp);
    vm.runInContext("session.remoteSDP = 'new generation';", runtime);
    await timer();
    assert.equal(added.length, 2, 'never add stale candidates after a restart');
    await runtime.window.acceptReceiverAnswer(1, header + relay);
    assert.equal(answer, header + relay, 'relay-only answers need no wait');
    peer.localDescription.sdp = relay;
    await runtime.window.acceptReceiverAnswer(1, sdp);
    assert.equal(answer, sdp, 'relay-only controllers need no wait');
}

async function verifyEarlyCandidates() {
    const listeners = new Map();
    const timers = new Map();
    let id = 0;
    context.setTimeout = (callback, delay) => { timers.set(++id, { callback, delay }); return id; };
    context.clearTimeout = timer => timers.delete(timer);
    const peer = {
        iceGatheringState: 'gathering', localDescription: { sdp: 'a=candidate:1 1 udp 10 10.0.0.1 53000 typ host\r\n' },
        getConfiguration: () => ({ iceTransportPolicy: 'all', iceServers: [{ urls: ['stun:fixture', 'turn:fixture'] }] }),
        addEventListener: (name, callback) => listeners.set(name, callback),
        removeEventListener: name => listeners.delete(name)
    };
    context.testPeer = peer;
    const offer = vm.runInContext('localOffer(testPeer, 15000)', context);
    const deadlines = () => [...timers.values()].map(t => t.delay);
    assert.ok(deadlines().every(ms => ms >= 3500), 'give WAN candidates time to arrive before a host-only offer');
    peer.localDescription.sdp += 'a=candidate:2 1 udp 10 192.0.2.7 53001 typ srflx\r\n';
    listeners.get('icecandidate')();
    assert.ok(deadlines().every(ms => ms >= 2500), 'a configured TURN fallback gets a chance to gather');
    peer.localDescription.sdp += 'a=candidate:3 1 udp 10 192.0.2.8 53002 typ relay\r\n';
    listeners.get('icecandidate')();
    const settle = Array.from(timers.values()).find(timer => timer.delay === 350);
    assert.ok(settle, 'establish the connection once all required candidate types are available');
    settle.callback();
    assert.equal(await offer, peer.localDescription);
    assert.equal(listeners.size, 0);

    peer.localDescription.sdp = 'a=candidate:2 1 udp 10 192.0.2.7 53001 typ srflx\r\n';
    const partial = vm.runInContext('localOffer(testPeer, 15000)', context);
    const partialTimer = Array.from(timers.values()).find(timer => timer.delay >= 2500 && timer.delay <= 4000);
    assert.ok(partialTimer, 'a silent TURN endpoint should not cost 15 seconds once STUN has succeeded');
    partialTimer.callback();
    assert.equal(await partial, peer.localDescription, 'a stalled TURN server must not discard a usable direct candidate');
    assert.equal(timers.size, 0);

    peer.getConfiguration = () => ({ iceTransportPolicy: 'relay', iceServers: [{ urls: ['turn:fixture'] }] });
    const missingRelay = vm.runInContext('localOffer(testPeer, 15000)', context);
    Array.from(timers.values()).find(timer => timer.delay === 15000).callback();
    await assert.rejects(missingRelay, /超时/, 'relay-only attempts must not submit host-only candidates');

    peer.iceGatheringState = 'complete';
    await assert.rejects(vm.runInContext('localOffer(testPeer, 7000)', context), /中继/,
        'a completed but empty relay gather must allow the restart to roll back');
    peer.getConfiguration = () => ({ iceTransportPolicy: 'all', iceServers: [] });
    peer.localDescription.sdp = 'a=candidate:1 1 tcp 10 10.0.0.1 9 typ host tcptype active\r\n';
    await assert.rejects(vm.runInContext('localOffer(testPeer, 8000)', context), /候选/,
        'ICE-TCP alone cannot connect to the UDP-only host');

    peer.currentLocalDescription = { sdp: 'a=ice-ufrag:old\r\n' };
    peer.localDescription.sdp = 'a=ice-ufrag:new\r\n';
    const restarted = vm.runInContext('localOffer(testPeer, 5000)', context);
    restarted.catch(() => {});
    assert.ok(listeners.has('icegatheringstatechange'), 'an old complete state must not reject a newly installed ICE restart');
    peer.iceGatheringState = 'gathering';
    listeners.get('icegatheringstatechange')();
    peer.localDescription.sdp += 'a=candidate:4 1 udp 10 10.0.0.1 54000 typ host\r\n';
    peer.iceGatheringState = 'complete';
    listeners.get('icegatheringstatechange')();
    assert.equal(await restarted, peer.localDescription);
    const gathering = new AbortController();
    context.gatheringSignal = gathering.signal;
    peer.iceGatheringState = 'gathering';
    const abandoned = vm.runInContext('localOffer(testPeer, 15000, gatheringSignal)', context);
    gathering.abort();
    assert.equal(listeners.size, 0, 'stop must immediately release candidate handlers');
    assert.equal(timers.size, 0, 'stop must remove both offer timers');
    await assert.rejects(abandoned, /cancel/i);
    await assert.rejects(vm.runInContext('localOffer(testPeer, 15000, gatheringSignal)', context), /cancel/i);
    assert.equal(timers.size, 0, 'canceled creation cannot re-arm gathering after stop');
}

context.freezeMessages = [];
vm.runInContext("session.control = { readyState: 'open', bufferedAmount: 0, send: msg => freezeMessages.push(msg) }; " +
    "session.peer.connectionState = 'connected'; session.recovering = 0;", context);
for (const [now, framesDecoded] of [[0, 1], [1400, 1], [2800, 1], [4100, 1], [5900, 1], [6000, 2], [8000, 3]]) {
    vm.runInContext("watchDecodedFrames(session, {id: 'v', framesDecoded:" + framesDecoded + "}," + now + ")", context);
}
assert.deepEqual(context.freezeMessages, ['quality/keyframe', 'quality/stalled/1', 'quality/stalled'],
    'a live heartbeat with only the first picture requests an IDR, then a smaller automatic stream');

async function verifyWindowsDecoderProbes() {
    const controller = readFileSync(resolve(__dirname, '../apps/windows-host/desktop/windows-receiver.js'), 'utf8');
    const offers = [];
    function connectReceiver(id, servers, restart, hfr, fullHD, uhd, qhd, uhd60, control, tall, audio, uhd120) {
        offers.push({ hfr, fullHD, uhd, qhd, uhd60, tall, uhd120 });
    }
    let receive, expire, finishProbe, ready, queries = 0;
    const sent = [];
    const webview = { addEventListener(_, callback) { receive = callback; }, postMessage(message) { sent.push(message); } };
    const browser = { chrome: { webview }, connectReceiver, stopReceiver() {} };
    const supported = { supported: true, smooth: true };
    const pending = new Promise(resolve => { finishProbe = resolve; });
    const mediaCapabilities = {
        decodingInfo: ({ video }) => {
            queries++;
            return video.width === 3840 && video.framerate === 120 ? pending : supported;
        }
    };
    vm.runInNewContext(controller, {
        document: { addEventListener(name, callback) { if (name === 'DOMContentLoaded') ready = callback; },
            documentElement: { classList: { add() {} } }, querySelector: () => ({ addEventListener() {} }) },
        navigator: { mediaCapabilities },
        window: browser,
        setTimeout(callback, delay) { assert.equal(delay, 1500); expire = callback; return 1; },
        clearTimeout() { expire = null; }
    });
    let attempt = 0;
    const start = () => receive({ data: { type: 'candidates', data: { servers: [], playAudio: false, attempt: ++attempt } } });
    const flush = () => new Promise(resolve => setImmediate(resolve));
    ready();
    assert.equal(queries, 6, 'probe the Windows decoder while signaling starts');
    start();
    await flush();
    assert.equal(queries, 6, 'the first attempt reuses its pending capability queries');
    assert.equal(offers.length, 0);
    expire();
    await flush();
    assert.deepEqual(offers[0], { hfr: true, fullHD: true, uhd: true, qhd: true, uhd60: true, tall: true, uhd120: false },
        'a slow 4K120 probe must preserve 1080p120, 1440p60, 1600p60 and 4K60');
    finishProbe(supported);
    await flush();
    assert.equal(offers.length, 1, 'late probe results cannot renegotiate an active session');
    mediaCapabilities.decodingInfo = () => { throw new Error('unsupported API'); };
    start();
    await flush();
    assert.deepEqual(offers[1], { hfr: false, fullHD: true, uhd: false, qhd: false, uhd60: false, tall: false, uhd120: false },
        'old WebView2 builds retain the Full HD fallback');
    assert.equal(expire, null);
    browser.RomateLink.sendOffer(1, 'late offer');
    browser.RomateLink.clipboardState(1, 'previous');
    browser.RomateLink.updateVideo(1, 8, 1280, 720, 'direct', 'udp', 2, 30);
    browser.RomateLink.report(1, 'ended');
    browser.RomateLink.sendOffer(2, 'active offer');
    assert.deepEqual(sent.map(({ attempt, type, value }) => [attempt, type, value]),
        [[2, 'offer', 'active offer']], 'a prior WebView2 connection must not speak for a new attempt');
    mediaCapabilities.decodingInfo = () => new Promise(() => {});
    start();
    receive({ data: { type: 'stop' } });
    expire();
    await flush();
    assert.equal(offers.length, 2, 'stopped sessions must ignore a late probe timeout');
}

async function verifyVideoStart() {
    let frame, decoded = 1, polls = 0, unlock;
    const calls = [], peers = [], probes = [], intervals = [];
    const video = {
        videoWidth: 1280, videoHeight: 720,
        requestVideoFrameCallback(callback) { frame = callback; return 42; },
        cancelVideoFrameCallback() { frame = null; }
    };
    class Peer {
        constructor() { peers.push(this); }
        createDataChannel() { return { readyState: 'closed', send: value => probes.push(value) }; }
        addTransceiver() { return { setCodecPreferences() {} }; }
        createOffer() { return { sdp: 'a=candidate:1 1 udp 10 10.0.0.1 2345 typ host\r\nm=video' }; }
        setLocalDescription(offer) { this.localDescription = offer; this.iceGatheringState = 'complete'; }
        getConfiguration() { return { iceServers: [] }; }
        addEventListener() {}
        removeEventListener() {}
        getReceivers() { return []; }
        close() {}
        async getStats() {
            polls++;
            const framesDecoded = decoded;
            if (this.block) await new Promise(resolve => { unlock = resolve; });
            return new Map([['v', { type: 'inbound-rtp', id: 'v', kind: 'video', framesDecoded }]]);
        }
    }
    const runtime = vm.createContext({
        window: {}, document: { querySelector: () => video }, performance: { now: () => 12345 },
        RTCPeerConnection: Peer, AbortController, MediaStream: class { addTrack() {} },
        RTCRtpReceiver: { getCapabilities: () => ({ codecs: [{ mimeType: 'video/H264', sdpFmtpLine: 'packetization-mode=1' }] }) },
        ReceiverStats: class { sample() { return {}; } reset() {} },
        ReceiverTraffic: class { sample() {} },
        ReceiverFiles: class { ready() {} pause() {} close() {} },
        openDesktopInput: () => ({ close() {}, transport: enabled => calls.push(enabled) }),
        RomateLink: {
            sendOffer() {}, clipboardState() {}, report: (_, status) => calls.push(status),
            restartCandidates: () => calls.push('fetching'),
            updateVideo: (_, frames) => calls.push(frames)
        },
        setInterval: callback => intervals.push(callback), clearInterval() {}, setTimeout, clearTimeout
    });
    vm.runInContext(script, runtime);
    const flush = () => new Promise(resolve => setImmediate(resolve));
    await runtime.window.connectReceiver(1);
    const peer = peers[0];
    peer.ontrack({ track: {} });
    peer.connectionState = 'connected';
    peer.onconnectionstatechange();
    assert.equal(typeof frame, 'function', 'report the first presented video without waiting for a stats interval');
    peer.block = true;
    frame();
    intervals.at(-1)();
    assert.equal(polls, 1, 'a concurrent interval cannot overtake the pending sample');
    peer.block = false;
    unlock();
    await flush();
    assert.deepEqual(calls, ['connected', 1]);
    vm.runInContext("session.supported = true; session.pulse.readyState = 'open'; session.pulse.bufferedAmount = 0", runtime);
    peer.connectionState = 'disconnected';
    peer.onconnectionstatechange();
    peer.connectionState = 'connected';
    peer.onconnectionstatechange();
    decoded++;
    await intervals.at(-1)();
    assert.equal(calls.includes(true), false, 'a frame alone cannot restore control');
    vm.runInContext("session.pulse.onmessage({ data: 'probe/1' })", runtime);
    await flush();
    assert.equal(calls.includes(true), false, 'a heartbeat with a stale frame cannot restore control');
    decoded++;
    frame();
    await flush();
    assert.deepEqual(calls.slice(-3), ['connected', true, 3], 'a fresh probe and new frame promptly restore input');
    vm.runInContext(`
        session.control.readyState = 'open';
        session.control.bufferedAmount = 0;
        session.control.onmessage({data:'recover/pause'});
        session.canRestart = true;
        session.lastProbe = 0;
    `, runtime);
    runtime.window.receiverPathChanged(1);
    assert.equal(calls.at(-1), 'fetching');
    assert.equal(probes.at(-1), 'pause/1');
    vm.runInContext("session.control.onmessage({data:'probe/1'})", runtime);
    await flush();
    assert.equal(probes.at(-1), 'probe/1', 'echo the reliable copy if the first reply was lost');
    assert.equal(vm.runInContext("session.lastProbe", runtime), 0, 'a duplicate probe is not a new heartbeat');
    vm.runInContext("session.pulse.onmessage({data:'probe/2'})", runtime);
    await flush();
    decoded++;
    frame();
    await flush();
    assert.equal(vm.runInContext("session.restartRound", runtime), 0,
        'the old path recovered with fresh video before receiving the new candidates');
    await runtime.window.createReceiverRestart(1, 1, []);
    assert.deepEqual(calls.slice(-3), ['connected', true, 4], 'a late candidate response must not replace the healthy path');
    runtime.window.deferReceiverRestart(1, 1, true);
    assert.equal(vm.runInContext('session.canRestart', runtime), true,
        'a superseded error must not disable a recovered route');
    vm.runInContext(`
        session.pulse.onmessage({data:'probe/1'});
        session.lastProbe = 0;
        session.control.bufferedAmount = 300;
    `, runtime);
    runtime.window.receiverPathChanged(1);
    assert.equal(vm.runInContext('session.pendingPause', runtime), 'pause/2',
        'an out-of-order pulse cannot roll back the pause boundary');
    vm.runInContext(`
        session.pulse.onmessage({data:'probe/f'});
        session.pulse.onmessage({data:'probe/10'});
        session.control.bufferedAmount = 0;
    `, runtime);
    intervals[0]();
    assert.equal(probes.at(-1), 'pause/2', 'retry the original pause after congestion, not a newer one');
    assert.equal(vm.runInContext('session.probeSequence', runtime), '10', 'probe order crosses hexadecimal digit boundaries');
    assert.equal(vm.runInContext('session.pendingPause', runtime), null);
    runtime.window.deferReceiverRestart(1, 1, true);
    assert.equal(vm.runInContext('session.canRestart', runtime), false,
        'a denied or invalid candidate request must not be repeated');
    assert.equal(vm.runInContext('session.restartRound', runtime), 0);
    assert.equal(calls.includes('ended'), false, 'the original ICE path retains its normal recovery window');
    await runtime.window.connectReceiver(1);
    peer.connectionState = 'closed';
    peer.onconnectionstatechange();
    assert.equal(calls.includes('ended'), false, 'an old peer must not end another Windows session with the same id');
}

async function verifyRestartRollback() {
    const before = 'm=video 9 UDP/TLS/RTP/SAVPF 102\r\na=ice-ufrag:u0\r\na=ice-pwd:p0\r\na=fingerprint:sha-256 01\r\n';
    const after = before.replace('u0', 'u1').replace('p0', 'p1');
    const statuses = [], offers = [];
    const peer = {
        signalingState: 'stable', currentLocalDescription: { sdp: before },
        iceGatheringState: 'complete', configuration: { iceTransportPolicy: 'all', iceServers: [] },
        getConfiguration() { return this.configuration; },
        setConfiguration(config) { this.configuration = config; },
        addEventListener(type, callback) {
            if (type === 'icegatheringstatechange') queueMicrotask(() => callback({type}));
        }, removeEventListener() {},
        createOffer() { return { type: 'offer', sdp: after }; },
        setLocalDescription(description) {
            this.signalingState = description.type === 'rollback' ? 'stable' : 'have-local-offer';
            this.localDescription = description;
        }
    };
    const runtime = vm.createContext({
        window: {}, document: { querySelector: () => ({}) }, peer, performance: { now: () => 12345 },
        RomateLink: { report: (_, state) => statuses.push(state), sendRestart: (_, round) => offers.push(round) },
        setTimeout, clearTimeout
    });
    vm.runInContext(script + `\nsession = { id: 2, peer, restartRound: 1, restartPreparing: true, recovering: 5000, retriedDirect: true };`, runtime);
    await runtime.window.createReceiverRestart(2, 1, [{ urls: ['turn:relay.test'] }]);
    assert.equal(peer.signalingState, 'stable', 'roll back an empty relay and then an empty direct offer');
    assert.equal(vm.runInContext('session.restartRound', runtime), 0);
    assert.deepEqual(offers, []);
    assert.deepEqual(statuses, ['restart-relay'], 'a local gather failure must not end an authorized session');
    vm.runInContext('session.restartRound = 1; session.restartPreparing = true;', runtime);
    peer.createOffer = () => ({ type: 'offer', sdp: after.replace('sha-256 01', 'sha-256 02') });
    await runtime.window.createReceiverRestart(2, 1, []);
    assert.match(statuses.at(-1), /会话身份/, 'identity changes must still be fatal');
}

// A promise pending on a mocked timer alone would let Node exit successfully.
const deadline = setTimeout(() => { throw new Error('Receiver recovery test did not settle'); }, 10000);
Promise.all([verifyRelayDelay(), verifyEarlyCandidates(), verifyWindowsDecoderProbes(), verifyVideoStart(), verifyRestartRollback()])
    .then(() => console.log('Verified ICE gathering, rollback, decoder probes, startup and session recovery.'))
    .catch(error => {
        console.error(error);
        process.exitCode = 1;
    }).finally(() => clearTimeout(deadline));

context.freezeMessages.length = 0;
vm.runInContext(`
    session.recovering = 10000;
    session.restartRound = 0;
    session.decodeWatch = null;
    for (const now of [11000, 13800, 17000]) {
        session.lastProbe = now - 100;
        watchDecodedFrames(session, {id: 'v', framesDecoded: 7}, now);
    }
`, context);
assert.ok(context.freezeMessages.includes('quality/stalled/1'),
    'after heartbeat recovery, a frozen picture must request a decodable stream before input can resume');

context.freezeMessages.length = 0;
vm.runInContext(`
    session.videoSettings = {rate: '4', fps: '4'};
    session.resolutionMode = '2';
    session.qualityTiers = '4';
    session.displayWaiting = true;
    const sample = {id: 'v', timestamp: 1000, packetsReceived: 100, packetsLost: 0,
        jitterBufferDelay: 1, jitterBufferEmittedCount: 30, nackCount: 0, framesDecoded: 30, framesDropped: 0};
    reportQuality(session, sample, 'pair', 0.08);
    sample.timestamp += 1350; sample.packetsReceived += 100;
    reportQuality(session, sample, 'pair', 0.08);
    sample.timestamp += 1350; sample.packetsReceived += 100; sample.framesDecoded += 15;
    sample.jitterBufferDelay += 0.75; sample.jitterBufferEmittedCount += 15;
    reportQuality(session, sample, 'pair', 0.08);
`, context);
assert.deepEqual(context.freezeMessages, ['quality/net/0/80/50/0/0'],
    'manual settings and a pending resize must report actual decoding progress, even without an input acknowledgement');

context.freezeMessages.length = 0;
vm.runInContext(`
    reportQuality(session, {...sample, timestamp: 2350, framesDecoded: 30, packetsReceived: 200}, 'pair', 0.08);
    sample.timestamp += 1350; sample.packetsReceived += 100;
    reportQuality(session, sample, 'pair', 0.08);
`, context);
assert.deepEqual(context.freezeMessages, [], 'late stats must not turn a frozen window into a healthy one');

function trickle(frames, lost, windows, pair = 'pair') {
    for (let i = 0; i < windows; i++) {
        const video = context.currentVideo;
        video.timestamp += 1350;
        video.packetsReceived += 100;
        video.packetsLost += lost;
        video.framesDecoded += frames;
        video.jitterBufferEmittedCount += frames;
        video.jitterBufferDelay += 0.050 * frames;
        context.reportQuality(context.currentReceiver, video, pair, 0.03);
    }
}
vm.runInContext('this.currentReceiver = session; this.currentVideo = sample; session.recovering = 0;', context);
context.performance.now = () => 20000 + context.currentVideo.timestamp;
const rescues = () => context.freezeMessages.filter(message => message.startsWith('quality/stalled'));
trickle(1, 0, 5);
trickle(5, 25, 5);
assert.deepEqual(rescues(), [], 'sparse clean updates and idle pacing are not a decoder stall');
trickle(1, 25, 3);
trickle(1, 25, 4, 'new-route');
assert.deepEqual(rescues(), [], 'a route change starts a new observation period');
trickle(1, 25, 1, 'new-route');
assert.deepEqual(rescues(), ['quality/stalled/1', 'quality/stalled'],
    'sustained loss with fewer than two decoded FPS should rescue pinned settings even if individual frames arrive');

context.freezeMessages.length = 0;
const testReceiver = context.currentReceiver;
testReceiver.qualitySample = null;
testReceiver.decoderLoad = true;
testReceiver.nextRescueAt = 0;
const video = context.currentVideo;
video.framesReceived = video.framesDecoded;
video.totalDecodeTime = 12;
trickle(5, 0, 1);
video.totalDecodeTime += 1.08;
video.framesReceived += 45;
trickle(45, 0, 1);
assert.equal(context.freezeMessages.at(-1), 'quality/net/0/30/50/0/0/800',
    'only a compatible host receives the decode load, in thousandths of the sampling interval');
function backedUp(windows, pair) {
    for (let i = 0; i < windows; i++) {
        video.framesReceived += 70;
        video.totalDecodeTime += 1.25;
        trickle(3, 0, 1, pair);
    }
}
backedUp(2, 'pair');
backedUp(3, 'new-pair');
assert.deepEqual(rescues(), [], 'two windows or a route change must not trigger an early decoder rescue');
backedUp(1, 'new-pair');
assert.deepEqual(rescues(), ['quality/stalled/1', 'quality/stalled'],
    'a steady flow of complete pictures with very little decode progress must recover even at zero loss');
context.freezeMessages.length = 0;
video.totalDecodeTime = 0;
video.framesReceived = 0;
trickle(1, 0, 4, 'new-pair');
assert.deepEqual(rescues(), [], 'receiver counter resets and sparse clean updates are harmless');
function decoding(received, decoded, count) {
    for (let i = 0; i < count; ++i) {
        video.framesReceived += received;
        video.totalDecodeTime += 1.3;
        trickle(decoded, 0, 1, 'new-pair');
    }
}
decoding(80, 80, 4);
decoding(80, 40, 2);
decoding(80, 80, 1);
assert.deepEqual(rescues(), [], 'high decode load alone or a brief backlog must not cause a rescue');
decoding(80, 40, 3);
assert.deepEqual(rescues(), ['quality/stalled/1', 'quality/stalled'],
    'a saturated decoder losing half its input cadence must recover before the queue freezes');
context.freezeMessages.length = 0;
testReceiver.displayWaiting = false;
testReceiver.nextRescueAt = 0;
trickle(0, 0, 2, 'new-pair');
assert.deepEqual(context.freezeMessages, [], 'a motionless desktop must not trigger network backoff');
video.nackCount += 60;
trickle(0, 25, 1, 'new-pair');
assert.deepEqual(context.freezeMessages, ['quality/net/200/30/-1/44/-1'],
    'loss with no completed frames reports congestion immediately, without inventing a buffer delay');
video.nackCount += 60;
trickle(0, 25, 1, 'new-pair');
assert.deepEqual(rescues(), ['quality/stalled/1', 'quality/stalled'], 'sustained heavy loss must not wait for the normal stall timeout');
assert.ok(context.freezeMessages.every(packet => packet.length <= 48));
