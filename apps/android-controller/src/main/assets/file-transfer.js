const fileTransferLimit = 128 * 1024 * 1024;
const fileExtendedLimit = 0x7fffffff;
const fileCredit = 4;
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
    constructor(id, peer, connected, metrics = () => null, interacting = () => false) {
        this.id = id;
        this.connected = connected;
        this.metrics = metrics;
        this.interacting = interacting;
        this.limit = fileTransferLimit;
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
        if (this.epoch && this.connected()) RemoteFiles.state(this.id, this.epoch, this.limit);
    }

    pause() {
        if (this.epoch) this.previous = this.epoch;
        this.epoch = '';
        this.picking = false;
        this.finish('');
        this.limit = fileTransferLimit;
        RemoteFiles.state(this.id, '', this.limit);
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
        RemoteFiles.event(this.id, this.epoch, kind, t.id, t.name, t.size, t.offset);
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
        RemoteFiles.remove(this.id, t.id);
        if (kind) this.event(kind);
        this.transfer = null;
    }

    abort(kind) {
        this.send({ op: 'cancel', id: this.transfer.id });
        this.finish(kind);
    }

    track(id, name, size, state) {
        this.transfer = { id, name, size, state, offset: 0, acked: 0, progress: -Infinity,
            credit: this.limit === fileExtendedLimit ? fileCredit : 1, receipts: [], slowUntil: 0, next: 0,
            quickReceipts: 0, interval: 0 };
        this.timeout(90000);
    }

    timeout(milliseconds = 20000) {
        const t = this.transfer;
        clearTimeout(t.timer);
        t.timer = setTimeout(() => {
            if (this.transfer === t) this.abort('timeout');
        }, milliseconds);
    }

    // Android returns a value directly. WebView2 performs one outstanding
    // block operation by message. A late completion cannot acknowledge an
    // earlier epoch, even if the sender reuses the same file id.
    async storage(operation, complete) {
        const t = this.transfer;
        t.busy = true;
        try {
            let result = operation();
            if (result && typeof result.then === 'function') result = await result;
            if (this.transfer !== t) return;
            t.busy = false;
            if (!result || !this.connected() || !complete(result)) this.abort('error');
        } catch {
            if (this.transfer === t) this.abort('error');
        }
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
            this.lastOffer = -Infinity;
            this.limit = signal.v === 2 && this.send({ op: 'options', v: 2, epoch: this.epoch })
                ? fileExtendedLimit : fileTransferLimit;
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
            if (t?.id === signal.id) return;
            if (now - this.lastOffer < 1000) {
                if (!this.throttleReplied) {
                    this.throttleReplied = true;
                    this.send({ op: 'cancel', id: signal.id });
                }
                return;
            }
            this.lastOffer = now;
            this.throttleReplied = false;
            const size = signal.size ?? 0;
            if (this.picking || t || !validFileName(signal.name) || !Number.isInteger(size) || size < 0 || size > this.limit) {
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
            this.pump(t, 10);
        } else if (signal.op === 'ack' && t.state === 'sending' &&
            signal.offset > t.acked && signal.offset <= t.offset &&
            signal.offset === Math.min(t.acked + fileTransferWindow, t.size)) {
            t.acked = signal.offset;
            const sentAt = t.receipts.shift(), now = performance.now();
            if (now - sentAt > (this.metrics()?.recentMinRttMs ?? 120) + 95) t.slowUntil = now + 2000;
            t.quickReceipts = now >= t.slowUntil && now >= sentAt && now - sentAt <= 22
                ? Math.min(t.quickReceipts + 1, 8) : 0;
            this.timeout();
            this.progress();
        } else if (signal.op === 'finish' && t.state === 'receiving') {
            if (t.busy || t.acked !== t.size || typeof signal.digest !== 'string' || !/^[a-f0-9]{64}$/.test(signal.digest)) {
                this.abort('error');
                return;
            }
            t.state = 'verifying';
            this.storage(() => RemoteFiles.verify(this.id, t.id, signal.digest), () => {
                t.state = 'received';
                clearTimeout(t.timer);
                this.send({ op: 'done', id: t.id });
                this.event('received');
                return true;
            });
        } else if (signal.op === 'done' && t.state === 'sent') {
            this.finish('sent');
        }
    }

    command(message) {
        if (!this.epoch || message.epoch !== this.epoch || !this.connected()) return false;
        const t = this.transfer;
        if (message.op === 'send' && !t && validFileID(message.id) && validFileName(message.name) &&
            Number.isInteger(message.size) && message.size >= 0 && message.size <= this.limit &&
            /^[a-f0-9]{64}$/.test(message.digest) && this.send({ ...message, digest: undefined, op: 'offer' })) {
            this.track(message.id, message.name, message.size, 'offered-send');
            this.transfer.digest = message.digest;
            this.event('offered');
            return true;
        }
        if (!t || message.id !== t.id) return false;
        if (message.op === 'accept' && t.state === 'offered-receive') {
            if (!RemoteFiles.begin(this.id, t.id, t.size) || !this.send({ op: 'accept', id: t.id, v: t.credit > 1 ? 2 : undefined })) {
                this.abort('error');
                return false;
            }
            t.state = 'receiving';
            t.downloadBlock = new Uint8Array(fileTransferWindow);
            t.writes = [];
            this.timeout();
            this.event('progress');
            return true;
        }
        if (message.op === 'saved' && t.state === 'received') {
            this.lastOffer = -Infinity;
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

    pump(t, interval) {
        if (t.interval === interval) return;
        clearInterval(t.pump);
        t.interval = interval;
        t.pump = setInterval(() => { if (this.transfer === t) this.sendBurst(); }, interval);
    }

    sendBurst() {
        if (!this.connected()) return;
        const t = this.transfer;
        if (!t || t.busy || t.state !== 'sending') return;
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
        const now = performance.now();
        if (now < t.next || t.offset === t.size) return;
        // The camera stream measures the *other* direction. Avoid estimating
        // upload capacity from it. Defer to control, ACKs and local backlog.
        const path = this.metrics();
        const loaded = now < t.slowUntil || path?.lossPercent > 0.5 || path?.bufferMs > 220 ||
            (Number.isFinite(path?.recentMinRttMs) && path.rttMs - path.recentMinRttMs > 60);
        const yieldToInput = this.interacting();
        const width = loaded || yieldToInput ? 1 : t.credit;
        const direct = width > 1 && path?.path === 'direct' && Number.isFinite(path.rttMs) && path.rttMs < 45;
        // Keep the same bounded in-flight window. Only reduce the interval
        // after sustained fast storage receipts and a fresh, clean picture.
        const fast = direct && path.protocol === 'udp' && path.rttMs <= 25 && path.decodedFps > 0 &&
            path.lossPercent === 0 && Number.isFinite(path.bufferMs) && path.bufferMs < 120 && t.quickReceipts === 8;
        this.pump(t, fast ? 4 : 10);
        const burst = loaded || yieldToInput ? 1 : fast ? 12 : direct ? 10 : fileTransferBurst;
        const from = t.offset - t.offset % fileTransferWindow;
        const end = Math.min(from + fileTransferWindow, t.size);
        if (end > t.acked + width * fileTransferWindow) return;
        if (!t.uploadBlock) {
            this.storage(() => RemoteFiles.read(this.id, t.id, end - from), encoded => {
                if (typeof encoded !== 'string' || encoded.length > 21336) return false;
                t.uploadBlock = Uint8Array.from(atob(encoded), value => value.charCodeAt(0));
                if (t.uploadBlock.length !== end - from) return false;
                this.sendBurst();
                return true;
            });
            return;
        }
        const prefix = new TextEncoder().encode(t.id);
        for (let i = 0; i < burst && t.offset < end &&
            this.channel.bufferedAmount < burst * (fileIDSize + fileTransferChunk); i++) {
            const start = t.offset - from;
            const part = t.uploadBlock.subarray(start, start + fileTransferChunk);
            const frame = new Uint8Array(fileIDSize + part.length);
            frame.set(prefix);
            frame.set(part, fileIDSize);
            if (!this.send(frame)) { this.abort('error'); return; }
            t.offset += part.length;
            if (loaded || yieldToInput) t.next = now + (loaded ? 60 : 20);
        }
        if (t.offset === end) {
            t.uploadBlock = null;
            t.receipts.push(now);
        }
    }

    chunk(data) {
        const t = this.transfer;
        if (!t || t.state !== 'receiving' || data.byteLength <= fileIDSize || data.byteLength > 1024 ||
            new TextDecoder().decode(data.slice(0, fileIDSize)) !== t.id) return;
        const from = t.offset - t.offset % fileTransferWindow;
        const end = Math.min(from + fileTransferWindow, t.size);
        const bytes = new Uint8Array(data, fileIDSize);
        if (end > t.acked + t.credit * fileTransferWindow ||
            bytes.length !== Math.min(fileTransferChunk, end - t.offset)) {
            this.abort('error');
            return;
        }
        t.downloadBlock.set(bytes, t.offset - from);
        t.offset += bytes.length;
        if (t.offset === end) {
            t.writes.push({ end, bytes: t.downloadBlock.subarray(0, end - from) });
            t.downloadBlock = new Uint8Array(fileTransferWindow);
            this.writeNext(t);
        }
    }

    writeNext(t) {
        if (t.busy || !t.writes.length) return;
        const { end, bytes } = t.writes.shift();
        this.storage(() => RemoteFiles.write(this.id, t.id, btoa(String.fromCharCode(...bytes))), () => {
            if (!this.send({ op: 'ack', id: t.id, offset: end })) return false;
            t.acked = end;
            this.timeout();
            this.progress();
            this.writeNext(t);
            return true;
        });
    }
}
