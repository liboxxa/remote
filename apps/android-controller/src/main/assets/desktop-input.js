const desktop = document.querySelector('video');
const tools = document.querySelector('#control-tools');
const keyboardButton = document.querySelector('#keyboard');
const rightButton = document.querySelector('#right-click');
const textEntry = document.querySelector('#remote-text');
const remoteCursor = document.querySelector('#remote-cursor');
const cursorColor = document.querySelector('#cursor-color');
const cursorInvert = document.querySelector('#cursor-invert');
const virtualMouse = document.querySelector('#virtual-mouse');
const characters = new TextEncoder();
const dragHoldMs = 300;
const rightClickHoldMs = 500;
const twoFingerTapMs = 450;
const dragThreshold = 8;
const scrollStep = 32;
const maxZoom = 4;

const virtualKeys = new Map(Object.entries({
    Backspace: 8, Tab: 9, Enter: 13, Escape: 27, Space: 32,
    PageUp: 33, PageDown: 34, End: 35, Home: 36, ArrowLeft: 37, ArrowUp: 38,
    ArrowRight: 39, ArrowDown: 40, Insert: 45, Delete: 46, ShiftLeft: 160,
    ShiftRight: 161, ControlLeft: 162, ControlRight: 163, AltLeft: 164, AltRight: 165,
    Semicolon: 186, Equal: 187, Comma: 188, Minus: 189, Period: 190, Slash: 191,
    Backquote: 192, BracketLeft: 219, Backslash: 220, BracketRight: 221, Quote: 222
}));
for (const letter of 'ABCDEFGHIJKLMNOPQRSTUVWXYZ') virtualKeys.set('Key' + letter, letter.charCodeAt(0));
for (let i = 0; i < 10; i++) virtualKeys.set('Digit' + i, 48 + i);
for (let i = 1; i <= 12; i++) virtualKeys.set('F' + i, 111 + i);

