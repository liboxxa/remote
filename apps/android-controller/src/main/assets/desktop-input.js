const desktop = document.querySelector('video');
const tools = document.querySelector('#control-tools');
const keyboardButton = document.querySelector('#keyboard');
const rightButton = document.querySelector('#right-click');
const textEntry = document.querySelector('#remote-text');
const remoteCursor = document.querySelector('#remote-cursor');
const touchpadCursor = document.querySelector('#touchpad-cursor');
const virtualMouse = document.querySelector('#virtual-mouse');
const characters = new TextEncoder();
const longPressMs = 500;
const twoFingerTapMs = 450;
const dragThreshold = 8;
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

function openDesktopInput(peer, granted, paused, failed, keyboardRequested, localEnabled = true) {
    const reliable = peer.createDataChannel('romate-input/1');
    const motion = peer.createDataChannel('romate-motion/1', { ordered: false, maxRetransmits: 0 });
    const hostCursor = peer.createDataChannel('romate-cursor/1', { ordered: false, maxRetransmits: 0 });
    hostCursor.binaryType = 'arraybuffer';
    const events = new AbortController();
    const pressed = new Set();
    let active = false;
    let transportReady = true;
    let displayReady = true;
    let serverReady = false;
    let epoch = 0;
    let sequence = 0;
    let frame = 0;
    let pending;
    let drag;
    let right = false;
    let composing = false;
    let mouseMode = false;
    let virtualEnabled = true;
    let swapButtons = false;
    let focusSupport = false;
    let lastTap;
    let focusRequest;
    let focusSerial = 0;
    let cursor = [32768, 32768];
    let cursorPosition;
    let cursorSequence;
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
        cancelAnimationFrame(frame);
        frame = 0;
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
        const picture = cursorPosition && displayReady && transportReady ? pictureBounds() : null;
        if (!picture) {
            remoteCursor.hidden = true;
            return;
        }
        const x = picture.left + picture.width * cursorPosition[0] / 65535;
        const y = picture.top + picture.height * cursorPosition[1] / 65535;
        remoteCursor.hidden = x < 0 || y < 0 || x > window.innerWidth || y > window.innerHeight;
        remoteCursor.style.left = x + 'px';
        remoteCursor.style.top = y + 'px';
        if (!remoteCursor.hidden) touchpadCursor.hidden = true;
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

    function setZoom(scale, center, anchor) {
        scale = Math.max(1, Math.min(maxZoom, scale));
        if (scale === 1) {
            zoom = { scale: 1, x: 0, y: 0 };
            desktop.style.transform = '';
            paintRemoteCursor();
            return;
        }
        const { viewport, width, height } = anchor;
        function translation(edge, available, image, focal, fraction) {
            const size = image * scale;
            const desired = focal - fraction * size;
            const position = size <= available ? edge + (available - size) / 2
                : Math.max(edge + available - size, Math.min(edge, desired));
            return position - edge - (available - image) / 2 * scale;
        }
        zoom = { scale, x: translation(viewport.left, viewport.width, width, center.x, anchor.x),
            y: translation(viewport.top, viewport.height, height, center.y, anchor.y) };
        // pictureBounds 读取变换后的绘制矩形，输入仍按真实图像坐标发送。
        desktop.style.transform = `translate(${zoom.x}px, ${zoom.y}px) scale(${zoom.scale})`;
        paintRemoteCursor();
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

    function pointerAction(kind, position, value, down) {
        clearMotion();
        const packet = new DataView(new ArrayBuffer(kind === 2 ? 11 : 10));
        packet.setUint8(0, kind);
        packet.setUint32(1, ++epoch, true);
        packet.setUint16(5, position[0], true);
        packet.setUint16(7, position[1], true);
        packet.setInt8(9, value);
        if (kind === 2) packet.setUint8(10, down ? 1 : 0);
        send(packet.buffer);
    }

    function clearLocalInput() {
        clearMotion();
        clearTimeout(drag?.timer);
        drag = undefined;
        pressed.clear();
        touchpadCursor.hidden = true;
        lastTap = focusRequest = undefined;
    }

    function release() {
        clearLocalInput();
        if (active) {
            const packet = new DataView(new ArrayBuffer(5));
            packet.setUint8(0, 5);
            packet.setUint32(1, ++epoch, true);
            send(packet.buffer);
        }
    }

    function close() {
        release();
        cursorPosition = undefined;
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
            active = localEnabled;
            tools.hidden = !active;
            updateVirtualMouse();
            granted();
        }
    }

    reliable.addEventListener('message', event => {
        if (events.signal.aborted || typeof event.data !== 'string') return;
        if (event.data === 'focus/1') {
            focusSupport = true;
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
            try {
                // 同一有序通道上的旧输入先于该确认到达主机。
                reliable.send(event.data);
            } catch {
                failed();
            }
        }
    }, { signal: events.signal });
    reliable.addEventListener('close', () => {
        if (active) failed();
        close();
    }, { signal: events.signal });

    const on = (target, event, handler) => target.addEventListener(
        event, handler, { signal: events.signal, passive: false });
    on(hostCursor, 'message', event => {
        if (!(event.data instanceof ArrayBuffer) || event.data.byteLength !== 7) return;
        const packet = new DataView(event.data);
        const sequence = packet.getUint16(0, true);
        const delta = (sequence - cursorSequence) & 65535;
        if (cursorSequence !== undefined && (!delta || delta > 32767)) return;
        cursorSequence = sequence;
        cursorPosition = packet.getUint8(2) === 1 ? [packet.getUint16(3, true), packet.getUint16(5, true)] : undefined;
        if (!active && cursorPosition) cursor = cursorPosition;
        paintRemoteCursor();
    });
    on(hostCursor, 'close', () => {
        cursorPosition = undefined;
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
        gesture.handled = true;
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
            pointerAction(3, cursor, Number(button.dataset.wheel));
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
    on(desktop, 'pointerdown', event => {
        const touch = event.pointerType === 'touch';
        if ((!active && !touch) || ![0, 1, 2].includes(event.button)) return;
        if (drag) {
            if (!touch || !drag.touches || drag.moved || drag.handled || drag.touches.has(event.pointerId)) return;
            event.preventDefault();
            clearTimeout(drag.timer);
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
            }
            touchpadCursor.hidden = true;
            desktop.setPointerCapture(event.pointerId);
            return;
        }
        const touchpad = mouseMode && touch;
        const position = touchpad ? cursor : coordinates(event, false);
        if (!position) return;
        focusRequest = undefined;
        event.preventDefault();
        cursor = position;
        desktop.focus({ preventScroll: true });
        desktop.setPointerCapture(event.pointerId);
        const point = { x: event.clientX, y: event.clientY, startX: event.clientX, startY: event.clientY };
        const gesture = { id: event.pointerId, button: touchpad || !active ? null : takeButton(event.button),
            position, start: point, x: point.x, y: point.y, touchpad, moved: false };
        drag = gesture;
        if (touch) {
            // 手势成立前延迟按下，避免右键动作先触发一次左键。
            gesture.touches = new Map([[event.pointerId, point]]);
            gesture.startedAt = performance.now();
            if (active) {
                gesture.timer = setTimeout(() => {
                    if (active && drag === gesture && !gesture.moved && !gesture.paired) touchRightClick(gesture);
                }, longPressMs);
            }
        } else {
            pointerAction(2, position, gesture.button, true);
        }
    });
    function sendMotion(position) {
        pending = position;
        if (frame) return;
        frame = requestAnimationFrame(() => {
            frame = 0;
            if (!pending || !active || motion.readyState !== 'open' || motion.bufferedAmount > 12) return;
            const packet = new DataView(new ArrayBuffer(12));
            packet.setUint32(0, epoch, true);
            packet.setUint32(4, ++sequence, true);
            packet.setUint16(8, pending[0], true);
            packet.setUint16(10, pending[1], true);
            try {
                motion.send(packet.buffer);
            } catch {
                // 指针移动可在通道关闭时丢弃。
            }
            pending = undefined;
        });
    }

    on(desktop, 'pointermove', event => {
        if (drag?.paired) {
            const touch = drag.touches.get(event.pointerId);
            if (!touch || drag.cancelled) return;
            touch.x = event.clientX;
            touch.y = event.clientY;
            drag.pinching ||= Math.hypot(touch.x - touch.startX, touch.y - touch.startY) >= dragThreshold;
            if (drag.pinching && drag.touches.size === 2 && drag.anchor && drag.startSpan > 0) {
                const pair = touchPair(drag.touches);
                setZoom(drag.startScale * pair.span / drag.startSpan, pair.center, drag.anchor);
            }
            return;
        }
        if (!active || (drag && drag.id !== event.pointerId)) return;
        if (drag?.handled) return;
        if (drag?.touches && !drag.moved) {
            const threshold = drag.touchpad ? 5 : dragThreshold;
            if (Math.hypot(event.clientX - drag.start.x, event.clientY - drag.start.y) < threshold) return;
            clearTimeout(drag.timer);
            lastTap = undefined;
            drag.moved = true;
            if (!drag.touchpad) pointerAction(2, drag.position, drag.button, true);
        }
        if (drag?.touchpad) {
            const picture = pictureBounds();
            if (!picture) return;
            const move = [(event.clientX - drag.x) / picture.width, (event.clientY - drag.y) / picture.height];
            cursor = cursor.map((value, index) => Math.round(Math.max(0, Math.min(65535, value + move[index] * 65535))));
            drag.x = event.clientX;
            drag.y = event.clientY;
            touchpadCursor.style.left = (picture.left + picture.width * cursor[0] / 65535) + 'px';
            touchpadCursor.style.top = (picture.top + picture.height * cursor[1] / 65535) + 'px';
            touchpadCursor.hidden = !remoteCursor.hidden;
            sendMotion(cursor);
            return;
        }
        const position = coordinates(event, !!drag);
        if (!position) return;
        touchpadCursor.hidden = true;
        cursor = position;
        if (drag) drag.position = position;
        sendMotion(position);
    });
    on(desktop, 'pointerup', event => {
        if (!drag || (drag.touches ? !drag.touches.delete(event.pointerId) : drag.id !== event.pointerId)) return;
        const previous = drag;
        if (previous.touches?.size) return;
        drag = undefined;
        clearTimeout(previous.timer);
        if (!active || previous.handled) return;
        if (previous.paired) {
            if (!previous.cancelled && !previous.pinching && performance.now() - previous.startedAt <= twoFingerTapMs) {
                touchRightClick(previous);
            }
            return;
        }
        const position = previous.touchpad ? cursor : coordinates(event, true) ?? previous.position;
        if (previous.touches && !previous.moved) {
            const button = previous.button ?? takeButton(0);
            clickAt(position, button);
            touchClick(event, position, button);
        } else if (!previous.touchpad) {
            pointerAction(2, position, previous.button, false);
        }
    });
    function cancelPointer(event) {
        if (drag && (drag.touches ? drag.touches.has(event.pointerId) : drag.id === event.pointerId)) release();
    }
    on(desktop, 'pointercancel', cancelPointer);
    on(desktop, 'lostpointercapture', cancelPointer);
    on(window, 'resize', () => {
        if (zoom.scale === 1) {
            paintRemoteCursor();
            return;
        }
        if (drag) release();
        const anchor = zoomAnchor();
        if (anchor) setZoom(zoom.scale, anchor.point, anchor);
    });
    on(desktop, 'wheel', event => {
        if (!active || !event.deltaY) return;
        const position = coordinates(event, false);
        if (!position) return;
        event.preventDefault();
        const steps = Math.max(1, Math.min(8, Math.round(Math.abs(event.deltaY) / 100)));
        pointerAction(3, position, -Math.sign(event.deltaY) * steps);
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
        useMouse(enabled) {
            if (mouseMode === enabled) return;
            release();
            right = false;
            rightButton.setAttribute('aria-pressed', 'false');
            mouseMode = enabled;
            if (cursorPosition) cursor = cursorPosition;
            updateVirtualMouse();
        },
        useLocalControl(enabled) {
            if (localEnabled === enabled) return;
            localEnabled = enabled;
            if (enabled) activate();
            else {
                release();
                active = false;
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
                cursorPosition = undefined;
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
                cursorPosition = undefined;
                serverReady = false;
                suspend();
            }
            paintRemoteCursor();
        }
    };
}
