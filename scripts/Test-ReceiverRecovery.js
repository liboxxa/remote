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
    { nacksPerSecond: 32, bufferMs: 60 }]) {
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
    const relay = recoveryIceConfiguration(ordinary, iceServers);
    const tcp = recoveryIceConfiguration(relay, iceServers);
    return [recoveryIceConfiguration(ordinary, iceServers.slice(0, 1)), relay, tcp,
        recoveryIceConfiguration(tcp, iceServers)];
})()`, context);
const [noRelay, relay, tcp, fallback] = JSON.parse(JSON.stringify(routes));
assert.equal(noRelay.iceTransportPolicy, 'all', 'a local deployment with STUN only can still retry direct');
assert.equal(relay.iceTransportPolicy, 'relay', 'a failed direct path should retry through TURN');
assert.equal(relay.iceServers[0].urls.length, 2, 'normal relay can choose either transport');
assert.deepEqual(tcp.iceServers[0].urls, ['turn:relay.example.com?transport=tcp'],
    'failure on the first relay path should try TCP');
assert.equal(tcp.iceServers[0].credential, 'fixture-credential');
assert.equal(fallback.iceTransportPolicy, 'all', 'failure on TCP can try all paths again');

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
    assert.equal(timers.size, 1, 'do not send a LAN-only offer while WAN candidates are pending');
    peer.localDescription.sdp += 'a=candidate:2 1 udp 10 192.0.2.7 53001 typ srflx\r\n';
    listeners.get('icecandidate')();
    assert.equal(timers.size, 1, 'a configured TURN fallback gets a chance to gather');
    peer.localDescription.sdp += 'a=candidate:3 1 udp 10 192.0.2.8 53002 typ relay\r\n';
    listeners.get('icecandidate')();
    const settle = Array.from(timers.values()).find(timer => timer.delay < 15000);
    assert.ok(settle, 'establish the connection once all required candidate types are available');
    settle.callback();
    assert.equal(await offer, peer.localDescription);
    assert.equal(listeners.size, 0);

    peer.localDescription.sdp = 'a=candidate:2 1 udp 10 192.0.2.7 53001 typ srflx\r\n';
    const partial = vm.runInContext('localOffer(testPeer, 15000)', context);
    Array.from(timers.values()).find(timer => timer.delay === 15000).callback();
    assert.equal(await partial, peer.localDescription, 'a stalled TURN server must not discard a usable direct candidate');

    peer.getConfiguration = () => ({ iceTransportPolicy: 'relay', iceServers: [{ urls: ['turn:fixture'] }] });
    const missingRelay = vm.runInContext('localOffer(testPeer, 15000)', context);
    Array.from(timers.values()).find(timer => timer.delay === 15000).callback();
    await assert.rejects(missingRelay, /超时/, 'relay-only attempts must not submit host-only candidates');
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
    let receive, expire, finishProbe;
    const webview = { addEventListener(_, callback) { receive = callback; } };
    const supported = { supported: true, smooth: true };
    const pending = new Promise(resolve => { finishProbe = resolve; });
    const mediaCapabilities = {
        decodingInfo: ({ video }) => video.width === 3840 && video.framerate === 120 ? pending : supported
    };
    vm.runInNewContext(controller, {
        document: { addEventListener() {} }, navigator: { mediaCapabilities },
        window: { chrome: { webview }, connectReceiver, stopReceiver() {} },
        setTimeout(callback, delay) { assert.equal(delay, 1500); expire = callback; return 1; },
        clearTimeout() { expire = null; }
    });
    const start = () => receive({ data: { type: 'candidates', data: { servers: [], playAudio: false } } });
    const flush = () => new Promise(resolve => setImmediate(resolve));
    start();
    await flush();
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
    mediaCapabilities.decodingInfo = () => new Promise(() => {});
    start();
    receive({ data: { type: 'stop' } });
    expire();
    await flush();
    assert.equal(offers.length, 2, 'stopped sessions must ignore a late probe timeout');
}

Promise.all([verifyEarlyCandidates(), verifyWindowsDecoderProbes()]).catch(error => {
    console.error(error);
    process.exitCode = 1;
});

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
