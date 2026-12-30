const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { resolve } = require('node:path');
const vm = require('node:vm');

const reports = [], packets = [];
const context = vm.createContext({
    window: {}, document: { querySelector: () => ({}) },
    EventTarget, Event, MessageEvent, setTimeout, clearTimeout, clearInterval,
    performance: { now: () => 3000 },
    RomateLink: {
        report: (id, state) => reports.push(state),
        restartCandidates: (id, round) => reports.push(round)
    }
});
function run(code) { return vm.runInContext(code, context); }
for (const asset of ['handoff', 'receiver']) {
    run(readFileSync(resolve(__dirname, '../apps/android-controller/src/main/assets/' + asset + '.js'), 'utf8'));
}
function connection(name) {
    return {
        name, channels: new Map(), connectionState: 'connected',
        close() { this.connectionState = 'closed'; },
        createDataChannel(label, options) {
            const stream = { options, readyState: 'open', bufferedAmount: 0, binaryType: 'blob',
                send: data => packets.push([name, data]) };
            this.channels.set(label, stream);
            return stream;
        }
    };
}

// Late events from a retired transport cannot end the live session, inject
// clipboard or input data, or steal the next send from the promoted channel.
const old = context.first = connection('one');
const next = connection('two');
const channels = run('new ReceiverChannels(first)');
const channel = channels.createDataChannel('romate-motion/1', { ordered: false, maxRetransmits: 0 });
channel.binaryType = 'arraybuffer';
const received = [];
channel.onmessage = event => received.push(event.data);
channel.onclose = () => received.push('close');
let drained = 0;
channel.addEventListener('bufferedamountlow', () => drained++);
const raw = old.channels.get('romate-motion/1');
const streams = channels.prepare(next);
const fresh = streams.get('romate-motion/1');
assert.equal(fresh.binaryType, 'arraybuffer');
assert.deepEqual(fresh.options, raw.options);
raw.onmessage({ data: 'initial' });
raw.onbufferedamountlow();
assert.equal(drained, 1, 'a pending pointer move must be flushed when the buffer empties');
channel.send('a');
channels.promote(next, streams);
channel.send('b');
raw.onclose();
raw.onbufferedamountlow();
assert.equal(drained, 1, 'a retired channel cannot release pending moves');
fresh.onbufferedamountlow();
assert.equal(drained, 2, 'the replacement channel also forwards a draining buffer');
raw.onmessage({ data: 'late' });
fresh.onmessage({ data: 'live' });
fresh.onclose();
assert.deepEqual(received, ['initial', 'live', 'close']);
assert.deepEqual(packets.splice(0), [['one', 'a'], ['two', 'b']]);

// Codec release is off the recovery path. Stale timers cannot close a newer
// peer and stopping a session cannot leave an extra decoder alive.
{
    const pending = new Map(), closed = [];
    context.setTimeout = (fn, ms) => { pending.set(ms, fn); return ms; };
    context.clearTimeout = ms => pending.delete(ms);
    const owner = context.owner = {
        input: { close() {} }, files: { close() {} }, control: { readyState: 'closed' },
        peer: { close: () => closed.push('live') }
    };
    const retire = name => context.retirePrevious(owner, { close: () => closed.push(name) });
    try {
        retire('one');
        assert.equal(pending.size, 1);
        const stale = pending.get(1250);
        owner.retiring.ready();
        owner.retiring.ready();
        assert.equal(pending.size, 2);
        assert.deepEqual(closed, []);
        pending.get(250)();
        assert.deepEqual(closed, ['one']);
        assert.equal(pending.size, 0);
        retire('two');
        stale();
        assert.deepEqual(closed, ['one']);
        pending.get(1250)();
        assert.deepEqual(closed, ['one', 'two']);
        retire('three');
        retire('four');
        assert.deepEqual(closed, ['one', 'two', 'three']);
        run('session = owner; window.stopReceiver()');
        assert.deepEqual(closed, ['one', 'two', 'three', 'four', 'live']);
        assert.equal(pending.size, 0);
    } finally {
        Object.assign(context, { setTimeout, clearTimeout });
    }
}

