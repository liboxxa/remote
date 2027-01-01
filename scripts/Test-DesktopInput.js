const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');

class Target {
    constructor() {
        this.listeners = new Map();
        this.attributes = new Map();
        this.style = {};
        this.hidden = true;
    }
    addEventListener(name, handler, options) { this.listeners.set(name, { handler, signal: options?.signal }); }
    dispatch(name, event = {}) {
        const listener = this.listeners.get(name);
        if (listener && !listener.signal?.aborted) listener.handler({ preventDefault() {}, ...event });
    }
    setAttribute(name, value) { this.attributes.set(name, value); }
    removeAttribute(name) { this.attributes.delete(name); }
    setPointerCapture() {}
    focus() {}
}

const elements = new Map(['video', '#input-notice', '#virtual-mouse', '#control-tools', '#keyboard', '#right-click',
    '#remote-text', '#remote-cursor', '#cursor-color', '#cursor-invert', '#virtual-primary', '#virtual-secondary'].map(name => [name, new Target()]));
for (const name of ['#cursor-color', '#cursor-invert']) {
    const canvas = elements.get(name);
    canvas.getContext = () => ({
        createImageData: (width, height) => ({ data: new Uint8ClampedArray(width * height * 4) }),
        putImageData: bitmap => { canvas.bitmap = bitmap.data; }
    });
}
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
document.elementFromPoint = () => video;
const sent = [];
const channel = new Target();
channel.readyState = 'open';
channel.bufferedAmount = 0;
channel.send = packet => sent.push(packet);
const cursorChannel = new Target();
const shapeChannel = new Target();
const channels = { 'romate-cursor/1': cursorChannel, 'romate-cursor-shape/1': shapeChannel };
const peer = { createDataChannel: name => channels[name] ?? channel };
let now = 0, keyboard = 0;
let timerId = 0;
const timers = new Map();
const environment = vm.createContext({ document, window: Object.assign(new Target(), { innerWidth: 1920, innerHeight: 1080 }),
    TextEncoder, AbortController, ArrayBuffer,
    performance: { now: () => now },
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

function pointer(event, id, x, pointerType = 'touch', button = 0, y = 400) {
    video.dispatch(event, { button, pointerType, pointerId: id, clientX: x, clientY: y });
}

function horizontalSwipe(first, second, delta) {
    pointer('pointerdown', 1, first);
    pointer('pointerdown', 2, second);
    pointer('pointermove', 1, first + delta);
    pointer('pointermove', 2, second + delta);
    pointer('pointerup', 1, first + delta);
    pointer('pointerup', 2, second + delta);
}

function clicks(since) {
    return sent.slice(since).filter(packet => typeof packet !== 'string' && new Uint8Array(packet)[0] === 2)
        .map(packet => [...new Uint8Array(packet).slice(9, 11)]);
}

function clickX() {
    const packet = sent.findLast(value => typeof value !== 'string' && value.byteLength === 11);
    return new DataView(packet).getUint16(5, true);
}

message('enabled');
{
    const start = sent.length;
    for (const invalid of [null, 'a', [91], [256], [65, 65], [65, 1], Array(25).fill(65)])
        assert.equal(input.setMappedKeys(invalid), false);
    assert.equal(input.setMappedKeys([162, 65]), true);
    assert.equal(input.setMappedKeys([162, 65]), true);
    document.dispatch('keydown', { code: 'KeyA', target: video });
    assert.equal(input.setMappedKeys([]), true);
    document.dispatch('keyup', { code: 'KeyA', target: video });
    document.dispatch('keydown', { code: 'Space', target: video });
    assert.equal(input.setMappedKeys([32]), true);
    document.dispatch('keyup', { code: 'Space', target: video });
    assert.equal(input.setMappedKeys([]), true);
    assert.deepEqual(sent.splice(start).map(p => Array.from(p)),
        [[1, 162, 1], [1, 65, 1], [1, 162, 0], [1, 65, 0], [1, 32, 1], [1, 32, 0]]);
}
const panel = elements.get('#virtual-mouse');
assert.equal(panel.hidden, true, 'virtual controls start hidden in a new connection');
assert.equal(elements.get('#remote-text').hidden, true, 'the software keyboard starts closed');
tap(300, 0);
assert.equal(input.lastEdge, 0, 'remember the last ordered operation for planned cutover');
tap(300, 200);
assert.equal(input.lastEdge, 200);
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
assert.equal(input.setMappedKeys([65]), false);
message('focus/00000002');
assert.equal(keyboard, 1, 'a paused session discards previous focus results');

message('enabled');
input.mapButtons(true);
input.useTool('virtual-mouse');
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

input.mapButtons(false);
const rightClick = [[2, 1], [2, 0]];
{
    let start = sent.length;
    pointer('pointerdown', 1, 360);
    assert.deepEqual(clicks(start), [], 'touch input must not send left down while classifying a gesture');
    advance(now + 500);
    pointer('pointerup', 1, 360);
    assert.deepEqual(clicks(start), rightClick, 'long press sends exactly one semantic right click');

    start = sent.length;
    pointer('pointerdown', 1, 360);
    advance(now + 450);
    pointer('pointerup', 1, 360);
    assert.deepEqual(clicks(start), [[0, 1], [0, 0]], 'a stationary hold below the right-click threshold still clicks normally');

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

input.transport(false);
input.transport(true);
message('enabled');
advance(now + 650);
cursorPacket(1, true, 20000, 15000);
tap(600, now + 650);
assert.equal(clickX(), 20000, 'touch tap uses the existing Windows cursor position');
tap(1200, now + 100);
assert.equal(clickX(), 20000, 'the next touch starts from the last position');
let start = sent.length;
pointer('pointerdown', 1, 370);
advance(now + 299);
pointer('pointermove', 1, 390);
advance(now + 9);
const moved = new DataView(sent.at(-1)).getUint16(8, true);
assert.equal(moved, 20000 + Math.round(20 / 1920 * 65535), 'touch motion is relative to the existing cursor');
advance(now + 600);
assert.deepEqual(clicks(start), [], 'sliding before the hold threshold sends no button event');
pointer('pointerup', 1, 390);
assert.deepEqual(clicks(start), []);
tap(900, now + 40);
assert.equal(clickX(), moved, 'lifting and touching elsewhere keeps the last moved position');

start = sent.length;
pointer('pointerdown', 1, 370);
advance(now + 300);
assert.deepEqual(clicks(start), [], 'the hold arms dragging without a press');
pointer('pointermove', 1, 390);
assert.deepEqual(clicks(start), [[0, 1]], 'movement after a 300 ms hold starts a left drag');
assert.equal(clickX(), moved);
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
const remoteCursor = elements.get('#remote-cursor');
input.mouseHover(0.25, 0.5);
assert.equal(sent.length, start + 1, 'an idle mouse channel sends the first position before the next animation frame');
const hover = new DataView(sent.at(-1));
assert.equal(hover.byteLength, 12);
assert.equal(hover.getUint16(8, true), 16384);
assert.equal(hover.getUint16(10, true), 32768);
const firstHoverCount = sent.length;
for (const x of [0.3, 0.4, 0.5]) input.mouseHover(x, 0.5);
assert.equal(sent.length, firstHoverCount, 'a burst does not queue intermediate coordinates on the wire');
advance(now + 9);
assert.equal(sent.length, firstHoverCount + 1);
assert.equal(new DataView(sent.at(-1)).getUint16(8, true), 32768, 'the paced update carries the newest position');
channel.bufferedAmount = 12;
input.mouseHover(0.6, 0.5);
input.mouseHover(0.75, 0.5);
advance(now + 50);
assert.equal(sent.length, firstHoverCount + 1);
channel.bufferedAmount = 0;
channel.dispatch('bufferedamountlow');
assert.equal(new DataView(sent.at(-1)).getUint16(8, true), 49151, 'draining sends the final position even after motion stops');
input.mouseHover(0.8, 0.5);
cursorPacket(2, true, 21000, 16000);
assert.equal(remoteCursor.hidden, true, 'a position without a Windows shape does not draw a placeholder');
shapeChannel.dispatch('message', { data: new Uint8Array([1, 1, 0, 0, 6, 7, 8, 255]).buffer });
pointer('pointerdown', 1, 370, 'mouse');
const countAtPress = sent.length;
advance(now + 10);
channel.dispatch('bufferedamountlow');
assert.equal(sent.length, countAtPress, 'a pending hover cannot follow a reliable button edge');
assert.equal(remoteCursor.hidden, false, 'physical mouse input preserves the Windows cursor');
const confirmedLeft = remoteCursor.style.left;
cursorPacket(3, true, 22000, 17000);
assert.notEqual(remoteCursor.style.left, confirmedLeft, 'Windows positions stay visible even before a click is acknowledged');
assert.equal(Math.round(parseFloat(remoteCursor.style.left)), Math.round(22000 * 1920 / 65535));
advance(now + 500);
assert.deepEqual(clicks(start), [[0, 1]], 'physical left mouse retains immediate, held left press');
pointer('pointerup', 1, 370, 'mouse');
pointer('pointerdown', 1, 370, 'mouse', 2);
pointer('pointerup', 1, 370, 'mouse', 2);
assert.deepEqual(clicks(start), [[0, 1], [0, 0], ...rightClick]);

input.display(false);
input.display(true);
message('enabled');
cursorPacket(4, true, 20000, 15000);
start = sent.length;
pointer('pointerdown', 1, 700);
pointer('pointerdown', 2, 1100);
pointer('pointermove', 1, 700, 'touch', 0, 340);
pointer('pointermove', 2, 1100, 'touch', 0, 340);
pointer('pointerup', 1, 700, 'touch', 0, 340);
pointer('pointerup', 2, 1100, 'touch', 0, 340);
assert.deepEqual(sent.slice(start).filter(packet => typeof packet !== 'string' && packet.byteLength === 10)
    .map(packet => new DataView(packet).getInt8(9)), [-1], 'parallel upward motion scrolls down once');
assert.equal(video.style.transform ?? '', '', 'parallel scrolling does not zoom');
assert.deepEqual(clicks(start), []);
start = sent.length;
pointer('pointerdown', 1, 700);
pointer('pointerdown', 2, 1100);
pointer('pointermove', 1, 760);
pointer('pointermove', 2, 1160);
pointer('pointerup', 1, 760);
pointer('pointerup', 2, 1160);
assert.equal(video.style.transform, 'translate(60px, 0px) scale(1)', 'parallel horizontal motion pans the fitted picture');
assert.equal(sent.length, start, 'horizontal panning sends no Windows pointer events');
pointer('pointerdown', 1, 760);
pointer('pointerdown', 2, 1160);
pointer('pointermove', 1, 700);
pointer('pointermove', 2, 1100);
pointer('pointerup', 1, 700);
pointer('pointerup', 2, 1100);
assert.equal(video.style.transform, '', 'the opposite swipe brings the picture back');
start = sent.length;
pointer('pointerdown', 1, 700);
pointer('pointerdown', 2, 1100);
pointer('pointermove', 1, 500);
pointer('pointermove', 2, 1300);
pointer('pointerup', 1, 500);
pointer('pointerup', 2, 1300);
assert.equal(video.style.transform, 'translate(-900px, -400px) scale(2)', 'pinch preserves the image under the midpoint');
assert.deepEqual(clicks(start), [], 'zooming sends no remote clicks');
input.useLocalControl(false);
start = sent.length;
pointer('pointerdown', 1, 750);
pointer('pointerdown', 2, 1050);
pointer('pointermove', 1, 810);
pointer('pointermove', 2, 1110);
pointer('pointerup', 1, 810);
pointer('pointerup', 2, 1110);
assert.equal(video.style.transform, 'translate(-840px, -400px) scale(2)', 'view-only horizontal pan preserves the zoom and height');
assert.equal(sent.length, start, 'view-only panning sends no input');
pointer('pointerdown', 1, 810);
pointer('pointerdown', 2, 1110);
pointer('pointermove', 1, 750);
pointer('pointermove', 2, 1050);
pointer('pointerup', 1, 750);
pointer('pointerup', 2, 1050);
horizontalSwipe(1100, 1400, -850);
horizontalSwipe(1100, 1400, -850);
assert.equal(video.style.transform, 'translate(-1920px, -400px) scale(2)', 'two fingers can reveal the far right edge');
for (let swipe = 0; swipe < 3; swipe++) horizontalSwipe(250, 600, 850);
assert.equal(video.style.transform, 'translate(0px, -400px) scale(2)', 'two fingers can reveal the far left edge without showing an empty strip');
horizontalSwipe(1050, 1400, -900);
assert.equal(sent.length, start, 'panning to both zoomed edges sends no input');
input.useLocalControl(true);
advance(now + 700);
pointer('pointerdown', 1, 900);
pointer('pointermove', 1, 920);
advance(now + 9);
pointer('pointerup', 1, 920);
tap(900, now + 700);
assert.equal(clickX(), 20000 + Math.round(20 / 3840 * 65535), 'zoomed touch scales relative motion to the visible picture');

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
function cursorPacket(sequence, visible, x, y, epoch, motion = 0) {
    const bytes = new DataView(new ArrayBuffer(epoch === undefined ? 7 : 15));
    bytes.setUint16(0, sequence, true);
    bytes.setUint8(2, visible ? 1 : 0);
    bytes.setUint16(3, x, true);
    bytes.setUint16(5, y, true);
    if (epoch !== undefined) {
        bytes.setUint32(7, epoch, true);
        bytes.setUint32(11, motion, true);
    }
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
input.useLocalControl(true);
start = sent.length;
const beforeStray = remoteCursor.style.left;
pointer('pointermove', 2, 1200);
advance(now + 9);
assert.equal(sent.length, start, 'moving a touch that did not start a tracked gesture sends no motion');
assert.equal(remoteCursor.style.left, beforeStray, 'an untracked touch cannot jump to an absolute screen position');

message('motion-end/1');
pointer('pointerdown', 1, 400);
const beforeMotion = remoteCursor.style.left;
pointer('pointermove', 1, 440);
assert.equal(remoteCursor.style.left, beforeMotion, 'local touch motion does not draw a predicted cursor');
cursorPacket(8, true, 34000, 32768);
const duringMotion = remoteCursor.style.left;
assert.equal(Math.round(parseFloat(duringMotion)), Math.round(34000 * 1920 / 65535),
    'Windows keeps driving the cursor during an active touch gesture');
pointer('pointerup', 1, 440);
advance(now + 9);
const end = new DataView(sent.at(-1));
assert.equal(end.getUint8(0), 6, 'the last position is sent reliably even when no animation frame ran');
assert.equal(end.getUint16(5, true), 32768 + Math.round(40 / 1920 * 65535));
advance(now + 600);
video.dispatch('resize');
assert.equal(remoteCursor.style.left, duringMotion, 'a repaint uses the latest Windows sample');
cursorPacket(9, true, 32768, 32768);
assert.equal(remoteCursor.style.left, beforeMotion, 'a fresh Windows position can differ from local input');
const endEpoch = end.getUint32(1, true);
const endX = end.getUint16(5, true);
cursorPacket(10, true, endX, 32768, endEpoch - 1);
cursorPacket(11, true, 32768, 32768, endEpoch - 1);
assert.equal(remoteCursor.style.left, beforeMotion, 'the host can still report its position before processing touch input');
cursorPacket(12, true, endX + 8, 32768, endEpoch);
assert.equal(Math.round(parseFloat(remoteCursor.style.left)), Math.round((endX + 8) * 1920 / 65535),
    'the overlay uses the exact Windows position after acknowledgment');
cursorPacket(13, true, 32000, 32768, endEpoch - 1);
const versionedLeft = remoteCursor.style.left;
cursorPacket(12, true, 31000, 32768, endEpoch);
cursorPacket(14, true, 31000, 32768);
assert.equal(remoteCursor.style.left, versionedLeft, 'an out-of-order or old format packet cannot replace a versioned position');
cursorPacket(15, true, 32000, 32768, endEpoch);
assert.equal(Math.round(parseFloat(remoteCursor.style.left)), 938, 'subsequent Windows cursor movement remains visible');
tap(500, now + 650);
assert.equal(clickX(), 32000, 'a touch operates on the actual Windows position even when it differs from the sent motion');
pointer('pointerdown', 1, 640, 'mouse', 0, 400);
pointer('pointerup', 1, 640, 'mouse', 0, 400);
const mouseEpoch = new DataView(sent.at(-1)).getUint32(1, true);
cursorPacket(16, true, 32000, 32768, mouseEpoch - 2);
pointer('pointerdown', 1, 800, 'touch', 0, 700);
pointer('pointermove', 1, 820, 'touch', 0, 700);
pointer('pointerup', 1, 820, 'touch', 0, 700);
assert.equal(new DataView(sent.at(-1)).getUint16(7, true), Math.round(400 / 1080 * 65535),
    'switching from mouse to touch cannot start from a stale Windows sample');
// A precision wheel can exceed the host's 160 reliable messages/s (burst 48).
// Exhausting that budget ends the session, even with a perfect network.
const wheel = deltaY => video.dispatch('wheel', { clientX: 640, clientY: 400, deltaY, deltaMode: 0 });
start = sent.length;
for (let i = 0; i < 1000; i++) {
    advance(now + 1);
    wheel(10);
}
advance(now + 50);
const scrolls = sent.slice(start).map(value => new DataView(value));
assert.ok(scrolls.length <= 65, 'high-frequency touchpad must leave room for keys and release events');
assert.equal(scrolls.reduce((sum, packet) => sum + packet.getInt8(9), 0), -100,
    'fine pixel deltas accumulate without magnifying a single gesture');
for (const [i, packet] of scrolls.entries()) {
    assert.equal(packet.getUint8(0), 3);
    assert.ok(Math.abs(packet.getInt8(9)) <= 8);
    if (i) assert.equal(packet.getUint32(1, true), (scrolls[i-1].getUint32(1, true) + 1) >>> 0);
}
advance(now + 100);
start = sent.length;
wheel(60);
advance(now + 500);
wheel(40);
assert.equal(sent.length, start, 'a new gesture cannot complete an old fractional scroll');
advance(now + 500);
wheel(100);
wheel(100);
pointer('pointermove', 1, 960, 'mouse');
advance(now + 50);
assert.equal(sent.slice(start).filter(packet => packet.byteLength === 10).length, 1,
    'do not move the cursor back to the old wheel position');
wheel(-100);
assert.equal(new DataView(sent.at(-1)).getInt8(9), 1, 'the first wheel detent is immediate');
wheel(-100);
message('paused');
start = sent.length;
message('sync/00000010');
message('enabled');
advance(now + 100);
assert.deepEqual(sent.slice(start), ['sync/00000010'], 'do not replay queued scrolls after reconnection');
start = sent.length;
pointer('pointerdown', 4, 800, 'mouse');
video.dispatch('pointermove', { pointerId: 4, pointerType: 'mouse', clientX: 800, clientY: 400, buttons: 0 });
pointer('pointerdown', 4, 800, 'mouse');
pointer('pointerup', 4, 800, 'mouse');
assert.deepEqual(clicks(start), [[0, 1], [0, 0], [0, 1], [0, 0]], 'a lost mouse-up must not swallow the next press');
pointer('pointerdown', 4, 800, 'mouse');
start = sent.length;
tap(800, now + 500);
assert.equal(new Uint8Array(sent[start])[0], 5, 'switching to touch clears a stranded physical press');
assert.deepEqual(clicks(start), [[0, 1], [0, 0]]);

input.useLocalControl(true, true);
const pixelX = x => Math.round(x / 1920 * 65535);
start = sent.length;
pointer('pointerdown', 1, 300);
pointer('pointerup', 1, 490);
assert.equal(clickX(), pixelX(490), 'a coalesced quick drag must use the release coordinate');
assert.deepEqual(clicks(start), [[0, 1], [0, 0]]);
input.useLocalControl(true, false);
start = sent.length;
pointer('pointerdown', 1, 800);
pointer('pointerup', 1, 880);
assert.deepEqual(clicks(start), [], 'a coalesced mouse-mode swipe must never turn into a tap');
assert.equal(new DataView(sent.at(-1)).getUint8(0), 6);
input.useLocalControl(true, true);
tap(1800, now + 500);
tap(1900, now + 500);
assert.equal(clickX(), pixelX(1900), 'touch mode targets the tapped close button, independent of previous clicks');
start = sent.length;
pointer('pointerdown', 1, 375);
pointer('pointerdown', 2, 500);
pointer('pointerup', 2, 500);
pointer('pointerup', 1, 375);
assert.deepEqual(clicks(start), rightClick);
assert.equal(clickX(), pixelX(375));
start = sent.length;
pointer('pointerdown', 1, 200);
pointer('pointermove', 1, 380);
assert.equal(clickX(), pixelX(200), 'drag presses at the first contact');
pointer('pointerup', 1, 450);
assert.equal(clickX(), pixelX(450), 'drag releases at the final position');
assert.deepEqual(clicks(start), [[0, 1], [0, 0]]);
pointer('pointerdown', 1, 550);
pointer('pointermove', 1, 630);
input.useLocalControl(true, false);
assert.equal(new Uint8Array(sent.at(-1))[0], 5, 'switching modes releases the drag');
start = sent.length;
pointer('pointerup', 1, 700);
assert.equal(sent.length, start);
tap(1100, now + 500);
assert.equal(clickX(), pixelX(630), 'mouse mode keeps the cursor anchor');
input.useLocalControl(false, true);
start = sent.length;
tap(1400, now + 500);
assert.equal(sent.length, start);
input.useLocalControl(true, true);
video.videoWidth = 1080;
tap(100, now + 500);
assert.equal(sent.length, start, 'touches in the letterbox cannot click the last target');
video.videoWidth = 1920;
input.close();
assert.equal(remoteCursor.hidden, true, 'disconnect clears the cursor overlay');
const viewer = vm.runInContext('openDesktopInput(peer, () => {}, () => {}, () => {}, keyboardRequested)', environment);
channel.dispatch('close');
cursorPacket(1, true, 32768, 32768);
assert.equal(remoteCursor.hidden, true, 'viewing without a native shape does not draw an old touch cursor');
const pixels = new Uint8Array([2, 2, 1, 1, 15, 16, 17, 255, 255, 255, 255, 0,
    0, 0, 0, 0, 20, 21, 22, 128]);
shapeChannel.dispatch('message', { data: pixels.buffer });
assert.equal(elements.get('#cursor-color').hidden, false);
assert.equal(Math.round(parseFloat(remoteCursor.style.left)), 959);
assert.equal(Math.round(parseFloat(remoteCursor.style.top)), 539);
assert.deepEqual([...elements.get('#cursor-invert').bitmap.slice(4, 8)], [255, 255, 255, 255]);
shapeChannel.dispatch('message', { data: new Uint8Array([96, 96, 1, 1]).buffer });
assert.equal(remoteCursor.style.width, '2px', 'a short shape packet cannot change the displayed cursor');
viewer.physicalMouse();
const beforeHover = sent.length;
viewer.mouseHover(0.25, 0.5);
advance(now + 9);
assert.equal(sent.length, beforeHover, 'hover during viewing cannot send input');
cursorPacket(2, true, 33000, 32768);
assert.equal(remoteCursor.hidden, false, 'the Windows cursor is visible with a physical mouse during viewing');
cursorPacket(3, false, 33000, 32768);
assert.equal(remoteCursor.hidden, true, 'hide a cursor Windows has suppressed');
cursorPacket(4, true, 33000, 32768);
shapeChannel.dispatch('message', { data: new Uint8Array([0]).buffer });
assert.equal(remoteCursor.hidden, true, 'an unreadable Windows shape never becomes a generic arrow');
shapeChannel.dispatch('message', { data: pixels.buffer });
assert.equal(remoteCursor.hidden, false, 'a valid Windows shape restores the visible cursor');
start = sent.length;
pointer('pointerdown', 1, 700);
pointer('pointerdown', 2, 1100);
pointer('pointermove', 1, 670);
pointer('pointermove', 2, 1070);
pointer('pointerup', 1, 670);
pointer('pointerup', 2, 1070);
assert.equal(video.style.transform, 'translate(-30px, 0px) scale(1)', 'viewer panning survives the host closing its unapproved input channel');
assert.equal(sent.length, start, 'a viewing session still sends no input');
viewer.display(false);
viewer.display(true);
video.videoWidth = 1080;
pointer('pointerdown', 1, 760);
pointer('pointerdown', 2, 1160);
pointer('pointermove', 1, 560);
pointer('pointermove', 2, 1360);
pointer('pointerup', 1, 560);
pointer('pointerup', 2, 1360);
assert.equal(video.style.transform, 'translate(-960px, -400px) scale(2)');
horizontalSwipe(760, 1160, -300);
assert.equal(video.style.transform, 'translate(-1080px, -400px) scale(2)', 'the right edge accounts for the fitted horizontal inset');
horizontalSwipe(760, 1160, 300);
assert.equal(video.style.transform, 'translate(-840px, -400px) scale(2)', 'the left edge accounts for the fitted horizontal inset');
assert.equal(sent.length, start, 'zoom and panning in viewing mode send no input');
viewer.close();
const privacyStates = [];
environment.privacyChanged = value => privacyStates.push(value);
const privateInput = vm.runInContext('openDesktopInput(peer, () => {}, () => {}, () => {}, keyboardRequested, true, true, privacyChanged)', environment);
message('privacy/off');
assert.equal(privateInput.setPrivacy(true), false, 'a viewing connection cannot enable privacy');
message('enabled');
assert.equal(privateInput.setPrivacy(true), false, 'do not send a new command to an old host');
message('privacy/off');
assert.equal(privateInput.setPrivacy(true), true);
assert.equal(privacyStates.at(-1), 'pending', 'only the Windows host may confirm the screen is covered');
assert.equal(sent.at(-1), 'privacy/on');
assert.equal(privateInput.setPrivacy(true), false, 'do not replay a queued enable request');
advance(now + 3100);
assert.equal(sent.at(-1), 'privacy/query');
advance(now + 3100);
assert.equal(privacyStates.at(-1), 'unknown');
message('privacy/on');
assert.equal(privacyStates.at(-1), 'on');
start = sent.length;
privateInput.useLocalControl(false);
assert.equal(sent[start], 'privacy/off', 'switching to local viewing releases the privacy screen');
message('privacy/off');
assert.equal(privateInput.setPrivacy(true), false);
privateInput.useLocalControl(true);
assert.equal(privacyStates.at(-1), 'off');
assert.equal(privateInput.setPrivacy(true), true);
message('privacy/on');
message('privacy/local');
assert.equal(privateInput.setPrivacy(true), false, 'a local exit prevents reactivation in this session');
message('paused');
assert.equal(privateInput.setPrivacy(true), false);
privateInput.close();
start = sent.length;
advance(now + 11000);
assert.equal(sent.length, start, 'a closed session cannot send delayed privacy requests');
const pressure = [];
const shortcuts = environment.openDesktopInput(peer, () => {}, () => {}, () => {}, () => {});
message('enabled');
start = sent.length;
shortcuts.useTool('desktop');
assert.equal(sent.length, start, 'never send an unnegotiated shortcut');
message('shortcuts/1');
shortcuts.useTool('desktop');
assert.deepEqual([...sent.at(-1)], [7, 1]);
shortcuts.useTool('windows');
assert.deepEqual([...sent.at(-1)], [7, 2]);
start = sent.length;
shortcuts.useTool('unrecognized');
message('paused');
shortcuts.useTool('windows');
assert.equal(sent.length, start, 'unsupported or paused shortcuts must be ignored');
shortcuts.close();
const loaded = environment.openDesktopInput(peer, () => {}, () => {}, () => pressure.push('end'),
    () => {}, true, true, () => {}, expired => pressure.push(expired ? 'expired' : 'pause'));
message('enabled');
channel.bufferedAmount = 17 * 1024;
start = sent.length;
tap(640, now + 50);
channel.bufferedAmount = 0;
tap(640, now + 100);
assert.deepEqual(pressure, ['pause'], 'congestion suspends input once without closing video');
assert.equal(sent.length, start, 'draining a buffer must not replay a click');
message('sync/00000010');
assert.equal(sent.at(-1), 'sync/00000010');
message('enabled');
tap(640, now + 150);
assert.equal(new DataView(sent.at(-2)).getUint32(1, true), 17, 'fresh clicks start in the acknowledged epoch');
// SCTP can reject a send against its shared buffer even when the input
// channel itself is empty. Lose the event, never the release barrier.
const sendNormal = channel.send;
const full = () => { throw Object.assign(new Error('SCTP queue full'), { name: 'OperationError' }); };
channel.send = full;
start = sent.length;
tap(640, now + 100);
assert.deepEqual(pressure, ['pause', 'pause'], 'a browser enqueue rejection must not disconnect the desktop');
assert.equal(loaded.active, false);
tap(640, now + 200);
message('sync/00000020');
message('sync/00000030');
channel.send = sendNormal;
advance(now + 250);
assert.deepEqual(sent.slice(start), ['sync/00000030'], 'retry only the newest sync, never the blocked press');
assert.equal(loaded.active, false, 'waiting for host to confirm the reset');
message('enabled');
tap(640, now + 300);
assert.equal(new DataView(sent.at(-2)).getUint32(1, true), 49);
channel.send = full;
message('sync/00000040');
loaded.transport(false);
channel.send = sendNormal;
advance(now + 250);
assert.ok(!sent.includes('sync/00000040'), 'no stale sync on a new path');
loaded.transport(true);
channel.send = full;
message('sync/00000048');
advance(now + 3010);
advance(now + 100);
assert.deepEqual(pressure, ['pause', 'pause', 'expired'], 'a stuck sync escalates to transport recovery only once');
message('sync/00000050');
loaded.close();
channel.send = sendNormal;
advance(now + 250);
assert.ok(!sent.includes('sync/00000050'), 'a disconnected viewer cannot send delayed sync');
assert.deepEqual(pressure, ['pause', 'pause', 'expired']);
const broken = environment.openDesktopInput(peer, () => {}, () => {}, () => pressure.push('end'),
    () => {}, true, true);
message('enabled');
channel.send = () => { throw Object.assign(new Error('closed'), { name: 'InvalidStateError' }); };
tap(640, now + 100);
assert.equal(broken.active, false);
assert.deepEqual(pressure, ['pause', 'pause', 'expired', 'end'], 'an unrecoverable error must stop input once');
broken.close();
channel.send = sendNormal;
// Idle interaction should leave a short, non-executable tail on the
// unordered stream. Never copy a mouse edge, keystroke or sync marker.
const hints = [];
const hintChannel = Object.assign(new Target(), { readyState: 'open', bufferedAmount: 0,
    send: value => hints.push(value) });
const hintPeer = { createDataChannel(name) {
    return name === 'romate-motion/1' ? hintChannel : peer.createDataChannel(name);
} };
const sparse = environment.openDesktopInput(hintPeer, () => {}, () => {}, () => assert.fail('probe failure ended input'),
    () => {}, true, true);
function tickProbe() { for (const ms of [14, 17, 17, 29, 29]) advance(now + ms); }
message('enabled');
tap(640, now + 500);
tickProbe();
assert.equal(hints.length, 0, 'do not send extra traffic to an old host');
message('ack-probe/1');
start = sent.length;
tap(640, now + 500);
tickProbe();
assert.deepEqual(hints, ['.', '.', '.', '.', '.']);
advance(now + 30);
assert.equal(hints.length, 5, 'no more than five hints per train');
assert.deepEqual(clicks(start), [[0, 1], [0, 0]]);
tap(640, now + 100);
tickProbe();
assert.equal(hints.length, 5, 'rate limit independent tap bursts');
tap(640, now + 500);
advance(now + 14);
message('paused');
advance(now + 20);
message('enabled');
assert.equal(hints.length, 6, 'do not send hints after suspension');
tap(640, now + 500);
hintChannel.bufferedAmount = 1;
tickProbe();
hintChannel.bufferedAmount = 0;
assert.equal(hints.length, 6, 'do not make a busy stream worse');
tap(640, now + 500);
advance(now + 260);
assert.equal(hints.length, 6, 'do not deliver stale timers');
hintChannel.send = full;
tap(640, now + 500);
tickProbe();
assert.equal(sparse.active, true, 'lost hints cannot affect input authorization');
hintChannel.send = value => hints.push(value);
tap(640, now + 500);
sparse.close();
tickProbe();
assert.equal(hints.length, 6);
const confirmed = environment.openDesktopInput(hintPeer, () => {}, () => {}, () => assert.fail('ack interrupted input'),
    () => {}, true, true);
message('sync/ffffffff');
message('ack-probe/1');
message('tap/1');
message('enabled');
hints.length = 0;
tap(640, now + 500);
assert.equal(new DataView(sent.at(-1)).getUint32(1, true), 0, 'the next position epoch wraps to uint32');
cursorPacket(1, true, 1000, 2000, 0xffffffff);
assert.equal(confirmed.clickStats(), undefined, 'no timing for a stale epoch');
advance(now + 14);
assert.deepEqual(hints, ['.'], 'an old cursor cannot retire a pending hint');
cursorPacket(2, true, 1000, 2000, 0);
assert.deepEqual({ ...confirmed.clickStats() }, { clickAcks: 1, clickP50: 14, clickP95: 14 });
tickProbe();
assert.deepEqual(hints, ['.'], 'stop on the matching cursor after wrap');
hints.length = 0;
tap(640, now + 500);
elements.get('#remote-text').dispatch('beforeinput', { inputType: 'deleteContentBackward' });
cursorPacket(3, true, 1000, 2000, 1);
advance(now + 14);
assert.deepEqual(hints, ['.'], 'a cursor does not acknowledge the subsequent key');
channel.bufferedAmount = 513;
advance(now + 17);
channel.bufferedAmount = 0;
tickProbe();
assert.deepEqual(hints, ['.'], 'cancel the remaining hints when the reliable channel is busy');
assert.equal(confirmed.clickStats().clickAcks, 2, 'time the click even when a key follows it');
confirmed.transport(false);
assert.equal(confirmed.clickStats(), undefined, 'never mix a new route with old timing samples');
confirmed.close();
// The last physical hover is unordered. If it is lost and the mouse
// stops, no later motion will correct it. Only the host can confirm it.
{
    cursorChannel.readyState = 'open';
    let report = 0;
    function openHover(versioned = true, absolute = true) {
        const mouse = environment.openDesktopInput(hintPeer, () => {}, () => {}, () => assert.fail('hover closed input'),
            () => {}, true, absolute);
        message('sync/00000100');
        message('enabled');
        cursorPacket(++report, true, 400, 300, versioned ? 256 : undefined);
        hints.length = 0;
        return mouse;
    }
    const legacy = openHover(false);
    legacy.mouseHover(.5, .5);
    advance(now + 100);
    assert.equal(hints.length, 1, 'no confirmation support');
    legacy.close();

    const mouse = openHover();
    start = sent.length;
    mouse.mouseHover(.4, .5);
    advance(now + 50);
    assert.equal(hints.length, 1);
    cursorPacket(++report, true, 123, 345, 255, 1);
    cursorPacket(++report, true, 123, 345, 256, 0);
    advance(now + 50);
    assert.equal(hints.length, 2, 'lost last hover needs one copy');
    assert.equal(hints[0].byteLength, 12);
    assert.deepEqual(new Uint8Array(hints[1]), new Uint8Array(hints[0]), 'same epoch, sequence and position');
    advance(now + 1401);
    assert.equal(mouse.recentOperation, false, 'a copy cannot extend input activity');
    assert.equal(hints.length, 2, 'no retry train');
    mouse.mouseHover(.7, .4);
    cursorPacket(++report, false, 0, 0, 256, 2);
    advance(now + 100);
    assert.equal(hints.length, 3, 'matching version suffices even when the cursor is hidden');
    for (let i = 0; i < 40; i++) {
        video.dispatch('pointermove', { pointerType: 'mouse', buttons: 0, clientX: 720 + i, clientY: 320 });
        advance(now + 10);
    }
    assert.equal(hints.length, 43, 'continuous motion never sends copies');
    advance(now + 90);
    assert.equal(hints.length, 44, 'protect the Windows mouse too');
    assert.deepEqual(hints.at(-1), hints.at(-2));
    assert.equal(sent.length, start, 'no ordered input');
    mouse.close();

    for (const [name, cancel] of Object.entries({
        blur: () => environment.window.dispatch('blur'), release: m => m.release(), close: m => m.close(),
        display: m => m.display(false), transport: m => m.transport(false), revoke: m => m.useLocalControl(false),
        pause: () => message('paused'), sync: () => { message('sync/00000102'); message('enabled'); },
        drag: () => pointer('pointerdown', 1, 720, 'mouse'), touch: () => pointer('pointerdown', 1, 720),
        key: () => elements.get('#remote-text').dispatch('beforeinput', { inputType: 'deleteContentBackward' }),
        busy: () => hintChannel.bufferedAmount = 1, queue: () => channel.bufferedAmount = 1,
        late: () => advance(now + 250), leave: () => video.dispatch('pointerleave')
    })) {
        const m = openHover();
        m.mouseHover(.35, .4);
        cancel(m);
        advance(now + 100);
        assert.equal(hints.length, 1, 'cancel hover on ' + name);
        hintChannel.bufferedAmount = channel.bufferedAmount = 0;
        m.close();
    }
    // A hover waiting for the unordered channel must never escape after
    // leaving the desktop, nor become the anchor of a relative tap.
    for (const [name, cancel] of Object.entries({
        leave: () => video.dispatch('pointerleave'), cancel: () => video.dispatch('pointercancel'),
        late: () => advance(now + 126), touch: () => pointer('pointerdown', 2, 810),
        letterbox: m => m.mouseHover(.02, .4), key: () => elements.get('#remote-text')
            .dispatch('beforeinput', { inputType: 'deleteContentBackward' })
    })) {
        const m = openHover(true, false);
        hintChannel.bufferedAmount = 64;
        m.mouseHover(.7, .5);
        cancel(m);
        hintChannel.bufferedAmount = 0;
        hintChannel.dispatch('bufferedamountlow');
        advance(now + 100);
        assert.equal(hints.length, 0, 'do not revive a queued hover on ' + name);
        if (name === 'touch') pointer('pointerup', 2, 810);
        tap(720, now + 50);
        assert.equal(clickX(), 400, 'an unsent hover cannot move the next relative click on ' + name);
        m.close();
    }
    {
        const m = openHover(true, false);
        m.mouseHover(.5, .5);
        hintChannel.bufferedAmount = 12;
        m.mouseHover(.63, .4);
        cursorPacket(++report, true, 9000, 12000, 256, 1);
        video.dispatch('pointerleave');
        hintChannel.bufferedAmount = 0;
        hintChannel.dispatch('bufferedamountlow');
        tap(720, now + 50);
        assert.equal(clickX(), 9000, 'a queued hover must not hide the last confirmed anchor');
        m.close();
    }
    {
        const m = openHover();
        hintChannel.bufferedAmount = 1;
        m.mouseHover(.55, .4);
        advance(now + 75);
        m.mouseHover(.63, .4);
        cursorPacket(++report, true, 640, 480, 256, 0);
        advance(now + 70);
        hintChannel.bufferedAmount = 0;
        hintChannel.dispatch('bufferedamountlow');
        assert.equal(hints.length, 1, 'keep a fresh sample after a long pause');
        assert.equal(new DataView(hints[0]).getUint16(8, true), Math.round((.63 * 1920 - 420) * 65535 / 1080));
        advance(now + 85);
        assert.equal(hints.length, 1, 'do not copy a sample older than 125 ms');
        pointer('pointerdown', 4, 740, 'mouse');
        hintChannel.bufferedAmount = 12;
        video.dispatch('pointermove', { pointerId: 4, pointerType: 'mouse', buttons: 1, clientX: 780, clientY: 400 });
        video.dispatch('pointerleave');
        advance(now + 160);
        hintChannel.bufferedAmount = 0;
        hintChannel.dispatch('bufferedamountlow');
        assert.equal(hints.length, 2, 'a captured drag can leave the viewport');
        pointer('pointerup', 4, 800, 'mouse');
        assert.deepEqual(clicks(sent.length - 2), [[0, 1], [0, 0]]);
        m.close();
    }
}
// Replay a ten-second physical mouse trace through the real sender.
// Delay selected timer callbacks but dispatch input events on time.
// A fresh event can overtake a late timer. Never queue old coordinates.
{
    const width = video.videoWidth;
    video.videoWidth = 1920;
    const sample = new Map();
    const flight = [];
    const link = Object.assign(new Target(), { readyState: 'open', bufferedAmount: 0,
        send(bytes) {
            const frame = new DataView(bytes);
            const index = frame.getUint16(8, true);
            flight.push({ at: now, age: now - sample.get(index), frame, latest: sample.size });
        }
    });
    const paced = { createDataChannel(name) {
        return name === 'romate-motion/1' ? link : peer.createDataChannel(name);
    } };
    for (const hz of [60, 120, 125, 144, 240, 1000]) {
        const mouse = environment.openDesktopInput(paced, () => {}, () => {}, () => assert.fail('motion ended input'),
            () => {}, true, true);
        message('sync/00000001');
        message('enabled');
        const origin = now + 200;
        flight.length = 0;
        sample.clear();
        function deliver(to) {
            for (;;) {
                let first, next = Infinity;
                for (const [id, timer] of timers) {
                    const at = timer.at + (id % 7 === 5 ? 4 : id % 3 * .65);
                    if (at < next) { next = at; first = id; }
                }
                if (next > to) break;
                const { handler } = timers.get(first);
                timers.delete(first);
                now = next;
                handler();
            }
            now = to;
        }
        for (let i = 0; i < 10 * hz; i++) {
            deliver(origin + Math.round(1000 * i / hz));
            sample.set(i + 1, now);
            mouse.mouseHover((i + 1) / 65535, .5);
        }
        deliver(origin + 10100);
        const age = flight.map(row => row.age).sort((a, b) => a - b);
        const p95 = age[Math.ceil(age.length * .95) - 1];
        assert.ok(flight.length <= 1201, 'bounded rate, including a final pending sample');
        let last = -Infinity, balance = 0, sequence = 0;
        for (const { at, frame, latest } of flight) {
            assert.equal(frame.byteLength, 12);
            assert.equal(frame.getUint32(4, true), ++sequence);
            assert.equal(frame.getUint16(8, true), latest, 'send only the most recent input sample');
            assert.ok(at - last >= 6, 'no catch-up burst');
            balance = Math.max(0, balance - .12 * (at - last)) + 1;
            assert.ok(balance < 1.4, 'leave margin for receiver jitter');
            last = at;
        }
        assert.equal(flight.at(-1)?.latest, sample.size, 'deliver the final position');
        if (hz <= 120) {
            assert.equal(flight.length, hz * 10, hz + ' Hz samples under timer jitter');
            assert.equal(p95, 0, 'no timer wait when input fits the budget');
        } else {
            assert.ok(flight.length >= 1140, 'deliver at least 95% of the 120 Hz budget');
            assert.ok(p95 <= 1000 / hz + .5, 'bound the age of samples sent during continuous motion');
        }
        if (hz === 120) {
            // A 3.5 ms late event followed 5.8 ms later by the next
            // physical sample used to displace dozens of subsequent writes.
            // Replay the onset with quantized browser timers.
            const jitter = [0, .5, 1.3, .5, .5, 3.5, 1, .5, .9, .6, 1.4, 1, 0, 1.6, .9, -.2];
            const resume = now + 200;
            flight.length = 0;
            sample.clear();
            for (let i = 0; i < 120; i++) {
                deliver(resume + 1000 * i / hz + (jitter[i] ?? .5));
                sample.set(i + 1, now);
                mouse.mouseHover((i + 1) / 65535, .5);
            }
            deliver(resume + 1100);
            assert.ok(flight.length >= 118 && flight.at(-1).latest === 120, 'retain cadence after a short stall');
            assert.ok(flight.filter(row => row.age > 2).length <= 2, 'single late event must not delay an entire run');
        }
        mouse.close();
    }
    video.videoWidth = width;
}
const single = environment.openDesktopInput(peer, () => {}, () => {}, () => assert.fail('unexpected input close'),
    () => {}, true, true);
message('tap/1');
message('sync/0000000a');
message('enabled');
start = sent.length;
tap(640, now + 500);
assert.equal(sent.length, start + 1, 'a completed touch must never wait for a second reliable packet to release');
const combined = new DataView(sent.at(-1));
assert.equal(combined.byteLength, 10);
assert.equal(combined.getUint8(0), 8);
assert.equal(combined.getUint32(1, true), 11);
assert.equal(combined.getUint8(9), 0);
advance(now + 45);
cursorPacket(1, true, 0, 0, 11);
cursorPacket(2, true, 0, 0, 11);
assert.equal(single.clickStats().clickAcks, 1, 'each click can contribute at most one reply');
for (let i = 0; i < 140; i++) {
    tap(640, now + 40);
    advance(now + (i % 10) * 5);
    cursorPacket(i + 3, true, 0, 0, 12 + i);
}
assert.deepEqual({ ...single.clickStats() }, { clickAcks: 128, clickP50: 25, clickP95: 45 });
advance(now + 30001);
assert.equal(single.clickStats(), undefined, 'expired samples must disappear while idle');
start = sent.length;
pointer('pointerdown', 9, 640);
pointer('pointermove', 9, 730);
pointer('pointerup', 9, 760);
assert.deepEqual(clicks(start), [[0, 1], [0, 0]], 'drag must retain separate edges');
elements.get('#remote-text').dispatch('beforeinput', { inputType: 'deleteContentBackward' });
assert.deepEqual([...sent.at(-1)], [9, 8], 'a soft backspace is a single complete action');
start = sent.length;
assert.equal(single.pendingDelivery(now), null, 'a legacy host cannot understand a receipt request');
message('drain/1');
assert.equal(single.pendingDelivery(now), true);
assert.equal(single.pendingDelivery(now + 40), true);
assert.equal(sent.length, start + 1);
const firstDrain = sent.at(-1);
assert.match(firstDrain, /^drain\/[a-f0-9]{8}$/);
// Two input callbacks can have an identical coarse timestamp.
elements.get('#remote-text').dispatch('beforeinput', { inputType: 'deleteContentBackward' });
message(firstDrain);
assert.equal(single.pendingDelivery(now + 80), true);
assert.equal(sent.length, start + 2, 'do not send unbounded marker traffic');
assert.equal(single.pendingDelivery(now + 200), true);
const secondDrain = sent.at(-1);
assert.notEqual(secondDrain, firstDrain);
message(firstDrain);
assert.equal(single.pendingDelivery(now + 220), true);
message(secondDrain);
assert.equal(single.pendingDelivery(now + 240), false, 'ordered channel confirmed the latest input');
assert.equal(sent.length, start + 3, 'no input is replayed');
message('sync/00000010');
message('enabled');
message(secondDrain);
assert.equal(single.pendingDelivery(now + 250), false, 'sync invalidates the old receipt');
start = sent.length;
single.handoffSync('11111111');
assert.equal(sent.length, start, 'no standby marker on a live transport');
single.transport(false);
single.handoffSync('0000045g');
single.handoffSync('00000456/1');
assert.equal(sent.length, start);
single.handoffSync('00000456');
assert.deepEqual(sent.slice(start), ['sync/00000456']);
message('enabled');
assert.equal(single.active, false, 'the host grant alone must still wait for picture and heartbeat');
single.transport(true);
assert.equal(single.active, true);
message('input/refused');
assert.equal(elements.get('#input-notice').hidden, false);
advance(now + 4300);
assert.equal(elements.get('#input-notice').hidden, true);
message('input/refused');
single.close();
assert.equal(elements.get('#input-notice').hidden, true);
{
    const feedback = environment.openDesktopInput(peer, () => {}, () => {}, () => assert.fail('video timing affected input'),
        () => {}, true, true);
    let callback;
    video.requestVideoFrameCallback = fn => { callback = fn; return 3; };
    video.cancelVideoFrameCallback = id => { assert.equal(id, 3); callback = null; };
    message('tap/1');
    message('sync/fffffffd');
    message('enabled');
    tap(640, now + 500);
    assert.equal(callback, undefined, 'old host does not start a video sample');
    message('picture/1');
    tap(640, now + 500);
    const first = now;
    assert.equal(typeof callback, 'function', 'observe a post-click frame');
    callback(first + 12, { rtpTimestamp: 0xfffffffe });
    callback(first + 27, { rtpTimestamp: 0xffffffff });
    advance(first + 41);
    feedback.picture('picture/fffffffe/ffffffff');
    feedback.picture('picture/ffffffff/ffffffffjunk');
    assert.equal(feedback.clickStats().pictureAcks, 0);
    feedback.picture('picture/ffffffff/ffffffff');
    assert.equal(callback, null);
    assert.equal(feedback.clickStats().pictureP50, 27, 'measure callback, not delayed receipt');
    tap(640, now + 500);
    const second = now;
    feedback.picture('picture/00000000/00000000');
    callback(second + 5, { rtpTimestamp: 0xffffffff });
    callback(second + 86, { rtpTimestamp: 0 });
    advance(second + 95);
    assert.deepEqual({ ...feedback.clickStats() }, {
        pictureAttempts: 2, pictureAcks: 2, pictureExact: 2, pictureP50: 27, pictureP95: 86, pictureP99: 86
    });
    tap(640, now + 500);
    feedback.picture('picture/00000001/00000002');
    callback(now + 25, { rtpTimestamp: 3 });
    assert.equal(feedback.clickStats().pictureAcks, 3, 'an advancing frame proves crossing the capture boundary');
    assert.equal(feedback.clickStats().pictureExact, 2, 'do not count a subsequent frame as the original one');
    assert.equal(feedback.clickStats().pictureAttempts, 3);
    tap(640, now + 500);
    callback(now + 10, { rtpTimestamp: 0xfffffffe });
    callback(now + 15, { rtpTimestamp: 1 });
    callback(now + 38, { rtpTimestamp: 2 });
    feedback.picture('picture/00000002/ffffffff');
    assert.equal(feedback.clickStats().pictureAcks, 4, 'retrospective match across wrap');
    assert.equal(feedback.clickStats().pictureExact, 2);
    assert.equal(feedback.clickStats().pictureP50, 25, 'match the earliest callback after the boundary');
    tap(640, now + 500);
    callback(now + 18, { rtpTimestamp: 0x100000 });
    feedback.picture('picture/00000003/00000000');
    assert.equal(feedback.clickStats().pictureAcks, 4, 'no match outside the three second RTP window');
    const stale = callback;
    feedback.transport(false);
    stale(now + 75, { rtpTimestamp: 4 });
    feedback.picture('picture/00000003/00000004');
    assert.equal(feedback.clickStats(), undefined);
    feedback.close();
    delete video.requestVideoFrameCallback;
    delete video.cancelVideoFrameCallback;
}
console.log('Verified cursor acknowledgment, touch and mouse changes, horizontal panning, scrolling, zoom and input release.');
