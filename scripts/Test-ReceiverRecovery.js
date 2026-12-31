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
    RemoteLink: {
        report: (id, state) => reports.push([id, state]),
        clipboardState: () => {},
        restartCandidates: (id, round) => reports.push([id, round])
    }
});
const script = readFileSync(resolve(__dirname, '../apps/android-controller/src/main/assets/receiver.js'), 'utf8');
{
    const images = [], requested = [];
    const bridge = { previewState() {}, previewFrame(...args) { images.push(args); } };
    const c = { readyState: 'open', bufferedAmount: 0, send(s) { requested.push(s); } };
    const r = { id: 3, channels: { createDataChannel: () => c }, seenVideo: true,
        displays: ['DISPLAY1','DISPLAY2'], displayActive: 'DISPLAY1' };
    const env = vm.createContext({ window: {}, document: {querySelector:()=>({})}, fixture: r,
        performance: { now: () => 1000 }, ArrayBuffer, btoa, RemoteLink: bridge });
    vm.runInContext(script + '\nsession=fixture; attachPreview(fixture);',env);
    const ask = env.window.requestReceiverPreview;
    const block = (...b) => c.onmessage({data: new Uint8Array(b).buffer});
    assert.equal(ask(3,'DISPLAY2',4),false);
    c.onmessage({data:'ready/1'});
    assert.equal(ask(3,'DISPLAY1',4),false);
    assert.equal(ask(3,'DISPLAY9',4),false);
    assert.equal(ask(3,'DISPLAY2',4),true);
    assert.deepEqual(requested,['get/00000004/DISPLAY2']);
    block(0,0,0,4,1,2,7);
    block(0,0,0,4,0,5,8);
    block(0,0,0,3,0,1,9);
    block(0,0,0,4,0,2,10);
    assert.equal(images.length,0);
    block(0,0,0,4,1,2,11);
    assert.deepEqual(images,[[3,'DISPLAY2',4,'Cgs=']]);
    assert.equal(ask(3,'DISPLAY2',5),true);
    r.recovering=11;
    block(0,0,0,5,0,1,12);
    assert.equal(images.length,1);
    c.onclose();
    r.recovering=0;
    assert.equal(ask(3,'DISPLAY2',6),false);
}
vm.runInContext(script + `
session = { id: 7, canRestart: true, metrics: 1, recovering: 0, restartRound: 0, nextRound: 1,
    tryRestartAfter: 0, peer: { connectionState: 'connected' }, lastProbe: 9950,
    pulse: { readyState: 'open', bufferedAmount: 0, send() {} },
    files: { pause() {} }, input: { transport() {} }, stats: { reset() {} } };
`, context);

window.receiverPathChanged(7);
assert.deepEqual(reports, [], 'address changes alone must preserve a healthy session');

assert.equal(vm.runInContext('visibleDesktopEdge(3840,2160,{width:360,height:640},2)', context), 768);
assert.equal(vm.runInContext('visibleDesktopEdge(3840,2160,{width:1440,height:810},2)', context), 2880);
assert.equal(vm.runInContext('visibleDesktopEdge(1920,1080,{width:2400,height:1080},1)', context), 1920);
assert.equal(vm.runInContext('visibleDesktopEdge(0,1080,{width:360,height:640},3)', context), 0);
assert.equal(vm.runInContext('visibleDesktopEdge(1920,1080,{width:8192,height:4100},3)', context), 8192);

{
    const commands = [];
    context.limitChannel = { readyState: 'open', bufferedAmount: 0, send: cmd => commands.push(cmd) };
    vm.runInContext('session.control = limitChannel; session.maximumKbps = 48000; session.limitKbps = 0;', context);
    for (const limit of [Infinity, -1, 100, 16750, 49000, '500', undefined, null])
        assert.equal(window.setReceiverLimit(7, limit), false);
    assert.equal(window.setReceiverLimit(5, 1000), false);
    for (const limit of [750, 16000, 18000, 0]) assert.equal(window.setReceiverLimit(7, limit), true);
    assert.deepEqual(commands, [750, 16000, 18000, 0].map(limit => 'quality/limit/' + limit));
    vm.runInContext('session.pendingLimit = null;', context);
}