function fixture() {
    reports.length = packets.length = 0;
    const peer = connection('standby');
    const path = {
        peer, control: peer.createDataChannel('session'), preview: { remove() { this.removed = true; } },
        round: 3, remoteSDP: 'answered'
    };
    const receiver = context.receiver = {
        id: 9, supported: true, peer: next, handoff: true, canRestart: true, seenVideo: true,
        nextRound: 3, restartRound: 3, standby: path, files: {}, lastProbe: 2900,
        routes: 'ut', input: { active: true, release() { this.active = false; } }
    };
    run('session = receiver; watchStandby(session, session.standby)');
    return { receiver, path, receive: data => path.control.onmessage({ data }) };
}
const token = 'aec071badced'.repeat(2);
// A pending input marker is optional. Bind it to the active message of
// this exact standby. A malformed extension must never switch the owner.
for (const mode of ['plain', 'legacy', 'parallel']) {
    const { receiver, path, receive } = fixture();
    const acknowledgments = [];
    const original = context.promoteStandby;
    context.promoteStandby = (owner, promoted) => {
        assert.equal(owner, receiver);
        assert.equal(promoted, path);
        acknowledgments.push(promoted.inputSync);
    };
    try {
        path.token = token;
        path.parallelInput = mode !== 'legacy';
        const active = 'path/active/' + token;
        receive(active + '/000012ab');
        path.committing = true;
        for (const malformed of ['/0000', '/000012abx', '/000012aG', '//000012ab']) receive(active + malformed);
        receive('path/active/' + 'e'.repeat(24) + '/000012ab');
        if (mode === 'legacy') receive(active + '/000012ab');
        assert.deepEqual(acknowledgments, []);
        receive(mode === 'parallel' ? active + '/000012ab' : active);
        assert.deepEqual(acknowledgments, [mode === 'parallel' ? '000012ab' : undefined]);
    } finally {
        context.promoteStandby = original;
    }
}
// A single IDR can arrive just before the standby stalls. Do not give up
// a healthy input path for that image, even when the echo arrives later.
for (const mode of ['live', 'delayed', 'late-echo', 'withdrawn', 'outage', 'no-stamp']) {
    const { receiver, path, receive } = fixture();
    let now = 3000, callback, serial = 0;
    context.performance.now = () => now;
    context.RomateLink.clipboardState = () => {};
    Object.assign(receiver, {
        stats: { reset() {} }, files: { pause() {} }, warming: 'network',
        input: { active: true, release() {}, transport(on) { this.active = on; } }
    });
    if (mode === 'outage') Object.assign(receiver, { recovering: 2900, lastProbe: 0 });
    Object.assign(path.preview, {
        play() { return Promise.resolve(); },
        requestVideoFrameCallback(fn) {
            assert.equal(callback, undefined);
            callback = fn;
            return ++serial;
        },
        cancelVideoFrameCallback() { callback = undefined; }
    });
    path.media = { addTrack() {} };
    const frame = stamp => {
        const f = callback;
        callback = undefined;
        f(now, { rtpTimestamp: stamp });
    };
    try {
        path.peer.ontrack({ track: { kind: 'video' } });
        receive('path/test/' + token);
        if (mode !== 'late-echo') receive('path/ready/' + token);
        frame(mode === 'no-stamp' ? undefined : 0xfffffffe);
        if (mode !== 'outage') {
            if (mode === 'late-echo') {
                now += 950;
                receiver.lastProbe = now;
                receive('path/ready/' + token);
            }
            assert.equal(receiver.input.active, true, 'one standby picture must not interrupt a healthy session');
            assert.equal(path.committing, undefined);
            if (mode === 'withdrawn') {
                const late = callback;
                context.rejectStandby(receiver, path);
                assert.equal(callback, undefined);
                late(now, { rtpTimestamp: 2 });
                assert.equal(receiver.input.active, true);
                assert.equal(path.committing, undefined);
                continue;
            }
            if (mode === 'live') {
                frame(0xfffffffd);
                frame(0xfffffffe);
                assert.equal(receiver.input.active, true, 'old and duplicate frames prove no progress');
            }
            if (mode === 'delayed') {
                now += 950;
                receiver.lastProbe = now;
            }
            if (mode === 'delayed' || mode === 'late-echo') {
                frame(0xffffffff);
                assert.equal(receiver.input.active, true, 'wait for the stalled preview to advance again');
            }
            now += 35;
            frame(mode === 'no-stamp' ? undefined : 2);
        }
        assert.equal(path.committing, true);
        assert.equal(callback, undefined);
        assert.deepEqual(packets.slice(-1), [['standby', 'path/commit/' + token]]);
    } finally {
        clearTimeout(path.timeout);
        context.performance.now = () => 3000;
        delete context.RomateLink.clipboardState;
    }
}
// A radio change can be announced while the old route is still carrying a
// drag. Keep it alive through the release, without extending standby expiry.
for (const end of ['release', 'receipt', 'expiry', 'offline', 'stale', 'transfer']) {
    const { receiver, path } = fixture();
    let now = 3000, scheduled, serial = 0, released = 0;
    context.RomateLink.clipboardState = () => {};
    context.performance.now = () => now;
    context.setTimeout = (fn, ms) => {
        assert.equal(scheduled, undefined, 'one handoff retry at a time');
        scheduled = { id: ++serial, fn, ms };
        return serial;
    };
    context.clearTimeout = id => { if (scheduled?.id === id) scheduled = undefined; };
    function tick(at) {
        now = at;
        const { fn } = scheduled;
        scheduled = undefined;
        fn();
    }
    Object.assign(receiver, {
        warming: 'network', stats: { reset() {} }, files: { pause() {} },
        playoutSample: { rttMs: 190 },
        input: { active: true, holding: true, release() { released++; }, transport(on) { this.active = on; } }
    });
    Object.assign(path, { decoded: true, advancing: true, previewAt: now, ready: true, token, timeout: 77 });
    try {
        context.tryStandbyCommit(receiver, path);
        context.tryStandbyCommit(receiver, path);
        assert.equal(released, 0, 'a network notification must not release a live drag');
        assert.equal(packets.length, 0);
        assert.equal(receiver.input.active, true);
        assert.equal(path.timeout, 77);
        const late = scheduled.fn;
        if (end === 'expiry' || end === 'transfer') {
            if (end === 'expiry') context.rejectStandby(receiver, path);
            else {
                receiver.files.transfer = {};
                tick(3050);
            }
            assert.equal(scheduled, undefined);
            late();
            assert.equal(receiver.input.active, true);
            assert.equal(released, 0);
            assert.deepEqual(packets, [['standby', 'path/cancel/' + token]]);
            continue;
        }
        if (end === 'receipt') {
            receiver.input.holding = false;
            receiver.input.lastEdge = 3049;
            let waiting = true;
            receiver.input.pendingDelivery = () => waiting;
            tick(3050);
            tick(3560);
            assert.equal(released, 0, 'an RTT is not proof of delivery during retransmission');
            assert.equal(receiver.input.active, true);
            assert.equal(path.timeout, 77);
            waiting = false;
            tick(3600);
        } else if (end === 'release') {
            receiver.input.holding = false;
            receiver.input.lastEdge = 3049;
            tick(3050);
            assert.equal(released, 0, 'allow the final ordered edge to travel on the incumbent');
            tick(3250);
        } else if (end === 'offline') {
            receiver.recovering = 3030;
            receiver.input.active = false;
            tick(3050);
        } else {
            tick(4400);
        }
        late();
        assert.deepEqual(packets, [['standby', 'path/commit/' + token]]);
        assert.equal(released, end === 'offline' ? 0 : 1);
        assert.equal(receiver.input.active, false);
        assert.equal(scheduled.ms, 4500);
    } finally {
        Object.assign(context, { setTimeout, clearTimeout });
        context.performance.now = () => 3000;
        delete context.RomateLink.clipboardState;
    }
}
{
    const { receiver, path } = fixture();
    const stopped = [];
    context.RomateLink.clipboardState = (id, epoch) => stopped.push(['clipboard', id, epoch]);
    Object.assign(receiver, {
        stats: { reset() {} }, clipboardEpoch: "old",
        input: {
            active: true, release() { stopped.push('released'); },
            transport(ready) { this.active = ready; stopped.push(['input', ready]); }
        },
        files: { pause() { stopped.push('files'); } }
    });
    Object.assign(path, { decoded: true, advancing: true, previewAt: 3000, ready: true, token });
    try {
        run('tryStandbyCommit(session, session.standby)');
        assert.equal(path.committing, true);
        assert.deepEqual(reports, ['route-changing'], 'do not report an interruption for a planned handoff');
        assert.deepEqual(packets, [['standby', 'path/commit/' + token]]);
        assert.deepEqual(stopped, ['released', ['input', false], ['clipboard', 9, ''], 'files']);
        assert.equal(receiver.input.active, false);
        assert.equal(receiver.clipboardEpoch, '');
        assert.equal(receiver.previousClipboardEpoch, 'old');
    } finally {
        clearTimeout(path.timeout);
        delete context.RomateLink.clipboardState;
    }
}
for (const frameFirst of [true, false]) {
    const { receiver } = fixture();
    let onFrame;
    const video = context.video = {
        videoWidth: 1280, videoHeight: 720,
        requestVideoFrameCallback(fn) { onFrame = fn; return 1; },
        cancelVideoFrameCallback() { onFrame = null; }
    };
    const enabled = [];
    // A pending getStats() may be running on a slow renderer or still
    // draining the old path. The new surface has its own RTP timestamps.
    Object.assign(receiver, {
        standby: null, restartRound: 0, recovering: 2950, lastProbe: 0, readingStats: true,
        resumeFrames: null, probeSequence: '1', warmFrame: { stamp: 0xfffffffe, visible: false },
        control: { readyState: 'open', bufferedAmount: 0, send() {} },
        files: { ready() {} }, input: { transport: state => enabled.push(state) }
    });
    run('screenVideo = video; sampleNextFrame(session)');
    const pulse = n => context.receiveProbe(receiver, receiver.control, 'probe/' + n);
    if (!frameFirst) pulse(2);
    for (const stamp of [0xfffffffd, 0xfffffffe]) {
        onFrame(0, { rtpTimestamp: stamp });
        assert.deepEqual(enabled, [], 'stale or repeated picture');
    }
    onFrame(0, { rtpTimestamp: 2 });
    if (frameFirst) {
        pulse(1);
        assert.deepEqual(enabled, [], 'no fresh heartbeat');
        pulse(2);
    }
    assert.deepEqual(enabled, [true], 'do not wait on stats after seeing the new path and fresh heartbeat');
    pulse(3);
    assert.deepEqual(enabled, [true], 'only resume once');
    assert.deepEqual(reports, ['connected']);
    assert.equal(video.muted, true);
}
// A recovered incumbent should be usable while the alternate SDP is in
// flight. Never clear an outstanding round before its answer, or revive
// the incumbent once a commit might have reached the host.
for (const state of ['local', 'pending', 'answered', 'committing', 'manual', 'same-peer']) {
    const { receiver, path } = fixture();
    const gate = [], withdrawn = [];
    context.video = { videoWidth: 1280, videoHeight: 720 };
    run('screenVideo = video');
    Object.assign(receiver, {
        recovering: 2700, lastProbe: 2600, resumeFrames: null,
        control: { readyState: 'open', bufferedAmount: 0, send: message => withdrawn.push(message) },
        remoteSDP: 'm=video 9 RTP/AVP 96\na=ice-ufrag:a\na=ice-pwd:b',
        input: { transport: enabled => gate.push(enabled) },
        files: { ready() {} }, manualRoute: state === 'manual' ? 'tcp' : ''
    });
    path.sent = state !== 'local';
    path.answered = ['answered','committing'].includes(state);
    path.committing = state === 'committing';
    if (state === 'same-peer') receiver.standby = null;
    if (path.answered) receiver.nextRound++;
    const observe = n => context.resumeReceiver(receiver, { id: 'live', framesDecoded: n });
    assert.equal(observe(4), false, 'no recent challenge');
    receiver.lastProbe = 2900;
    assert.equal(observe(5), false, 'no freshly decoded picture');
    assert.equal(observe(5), false);
    if (['committing', 'same-peer'].includes(state)) {
        assert.equal(observe(6), false, 'never revive a transport past the point of commitment');
        assert.deepEqual(gate, []);
        continue;
    }
    assert.equal(observe(6), true, 'a healthy incumbent need not wait for another peer: ' + state);
    assert.deepEqual(gate, [true]);
    assert.equal(receiver.recovering, 0);
    if (state === 'manual') {
        assert.equal(receiver.standby, path, 'preserve an explicit route selection');
        assert.equal(receiver.restartRound, 3);
        continue;
    }
    if (state === 'pending') {
        assert.equal(receiver.restartRound, 3, 'consume the outstanding answer first');
        assert.equal(receiver.nextRound, 3);
        context.acceptStandby(receiver, path, 'm=video 9 RTP/AVP 96\na=ice-ufrag:c\na=ice-pwd:d');
    }
    assert.equal(receiver.standby, null);
    assert.equal(receiver.restartRound, 0);
    assert.equal(receiver.nextRound, state === 'local' ? 3 : 4);
    assert.deepEqual(withdrawn, state === 'local' ? [] : ['path/drop/3']);
    assert.equal(path.peer.connectionState, 'closed');
    assert.deepEqual(reports, ['connected']);
}
for (const block of ['transfer', 'picker', 'display', 'cooldown', 'expiry', 'manual']) {
    const { receiver } = fixture();
    Object.assign(receiver, { restartRound: 0, standby: null, tryRestartAfter: block === 'cooldown' ? 3500 : 0,
        displayWaiting: block === 'display', files: { picking: block === 'picker', transfer: block === 'transfer' } });
    context.window.receiverPathChanged(9);
    context.window.receiverPathChanged(9);
    clearTimeout(receiver.pathTimer);
    context.tryNetworkWarmup(receiver, 3050);
    assert.deepEqual(reports, [], 'coalesce related address changes');
    if (block === 'expiry') {
        context.tryNetworkWarmup(receiver, 11001);
    } else if (block === 'manual') {
        receiver.restartRound = 3;
        context.tryNetworkWarmup(receiver, 3200);
    } else {
        context.tryNetworkWarmup(receiver, 3200);
        assert.deepEqual(reports, [], 'do not interrupt ' + block);
        Object.assign(receiver, { displayWaiting: false, files: {}, tryRestartAfter: 0 });
        context.tryNetworkWarmup(receiver, 3700);
        context.tryNetworkWarmup(receiver, 4200);
    }
    assert.equal(receiver.networkDue, 0);
    assert.deepEqual(reports, block === 'expiry' || block === 'manual' ? [] : [3]);
    assert.equal(receiver.input.active, true);
}
{
    const { receiver, path, receive } = fixture();
    receive('path/test/invalid');
    receive('path/ready/' + token);
    receive('path/active/' + token);
    assert.equal(packets.length, 0);
    receive('path/test/' + token);
    receive('path/test/' + token);
    receive('path/ready/' + '0'.repeat(24));
    assert.equal(path.ready, undefined);
    receive('path/ready/' + token);
    assert.equal(path.ready, true);
    assert.deepEqual(packets, [['standby', 'path/test/' + token]], 'no picture yet');
    receiver.files.transfer = { id: 'busy' };
    path.decoded = true;
    run('tryStandbyCommit(session, session.standby)');
    assert.equal(path.preview.removed, true);
    assert.equal(path.peer.connectionState, 'closed');
    assert.equal(receiver.peer, next);
    assert.equal(receiver.input.active, true);
    assert.equal(receiver.restartRound, 0);
    assert.equal(receiver.standby, null);
    assert.equal(context.window.requestReceiverRoute(9, 'udp'), false);
    run('session.tryRestartAfter = 0; warmReceiverPath(session, "network")');
    receive('path/active/' + token);
    assert.deepEqual(reports, []);
    assert.deepEqual(packets.at(-1), ['standby', 'path/cancel/' + token]);
}
{
    const { receiver, path } = fixture();
    context.window.acceptReceiverRestart(9, 2, 'handoff-unavailable/1');
    assert.equal(receiver.nextRound, 3, 'ignore old round');
    context.window.acceptReceiverRestart(9, 3, 'handoff-unavailable/1');
    context.window.acceptReceiverRestart(9, 3, 'handoff-unavailable/1');
    assert.equal(receiver.nextRound, 4);
    assert.equal(receiver.standby, null);
    assert.equal(path.peer.connectionState, 'closed');
    assert.equal(receiver.peer.connectionState, 'connected');
    assert.equal(receiver.input.active, true);
}
{
    const { receiver, path } = fixture();
    path.committing = true;
    context.window.deferReceiverRestart(9, 3, true);
    assert.equal(receiver.standby, path, 'late signaling errors cannot roll back a commit');
    run('rejectStandby(session, session.standby)');
    assert.deepEqual(reports, ['ended'], 'an ambiguous acknowledgement must fail closed');
}
{
    const { receiver } = fixture();
    receiver.remoteSDP = 'm=video 9 UDP/TLS/RTP/SAVPF 96\na=fingerprint:sha-256 00\na=ice-ufrag:a\na=ice-pwd:b';
    context.window.acceptReceiverRestart(9, 3, receiver.remoteSDP.replace('00', '11').replace(':a', ':c').replace(':b', ':d'));
    assert.deepEqual(reports, ['备用连接身份不一致']);
    assert.equal(receiver.standby, null);
}
{
    const old = { path: 'relay', rttMs: 90 };
    assert.equal(context.acceptableDirect(old, 'direct', 100), true);
    assert.equal(context.acceptableDirect(old, 'direct', 101), false);
    assert.equal(context.acceptableDirect(old, 'relay', 10), false);
    assert.equal(context.acceptableDirect(old, 'direct', null), false);
    const config = context.directConfiguration({ iceTransportPolicy: 'relay' },
        [{ urls: ['stun:discovery.invalid', 'turns:relay.invalid'], username: 'private' }, { urls: 'turn:relay.invalid' }]);
    assert.deepEqual(JSON.parse(JSON.stringify(config)), { iceTransportPolicy: 'all', iceServers: [{ urls: ['stun:discovery.invalid'] }] });
    const { receiver } = fixture();
    Object.assign(receiver, { restartRound: 0, standby: null, preferredRoute: 'udp', directTries: 0, nextDirectCheck: 0 });
    const sample = { ...old, decodedFps: 30, lossPercent: 0, bufferMs: 28, nacksPerSecond: 1 };
    function at(now, data = sample) {
        receiver.lastProbe = now - 200;
        context.observeRelay(receiver, data, now);
    }
    at(3000); at(93000);
    assert.equal(receiver.nextDirectCheck, 0, 'do not change an explicit user choice');
    receiver.preferredRoute = 'auto';
    at(93000); at(112999);
    at(113001, { ...sample, bufferMs: 300 });
    assert.deepEqual(reports, [], 'wait for a stable relay before probing');
    for (const now of [113002, 160000, 310000]) {
        at(now);
        assert.equal(receiver.warming, 'direct');
        assert.equal(receiver.restartRound, 3);
        context.window.deferReceiverRestart(9, 3);
        receiver.tryRestartAfter = 0;
        at(now + 1);
    }
    at(600000);
    assert.deepEqual(reports, [3, 3, 3], 'stop after three unsuccessful direct checks');
    at(600001, { ...sample, path: 'direct' });
    assert.equal(receiver.directTries, 0);
}
{
    const { receiver } = fixture();
    Object.assign(receiver, { restartRound: 0, standby: null, preferredRoute: 'auto' });
    const direct = { path: 'direct', rttMs: 270, recentMinRttMs: 200, jitterMs: 10,
        lossPercent: 0.2, nacksPerSecond: 1, bufferMs: 33, videoKbps: 2500, decodedFps: 30 };
    let now = 3000;
    function samples(n, change = {}) {
        for (let i = 0; i < n; i++, now += 1100) {
            receiver.lastProbe = now - 100;
            context.observeRelay(receiver, { ...direct, ...change }, now);
        }
    }
    samples(8);
    receiver.input.recentOperation = true;
    for (const change of [{recentMinRttMs: 30}, {lossPercent: 5}, {bufferMs: 350}, {jitterMs: null},
        {decodedFps: 0}, {videoKbps: 40000}, {rttMs: 55}]) samples(8, change);
    receiver.files.transfer = {};
    samples(8);
    receiver.files.transfer = null;
    receiver.input.holding = true;
    samples(8);
    receiver.input.holding = false;
    receiver.preferredRoute = 'tcp';
    samples(8);
    receiver.preferredRoute = 'auto';
    samples(4);
    now += 8000;
    samples(5);
    assert.deepEqual(reports, [], 'wait for sustained delay and an interactive, unpinned healthy stream');
    samples(1);
    assert.deepEqual(reports, [3]);
    assert.equal(receiver.warming, 'relay');
    assert.equal(receiver.input.active, true, 'only compare paths, leave the incumbent in control');
    assert.equal(context.acceptableRelay(direct, 'relay', 145, 150), true);
    for (const [kind, rtt, echo] of [['direct', 10, 10], ['relay', null, 20], ['relay', 151, 40],
        ['relay', 120, 155], ['relay', 120, undefined], ['relay', -1, 50]]) {
        assert.equal(context.acceptableRelay(direct, kind, rtt, echo), false);
    }
    assert.equal(context.acceptableRelay({ ...direct, rttMs: 78 }, 'relay', 10, 10), false, 'incumbent recovered');
    context.window.deferReceiverRestart(9, 3);
    receiver.tryRestartAfter = 0;
    samples(20);
    assert.equal(reports.length, 1, 'avoid repeated relay traffic');
    now += 130000;
    samples(8);
    context.window.deferReceiverRestart(9, 3);
    receiver.tryRestartAfter = 0;
    now += 130000;
    samples(8);
    assert.equal(reports.length, 2, 'cap the number of automatic relay trials per session');
}
console.log('Receiver handoff tests passed.');
