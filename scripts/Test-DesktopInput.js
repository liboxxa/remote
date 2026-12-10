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
    '#remote-text', '#remote-cursor', '#touchpad-cursor', '#virtual-primary', '#virtual-secondary'].map(name => [name, new Target()]));
const video = elements.get('video');
video.videoWidth = 1920;
video.videoHeight = 1080;
video.getBoundingClientRect = () => {
    const transform = video.style.transform?.match(/^translate\(([-\d.]+)px, ([-\d.]+)px\) scale\(([-\d.]+)\)$/);
    const [left, top, scale] = transform ? transform.slice(1).map(Number) : [0, 0, 1];
    return { left, top, width: 1920 * scale, height: 1080 * scale };
};
const document = new Target();
document.querySelector = name => elements.get(name);
const sent = [];
const channel = new Target();
channel.readyState = 'open';
channel.bufferedAmount = 0;
channel.send = packet => sent.push(packet);
const cursorChannel = new Target();
const peer = { createDataChannel: name => name === 'romate-cursor/1' ? cursorChannel : channel };
let now = 0, keyboard = 0;
let timerId = 0;
const timers = new Map();
const environment = vm.createContext({ document, window: Object.assign(new Target(), { innerWidth: 1920, innerHeight: 1080 }),
    TextEncoder, AbortController, ArrayBuffer,
    performance: { now: () => now }, requestAnimationFrame: () => 1, cancelAnimationFrame() {},
    setTimeout(handler, delay) {
        const id = ++timerId;
        timers.set(id, { handler, at: now + delay });
        return id;
    },
    clearTimeout: id => timers.delete(id), peer, keyboardRequested: () => keyboard++ });
vm.runInContext(fs.readFileSync('apps/android-controller/src/main/assets/desktop-input.js', 'utf8'), environment);
const input = vm.runInContext('openDesktopInput(peer, () => {}, () => {}, () => {}, keyboardRequested)', environment);
const message = data => channel.dispatch('message', { data });
function tap(x, at) {
    now = at;
    const pointer = { button: 0, pointerType: 'touch', pointerId: 1, clientX: x, clientY: 400 };
    video.dispatch('pointerdown', pointer);
    video.dispatch('pointerup', pointer);
}

function advance(at) {
    now = at;
    for (const [id, { handler, at: due }] of timers) {
        if (due > at) continue;
        timers.delete(id);
        handler();
    }
}

function pointer(event, id, x, pointerType = 'touch', button = 0) {
    video.dispatch(event, { button, pointerType, pointerId: id, clientX: x, clientY: 400 });
}

