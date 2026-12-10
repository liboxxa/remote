const desktop = document.querySelector('video');
const tools = document.querySelector('#control-tools');
const keyboardButton = document.querySelector('#keyboard');
const rightButton = document.querySelector('#right-click');
const textEntry = document.querySelector('#remote-text');
const touchpadCursor = document.querySelector('#touchpad-cursor');
const virtualMouse = document.querySelector('#virtual-mouse');
const characters = new TextEncoder();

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

    function pictureBounds() {
        const bounds = desktop.getBoundingClientRect();
        const scale = Math.min(bounds.width / desktop.videoWidth, bounds.height / desktop.videoHeight);
        const width = desktop.videoWidth * scale;
        const height = desktop.videoHeight * scale;
        if (!width || !height) return null;
        return { left: bounds.left + (bounds.width - width) / 2,
            top: bounds.top + (bounds.height - height) / 2, width, height };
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
    const mappedButton = button => swapButtons && button !== 1 ? 2 - button : button;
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
            const mapped = mappedButton(Number(button.dataset.mouse));
            pointerAction(2, cursor, mapped, true);
            pointerAction(2, cursor, mapped, false);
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
        if (!active || drag || ![0, 1, 2].includes(event.button)) return;
        focusRequest = undefined;
        if (mouseMode && event.pointerType === 'touch') {
            event.preventDefault();
            desktop.focus({ preventScroll: true });
            desktop.setPointerCapture(event.pointerId);
            drag = { id: event.pointerId, touchpad: true, moved: false, x: event.clientX, y: event.clientY,
                startX: event.clientX, startY: event.clientY };
            return;
        }
        const position = coordinates(event, false);
        if (!position) return;
        event.preventDefault();
        cursor = position;
        desktop.focus({ preventScroll: true });
        const button = right ? 2 : mappedButton(event.button);
        right = false;
        rightButton.setAttribute('aria-pressed', 'false');
        desktop.setPointerCapture(event.pointerId);
        drag = { id: event.pointerId, button, position, startX: event.clientX, startY: event.clientY, moved: false };
        pointerAction(2, position, button, true);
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
        if (!active || (drag && drag.id !== event.pointerId)) return;
        if (drag?.touchpad) {
            const picture = pictureBounds();
            if (!picture) return;
            if (!drag.moved && Math.hypot(event.clientX - drag.startX, event.clientY - drag.startY) < 5) return;
            drag.moved = true;
            const move = [(event.clientX - drag.x) / picture.width, (event.clientY - drag.y) / picture.height];
            cursor = cursor.map((value, index) => Math.round(Math.max(0, Math.min(65535, value + move[index] * 65535))));
            drag.x = event.clientX;
            drag.y = event.clientY;
            touchpadCursor.style.left = (picture.left + picture.width * cursor[0] / 65535) + 'px';
            touchpadCursor.style.top = (picture.top + picture.height * cursor[1] / 65535) + 'px';
            touchpadCursor.hidden = false;
            sendMotion(cursor);
            return;
        }
        const position = coordinates(event, !!drag);
        if (!position) return;
        touchpadCursor.hidden = true;
        cursor = position;
        if (drag) {
            drag.position = position;
            drag.moved ||= Math.hypot(event.clientX - drag.startX, event.clientY - drag.startY) >= 8;
        }
        sendMotion(position);
    });
    on(desktop, 'pointerup', event => {
        if (!drag || drag.id !== event.pointerId) return;
        const previous = drag;
        drag = undefined;
        if (previous.touchpad) {
            if (!previous.moved) {
                const button = right ? 2 : mappedButton(0);
                right = false;
                rightButton.setAttribute('aria-pressed', 'false');
                pointerAction(2, cursor, button, true);
                pointerAction(2, cursor, button, false);
                touchClick(event, cursor, button);
            }
            return;
        }
        const position = coordinates(event, true) ?? previous.position;
        pointerAction(2, position, previous.button, false);
        if (!previous.moved) touchClick(event, position, previous.button);
    });
    on(desktop, 'pointercancel', event => {
        if (drag?.id === event.pointerId) release();
    });
    on(desktop, 'lostpointercapture', event => {
        if (drag?.id === event.pointerId) release();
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
                serverReady = false;
                suspend();
            }
        },
        transport(ready) {
            transportReady = ready;
            if (ready) activate();
            else {
                serverReady = false;
                suspend();
            }
        }
    };
}
