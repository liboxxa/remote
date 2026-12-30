const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { resolve } = require('node:path');
const vm = require('node:vm');

const source = readFileSync(resolve(__dirname, '../apps/android-controller/src/main/assets/receiver-stats.js'), 'utf8');
const stats = vm.runInNewContext(source + '\nnew ReceiverStats();');
const initial = {
    id: 'video', timestamp: 1000, packetsReceived: 2000, packetsLost: -5, bytesReceived: 200_000,
    framesDecoded: 80, framesRendered: 77, framesDropped: 3, totalDecodeTime: 0.15, nackCount: 10,
    jitterBufferEmittedCount: 80, jitterBufferDelay: 0.3, jitter: 0.007, freezeCount: 1, totalFreezesDuration: 0.3
};
const audio = { id: 'audio', timestamp: 1000, bytesReceived: 12_000 };
const transport = { bytesReceived: 220_000 };
const pair = { id: 'pair', currentRoundTripTime: 0.023 };
const local = { candidateType: 'host', protocol: 'udp', address: '192.0.2.1' };
const remote = { candidateType: 'host', protocol: 'udp', address: '192.0.2.2' };
let report = stats.sample(initial, audio, transport, pair, local, remote);
assert.equal(report.videoKbps, null, 'first sample must not report zero bitrate');
assert.equal(report.lossPercent, null);
assert.equal(report.nacksPerSecond, null);
assert.equal(report.rttMs, 23);
assert.equal(report.family, 4);
assert.equal(report.freezeSeconds, 0.3);

const next = {
    ...initial, timestamp: 2000, packetsReceived: 2095, packetsLost: 0, bytesReceived: 325_000,
    framesDecoded: 110, framesRendered: 105, totalDecodeTime: 0.21, nackCount: 37,
    jitterBufferEmittedCount: 110, jitterBufferDelay: 0.45
};
report = stats.sample(next, { ...audio, timestamp: 2000, bytesReceived: 20_000 }, transport, pair, local, remote);
assert.equal(report.videoKbps, 1000);
assert.equal(report.nacksPerSecond, 27);
assert.equal(report.audioKbps, 64);
assert.equal(report.decodedFps, 30);
assert.equal(report.renderedFps, 28);
assert.equal(report.lossPercent, 5);
assert.ok(Math.abs(report.decodeMs - 2) < 0.001);
assert.ok(Math.abs(report.bufferMs - 5) < 0.001);
assert.equal(report.transportBytes, 220_000);
assert.ok(!JSON.stringify(report).includes('192.0.2.'), 'never expose candidate addresses');

const late = { ...next, timestamp: 3000, packetsReceived: 2100, packetsLost: -1 };
assert.equal(stats.sample(late, undefined, transport, pair, local, remote).lossPercent, 0);
const timed = { ...late, timestamp: 4000, bytesReceived: 2 };
report = stats.sample(timed, undefined, transport, { id: 'new-path' },
    { candidateType: 'relay', relayProtocol: 'tls', address: '2001:db8::1' }, remote);
assert.equal(report.path, 'relay');
assert.equal(report.protocol, 'tls');
assert.equal(report.family, 6);
assert.equal(report.rttMs, null);
assert.equal(report.lossPercent, null, 'do not attribute losses from the previous route');
assert.equal(report.videoKbps, null, 'counter resets are missing samples');
assert.equal(report.audioKbps, null);
stats.reset();
report = stats.sample({ ...timed, id: 'new-video', timestamp: 5000 }, undefined, undefined, pair,
    { candidateType: 'host', address: 'masked.local' }, remote);
assert.equal(report.decodedFps, null, 'do not calculate a rate across recovery');
assert.equal(report.family, null, 'do not infer family when the address is masked');
assert.equal(report.transportBytes, null);

stats.reset();
stats.sample(initial, audio, transport, pair, local, remote);
const active = { ...initial, timestamp: 2350, packetsReceived: 2400, bytesReceived: 1_550_000, framesDecoded: 161 };
const playing = { ...audio, timestamp: 2350, bytesReceived: 28_200 };
report = stats.sample(active, playing, transport, pair, local, remote);
assert.equal(report.decodedFps, 60);
assert.equal(report.videoKbps, 8000);
report = stats.sample(initial, audio, transport, pair, local, remote);
assert.equal(report.decodedFps, null, 'a late getStats result is not a new measurement');
report = stats.sample({ ...active, timestamp: 3700, packetsReceived: 2500, bytesReceived: 1_685_000 },
    { ...playing, timestamp: 3700 }, transport, pair, local, remote);