context.RemoteLink.switchingDisplay = () => {};
const refreshTimers = [];
context.setTimeout = (callback, ms) => { refreshTimers.push({ callback, ms }); return refreshTimers.length; };
context.clearTimeout = index => { refreshTimers[index - 1].cancelled = true; };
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
vm.runInContext(`
    clearDisplayBoundary(session);
    session.displayWaiting = false;
    session.input.display = () => { throw new Error('same desktop scale paused input'); };
    handleDisplayMessage(session, 'display/scale/00000017');
    scheduledFrame(0, {rtpTimestamp: 22});
    scheduledFrame(0, {rtpTimestamp: 23});
`, context);
assert.deepEqual(context.displaySent, ['display/seen/ffffffff','display/seen/00000017']);
assert.equal(refreshTimers.length, 1, 'a monitor switch never schedules a scale refresh');
assert.equal(refreshTimers[0].cancelled, true, 'the renderer confirmed the new size');
refreshTimers[0].callback();
assert.equal(context.displaySent.length, 2);
vm.runInContext(`
    session.playoutSample = { rttMs: 500 };
    handleDisplayMessage(session, 'display/scale/0000001a');
    handleDisplayMessage(session, 'display/scale/0000001b');
    scheduledFrame(0, {rtpTimestamp: 26});
`, context);
assert.equal(refreshTimers[1].cancelled, true);
assert.deepEqual(refreshTimers.map(t => t.ms), [500, 1000, 1000]);
refreshTimers[1].callback();
refreshTimers[2].callback();
refreshTimers[2].callback();
assert.deepEqual(context.displaySent.splice(2), ['quality/keyframe'], 'only retry the newest unrendered scale, once');
vm.runInContext(`
    scheduledFrame(0, {rtpTimestamp: 27});
    handleDisplayMessage(session, 'display/scale/0000001c');
`, context);
assert.deepEqual(context.displaySent.splice(2), ['display/seen/0000001b']);
vm.runInContext(`
    session.input.display = () => {};
    handleDisplayMessage(session, 'display/wait');
    handleDisplayMessage(session, 'display/scale/00000018');
    scheduledFrame(0, {rtpTimestamp: 25});
`, context);
assert.equal(context.displaySent.length, 2, 'a scaler update cannot acknowledge a different monitor');
assert.equal(refreshTimers[3].cancelled, true);
refreshTimers[3].callback();
assert.equal(context.displaySent.length, 2);
for (const render of [true, false]) {
    const start = refreshTimers.length;
    vm.runInContext(`
        session.displayWaiting = false;
        session.playoutSample = { rttMs: 120 };
        session.appliedResolution = { width: 960 };
        handleDisplayMessage(session, 'display/scale/0000002a');
        session.appliedResolution = { width: 1920 };
    `, context);
    refreshTimers[start].callback();
    assert.deepEqual(refreshTimers.slice(start).map(t => t.ms), [500, 600]);
    assert.equal(context.displaySent.length, 2, 'avoid duplicate refreshes during an upgrade');
    if (render) vm.runInContext('scheduledFrame(0, {rtpTimestamp: 42})', context);
    refreshTimers[start + 1].callback();
    refreshTimers[start + 1].callback();
    assert.deepEqual(context.displaySent.splice(2), [render ? 'display/seen/0000002a' : 'quality/keyframe']);
}
vm.runInContext('clearDisplayBoundary(session)', context);
delete context.setTimeout;
delete context.clearTimeout;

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
for (const path of ['direct', 'relay']) {
    const repair = { ...good, path, recentMinRttMs: 58, rttMs: 70, nacksPerSecond: 9, lossPercent: 0.8,
        bufferMs: 225, decodedFps: 24, jitterMs: 25 };
    for (const backoff of [{ lossPercent: 2 }, { nacksPerSecond: 25 }, { rttMs: 118 },
        { protocol: 'tcp' }, { recentMinRttMs: null }, { decodedFps: 1 }, { bufferMs: 412 }]) {
        delaySession.playoutSample = { ...repair, ...backoff };
        updateDelay();
        assert.equal(delayMessages.at(-1), 'playout/auto');
        for (let i = 0; i < 2; i++) {
            delaySession.playoutSample = { ...repair };
            updateDelay();
            assert.equal(delayMessages.at(-1), i ? 'playout/av' : 'playout/auto');
        }
    }
}

for (const [tiers, maximum] of [['345','3'], ['34', '3'], ['3', '3'], ['4', '4'], ['', '2']]) {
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
    assert.deepEqual(commands, ['quality/resolution/2', 'quality/settings/' + maximum + '/' + (tiers === '345' ? '5' : maximum)]);
    scope.window.setReceiverVideoSetting(51, 'rate', '5');
    assert.equal(commands.length, 2, 'the high cadence option is never an additional bitrate');
    scope.window.setReceiverVideoPreset(51, false);
    assert.deepEqual(commands.slice(-2), ['quality/resolution/a', 'quality/settings/a/a']);
}

{
    let now = 1000, flush;
    const commands = [];
    const state = { id: 9, videoProfiles: true, resolutionMode: 'a', qualityTiers: '345',
        videoSettings: { rate: 'a', fps: 'a' }, peer: { connectionState: 'connected' },
        control: { readyState: 'open', bufferedAmount: 0, send(value) { commands.push(value); } } };
    const scope = vm.createContext({ state, document: { querySelector: () => ({}) }, window: {},
        performance: { now: () => now }, setTimeout(fn, ms) {
            assert.ok(ms <= 32);
            assert.equal(flush, undefined, 'edits share a single timer');
            flush = () => { flush = undefined; fn(); };
            return 1;
        } });
    vm.runInContext(script + '\nsession = state;', scope);
    const ui = scope.window;
    ui.setReceiverVideoSetting(9, 'rate', '3');
    ui.setReceiverVideoSetting(9, 'fps', '4');
    ui.setReceiverResolution(9, '0');
    ui.setReceiverResolution(9, '2');
    assert.deepEqual(commands, []);
    flush();
    assert.deepEqual(commands, ['quality/profile/3/4/2']);
    now += 999;
    vm.runInContext('sendQualityRequest(state)', scope);
    assert.equal(commands.length, 1);
    now += 1;
    vm.runInContext('sendQualityRequest(state)', scope);
    assert.equal(commands[1], 'quality/profile/3/4/2');
    ui.setReceiverVideoPreset(9, false);
    flush();
    assert.equal(commands.length, 2, 'wait for the current encoder size before another resize');
    vm.runInContext("profileSizeApplied(state, '2', '1')", scope);
    assert.equal(commands.length, 2, 'requested and applied sizes are different');
    vm.runInContext("profileSizeApplied(state, '2', '2')", scope);
    assert.equal(commands[2], 'quality/profile/a/a/a');
    ui.setReceiverVideoPreset(9, true);
    state.displayWaiting = true;
    flush();
    assert.equal(commands.length, 3, 'a display switch keeps the combined request pending');
    state.displayWaiting = false;
    vm.runInContext('sendQualityRequest(state)', scope);
    assert.equal(commands[3], 'quality/profile/3/5/2');
    now += 150;
    ui.setReceiverResolution(9, '1');
    flush();
    assert.equal(commands.length, 4);
    now += 1000;
    vm.runInContext('sendQualityRequest(state)', scope);
    assert.equal(commands[4], 'quality/profile/3/5/1', 'a missing status cannot strand the newest choice');
    ui.setReceiverResolution(9, '0');
    vm.runInContext('session = null', scope);
    flush();
    assert.equal(commands.length, 5, 'discard stale UI work after leaving the session');
}

