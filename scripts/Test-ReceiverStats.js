const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { resolve } = require('node:path');
const vm = require('node:vm');

const source = readFileSync(resolve(__dirname, '../apps/android-controller/src/main/assets/receiver-stats.js'), 'utf8');
const stats = vm.runInNewContext(source + '\nnew ReceiverStats();');
const initial = {
    id: 'video', timestamp: 1000, packetsReceived: 2000, packetsLost: -5, bytesReceived: 200_000,
    framesDecoded: 80, framesRendered: 77, framesDropped: 3, totalDecodeTime: 0.15,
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
assert.equal(report.rttMs, 23);
assert.equal(report.family, 4);
assert.equal(report.freezeSeconds, 0.3);

const next = {
    ...initial, timestamp: 2000, packetsReceived: 2095, packetsLost: 0, bytesReceived: 325_000,
    framesDecoded: 110, framesRendered: 105, totalDecodeTime: 0.21,
    jitterBufferEmittedCount: 110, jitterBufferDelay: 0.45
};
report = stats.sample(next, { ...audio, timestamp: 2000, bytesReceived: 20_000 }, transport, pair, local, remote);
assert.equal(report.videoKbps, 1000);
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
console.log('Verified WebRTC diagnostic rates, path changes, missing fields and address redaction.');
