const fileTransferLimit = 128 * 1024 * 1024;
const fileIDSize = 16;
const fileTransferChunk = 1000;
const fileTransferWindow = 16 * fileTransferChunk;
const fileTransferBurst = 4;
const validFileID = value => typeof value === 'string' && /^[a-f0-9]{16}$/.test(value);

function validFileName(name) {
    return typeof name === 'string' && name.length > 0 && name.length <= 128 &&
        new TextEncoder().encode(name).length <= 128 && name === name.trim() && !name.endsWith('.') &&
        !/[<>:"/\\|?*\p{Cc}\p{Cf}]/u.test(name) &&
        !/^(?:CON|PRN|AUX|NUL|CONIN\$|CONOUT\$|(?:COM|LPT)[0-9¹²³]) *(?:\.|$)/i.test(name);
}

class ReceiverFiles {
    constructor(id, peer, connected) {
        this.id = id;
        this.connected = connected;
        this.channel = peer.createDataChannel('romate-file/1');
        this.channel.binaryType = 'arraybuffer';
        this.channel.onmessage = ({ data }) => this.message(data);
        this.channel.onclose = () => this.pause();
        this.epoch = this.previous = '';
        this.transfer = null;
        this.lastOffer = -Infinity;
        this.picking = false;
    }

    ready() {
        if (this.epoch && this.connected()) RomateFiles.state(this.id, this.epoch);
    }

    pause() {
        if (this.epoch) this.previous = this.epoch;
        this.epoch = '';
        this.picking = false;
        this.finish('');
        RomateFiles.state(this.id, '');
    }

    close() {
        this.channel.onmessage = this.channel.onclose = null;
        this.pause();
    }

    send(data) {
        if (this.channel.readyState !== 'open' || this.channel.bufferedAmount > fileTransferWindow) return false;
        try {
            this.channel.send(typeof data === 'object' && !(data instanceof Uint8Array) ? JSON.stringify(data) : data);
            return true;
        } catch {
            return false;
        }
    }

    event(kind) {
        const t = this.transfer;
        RomateFiles.event(this.id, this.epoch, kind, t.id, t.name, t.size, t.offset);
    }

    progress() {
        const t = this.transfer;
        if (t.offset === t.size || performance.now() - t.progress > 250) {
            t.progress = performance.now();
            this.event('progress');
        }
    }

    finish(kind) {
        const t = this.transfer;
        if (!t) return;
        clearTimeout(t.timer);
        clearInterval(t.pump);
        RomateFiles.remove(this.id, t.id);
        if (kind) this.event(kind);
        this.transfer = null;
    }

    abort(kind) {
        this.send({ op: 'cancel', id: this.transfer.id });
        this.finish(kind);
    }

    track(id, name, size, state) {
        this.transfer = { id, name, size, state, offset: 0, acked: 0, progress: -Infinity };
        this.timeout(90000);
    }

    timeout(milliseconds = 20000) {
        const t = this.transfer;
        clearTimeout(t.timer);
        t.timer = setTimeout(() => this.abort('timeout'), milliseconds);
    }

    message(data) {
        if (data instanceof ArrayBuffer) {
            if (this.epoch && this.connected()) this.chunk(data);
            return;
        }
        if (typeof data !== 'string' || data.length > 1024) return;
        let signal;
        try { signal = JSON.parse(data); } catch { return; }
        if (!signal || typeof signal !== 'object') return;
        if (signal.op === 'ready' && validFileID(signal.epoch) &&
            signal.epoch !== this.previous && signal.epoch !== this.epoch) {
            this.finish('');
            this.epoch = signal.epoch;
            this.ready();
            return;
        }
        if (signal.op === 'paused' && signal.epoch === this.epoch) {
            this.pause();
            return;
        }
        if (!this.epoch || !this.connected() || !validFileID(signal.id)) return;
        const t = this.transfer;
        if (signal.op === 'offer' && signal.epoch === this.epoch) {
            const now = performance.now();
            if (now - this.lastOffer < 1000) return;
            this.lastOffer = now;
            const size = signal.size ?? 0;
            if (this.picking || t || !validFileName(signal.name) || !Number.isInteger(size) || size < 0 || size > fileTransferLimit) {
                this.send({ op: 'cancel', id: signal.id });
                return;
            }
            this.track(signal.id, signal.name, size, 'offered-receive');
            this.event('request');
            return;
        }
        if (!t || signal.id !== t.id || t.state === 'received') return;
        if (signal.op === 'cancel') {
            this.finish('canceled');
        } else if (signal.op === 'accept' && t.state === 'offered-send') {
            t.state = 'sending';
            this.timeout();
            this.event('progress');
            t.pump = setInterval(() => this.sendBurst(), 10);
        } else if (signal.op === 'ack' && t.state === 'sending' &&
            signal.offset > t.acked && signal.offset === t.offset &&
            signal.offset === Math.min(t.acked + fileTransferWindow, t.size)) {
            t.acked = signal.offset;
            t.uploadBlock = null;
            this.timeout();
            this.progress();
        } else if (signal.op === 'finish' && t.state === 'receiving') {
            if (t.offset !== t.size || typeof signal.digest !== 'string' || !/^[a-f0-9]{64}$/.test(signal.digest) ||
                !RomateFiles.verify(this.id, t.id, signal.digest)) {
                this.abort('error');
                return;
            }
            t.state = 'received';
            clearTimeout(t.timer);
            this.send({ op: 'done', id: t.id });
            this.event('received');
        } else if (signal.op === 'done' && t.state === 'sent') {
            this.finish('sent');
        }
    }

    command(message) {
        if (!this.epoch || message.epoch !== this.epoch || !this.connected()) return false;
        const t = this.transfer;
        if (message.op === 'send' && !t && validFileID(message.id) && validFileName(message.name) &&
            Number.isInteger(message.size) && message.size >= 0 && message.size <= fileTransferLimit &&
            /^[a-f0-9]{64}$/.test(message.digest) && this.send({ ...message, digest: undefined, op: 'offer' })) {
            this.track(message.id, message.name, message.size, 'offered-send');
            this.transfer.digest = message.digest;
            this.event('offered');
            return true;
        }
        if (!t || message.id !== t.id) return false;
        if (message.op === 'accept' && t.state === 'offered-receive') {
            if (!RomateFiles.begin(this.id, t.id) || !this.send({ op: 'accept', id: t.id })) {
                this.abort('error');
                return false;
            }
            t.state = 'receiving';
            t.downloadBlock = new Uint8Array(fileTransferWindow);
            this.timeout();
            this.event('progress');
            return true;
        }
        if (message.op === 'saved' && t.state === 'received') {
            this.finish('saved');
            return true;
        }
        if (message.op === 'cancel') {
            if (t.state === 'received') this.finish('canceled');
            else this.abort('canceled');
            return true;
        }
        return false;
    }

    sendBurst() {
        if (!this.connected()) return;
        const t = this.transfer;
        if (t.acked === t.size) {
            if (!this.send({ op: 'finish', id: t.id, digest: t.digest })) {
                this.abort('error');
                return;
            }
            t.state = 'sent';
            clearInterval(t.pump);
            this.timeout();
            return;
        }
        const end = Math.min(t.acked + fileTransferWindow, t.size);
        if (!t.uploadBlock) {
            const encoded = RomateFiles.read(this.id, t.id, end - t.acked);
            if (!encoded) { this.abort('error'); return; }
            t.uploadBlock = Uint8Array.from(atob(encoded), value => value.charCodeAt(0));
            if (t.uploadBlock.length !== end - t.acked) { this.abort('error'); return; }
        }
        const prefix = new TextEncoder().encode(t.id);
        for (let i = 0; i < fileTransferBurst && t.offset < end &&
            this.channel.bufferedAmount < fileTransferBurst * (fileIDSize + fileTransferChunk); i++) {
            const start = t.offset - t.acked;
            const part = t.uploadBlock.subarray(start, start + fileTransferChunk);
            const frame = new Uint8Array(fileIDSize + part.length);
            frame.set(prefix);
            frame.set(part, fileIDSize);
            if (!this.send(frame)) { this.abort('error'); return; }
            t.offset += part.length;
        }
    }

    chunk(data) {
        const t = this.transfer;
        if (!t || t.state !== 'receiving' || data.byteLength <= fileIDSize || data.byteLength > 1024 ||
            new TextDecoder().decode(data.slice(0, fileIDSize)) !== t.id) return;
        const end = Math.min(t.acked + fileTransferWindow, t.size);
        const bytes = new Uint8Array(data, fileIDSize);
        if (bytes.length !== Math.min(fileTransferChunk, end - t.offset)) {
            this.abort('error');
            return;
        }
        t.downloadBlock.set(bytes, t.offset - t.acked);
        t.offset += bytes.length;
        if (t.offset === end) {
            const encoded = btoa(String.fromCharCode(...t.downloadBlock.subarray(0, end - t.acked)));
            if (!RomateFiles.write(this.id, t.id, encoded) || !this.send({ op: 'ack', id: t.id, offset: end })) {
                this.abort('error');
                return;
            }
            t.acked = end;
            this.timeout();
            this.progress();
        }
    }
}