// Give a stream of changes through the selectors a single trailing
// resize. Exercise both early and late encoder acknowledgments.
for (const [firstAck, step] of [[22, 35], [95, 48], [160, 53], [410, 56]]) {
    const sent = [];
    let now = 0, timer;
    const state = { id: 12, videoProfiles: true, resolutionMode: '2', qualityTiers: '34',
        videoSettings: { rate: '3', fps: '2' }, peer: { connectionState: 'connected' },
        control: { readyState: 'open', bufferedAmount: 0, send(value) { sent.push([now, value]); } } };
    const scope = vm.createContext({ state, window: {}, document: { querySelector: () => ({}) },
        performance: { now: () => now }, setTimeout(fn, delay) {
            assert.equal(timer, undefined, 'only one profile timer');
            assert.ok(delay > 0 && delay <= 70);
            timer = { at: now + delay, fn };
            return 1;
        } });
    vm.runInContext(script + '\nsession = state;', scope);
    const advance = to => {
        while (timer && timer.at <= to) {
            const { at, fn } = timer;
            timer = undefined;
            now = at;
            fn();
        }
        now = to;
    };
    const input = (at, plan) => {
        advance(at);
        scope.window.setReceiverVideoSetting(12, 'rate', plan[0]);
        scope.window.setReceiverVideoSetting(12, 'fps', plan[1]);
        scope.window.setReceiverResolution(12, plan[2]);
    };
    const actions = ['110', '341', '222', '440', '112', '441'].map((value, i) => [i * step, value]);
    actions.push([firstAck, 'ack']);
    for (const [at, plan] of actions.sort(([a], [b]) => a - b)) {
        if (plan !== 'ack') input(at, plan);
        else {
            advance(at);
            state.resolutionMode = '0';
            vm.runInContext("profileSizeApplied(state, '0', '0')", scope);
        }
    }
    advance(500);
    assert.deepEqual(sent.map(pair => pair[1]), ['quality/profile/1/1/0', 'quality/profile/4/4/1']);
    assert.ok(sent[0][0] <= 10 && sent[1][0] >= 5 * step && sent[1][0] <= Math.max(5 * step + 70, firstAck));
    assert.equal(timer, undefined);
    // Continuous changes still make progress, including on a fast path.
    state.profileResize = null;
    state.resolutionMode = '1';
    for (let i = 0; i < 20; i++) {
        input(520 + i * 30, i % 2 ? '111' : '442');
        state.profileResize = null;
    }
    advance(1200);
    assert.ok(sent.length >= 5 && sent.length <= 8);
    assert.equal(sent.at(-1)[1], 'quality/profile/1/1/1');
    state.pendingResolution = null;
    state.pendingQuality = null;
    state.videoSettings = { rate: '1', fps: '1' };
    input(1250, '121');
    advance(1260);
    input(1290, '141');
    advance(1300);
    assert.deepEqual(sent.slice(-2), [[1258, 'quality/profile/1/2/1'], [1298, 'quality/profile/1/4/1']]);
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

function verifyManualRoute() {
    const calls = [];
    const runtime = vm.createContext({
        window: {}, document: {querySelector: () => ({})}, performance: { now: () => 10000 },
        RemoteLink: { restartCandidates: (_, round) => calls.push(round), report: (_, event) => calls.push(event),
            routeOptions: (_, options) => calls.push('routes/' + options) },
        iceServers: [...retry.iceServers, {urls:'turns:secure.example.com'}]
    });
    vm.runInContext(script + `
        session = { id:5, seenVideo:true, supported:true, files:{picking:false}, metrics:1, nextRound:1,
            tryRestartAfter:0, peer:{connectionState:'connected'}, routes:routeOptions(iceServers) };
    `, runtime);
    const choose = runtime.window.requestReceiverRoute;
    assert.equal(choose(5, 'udp'), false, 'no change before the approved session arms ICE restarts');
    runtime.window.armReceiverRestart(5);
    assert.equal(calls.at(-1), 'routes/ut');
    assert.equal(choose(5, 'turn:elsewhere'), false);
    assert.equal(choose(6, 'udp'), false);
    vm.runInContext('session.files.picking = true', runtime);
    assert.equal(choose(5, 'tcp'), false);
    vm.runInContext('session.files.picking = false', runtime);
    assert.equal(choose(5, 'tcp'), true);
    assert.equal(calls.at(-1), 1);
    assert.equal(choose(5, 'udp'), false, 'do not overlap requests');
    assert.equal(calls.includes('recovering'), false, 'keep input active until the socket policy can change');
    const config = route => JSON.parse(JSON.stringify(vm.runInContext(
        'manualIceConfiguration({}, iceServers, ' + JSON.stringify(route) + ')', runtime)));
    assert.deepEqual(config('tcp').iceServers.map(s => s.urls), [['turn:relay.example.com?transport=tcp'], ['turns:secure.example.com']]);
    assert.deepEqual(config('udp').iceServers.map(s => s.urls), [['turn:relay.example.com?transport=udp']]);
    assert.equal(config('auto').iceTransportPolicy, 'all');
    assert.equal(config('tcp').iceServers[0].credential, 'fixture-credential');
    assert.equal(vm.runInContext("manualIceConfiguration({}, [{urls:'stun:test'}], 'udp')", runtime), null);
    assert.equal(vm.runInContext("routeOptions([{urls:'turn:fixture.test'}])", runtime), 'u');
    runtime.window.deferReceiverRestart(5, 1);
    assert.ok(calls.includes('route-unavailable'), 'preserve the original connection on failed candidate fetch');
    assert.equal(vm.runInContext("session.manualRoute", runtime), '');
    assert.equal(choose(5,'auto'),false,'rate limit repeated attempts');
}
verifyManualRoute();

async function verifyRelayDelay() {
    const direct = 'a=candidate:1 1 udp 100 192.0.2.1 5277 typ srflx\r\n';
    const relay = 'a=candidate:2 1 udp 10 192.0.2.3 5280 typ relay\r\n';
    const header = 'm=video 9 UDP/TLS/RTP/SAVPF 102\r\na=ice-ufrag:fixture\r\n';
    const sdp = header + direct + relay + 'a=end-of-candidates\r\n';
    const added = [];
    let answer, timer, wait;
    const peer = {
        signalingState: 'stable', localDescription: { sdp: direct + relay },
        getConfiguration() { return { iceTransportPolicy: 'all' }; },
        setRemoteDescription(description) { answer = description.sdp; },
        addIceCandidate(item) { added.push(item); }
    };
    const runtime = vm.createContext({
        window: {}, document: { querySelector: () => ({}) }, peer,
        setTimeout(handler, ms) { wait = ms; timer = handler; }, clearTimeout() {}
    });
    vm.runInContext(script + '\nsession = { id: 1, peer };', runtime);
    await runtime.window.acceptReceiverAnswer(1, sdp);
    assert.equal(wait, 2400, 'give two mapped endpoints a few more UDP checks');
    assert.equal(answer, header + direct);
    assert.equal(added.length, 0);
    await timer();
    assert.deepEqual(JSON.parse(JSON.stringify(added)), [{ candidate: relay.slice(2).trim(), sdpMLineIndex: 0 }, null]);
    await runtime.window.acceptReceiverAnswer(1, sdp);
    vm.runInContext("session.remoteSDP = 'new generation';", runtime);
    await timer();
    assert.equal(added.length, 2, 'never add stale candidates after a restart');
    peer.localDescription.sdp = direct.replace('srflx', 'host') + relay;
    await runtime.window.acceptReceiverAnswer(1, sdp);
    assert.equal(wait, 1200, 'an unmapped side keeps the short fallback');
    peer.localDescription.sdp = direct + relay;
    await runtime.window.acceptReceiverAnswer(1, sdp.replace('srflx', 'host'));
    assert.equal(wait, 1200);
    vm.runInContext('session.restartRound = 1', runtime);
    await runtime.window.acceptReceiverAnswer(1, sdp);
    assert.equal(wait, 700, 'do not delay emergency route recovery');
    vm.runInContext('session.restartRound = 0', runtime);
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
    const settle = Array.from(timers.values()).find(timer => timer.delay === 300);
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

    const restart = vm.runInContext("localOffer(testPeer, 5000, undefined, true)",context);
    const retryTimer = Array.from(timers.values()).find(timer => timer.delay >= 1200 && timer.delay <= 2000);
    assert.ok(retryTimer, 'a restart should reserve time for another round when TURN does not answer');
    retryTimer.callback();
    assert.equal(await restart,peer.localDescription);
    assert.equal(timers.size,0);

    const host = 'a=candidate:1 1 udp 10 10.0.0.1 53000 typ host\r\n';
    const second = host.replace('10.0.0.1', '10.0.0.2');
    const mapping = 'a=candidate:2 1 udp 10 192.0.2.7 53001 typ srflx raddr 10.0.0.1 rport 53000\r\n';
    const sibling = mapping.replace('10.0.0.1', '10.0.0.2');
    const hidden = mapping.replace('10.0.0.1', '0.0.0.0');
    for (const [lines, retry, expected] of [
        [host + second + mapping, false, 700],
        [host + second + mapping + mapping, false, 700],
        [host + second + mapping, true, 180],
        [host + second + mapping + sibling, false, 300],
        [host + host + mapping, false, 300],
        [host + second + hidden, false, 300],
        [host + second.replace('10.0.0.2', 'masked.local') + mapping, false, 300],
        [host + second.replace('10.0.0.2', '2001:db8::1') + mapping, false, 300],
        [host + second.replace(' 1 udp ', ' 2 udp ') + mapping, false, 300],
        [host + second.replace(' 1 udp ', ' 1 tcp ') + mapping, false, 300]
    ]) {
        peer.localDescription.sdp = lines + 'a=candidate:3 1 udp 10 192.0.2.8 53002 typ relay\r\n';
        const pending = vm.runInContext('localOffer(testPeer, 5000, undefined, ' + retry + ')', context);
        const timer = [...timers.values()].sort((a, b) => a.delay - b.delay)[0];
        assert.equal(timer.delay, expected, 'only missing mappings of identifiable IPv4 sources need the first retry');
        timer.callback();
        assert.equal(await pending, peer.localDescription);
        assert.equal(timers.size, 0);
    }
    for (const retry of [false,true]) {
        peer.localDescription.sdp = host + 'a=candidate:3 1 udp 10 192.0.2.8 53002 typ relay\r\n';
        const fallback = vm.runInContext('localOffer(testPeer, 5000, undefined, ' + retry + ')',context);
        const budget = Array.from(timers.values()).find(timer => timer.delay === (retry ? 950 : 1600));
        assert.ok(budget, 'a working relay must not wait for an unreachable STUN service');
        budget.callback();
        assert.equal(await fallback,peer.localDescription);
        assert.equal(timers.size,0);
    }
    for (const url of ['turn:fixture', 'turn:fixture?transport=udp', 'turn:fixture?transport=tcp', 'turns:fixture']) {
        peer.getConfiguration = () => ({ iceTransportPolicy: 'all', iceServers: [{ urls: url }] });
        const pending = vm.runInContext('localOffer(testPeer, 5000)', context);
        const discovery = context.relayTransport(url) === 'udp';
        const timer = Array.from(timers.values()).find(timer => timer.delay === (discovery ? 1600 : 300));
        assert.ok(timer, 'only UDP TURN can provide a late mapping after a lost first STUN request');
        timer.callback();
        assert.equal(await pending, peer.localDescription);
        assert.equal(timers.size, 0);
    }
    // A relay may reply after two round trips on a slow route. A UDP
    // Binding response after losses at 0 and 500 ms needs the 1500 ms
    // retransmission plus the trip back. Keep restarts and TLS bounded.
    const savedNow = context.performance.now;
    // A STUN reply on the working interface takes a full round trip
    // after the 500 ms retransmission. Bound the estimate to the first
    // observed mapping even if more candidates arrive before the relay.
    for (const [first, relayAt, retry, total, expected] of [
        [60, 0, false, 5000, 700],
        [280, 0, false, 5000, 830],
        [530, 0, false, 5000, 1000],
        [750, 0, false, 5000, 1050],
        [280, 420, false, 5000, 830],
        [280, 0, true, 5000, 460],
        [280, 0, false, 760, 760]
    ]) {
        let elapsed = 0;
        context.performance.now = () => 1000 + elapsed;
        peer.localDescription.sdp = host + second;
        peer.getConfiguration = () => ({ iceTransportPolicy: 'all',
            iceServers: [{ urls: relayAt ? ['stun:fixture', 'turn:fixture'] : ['stun:fixture'] }] });
        const pending = vm.runInContext('localOffer(testPeer, ' + total + ', undefined, ' + retry + ')', context);
        elapsed = first;
        peer.localDescription.sdp += mapping;
        listeners.get('icecandidate')();
        if (relayAt) {
            elapsed = relayAt;
            peer.localDescription.sdp += 'a=candidate:3 1 udp 10 192.0.2.8 53002 typ relay\r\n';
            listeners.get('icecandidate')();
        }
        const timer = [...timers.values()].sort((a, b) => a.delay - b.delay)[0];
        assert.equal(timer.delay, expected === total ? total : expected - elapsed, 'allow the second mapping to return');
        timer.callback();
        assert.equal(await pending, peer.localDescription);
        assert.equal(timers.size, 0);
    }
    for (const [delay, retry, endpoint, total, bound] of [
        [60, false, 'turn:fixture', 5000, 1600],
        [365, false, 'turn:fixture?transport=udp', 5000, 1865],
        [610, false, 'turn:fixture', 5000, 1900],
        [365, false, 'turn:fixture', 1700, 1700],
        [365, true, 'turn:fixture', 5000, 950],
        [365, false, 'turns:fixture', 5000, 1600],
        [365, false, 'turn:fixture?transport=tcp', 5000, 1600]
    ]) {
        let elapsed = 0;
        context.performance.now = () => 1000 + elapsed;
        peer.localDescription.sdp = host;
        peer.getConfiguration = () => ({ iceTransportPolicy: 'all',
            iceServers: [{ urls: ['stun:fixture', endpoint] }] });
        const pending = vm.runInContext('localOffer(testPeer, ' + total + ', undefined, ' + retry + ')', context);
        elapsed = delay;
        peer.localDescription.sdp += 'a=candidate:3 1 udp 10 192.0.2.8 53002 typ relay\r\n';
        listeners.get('icecandidate')();
        elapsed += 50;
        listeners.get('icecandidate')();
        const earliest = () => [...timers.values()].sort((a, b) => a.delay - b.delay)[0];
        assert.equal(earliest().delay, total === bound ? total : bound - delay, endpoint);
        if (bound === 1865) {
            elapsed = 1690;
            peer.localDescription.sdp += 'a=candidate:4 1 udp 10 192.0.2.7 53001 typ srflx\r\n';
            listeners.get('icecandidate')();
            assert.equal(earliest().delay, bound - delay, 'receiving a late direct candidate must not add another settle window');
        }
        earliest().callback();
        assert.equal(await pending, peer.localDescription);
        assert.equal(timers.size, 0);
    }
    context.performance.now = savedNow;
    peer.localDescription.sdp = host;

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
    function connectReceiver(id, servers, restart, hfr, fullHD, uhd, qhd, uhd60, control, tall, audio, uhd120, touch, quad, high) {
        offers.push({ hfr, fullHD, uhd, qhd, uhd60, tall, uhd120, av1: high.av1, hevc: high.hevc });
    }
    let receive, expire, finishProbe, ready, queries = 0;
    const sent = [];
    const webview = { addEventListener(_, callback) { receive = callback; }, postMessage(message) { sent.push(message); } };
    const browser = { chrome: { webview }, connectReceiver, stopReceiver() {} };
    const supported = { supported: true, smooth: true, powerEfficient: true };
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
        RTCRtpReceiver: { getCapabilities: () => ({ codecs: [{ mimeType: 'video/H265' }] }) },
        window: browser,
        setTimeout(callback, delay) { assert.equal(delay, 1500); expire = callback; return 1; },
        clearTimeout() { expire = null; }
    });
    let attempt = 0;
    const start = () => receive({ data: { type: 'candidates', data: { servers: [], playAudio: false, attempt: ++attempt } } });
    const flush = () => new Promise(resolve => setImmediate(resolve));
    ready();
    assert.equal(queries, 17, 'probe the available formats in the same Windows startup budget');
    start();
    await flush();
    assert.equal(queries, 17, 'the first attempt reuses its pending capability queries');
    assert.equal(offers.length, 0);
    expire();
    await flush();
    assert.deepEqual(offers[0], { hfr: true, fullHD: true, uhd: true, qhd: true, uhd60: true, tall: true, uhd120: false, av1: 14, hevc: 153 },
        'a slow 4K120 probe must preserve 1080p120, 1440p60, 1600p60 and 4K60');
    finishProbe(supported);
    await flush();
    assert.equal(offers.length, 1, 'late probe results cannot renegotiate an active session');
    mediaCapabilities.decodingInfo = () => { throw new Error('unsupported API'); };
    start();
    await flush();
    assert.deepEqual(offers[1], { hfr: false, fullHD: true, uhd: false, qhd: false, uhd60: false, tall: false, uhd120: false, av1: 0, hevc: 0 },
        'old WebView2 builds retain the Full HD fallback');
    assert.equal(expire, null);
    browser.RemoteLink.sendOffer(1, 'late offer');
    browser.RemoteLink.clipboardState(1, 'previous');
    browser.RemoteLink.updateVideo(1, 8, 1280, 720, 'direct', 'udp', 2, 30);
    browser.RemoteLink.report(1, 'ended');
    browser.RemoteLink.sendOffer(2, 'active offer');
    assert.deepEqual(sent.map(({ attempt, type, value }) => [attempt, type, value]),
        [[2, 'offer', 'active offer']], 'a prior WebView2 connection must not speak for a new attempt');
    mediaCapabilities.decodingInfo = () => new Promise(() => {});
    start();
    receive({ data: { type: 'stop' } });
    expire();
    await flush();
    assert.equal(offers.length, 2, 'stopped sessions must ignore a late probe timeout');

    const offer = { type: 'offer', sdp: 'a=rtpmap:45 AV1/90000\r\na=fmtp:45 level-idx=5;profile=0;tier=0\r\n' +
        'a=rtpmap:46 AV1/90000\r\na=fmtp:46 level-idx=5;profile=1;tier=0\r\n' +
        'a=rtpmap:47 VP9/90000\r\na=fmtp:47 level-idx=5;profile=0;tier=0\r\n' };
    const main = vm.runInContext("mainProfileOffer", context);
    assert.equal(main(offer.sdp, 9), offer.sdp.replace('level-idx=5', 'level-idx=9'));
    assert.equal(main(offer.sdp, 14), offer.sdp.replace('level-idx=5', 'level-idx=14'));
    assert.equal(main(offer.sdp, 23), offer.sdp);
    const h265 = 'a=rtpmap:116 H265/90000\r\na=fmtp:116 level-id=156;profile-id=1;tier-flag=0;tx-mode=SRST\r\n';
    assert.equal(main(h265, 0, 153), h265.replace('156', '153'));
    assert.equal(main(h265, 0, 123), h265.replace('156', '123'));
    assert.equal(main(h265, 0, 0), h265);
    for (const bad of ['profile-id=2', 'tier-flag=1', 'tx-mode=MRST', 'sprop-max-don-diff=1', 'level-id=123']) {
        const line = h265.trimEnd() + ';' + bad + '\r\n';
        assert.equal(main(line, 0, 153), line);
    }
    const fhd = h265.replace('156', '123');
    assert.equal(main(fhd, 0, 153), fhd, 'never increase HEVC beyond the browser offer');
    const installed = [];
    const peer = { signalingState: 'stable', async setLocalDescription(desc) {
        installed.push(desc.sdp);
        if (desc !== offer) throw Error('unsupported level');
    } };
    const receiver = { av1Level: 14, hevcLevel: 123 };
    const install = vm.runInContext("installReceiverOffer", context);
    await assert.rejects(install(peer, offer, receiver), /unsupported level/);
    assert.equal(receiver.av1Level, 14, 'the preview cannot downgrade the live decoder');
    assert.equal(receiver.hevcLevel, 123);
    assert.deepEqual(installed, [main(offer.sdp, 14)], 'never reuse a peer after it rejects local video');
    await install(peer, offer, { av1Level: 0, hevcLevel: 0 });
    assert.deepEqual(installed, [main(offer.sdp, 14), offer.sdp]);
}