function clicks(since) {
    return sent.slice(since).filter(packet => typeof packet !== 'string' && new Uint8Array(packet)[0] === 2)
        .map(packet => [...new Uint8Array(packet).slice(9, 11)]);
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
input.transport(true);
message('enabled');

const rightClick = [[2, 1], [2, 0]];
for (const mouseMode of [false, true]) {
    input.useMouse(mouseMode);
    let start = sent.length;
    pointer('pointerdown', 1, 360);
    assert.deepEqual(clicks(start), [], 'touch input must not send left down while classifying a gesture');
    advance(now + 500);
    pointer('pointerup', 1, 360);
    assert.deepEqual(clicks(start), rightClick, 'long press sends exactly one semantic right click');

    start = sent.length;
    pointer('pointerdown', 1, 360);
    advance(now + 50);
    pointer('pointerdown', 2, 390);
    pointer('pointerup', 1, 360);
    video.dispatch('lostpointercapture', { pointerId: 1 });
    pointer('pointerup', 2, 390);
    assert.deepEqual(clicks(start), rightClick, 'both releases complete one right click in either mode');

    start = sent.length;
    pointer('pointerdown', 1, 360);
    pointer('pointerdown', 2, 390);
    pointer('pointermove', 2, 410);
    pointer('pointerup', 1, 360);
    pointer('pointerup', 2, 410);
    advance(now + 510);
    assert.deepEqual(clicks(start), [], 'moving two fingers does not fire a click');
}

input.useMouse(false);
input.mapButtons(false);
let start = sent.length;
pointer('pointerdown', 1, 370);
pointer('pointermove', 1, 390);
advance(now + 500);
assert.deepEqual(clicks(start), [[0, 1]], 'direct touch movement starts a left drag and cancels long press');
pointer('pointerup', 1, 390);
assert.deepEqual(clicks(start), [[0, 1], [0, 0]]);

start = sent.length;
pointer('pointerdown', 1, 370);
pointer('pointercancel', 1, 370);
advance(now + 500);
assert.deepEqual(clicks(start), [], 'cancelled long press cannot send a click');

start = sent.length;
pointer('pointerdown', 1, 370);
input.transport(false);
advance(now + 500);
pointer('pointerup', 1, 370);
assert.deepEqual(clicks(start), [], 'disconnect discards a pending gesture');

input.transport(true);
message('enabled');
start = sent.length;
pointer('pointerdown', 1, 370, 'mouse');
advance(now + 500);
assert.deepEqual(clicks(start), [[0, 1]], 'physical left mouse retains immediate, held left press');
pointer('pointerup', 1, 370, 'mouse');
pointer('pointerdown', 1, 370, 'mouse', 2);
pointer('pointerup', 1, 370, 'mouse', 2);
assert.deepEqual(clicks(start), [[0, 1], [0, 0], ...rightClick]);

input.display(false);
input.display(true);
message('enabled');
start = sent.length;
pointer('pointerdown', 1, 700);
pointer('pointerdown', 2, 1100);
pointer('pointermove', 1, 500);
pointer('pointermove', 2, 1300);
pointer('pointerup', 1, 500);
pointer('pointerup', 2, 1300);
assert.equal(video.style.transform, 'translate(-900px, -400px) scale(2)', 'pinch preserves the image under the midpoint');
assert.deepEqual(clicks(start), [], 'zooming sends no remote clicks');
tap(900, now + 700);
const click = new DataView(sent.at(-1));
assert.equal(click.getUint16(5, true), Math.round(900 / 1920 * 65535), 'zoomed touch maps to the intended Windows x');
assert.equal(click.getUint16(7, true), Math.round(400 / 1080 * 65535), 'zoomed touch maps to the intended Windows y');

input.useLocalControl(false);
start = sent.length;
pointer('pointerdown', 1, 500);
pointer('pointerdown', 2, 1300);
pointer('pointermove', 1, 700);
pointer('pointermove', 2, 1100);
pointer('pointerup', 1, 700);
pointer('pointerup', 2, 1100);
assert.equal(video.style.transform, '', 'pinch inward restores the fitted image in viewing mode');
assert.equal(sent.length, start, 'viewing mode zoom produces no remote input');
const remoteCursor = elements.get('#remote-cursor');
function cursorPacket(sequence, visible, x, y) {
    const bytes = new DataView(new ArrayBuffer(7));
    bytes.setUint16(0, sequence, true);
    bytes.setUint8(2, visible ? 1 : 0);
    bytes.setUint16(3, x, true);
    bytes.setUint16(5, y, true);
    cursorChannel.dispatch('message', { data: bytes.buffer });
}
cursorPacket(5, true, 32768, 16384);
assert.equal(remoteCursor.hidden, false, 'viewing mode still shows the cursor from Windows');
assert.equal(Math.round(parseFloat(remoteCursor.style.left)), 960);
assert.equal(Math.round(parseFloat(remoteCursor.style.top)), 270);
cursorPacket(4, false, 0, 0);
assert.equal(remoteCursor.hidden, false, 'an out-of-order packet cannot hide the current cursor');
cursorPacket(6, false, 0, 0);
assert.equal(remoteCursor.hidden, true, 'the cursor is hidden outside the selected display');
cursorPacket(7, true, 32768, 32768);
input.close();
assert.equal(remoteCursor.hidden, true, 'disconnect clears the cursor overlay');
console.log('Verified keyboard focus, mouse mapping, right-click gestures, pinch mapping, dragging and cancellation.');