function openDesktopInput(peer, granted, paused, failed, keyboardRequested, localEnabled = true, directTouch = false,
                          privacyChanged = () => {}) {
    const reliable = peer.createDataChannel('romate-input/1');
    const motion = peer.createDataChannel('romate-motion/1', { ordered: false, maxRetransmits: 0 });
    const hostCursor = peer.createDataChannel('romate-cursor/1', { ordered: false, maxRetransmits: 0 });
    const hostShape = peer.createDataChannel('romate-cursor-shape/1');
    hostCursor.binaryType = 'arraybuffer';
    hostShape.binaryType = 'arraybuffer';
    const events = new AbortController();
    const pressed = new Set();
    let active = false;
    let transportReady = true;
    let displayReady = true;
    let serverReady = false;
    let epoch = 0;
    let sequence = 0;
    let motionTimer;
    let lastMotionAt = -Infinity;
    let pending;
    let scrollTimer, scrollPosition;
    let scrollPixels = 0, lastScrollAt = -Infinity, lastWheelAt = -Infinity;
    let drag;
    let right = false;
    let composing = false;
    let physicalMouse = false;
    let virtualEnabled = false;
    let swapButtons = false;
    let focusSupport = false;
    let privacy = '', privacyTimer;
    let motionEndSupport = false;
    let lastTap;
    let focusRequest;
    let focusSerial = 0;
    let cursor;
    let hostPosition;
    let cursorHotspot;
    let cursorSequence;
    let cursorVersioned = false;
    let cursorAwaiting = false;
    let cursorMotion = 0;
    let zoom = { scale: 1, x: 0, y: 0 };

    function send(packet) {
        if (!active || reliable.readyState !== 'open') {
            return false;
        }
        if (reliable.bufferedAmount > 16 * 1024) {
            failed();
            return false;
        }
        try {
            reliable.send(packet);
            return true;
        } catch {
            failed();
            return false;
        }
    }

    function clearMotion() {
        clearTimeout(motionTimer);
        motionTimer = undefined;
        lastMotionAt = -Infinity;
        pending = undefined;
    }

    function pictureBounds(bounds = desktop.getBoundingClientRect()) {
        const scale = Math.min(bounds.width / desktop.videoWidth, bounds.height / desktop.videoHeight);
        const width = desktop.videoWidth * scale;
        const height = desktop.videoHeight * scale;
        if (!width || !height) return null;
        return { left: bounds.left + (bounds.width - width) / 2,
            top: bounds.top + (bounds.height - height) / 2, width, height };
    }

    function paintRemoteCursor() {
        const picture = hostPosition && cursorHotspot && displayReady && transportReady ? pictureBounds() : null;
        if (!picture) {
            remoteCursor.hidden = true;
            return;
        }
        const x = picture.left + picture.width * hostPosition[0] / 65535;
        const y = picture.top + picture.height * hostPosition[1] / 65535;
        remoteCursor.hidden = x < 0 || y < 0 || x > window.innerWidth || y > window.innerHeight;
        remoteCursor.style.left = x - cursorHotspot[0] + 'px';
        remoteCursor.style.top = y - cursorHotspot[1] + 'px';
    }

    function clearCursorShape() {
        cursorHotspot = undefined;
        cursorColor.hidden = cursorInvert.hidden = true;
        remoteCursor.hidden = true;
    }

    function moveCursor(position) {
        cursor = position;
        cursorAwaiting = true;
    }

    function setPhysicalMouse(enabled) {
        if (physicalMouse === enabled) return;
        if (drag && (enabled ? drag.touches : !drag.touches)) release();
        physicalMouse = enabled;
    }

    function zoomAnchor(center) {
        const bounds = desktop.getBoundingClientRect();
        const picture = pictureBounds(bounds);
        if (!picture) return null;
        const viewport = { left: bounds.left - zoom.x, top: bounds.top - zoom.y,
            width: bounds.width / zoom.scale, height: bounds.height / zoom.scale };
        const point = center ?? { x: viewport.left + viewport.width / 2, y: viewport.top + viewport.height / 2 };
        return { viewport, point, width: picture.width / zoom.scale, height: picture.height / zoom.scale,
            x: Math.max(0, Math.min(1, (point.x - picture.left) / picture.width)),
            y: Math.max(0, Math.min(1, (point.y - picture.top) / picture.height)) };
    }

    function renderZoom() {
        desktop.style.transform = zoom.scale !== 1 || zoom.x || zoom.y
            ? `translate(${zoom.x}px, ${zoom.y}px) scale(${zoom.scale})` : '';
        paintRemoteCursor();
    }

    function axisBounds(available, image, scale) {
        const size = image * scale;
        // 缩放原点是元素左上角，contain 留出的空白也会随元素缩放。
        const inset = (available - image) / 2 * scale;
        return { size, inset, center: (available - size) / 2 - inset,
            min: available - size - inset, max: -inset };
    }

    function setZoom(scale, center, anchor) {
        scale = Math.max(1, Math.min(maxZoom, scale));
        if (scale === 1) {
            zoom = { scale: 1, x: 0, y: 0 };
            renderZoom();
            return;
        }
        const { viewport, width, height } = anchor;
        function translation(available, image, focal, fraction) {
            const axis = axisBounds(available, image, scale);
            if (axis.size <= available) return axis.center;
            const desired = focal - fraction * axis.size - axis.inset;
            return Math.max(axis.min, Math.min(axis.max, desired));
        }
        zoom = { scale, x: translation(viewport.width, width, center.x - viewport.left, anchor.x),
            y: translation(viewport.height, height, center.y - viewport.top, anchor.y) };
        // pictureBounds 读取变换后的绘制矩形，输入仍按真实图像坐标发送。
        renderZoom();
    }

    function panHorizontally(gesture, delta) {
        const { viewport, width } = gesture.anchor;
        const axis = axisBounds(viewport.width, width, gesture.startScale);
        const fits = axis.size <= viewport.width;
        const min = fits ? axis.center - axis.size / 3 : axis.min;
        const max = fits ? axis.center + axis.size / 3 : axis.max;
        zoom.x = Math.max(min, Math.min(max, gesture.startPan + delta));
        renderZoom();
    }

    function touchPair(touches) {
        const [first, second] = touches.values();
        return { center: { x: (first.x + second.x) / 2, y: (first.y + second.y) / 2 },
            span: Math.hypot(first.x - second.x, first.y - second.y) };
    }

    function coordinates(event, clamp) {
        const picture = pictureBounds();
        if (!picture) return null;
        const x = (event.clientX - picture.left) / picture.width;
        const y = (event.clientY - picture.top) / picture.height;
        if (!clamp && (x < 0 || x > 1 || y < 0 || y > 1)) return null;
        return [x, y].map(value => Math.round(Math.max(0, Math.min(1, value)) * 65535));
    }

    function positionPacket(kind, length, position) {
        if (kind !== 3) clearScroll();
        clearMotion();
        const packet = new DataView(new ArrayBuffer(length));
        packet.setUint8(0, kind);
        packet.setUint32(1, ++epoch, true);
        cursorMotion = 0;
        packet.setUint16(5, position[0], true);
        packet.setUint16(7, position[1], true);
        return packet;
    }

    function pointerAction(kind, position, value, down) {
        if (!position) return;
        moveCursor(position);
        const packet = positionPacket(kind, kind === 2 ? 11 : 10, position);
        packet.setInt8(9, value);
        if (kind === 2) packet.setUint8(10, down ? 1 : 0);
        send(packet.buffer);
    }

    function clearLocalInput() {
        clearMotion();
        clearScroll();
        clearTimeout(drag?.pinchTimer);
        drag = undefined;
        pressed.clear();
        lastTap = focusRequest = undefined;
    }

    function release() {
        clearLocalInput();
        if (active) {
            const packet = new DataView(new ArrayBuffer(5));
            packet.setUint8(0, 5);
            packet.setUint32(1, ++epoch, true);
            cursorMotion = 0;
            send(packet.buffer);
        }
    }

    function close() {
        clearTimeout(privacyTimer);
        release();
        cursor = undefined;
        hostPosition = undefined;
        clearCursorShape();
        setZoom(1);
        active = false;
        events.abort();
        tools.hidden = true;
        virtualMouse.hidden = true;
        textEntry.value = '';
        textEntry.hidden = true;
        rightButton.setAttribute('aria-pressed', 'false');
    }

    function suspend() {
        const wasActive = active;
        active = false;
        clearTimeout(privacyTimer);
        privacy = '';
        clearLocalInput();
        right = false;
        composing = false;
        tools.hidden = true;
        virtualMouse.hidden = true;
        textEntry.value = '';
        textEntry.hidden = true;
        rightButton.setAttribute('aria-pressed', 'false');
        if (wasActive) paused();
    }

    function activate() {
        if (!active && serverReady && transportReady && displayReady && !events.signal.aborted) {
            if (localEnabled) clearLocalInput();
            active = localEnabled;
            tools.hidden = !active;
            updateVirtualMouse();
            granted();
            if (active && privacy) privacyChanged(privacy);
        }
    }

    function setPrivacy(enabled) {
        if (!active || typeof enabled !== 'boolean' || (enabled ? privacy !== 'off' :
            !['on', 'pending', 'unknown'].includes(privacy))) return false;
        if (!send(enabled ? 'privacy/on' : 'privacy/off')) return false;
        clearTimeout(privacyTimer);
        privacy = 'pending';
        privacyChanged(privacy);
        // Never report success from a local button press. A timeout asks
        // for the state, and never replays a request to cover the desktop.
        privacyTimer = setTimeout(() => {
            if (!active || events.signal.aborted || privacy !== 'pending') return;
            send('privacy/query');
            privacyTimer = setTimeout(() => {
                if (active && !events.signal.aborted && privacy === 'pending') {
                    privacy = 'unknown';
                    privacyChanged(privacy);
                }
            }, 3000);
        }, 3000);
        return true;
    }

    reliable.addEventListener('message', event => {
        if (events.signal.aborted || typeof event.data !== 'string') return;
        if (serverReady && /^privacy\/(on|off|local|unavailable)$/.test(event.data)) {
            clearTimeout(privacyTimer);
            privacy = event.data.slice(8);
            if (active) privacyChanged(privacy);
        } else if (event.data === 'focus/1') {
            focusSupport = true;
        } else if (event.data === 'motion-end/1') {
            motionEndSupport = true;
        } else if (focusRequest && active && event.data === 'focus/' + focusRequest.id) {
            if (performance.now() - focusRequest.at < 1500) keyboardRequested();
            focusRequest = undefined;
        } else if (event.data === 'enabled') {
            serverReady = true;
            activate();
        } else if (event.data === 'paused') {
            serverReady = false;
            suspend();
        } else if (/^sync\/[a-f0-9]{8}$/.test(event.data)) {
            serverReady = false;
            suspend();
            epoch = Number.parseInt(event.data.slice(5), 16);
            sequence = 0;
            cursorMotion = 0;
            cursorAwaiting = false;
            try {
                // 同一有序通道上的旧输入先于该确认到达主机。
                reliable.send(event.data);
            } catch {
                failed();
            }
        }
    }, { signal: events.signal });
    reliable.addEventListener('close', () => {
        if (active) {
            failed();
            close();
        } else {
            // A viewing session may close the input channel while the video remains active.
            serverReady = false;
            suspend();
        }
    }, { signal: events.signal });

    const on = (target, event, handler) => target.addEventListener(
        event, handler, { signal: events.signal, passive: false });
    on(hostShape, 'message', event => {
        if (!(event.data instanceof ArrayBuffer)) return;
        const bytes = new Uint8Array(event.data);
        if (bytes.length === 1 && bytes[0] === 0) {
            clearCursorShape();
            return;
        }
        const [width, height, hotX, hotY] = bytes;
        if (!width || width > 96 || !height || height > 96 || hotX >= width || hotY >= height ||
            bytes.length !== 4 + width * height * 4) return;
        cursorColor.width = cursorInvert.width = width;
        cursorColor.height = cursorInvert.height = height;
        const colors = cursorColor.getContext('2d');
        const invert = cursorInvert.getContext('2d');
        if (!colors || !invert) return;
        const bitmap = colors.createImageData(width, height);
        const mask = invert.createImageData(width, height);
        bitmap.data.set(bytes.subarray(4));
        let hasInvert = false;
        for (let i = 0; i < bitmap.data.length; i += 4) {
            if (bitmap.data[i + 3] === 0 && bitmap.data[i] === 255) {
                mask.data.fill(255, i, i + 4);
                hasInvert = true;
            }
        }
        colors.putImageData(bitmap, 0, 0);
        if (hasInvert) invert.putImageData(mask, 0, 0);
        cursorColor.hidden = false;
        cursorInvert.hidden = !hasInvert;
        const scale = Math.min(1, 32 / Math.max(width, height));
        remoteCursor.style.width = width * scale + 'px';
        remoteCursor.style.height = height * scale + 'px';
        cursorHotspot = [hotX * scale, hotY * scale];
        paintRemoteCursor();
    });
    on(hostShape, 'close', clearCursorShape);
    on(hostCursor, 'message', event => {
        if (!displayReady || !transportReady || !(event.data instanceof ArrayBuffer) || ![7, 15].includes(event.data.byteLength)) return;
        const packet = new DataView(event.data);
        if (cursorVersioned && packet.byteLength === 7) return;
        const sequence = packet.getUint16(0, true);
        const delta = (sequence - cursorSequence) & 65535;
        if (cursorSequence !== undefined && (!delta || delta > 32767)) return;
        cursorSequence = sequence;
        cursorVersioned = packet.byteLength === 15;
        hostPosition = packet.getUint8(2) === 1 ? [packet.getUint16(3, true), packet.getUint16(5, true)] : undefined;
        paintRemoteCursor();

        // Only the input anchor waits for an acknowledgment. The cursor drawn above is Windows' latest sample.
        if (active) {
            if (pending || (drag?.touches && (directTouch || drag.moved || drag.paired))) return;
            if (cursorVersioned) {
                if (packet.getUint32(7, true) !== epoch || packet.getUint32(11, true) < cursorMotion) return;
            } else if (cursorAwaiting && hostPosition) {
                // Legacy samples offer coordinates alone as evidence that Windows applied the input.
                if (hostPosition.some((value, i) => Math.abs(value - cursor[i]) > 128)) return;
            }
        }
        cursorAwaiting = false;
        if (hostPosition) cursor = hostPosition;
    });
    on(hostCursor, 'close', () => {
        hostPosition = undefined;
        paintRemoteCursor();
    });
    on(desktop, 'resize', paintRemoteCursor);
    const mappedButton = button => swapButtons && button !== 1 ? 2 - button : button;
    function takeButton(button) {
        const selected = right ? 2 : mappedButton(button);
        clearRight();
        return selected;
    }

    function clearRight() {
        right = false;
        rightButton.setAttribute('aria-pressed', 'false');
    }

    function clickAt(position, button) {
        pointerAction(2, position, button, true);
        pointerAction(2, position, button, false);
    }

    function touchRightClick(gesture) {
        lastTap = focusRequest = undefined;
        clearRight();
        clickAt(gesture.position, 2);
    }

    function updateVirtualMouse() {
        virtualMouse.hidden = !active || !virtualEnabled || !textEntry.hidden;
    }

    function setKeyboard(visible) {
        textEntry.hidden = !visible;
        (visible ? textEntry : desktop).focus({ preventScroll: true });
        updateVirtualMouse();
    }

    function touchClick(event, position, button) {
        if (event.pointerType !== 'touch' || button !== 0 || !focusSupport) return;
        const now = performance.now();
        if (lastTap && now - lastTap.at < 350 &&
            Math.hypot(position[0] - lastTap.point[0], position[1] - lastTap.point[1]) < 1300) {
            lastTap = undefined;
            const id = (++focusSerial >>> 0).toString(16).padStart(8, '0');
            if (send('focus/' + id)) focusRequest = { id, at: now };
        } else lastTap = { at: now, point: position };
    }

    on(virtualMouse, 'click', event => {
        const button = event.target.closest('button');
        if (!active || !button) return;
        focusRequest = lastTap = undefined;
        if (button.dataset.mouse !== undefined) {
            clickAt(cursor, mappedButton(Number(button.dataset.mouse)));
        } else if (button.dataset.wheel !== undefined) {
            queueScroll(cursor, 100 * Number(button.dataset.wheel));
        } else if (button.dataset.key !== undefined) {
            const code = Number(button.dataset.key);
            send(new Uint8Array([1, code, 1]));
            send(new Uint8Array([1, code, 0]));
        } else {
            keyboardRequested();
            return;
        }
        desktop.focus({ preventScroll: true });
    });
    on(desktop, 'contextmenu', event => {
        if (active) event.preventDefault();
    });
    // WebView can lose the up event when a native popup takes capture. End
    // only our previous mouse press, without releasing modifiers or replaying a click.
    function finishMousePress() {
        const previous = drag;
        drag = undefined;
        if (active) pointerAction(2, previous.position, previous.button, false);
    }
    on(desktop, 'pointerdown', event => {
        const touch = event.pointerType === 'touch';
        if (touch || event.pointerType === 'mouse') setPhysicalMouse(!touch);
        if ((!active && !touch) || ![0, 1, 2].includes(event.button)) return;
        if (drag && !drag.touches && event.pointerType === 'mouse' && drag.id === event.pointerId) {
            finishMousePress();
        }
        if (drag) {
            if (!touch || !drag.touches || drag.moved || drag.touches.has(event.pointerId)) return;
            event.preventDefault();
            clearTimeout(drag.pinchTimer);
            if (drag.paired) drag.cancelled = true;
            drag.paired = true;
            lastTap = undefined;
            drag.touches.set(event.pointerId, { x: event.clientX, y: event.clientY,
                startX: event.clientX, startY: event.clientY });
            if (!drag.cancelled) {
                const pair = touchPair(drag.touches);
                drag.anchor = zoomAnchor(pair.center);
                drag.startSpan = pair.span;
                drag.startScale = zoom.scale;
                drag.startPan = zoom.x;
                drag.startCenter = pair.center;
                drag.scrollY = pair.center.y;
                for (const finger of drag.touches.values()) {
                    finger.startX = finger.x;
                    finger.startY = finger.y;
                }
            }
            desktop.setPointerCapture(event.pointerId);
            return;
        }
        const position = (touch && !directTouch ? cursor : undefined) ?? coordinates(event, false);
        if (!position) return;
        focusRequest = undefined;
        event.preventDefault();
        if (!touch || !directTouch) cursor = position;
        desktop.focus({ preventScroll: true });
        desktop.setPointerCapture(event.pointerId);
        const point = { x: event.clientX, y: event.clientY, startX: event.clientX, startY: event.clientY };
        const gesture = { id: event.pointerId, button: touch ? null : takeButton(event.button),
            position, start: point, x: point.x, y: point.y, moved: false };
        drag = gesture;
        if (touch) {
            gesture.touches = new Map([[event.pointerId, point]]);
            gesture.startedAt = event.timeStamp ?? performance.now();
        } else {
            pointerAction(2, position, gesture.button, true);
        }
    });
    function sendMotion(position) {
        if (scrollPosition && (scrollPosition[0] !== position[0] || scrollPosition[1] !== position[1])) {
            clearScroll();
        }
        pending = position;
        flushMotion();
    }

    function flushMotion() {
        if (!pending || motionTimer !== undefined || !active || motion.readyState !== 'open' || motion.bufferedAmount) return;
        const now = performance.now();
        const delay = lastMotionAt + 1000 / 120 - now;
        if (delay > 0) {
            motionTimer = setTimeout(() => {
                motionTimer = undefined;
                flushMotion();
            }, Math.ceil(delay));
            return;
        }
        const packet = new DataView(new ArrayBuffer(12));
        packet.setUint32(0, epoch, true);
        packet.setUint32(4, ++sequence, true);
        packet.setUint16(8, pending[0], true);
        packet.setUint16(10, pending[1], true);
        pending = undefined;
        try {
            motion.send(packet.buffer);
            cursorMotion = sequence;
            lastMotionAt = now;
        } catch {
            // 指针移动可在通道关闭时丢弃。
        }
    }
    on(motion, 'bufferedamountlow', flushMotion);
    on(motion, 'open', flushMotion);

    function updateTwoFingerGesture(gesture, allowAnchoredPinch = false) {
        if (gesture.touches.size !== 2 || !gesture.anchor || !gesture.startSpan) return;
        const pair = touchPair(gesture.touches);
        const [first, second] = gesture.touches.values();
        const firstX = first.x - first.startX, secondX = second.x - second.startX;
        const firstY = first.y - first.startY, secondY = second.y - second.startY;
        const movedFirst = Math.hypot(firstX, firstY);
        const movedSecond = Math.hypot(secondX, secondY);
        const spanChange = Math.abs(pair.span - gesture.startSpan);
        const dx = pair.center.x - gesture.startCenter.x, dy = pair.center.y - gesture.startCenter.y;
        if (!gesture.twoFingerAction) {
            const horizontal = Math.abs(dx) > Math.abs(dy);
            const [a, b, delta] = horizontal ? [firstX, secondX, dx] : [firstY, secondY, dy];
            const parallel = a * b > 0 && Math.min(Math.abs(a), Math.abs(b)) >= 5 &&
                Math.abs(delta) >= dragThreshold && spanChange < Math.abs(delta);
            const pinch = spanChange >= dragThreshold && spanChange > Math.hypot(dx, dy) * 1.3;
            if (parallel) gesture.twoFingerAction = horizontal ? 'pan' : 'scroll';
            else if (pinch && (allowAnchoredPinch || Math.min(movedFirst, movedSecond) >= 4)) {
                gesture.twoFingerAction = 'pinch';
            } else if (pinch && gesture.pinchTimer === undefined) {
                gesture.pinchTimer = setTimeout(() => {
                    gesture.pinchTimer = undefined;
                    if (drag === gesture && !gesture.cancelled) updateTwoFingerGesture(gesture, true);
                }, 65);
            }
        }
        if (gesture.twoFingerAction === 'pinch') {
            setZoom(gesture.startScale * pair.span / gesture.startSpan, pair.center, gesture.anchor);
        } else if (gesture.twoFingerAction === 'pan') {
            panHorizontally(gesture, dx);
        } else if (gesture.twoFingerAction === 'scroll') {
            const steps = Math.max(-8, Math.min(8, Math.trunc((pair.center.y - gesture.scrollY) / scrollStep)));
            if (steps) {
                gesture.scrollY += steps * scrollStep;
                if (active) queueScroll(directTouch ? gesture.position : cursor, steps * 100);
            }
        }
    }

    function pointerMove(event) {
        if (event.pointerType === 'mouse') setPhysicalMouse(true);
        if (drag?.paired) {
            const touch = drag.touches.get(event.pointerId);
            if (!touch || drag.cancelled) return;
            touch.x = event.clientX;
            touch.y = event.clientY;
            drag.multiMoved ||= Math.hypot(touch.x - touch.startX, touch.y - touch.startY) >= dragThreshold;
            updateTwoFingerGesture(drag);
            return;
        }
        if (!active || (drag ? drag.id !== event.pointerId : event.pointerType === 'touch')) return;
        if (drag && !drag.touches && event.pointerType === 'mouse' && event.buttons === 0) {
            finishMousePress();
        }
        if (drag?.touches && !drag.moved) {
            if (Math.hypot(event.clientX - drag.start.x, event.clientY - drag.start.y) < dragThreshold) return;
            lastTap = undefined;
            drag.moved = true;
            if (directTouch || (event.timeStamp ?? performance.now()) - drag.startedAt >= dragHoldMs) {
                drag.button = takeButton(0);
                pointerAction(2, directTouch ? drag.position : cursor, drag.button, true);
            }
        }
        if (drag?.touches && !directTouch) {
            const picture = pictureBounds();
            if (!picture) return;
            const move = [(event.clientX - drag.x) / picture.width, (event.clientY - drag.y) / picture.height];
            moveCursor(cursor.map((value, index) => Math.round(Math.max(0, Math.min(65535, value + move[index] * 65535)))));
            drag.x = event.clientX;
            drag.y = event.clientY;
            sendMotion(cursor);
            return;
        }
        const position = coordinates(event, !!drag);
        if (!position) return;
        moveCursor(position);
        if (drag) drag.position = position;
        sendMotion(position);
    }
    on(desktop, 'pointermove', pointerMove);
    on(desktop, 'pointerup', event => {
        // A busy WebView may coalesce the whole swipe between down and up.
        // Classify its displacement before interpreting it as a tap.
        const finger = drag?.touches?.get(event.pointerId);
        if (finger && drag.paired) {
            drag.multiMoved ||= Math.hypot(event.clientX - finger.startX, event.clientY - finger.startY) >= dragThreshold;
        } else if (finger && active && (event.clientX !== drag.x || event.clientY !== drag.y)) {
            pointerMove(event);
        }
        if (!drag || (drag.touches ? !drag.touches.delete(event.pointerId) : drag.id !== event.pointerId)) return;
        const previous = drag;
        clearTimeout(previous.pinchTimer);
        if (previous.touches?.size) return;
        drag = undefined;
        if (!active) return;
        const elapsed = (event.timeStamp ?? performance.now()) - previous.startedAt;
        if (previous.paired) {
            if (!previous.cancelled && !previous.multiMoved && elapsed <= twoFingerTapMs) {
                touchRightClick(previous);
            }
            return;
        }
        const position = previous.touches && !directTouch ? cursor :
            previous.touches && !previous.moved ? previous.position : coordinates(event, true) ?? previous.position;
        if (previous.touches && !previous.moved) {
            if (elapsed >= rightClickHoldMs) touchRightClick(previous);
            else {
                const button = takeButton(0);
                clickAt(position, button);
                touchClick(event, position, button);
            }
        } else if (previous.button !== null) {
            pointerAction(2, position, previous.button, false);
        } else if (motionEndSupport && position) {
            moveCursor(position);
            send(positionPacket(6, 9, position).buffer);
        }
    });
    function cancelPointer(event) {
        if (drag && (drag.touches ? drag.touches.has(event.pointerId) : drag.id === event.pointerId)) release();
    }
    on(desktop, 'pointercancel', cancelPointer);
    on(desktop, 'lostpointercapture', cancelPointer);
    on(window, 'resize', () => {
        if (zoom.scale === 1) {
            if (zoom.x) setZoom(1);
            else paintRemoteCursor();
            return;
        }
        if (drag) release();
        const anchor = zoomAnchor();
        if (anchor) setZoom(zoom.scale, anchor.point, anchor);
    });
    function clearScroll() {
        clearTimeout(scrollTimer);
        scrollTimer = scrollPosition = undefined;
        scrollPixels = 0;
        lastWheelAt = -Infinity;
    }

    function flushScroll() {
        scrollTimer = undefined;
        if (!active || !scrollPosition || Math.abs(scrollPixels) < 100) return;
        const now = performance.now();
        if (now - lastWheelAt > 250) return clearScroll();
        const delay = lastScrollAt + 1000 / 60 - now;
        if (delay > 0) {
            scrollTimer = setTimeout(flushScroll, Math.ceil(delay));
            return;
        }
        const steps = Math.trunc(scrollPixels / 100);
        scrollPixels -= steps * 100;
        lastScrollAt = now;
        pointerAction(3, scrollPosition, steps);
    }

    // High-resolution wheels can deliver hundreds of sub-detents per second.
    // Coalesce before assigning an input epoch and keep at most one packet pending.
    function queueScroll(position, pixels) {
        if (!position || !Number.isFinite(pixels)) return;
        const now = performance.now();
        if (now - lastWheelAt > 250) clearScroll();
        lastWheelAt = now;
        scrollPosition = position;
        scrollPixels = Math.max(-800, Math.min(800, scrollPixels + pixels));
        if (scrollTimer === undefined) flushScroll();
    }

    on(desktop, 'wheel', event => {
        if (!active || !event.deltaY) return;
        const position = coordinates(event, false);
        if (!position) return;
        event.preventDefault();
        const scale = event.deltaMode === 1 ? 100 / 3 : event.deltaMode === 2 ? 800 : 1;
        queueScroll(position, -event.deltaY * scale);
    });

    on(rightButton, 'click', () => {
        right = !right;
        rightButton.setAttribute('aria-pressed', String(right));
        desktop.focus({ preventScroll: true });
    });
    on(keyboardButton, 'click', () => {
        setKeyboard(textEntry.hidden);
    });
    on(document, 'keydown', event => {
        if (!active || ![desktop, textEntry].includes(event.target)) return;
        const code = virtualKeys.get(event.code);
        if (code === undefined || event.isComposing) return;
        if (event.target === textEntry && event.key.length === 1 && !event.ctrlKey && !event.altKey) return;
        event.preventDefault();
        if (!pressed.has(code) && send(new Uint8Array([1, code, 1]))) pressed.add(code);
    });
    on(document, 'keyup', event => {
        const code = virtualKeys.get(event.code);
        if (!active || !pressed.delete(code)) return;
        event.preventDefault();
        send(new Uint8Array([1, code, 0]));
    });
    on(window, 'blur', release);

    function flushText() {
        if (!active || composing || !textEntry.value) return;
        const value = textEntry.value;
        textEntry.value = '';
        let packet = [4];
        for (const char of value) {
            if (char === '\n') {
                if (packet.length > 1) send(new Uint8Array(packet));
                packet = [4];
                send(new Uint8Array([1, 13, 1]));
                send(new Uint8Array([1, 13, 0]));
                continue;
            }
            if (/\p{Cc}/u.test(char)) continue;
            const encoded = characters.encode(char);
            if (packet.length + encoded.length > 257) {
                send(new Uint8Array(packet));
                packet = [4];
            }
            packet.push(...encoded);
        }
        if (packet.length > 1) send(new Uint8Array(packet));
    }
    on(textEntry, 'compositionstart', () => { composing = true; });
    on(textEntry, 'compositionend', () => {
        composing = false;
        flushText();
    });
    on(textEntry, 'input', flushText);
    on(textEntry, 'beforeinput', event => {
        if (!active || composing || event.inputType !== 'deleteContentBackward' || textEntry.value) return;
        event.preventDefault();
        send(new Uint8Array([1, 8, 1]));
        send(new Uint8Array([1, 8, 0]));
    });

    return {
        close,
        setPrivacy,
        useTool(tool) {
            if (!active) return false;
            if (tool === 'keyboard') {
                keyboardButton.click();
                return !textEntry.hidden;
            }
            if (tool === 'keyboard-open') {
                setKeyboard(true);
                return true;
            }
            if (tool === 'keyboard-close') {
                setKeyboard(false);
                return false;
            }
            if (tool === 'virtual-mouse') {
                virtualEnabled = !virtualEnabled;
                updateVirtualMouse();
            }
            if (tool === 'right') {
                right = true;
                rightButton.setAttribute('aria-pressed', 'true');
                desktop.focus({ preventScroll: true });
            }
            return false;
        },
        get active() { return active; },
        physicalMouse: () => setPhysicalMouse(true),
        mouseHover(x, y) {
            if (!active || !Number.isFinite(x) || !Number.isFinite(y) || x < 0 || y < 0 || x > 1 || y > 1) return;
            const point = { clientX: x * window.innerWidth, clientY: y * window.innerHeight };
            if (document.elementFromPoint(point.clientX, point.clientY) !== desktop) return;
            setPhysicalMouse(true);
            if (drag) return;
            const position = coordinates(point, false);
            if (position) {
                moveCursor(position);
                sendMotion(position);
            }
        },
        useLocalControl(enabled, absolute = directTouch) {
            if (localEnabled === enabled && directTouch === absolute) return;
            // Android may report automatic mouse mode just after the first
            // physical press. Preserve that press until its matching up.
            if (enabled && localEnabled && !absolute && physicalMouse && drag && !drag.touches) {
                directTouch = false;
                return;
            }
            if (!enabled && active) setPrivacy(false);
            release();
            clearRight();
            directTouch = absolute;
            localEnabled = enabled;
            if (enabled) activate();
            else {
                active = false;
                cursorAwaiting = false;
                tools.hidden = true;
                setKeyboard(false);
            }
        },
        mapButtons(swapped) {
            if (swapButtons === swapped) return;
            release();
            swapButtons = swapped;
            const primary = document.querySelector('#virtual-primary');
            primary.textContent = swapped ? '右键' : '左键';
            primary.setAttribute('aria-label', '主鼠标键：' + primary.textContent);
            document.querySelector('#virtual-secondary').textContent = swapped ? '左键' : '右键';
        },
        display(ready) {
            displayReady = ready;
            if (ready) activate();
            else {
                hostPosition = undefined;
                cursor = undefined;
                cursorAwaiting = false;
                serverReady = false;
                suspend();
                setZoom(1);
            }
            paintRemoteCursor();
        },
        transport(ready) {
            transportReady = ready;
            if (ready) activate();
            else {
                hostPosition = undefined;
                cursorAwaiting = false;
                serverReady = false;
                suspend();
            }
            paintRemoteCursor();
        }
    };
}
