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