assert.equal(report.decodedFps, 0, 'a late result must not count old frames again during a stall');
assert.equal(report.videoKbps, 800);
assert.equal(report.audioKbps, 0);

stats.reset();
function latency(timestamp, seconds, id = 'directPath') {
    return stats.sample({ ...initial, timestamp }, audio, transport, { id, currentRoundTripTime: seconds }, local, remote);
}
assert.equal(latency(1000, 0.06).recentMinRttMs, null);
report = latency(2000, 0.18);
assert.equal(report.rttMs, 180, 'the displayed ICE RTT is still the latest actual reading');
assert.equal(report.recentMinRttMs, 60);
assert.equal(latency(1200, 0.001).recentMinRttMs, null);
for (let stamp = 3000; stamp <= 33000; stamp += 1500) report = latency(stamp, 0.18);
assert.equal(report.recentMinRttMs, 180, 'a previous low sample expires after 30 seconds');
assert.equal(latency(34000, 0.35, 'anotherPath').recentMinRttMs, null);
assert.equal(latency(35000, 0.36, 'anotherPath').recentMinRttMs, 350);
assert.equal(latency(39000, 0.4, 'anotherPath').recentMinRttMs, null);

const traffic = vm.runInNewContext(source + '\nnew ReceiverTraffic();');
const paths = new Map([
    ['local', local], ['remote', remote], ['turn1', { candidateType: 'relay' }], ['turn2', { candidateType: 'relay' }]
]);
function totals(id, timestamp, a, b, bytesSent, bytesReceived) {
    paths.set(id, { type: 'candidate-pair', id, timestamp, localCandidateId: a, remoteCandidateId: b, bytesSent, bytesReceived });
    return traffic.sample(paths);
}
assert.equal(totals('direct', 1000, 'local', 'remote', 100, 900), true);
assert.deepEqual([traffic.total, traffic.relay], [1000, 0]);
assert.equal(totals('turn', 2000, 'local', 'turn1', 25, 175), true);
assert.deepEqual([traffic.total, traffic.relay], [1200, 400]);
assert.equal(totals('direct', 2100, 'local', 'remote', 100, 1000), true, 'late bytes on previous route still count');
assert.equal(totals('turn', 1900, 'local', 'turn1', 0, 150), false, 'ignore out-of-order samples');
assert.equal(totals('turn', 3000, 'local', 'turn1', 2, 18), true, 'a fresh counter after ICE restart counts once');
assert.equal(totals('both-relay', 4000, 'turn2', 'turn1', 10, 90), true);
assert.equal(totals('unknown', 5000, 'missing', 'turn1', 10, 90), false);
assert.deepEqual([traffic.total, traffic.relay], [1420, 840]);
{
    const confirm = vm.runInNewContext(source + '\nconfirmedHostLeg;');
    const peer = {};
    const receiver = { peer, hostLeg: { peer, protocol: 'udp', at: 5000 } };
    const selected = new Map([
        ['transport', { type: 'transport', dtlsState: 'connected', selectedCandidatePairId: 'pair' }],
        ['pair', { id: 'pair', type: 'candidate-pair', state: 'succeeded', localCandidateId: 'local',
            remoteCandidateId: 'remote', bytesReceived: 900, bytesSent: 100, timestamp: 5000 }],
        ['local', local], ['remote', { ...remote, candidateType: 'prflx' }]
    ]);
    const corrected = confirm(selected, receiver, 5400);
    assert.equal(selected.get('remote').candidateType, 'prflx', 'keep raw ICE stats untouched');
    const view = stats.sample(initial, audio, transport, pair, local, corrected.get('remote'));
    assert.deepEqual([view.path, view.protocol], ['relay', 'udp']);
    const volume = vm.runInNewContext(source + '\nnew ReceiverTraffic();');
    volume.sample(corrected);
    assert.deepEqual([volume.total, volume.relay], [1000, 2000]);
    assert.equal(confirm(selected, receiver, 7501), selected, 'host hint expires');
    assert.equal(confirm(selected, { ...receiver, peer: {} }, 5400), selected, 'no hint across handoffs');
    selected.set('remote', remote);
    assert.equal(confirm(selected, receiver, 5400), selected, 'no rewrite of an explicit host candidate');
    selected.set('remote', { ...remote, candidateType: 'relay' });
    receiver.hostLeg.protocol = 'tcp';
    assert.equal(confirm(selected, receiver, 5300).get('remote').relayProtocol, 'tcp');
}
console.log('Verified WebRTC diagnostics and session traffic for direct paths, TURN, route changes, and counter resets.');