async function verifyVideoStart() {
    let frame, decoded = 1, polls = 0, unlock, congested;
    const calls = [], peers = [], probes = [], intervals = [];
    const video = {
        videoWidth: 1280, videoHeight: 720,
        requestVideoFrameCallback(callback) { frame = callback; return 42; },
        cancelVideoFrameCallback() { frame = null; }
    };
    class Peer {
        constructor() { peers.push(this); this.labels = []; this.media = []; }
        createDataChannel(label) {
            this.labels.push(label);
            return { readyState: 'closed', send: value => probes.push(value) };
        }
        addTransceiver(kind, config) {
            this.media.push([kind, config.direction]);
            return { setCodecPreferences() {} };
        }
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
            return new Map([['v', { type: 'inbound-rtp', id: 'v', kind: 'video', framesDecoded, codecId: 'c' }],
                ['c', { type: 'codec', mimeType: this.codec ?? 'video/H264' }]]);
        }
    }
    const runtime = vm.createContext({
        window: {}, document: { querySelector: () => video }, performance: { now: () => 12345 },
        RTCPeerConnection: Peer, AbortController, MediaStream: class { addTrack() {} },
        RTCRtpReceiver: { getCapabilities: () => ({ codecs: [{ mimeType: 'video/H264', sdpFmtpLine: 'packetization-mode=1' }] }) },
        ReceiverStats: class { sample() { return {}; } reset() {} },
        ReceiverTraffic: class { sample() {} },
        ReceiverFiles: class { ready() {} pause() {} close() {} },
        openDesktopInput: (...args) => {
            congested = args[8];
            return { close() {}, transport: enabled => calls.push(enabled) };
        },
        RemoteLink: {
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
    peer.setRemoteDescription = () => {};
    await runtime.window.acceptReceiverAnswer(1, 'fixture');
    peer.ontrack({ track: {} });
    peer.connectionState = 'connected';
    peer.onconnectionstatechange();
    assert.equal(typeof frame, 'function', 'report the first presented video without waiting for a stats interval');
    peer.block = true;
    frame(12591);
    intervals.at(-1)();
    assert.equal(polls, 1, 'a concurrent interval cannot overtake the pending sample');
    peer.block = false;
    unlock();
    await flush();
    assert.deepEqual(calls, ['connected', 1]);
    assert.equal(vm.runInContext('session.playoutSample.firstFrameMs', runtime), 246);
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
    assert.equal(vm.runInContext('session.playoutSample.firstFrameMs', runtime), 246, 'recovery cannot replace the initial presentation');
    vm.runInContext(`
        session.control.readyState = 'open';
        session.control.bufferedAmount = 0;
        session.control.onmessage({data:'recover/pause'});
        session.control.onmessage({data:'recover/input'});
        session.canRestart = true;
        session.lastProbe = 0;
    `, runtime);
    congested();
    assert.equal(probes.at(-1), 'input/resync', 'ask for a new input epoch without interrupting media');
    assert.equal(vm.runInContext("session.recovering", runtime), 0, 'a blocked press must not pause audio or files');
    runtime.window.receiverPathChanged(1);
    assert.equal(calls.at(-1), 'fetching');
    assert.equal(probes.at(-1), 'pause/1');
    const initial = probes.length;
    congested();
    assert.equal(probes.length, initial, 'a blocked release must not duplicate a pending transport pause');
    congested(true);
    assert.equal(probes.at(initial), 'pause/1', 'an expired sync needs another host fence even before a fresh frame');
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
    const samples = [];
    runtime.RemoteLink.updateVideo = (...args) => samples.push(JSON.parse(args.at(-1)));
    let offer;
    runtime.RemoteLink.sendOffer = (_, sdp) => { offer = sdp; };
    await runtime.window.watchPhone(2, []);
    const viewer = peers.at(-1);
    assert.deepEqual(viewer.labels, ['romate-session/1']);
    assert.deepEqual(viewer.media, [['video', 'recvonly']]);
    assert.doesNotMatch(offer, /x-romate-/);
    const control = vm.runInContext('session.control', runtime);
    control.readyState = 'open';
    control.bufferedAmount = 0;
    probes.length = 0;
    control.onopen();
    for (const data of ['recover/1', 'probe/1', 'quality/a/0', 'audio/ready', 'display/1',
        'restart-key/' + 'a'.repeat(43), 'remember/rg1-' + 'a'.repeat(43)]) control.onmessage({ data });
    assert.deepEqual(probes, ['recover/1', 'probe/1']);
    let rejected = 0;
    viewer.ondatachannel({ channel: { close() { rejected++; } } });
    assert.equal(rejected, 1);
    assert.equal(runtime.window.setReceiverPrivacy(2, true), false);
    assert.equal(runtime.window.receiverFileCommand(2, {}), false);
    assert.equal(runtime.window.receiverInputTool(2, 'keyboard-open'), false);
    runtime.window.setReceiverLocalControl(2, true, true);
    assert.equal(vm.runInContext('session.input.active', runtime), false);
    viewer.connectionState = 'connected';
    viewer.onconnectionstatechange();
    await vm.runInContext('reportStats(session)', runtime);
    assert.equal(samples.at(-1)?.codec, 'H.264');
    runtime.window.stopReceiver();
    assert.equal(probes.at(-1), 'stop');
    const capabilities = runtime.RTCRtpReceiver.getCapabilities;
    runtime.RTCRtpReceiver.getCapabilities = kind => kind === 'audio'
        ? { codecs: [{ mimeType: 'audio/opus' }] } : capabilities();
    await runtime.window.watchPhone(4, []);
    const listening = peers.at(-1);
    assert.deepEqual(listening.media, [['video', 'recvonly'], ['audio', 'recvonly']]);
    assert.deepEqual(listening.labels, ['romate-session/1']);
    const audioControl = vm.runInContext('session.control', runtime);
    audioControl.readyState = 'open';
    audioControl.bufferedAmount = 0;
    probes.length = 0;
    audioControl.onopen();
    audioControl.onmessage({data:'audio/1'});
    assert.equal(vm.runInContext('session.audioReady', runtime), false);
    for (const data of ['recover/1', 'probe/2', 'audio/1', 'audio/route/1', 'display/1', 'recover/input']) {
        audioControl.onmessage({data});
    }
    assert.equal(vm.runInContext('session.audioReady', runtime), true);
    assert.equal(vm.runInContext('session.input.active', runtime), false);
    assert.equal(vm.runInContext('session.playAudio', runtime), false, 'phone sound must require an explicit viewer choice');
    assert.deepEqual(probes, ['recover/1', 'probe/2']);
    runtime.window.setReceiverAudio(4, true);
    assert.equal(probes.at(-1), 'audio/on/1');
    assert.equal(video.muted, false);
    runtime.window.setReceiverAudio(4, false);
    assert.equal(probes.at(-1), 'audio/off/2');
    runtime.window.setReceiverAudio(4, true);
    audioControl.onmessage({data:'audio/failed/1'});
    assert.equal(video.muted, false);
    audioControl.onmessage({data:'audio/failed/3'});
    assert.equal(video.muted, true);
    runtime.window.setReceiverAudio(4, true);
    assert.equal(probes.at(-1), 'audio/on/4');
    audioControl.onmessage({data:'audio/revoked'});
    assert.equal(video.muted, true, 'sender withdrawal must mute queued playback');
    audioControl.onmessage({data:'audio/1'});
    runtime.window.setReceiverAudio(4, true);
    assert.equal(vm.runInContext('session.audioReady || session.playAudio', runtime), false,
        'later capability messages must not re-enable revoked phone sound');
    assert.equal(probes.at(-1), 'audio/on/4');
    runtime.window.stopReceiver();
    runtime.RTCRtpReceiver.getCapabilities = capabilities;
    await runtime.window.connectReceiver(3);
    const desktop = peers.at(-1);
    assert.ok(desktop.labels.includes('romate-clipboard/1'));
    desktop.codec = 'video/AV1';
    desktop.connectionState = 'connected';
    await vm.runInContext('reportStats(session)', runtime);
    assert.equal(samples.at(-1)?.codec, 'AV1');
    desktop.codec = 'other';
    await vm.runInContext('reportStats(session)', runtime);
    assert.equal(samples.at(-1)?.codec, undefined);
    runtime.window.stopReceiver();

    // A WebView can advertise all four formats and accept their ordering,
    // then poison the local session when it installs the receive parameters.
    const failure = new Error("Failed to execute 'setLocalDescription' on 'RTCPeerConnection': " +
        "Session error code: ERROR_CONTENT. Session error description: Failed to set local video description " +
        "recv parameters for m-section with mid='0'.");
    const baseline = { mimeType: 'video/H264', clockRate: 90000,
        sdpFmtpLine: 'packetization-mode=1;level-asymmetry-allowed=1;profile-level-id=42e01f' };
    const extra = [
        { ...baseline, sdpFmtpLine: baseline.sdpFmtpLine.replace('42e01f', 'f4001f') }, baseline,
        { mimeType: 'video/AV1', clockRate: 90000, sdpFmtpLine: 'profile=0;tier=0;level-idx=5' },
        { mimeType: 'video/H265', clockRate: 90000, sdpFmtpLine: 'profile-id=1;tier-flag=0;level-id=153' },
        { mimeType: 'video/flexfec-03', clockRate: 90000, sdpFmtpLine: 'repair-window=10000000' }
    ];
    const sent = [];
    runtime.RTCRtpReceiver.getCapabilities = kind => ({ codecs: kind === 'video' ? extra : [{ mimeType: 'audio/opus' }] });
    Object.assign(runtime.RemoteLink, {
        updateAV1() {}, updateHEVC() {}, updateColor() {}, sendOffer(id, sdp) { sent.push({ id, sdp }); }
    });
    let rejectCount, legacy, cancel, security;
    class WebView extends Peer {
        constructor() { super(); this.signalingState = 'stable'; }
        addTransceiver(kind, config) {
            super.addTransceiver(kind, config);
            if (legacy) return {};
            return { setCodecPreferences: items => { if (kind === 'video') this.prefs = Array.from(items); } };
        }
        async setLocalDescription(desc) {
            assert.ok(!this.attempted, 'ERROR_CONTENT is sticky on the failed WebView peer');
            this.attempted = true;
            if (cancel) runtime.window.stopReceiver();
            if (security) throw Object.assign(new Error('denied'), { name: 'SecurityError' });
            if (rejectCount-- > 0) throw failure;
            super.setLocalDescription(desc);
        }
        close() { this.closed = true; }
    }
    runtime.RTCPeerConnection = WebView;
    const start = () => runtime.window.connectReceiver(7, [], false, false, true, false, false,
        false, true, false, true, false, false, 0, { av1: 9, hevc: 123 });
    for (const count of [0, 1, 2, 3]) {
        calls.length = peers.length = sent.length = 0;
        rejectCount = count;
        await start();
        assert.equal(peers.length, Math.min(3, count + 1));
        assert.ok(peers.slice(0, count).every(p => p.closed));
        assert.deepEqual(peers[0].prefs, extra);
        if (count > 0) assert.deepEqual(peers[1].prefs, [baseline]);
        if (count > 1) assert.equal(peers[2].prefs, undefined);
        assert.equal(sent.length, count === 3 ? 0 : 1, 'at most one invitation can leave the device');
        if (count === 3) {
            assert.deepEqual(calls, ['video-incompatible']);
            assert.equal(vm.runInContext('session', runtime), null);
            continue;
        }
        assert.deepEqual(calls, []);
        assert.equal(sent[0].id, 7);
        assert.match(sent[0].sdp, /x-romate-quality:4/);
        assert.equal(/x-romate-(av1|hevc|color)/.test(sent[0].sdp), count === 0);
        const active = peers.at(-1);
        assert.ok(!active.closed);
        const standby = new WebView();
        vm.runInContext('session.addMedia', runtime)(standby);
        assert.deepEqual(standby.prefs, active.prefs, 'handoff keeps the installed receive policy');
        assert.deepEqual(standby.media, active.media);
        if (count > 0) {
            active.connectionState = 'connected';
            await vm.runInContext('reportStats(session)', runtime);
            assert.equal(samples.at(-1).videoPolicy, count === 1 ? 'h264' : 'native');
        }
        runtime.window.stopReceiver();
    }
    for (const mode of ['cancel', 'security', 'phone', 'legacy']) {
        calls.length = peers.length = sent.length = 0;
        cancel = mode === 'cancel'; security = mode === 'security'; legacy = mode === 'legacy';
        rejectCount = legacy ? 0 : 1;
        if (mode === 'phone') {
            await runtime.window.watchPhone(8, []);
            assert.ok(peers.every(p => p.labels.length === 1 && p.labels[0] === 'romate-session/1'));
            assert.doesNotMatch(sent[0].sdp, /x-romate-/);
        } else if (legacy) {
            await start();
            assert.equal(sent.length, 1, 'lack of setCodecPreferences can use the native offer');
        } else {
            await start();
            assert.equal(peers.length, 1, 'never try again after a stop or permission error');
            assert.equal(sent.length, 0);
            assert.deepEqual(calls, security ? ['denied'] : []);
        }
        runtime.window.stopReceiver();
    }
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
        RemoteLink: { report: (_, state) => statuses.push(state), sendRestart: (_, round) => offers.push(round) },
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
for (const [agreed,path,protocol,expected] of [[false,'relay','tls',false],[true,'direct','tcp',false],
    [true,'relay','',false],[true,'relay','udp',false],[true,'relay','tcp',true],[true,'relay','tls',true]]) {
    testReceiver.repairFeedback = agreed;
    testReceiver.playoutSample = {path,protocol};
    video.framesReceived += 45;
    trickle(45, 0, 1);
    assert.equal(context.freezeMessages.at(-1).endsWith('/s'), expected, 'report only confirmed relay TCP/TLS');
}
testReceiver.repairFeedback = false;
testReceiver.playoutSample = null;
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

// Mobile sharing is view-only. Only a visible, optional button can send
// one coordinate bound to a recent heartbeat on the same session.
{
    const listeners = () => {
        const map = new Map();
        return { style: {}, setAttribute(name, value) { this[name] = value; },
            addEventListener(name, fn, { signal }) {
                map.set(name, fn);
                signal.addEventListener('abort', () => map.delete(name));
            },
            fire(name, data) { map.get(name)?.(data); }
        };
    };
    const button = listeners(), picture = Object.assign(listeners(), {
        videoWidth: 360, videoHeight: 720,
        getBoundingClientRect: () => ({ width: 800, height: 600, left: 10, top: 20 })
    });
    const sent = [], receiver = { phone: true, supported: true,
        peer: { connectionState: 'connected' }, control: { readyState: 'open', bufferedAmount: 0, send: m => sent.push(m) } };
    const mock = vm.createContext({ AbortController, window: listeners(), receiver, performance: { now: () => 10000 },
        document: { getElementById: () => button, querySelector: () => picture } });
    vm.runInContext(script, mock);
    vm.runInContext('session = receiver; attachPhonePointer(receiver)', mock);
    assert.equal(button.hidden, true);
    const point = (x = 410, y = 320) => picture.fire('click', { button: 0, clientX: x, clientY: y });
    const arm = () => button.fire('click');
    point();
    vm.runInContext("receiveProbe(session, receiver.control, 'probe/2')", mock);
    assert.equal(button.hidden, false);
    point();
    arm(); point(100, 200);
    assert.deepEqual(sent, ['probe/2'], 'out-of-picture taps and ordinary viewing have no effect');
    arm(); point(); point();
    assert.deepEqual(sent, ['probe/2', 'point/2/80008000']);
    receiver.control.bufferedAmount = 1;
    arm(); point();
    receiver.control.bufferedAmount = 0;
    arm(); mock.window.fire('blur'); point();
    arm(); receiver.pointer.pause(); point();
    receiver.pointer.close();
    assert.equal(button.hidden, true);
    arm(); point();
    assert.equal(sent.length, 2);
    receiver.pointerRevoked = true;
    vm.runInContext('attachPhonePointer(receiver)', mock);
    assert.equal(receiver.pointer, null);
}
