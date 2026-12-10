const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');

class Target {
    constructor() {
        this.listeners = new Map();
        this.style = {};
        this.hidden = true;
    }
    addEventListener(name, handler) { this.listeners.set(name, handler); }
    dispatch(name, event = {}) {
        this.listeners.get(name)?.({ preventDefault() {}, ...event });
    }
    setAttribute() {}
    setPointerCapture() {}
    focus() {}
}

const elements = new Map(['video', '#virtual-mouse', '#control-tools', '#keyboard', '#right-click',
    '#remote-text', '#touchpad-cursor', '#virtual-primary', '#virtual-secondary'].map(name => [name, new Target()]));
const video = elements.get('video');
video.videoWidth = 1920;
video.videoHeight = 1080;
video.getBoundingClientRect = () => ({ left: 0, top: 0, width: 1920, height: 1080 });
const document = new Target();
document.querySelector = name => elements.get(name);
const sent = [];
const channel = new Target();
channel.readyState = 'open';
channel.bufferedAmount = 0;
channel.send = packet => sent.push(packet);
const peer = { createDataChannel: () => channel };
let now = 0, keyboard = 0;
const environment = vm.createContext({ document, window: new Target(), TextEncoder, AbortController,
    performance: { now: () => now }, cancelAnimationFrame() {}, peer, keyboardRequested: () => keyboard++ });
vm.runInContext(fs.readFileSync('apps/android-controller/src/main/assets/desktop-input.js', 'utf8'), environment);
const input = vm.runInContext('openDesktopInput(peer, () => {}, () => {}, () => {}, keyboardRequested)', environment);
const message = data => channel.dispatch('message', { data });
function tap(x, at) {
    now = at;
    const pointer = { button: 0, pointerType: 'touch', pointerId: 1, clientX: x, clientY: 400 };
    video.dispatch('pointerdown', pointer);
    video.dispatch('pointerup', pointer);
}

message('enabled');
tap(300, 0);
tap(300, 200);
assert.equal(sent.some(packet => typeof packet === 'string'), false, 'older hosts receive no focus request');
message('focus/1');
tap(300, 800);
tap(300, 970);
assert.equal(sent.at(-1), 'focus/00000001');
message('focus/00000002');
assert.equal(keyboard, 0, 'a mismatched response cannot open the keyboard');
message('focus/00000001');
assert.equal(keyboard, 1);
input.useTool('keyboard-open');
assert.equal(elements.get('#remote-text').hidden, false);
tap(300, 1700);
tap(300, 1900);
message('paused');
message('focus/00000002');
assert.equal(keyboard, 1, 'a paused session discards previous focus results');

message('enabled');
input.mapButtons(true);
const panel = elements.get('#virtual-mouse');
assert.equal(panel.hidden, false);
assert.equal(elements.get('#virtual-primary').textContent, '右键');
panel.dispatch('click', { target: { closest: () => ({ dataset: { mouse: '0' } }) } });
const [down, up] = sent.slice(-2).map(packet => Buffer.from(packet));
assert.deepEqual([down[0], down[9], down[10], up[0], up[9], up[10]], [2, 2, 1, 2, 2, 0]);
input.useLocalControl(false);
assert.equal(panel.hidden, true, 'local viewing mode hides virtual input');
const released = sent.length;
tap(300, 3000);
assert.equal(sent.length, released, 'local viewing mode sends no remote clicks');
input.useLocalControl(true);
assert.equal(panel.hidden, false, 'authorized control can be enabled again locally');
input.transport(false);
assert.equal(panel.hidden, true);
console.log('Verified double-tap focus negotiation, stale-response rejection and virtual mouse mapping.');
