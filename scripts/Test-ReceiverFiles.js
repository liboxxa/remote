const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { resolve } = require('node:path');
const vm = require('node:vm');

const source = readFileSync(resolve(__dirname, '../apps/android-controller/src/main/assets/file-transfer.js'), 'utf8');
const id = 'ab1234567890cdef', epoch = 'e1234567890abcde', digest = 'f'.repeat(64);
const offer = { id, epoch, op: 'offer', name: '测试.txt', size: 1001 };
const tick = () => new Promise(resolve => setImmediate(resolve));

function setup(handlers, v) {
    const sent = [], events = [];
    const bridge = {
        state() {}, event: (_id, _epoch, name) => events.push(name), remove() {},
        begin: () => true, write: () => true, verify: () => true, ...handlers
    };
    const context = vm.createContext({
        RemoteFiles: bridge, TextDecoder, TextEncoder, ArrayBuffer, Uint8Array, atob, btoa, performance,
        setInterval() { return 1; }, clearInterval() {}, setTimeout() { return 1; }, clearTimeout() {}
    });
    const Receiver = vm.runInContext(source + '\nReceiverFiles', context);
    const receiver = new Receiver(7, { createDataChannel() {
        return { readyState: 'open', bufferedAmount: 0, send: data => sent.push(
            typeof data === 'string' ? JSON.parse(data) : data) };
    } }, () => true);
    const signal = obj => receiver.message(JSON.stringify(obj));
    signal({ op: 'ready', epoch, v });
    const chunk = length => {
        const packet = new Uint8Array(length + 16);
        packet.set(new TextEncoder().encode(id));
        packet.fill(42, 16);
        receiver.message(packet.buffer);
    };
    return { receiver, sent, events, signal, chunk };
}

async function exercise() {
    for (const deferred of [false, true]) {
        const maybe = value => deferred ? Promise.resolve(value) : value;
        let reads = 0;
        const upload = setup({ read: (_sid, _id, length) => {
            ++reads;
            return maybe(Buffer.alloc(length, 7).toString('base64'));
        } });
        assert(upload.receiver.command({ ...offer, op: 'send', digest }));
        assert.equal(upload.sent[0].digest, undefined);
        upload.signal({ op: 'accept', id });
        upload.receiver.sendBurst();
        upload.receiver.sendBurst();
        await tick();
        assert.equal(reads, 1);
        assert.deepEqual(upload.sent.slice(1).map(data => data.length), [1016, 17]);
        upload.signal({ op: 'ack', offset: 1001, id });
        upload.receiver.sendBurst();
        assert.equal(upload.sent.at(-1).digest, digest);
        upload.signal({ op: 'done', id });
        assert.equal(upload.events.at(-1), 'sent');

        const download = setup({ write: (_sid, _id, value) => maybe(
            Buffer.from(value, 'base64').equals(Buffer.alloc(1001, 42))), verify: () => maybe(true) });
        download.signal(offer);
        assert(download.receiver.command({ op: 'accept', id, epoch }));
        download.chunk(1000);
        download.chunk(1);
        if (deferred) assert.equal(download.sent.at(-1).op, 'accept');
        await tick();
        assert.deepEqual(download.sent.at(-1), { op: 'ack', id, offset: 1001 });
        download.signal({ op: 'finish', id, digest });
        if (deferred) assert.equal(download.sent.at(-1).op, 'ack');
        await tick();
        assert.equal(download.sent.at(-1).op, 'done');
        assert.equal(download.events.at(-1), 'received');
        assert(download.receiver.command({ op: 'saved', epoch, id }));
        assert.equal(download.receiver.transfer, null);
        const next = '0000000000000091';
        download.signal({ ...offer, id: next });
        assert.equal(download.receiver.transfer?.id, next, 'a completed save permits a new prompt immediately');
        assert(download.receiver.command({ op: 'cancel', epoch, id: next }));
        const retry = '0000000000000092';
        download.signal({ ...offer, id: retry });
        assert.deepEqual(download.sent.at(-1), { op: 'cancel', id: retry }, 'avoid a silent sender timeout after decline');
        const count = download.sent.length;
        download.signal({ ...offer, id: '0000000000000093' });
        assert.equal(download.sent.length, count, 'repeated offers cannot flood cancellation replies');
        assert.equal(download.receiver.transfer, null);
    }

    for (const cancel of ['pause', 'cancel', 'failure']) {
        let release;
        const { receiver, signal, sent, chunk } = setup({ write: () => new Promise(ok => { release = ok; }) });
        signal(offer);
        receiver.command({ op: 'accept', id, epoch });
        chunk(1000);
        chunk(1);
        if (cancel === 'pause') receiver.pause();
        if (cancel === 'cancel') signal({ op: 'cancel', id });
        release(cancel !== 'failure');
        await tick();
        assert(!sent.some(m => m.op === 'ack' || m.op === 'done'));
        assert.equal(receiver.transfer, null);
    }
    const bad = setup({ verify: async () => false });
    bad.signal({ ...offer, size: 0 });
    assert(bad.receiver.command({ op: 'accept', id, epoch }));
    bad.signal({ op: 'finish', id, digest });
    await tick();
    assert.equal(bad.sent.at(-1).op, 'cancel');
    for (const name of ['../foo', 'a/b.txt', 'CON.prn', '\u202e.txt', 'abc:zone', 'a'.repeat(129)]) {
        const { receiver, signal, sent } = setup({});
        signal({ ...offer, name });
        assert.equal(receiver.transfer, null);
        assert.equal(sent.at(-1).op, 'cancel');
    }
    const old = setup({});
    old.signal({ ...offer, size: 134217729 });
    assert.equal(old.sent.at(-1).op, 'cancel');
    const extended = setup({}, 2);
    assert.deepEqual(extended.sent[0], { op: 'options', v: 2, epoch });
    extended.signal({ ...offer, size: 2147483647 });
    assert.equal(extended.events.at(-1), 'request');
    extended.receiver.pause();
    assert.equal(extended.receiver.limit, 134217728);
    const tooBig = setup({}, 2);
    tooBig.signal({ ...offer, size: 2147483648 });
    assert.equal(tooBig.sent.at(-1).op, 'cancel');

    // A delayed WebView2 write may overlap later chunks. ACK only durable
    // blocks, in order. No fifth window without at least one receipt.
    for (const overrun of [false, true]) {
        const releases = [];
        const deferred = setup({ write: () => new Promise(ok => releases.push(ok)) }, 2);
        deferred.signal({ ...offer, size: 64001 });
        assert(deferred.receiver.command({ op: 'accept', id, epoch }));
        assert.equal(deferred.sent.at(-1).v, 2);
        for (let i = 0; i < 64; ++i) deferred.chunk(1000);
        assert.equal(releases.length, 1);
        if (overrun) {
            deferred.chunk(1);
            assert.equal(deferred.sent.at(-1).op, 'cancel');
            releases[0](true);
            await tick();
            assert(!deferred.sent.some(m => m.op === 'ack'));
            continue;
        }
        for (let i = 0; i < 5; ++i) {
            releases[i](true);
            await tick();
            assert.equal(deferred.sent.at(-1).offset, Math.min((i+1)*16000, 64001));
            if (i === 0) deferred.chunk(1);
        }
        deferred.signal({ op: 'finish', id, digest });
        assert.equal(deferred.events.at(-1), 'received');
    }
    const upload = setup({ read: (_sid, _id, n) => Buffer.alloc(n, 7).toString('base64') }, 2);
    assert(upload.receiver.command({ ...offer, size: 64001, op: 'send', digest }));
    upload.signal({ op: 'accept', id });
    const pump = () => upload.receiver.sendBurst();
    for (let i = 0; i < 25; ++i) pump();
    assert.equal(upload.receiver.transfer.offset, 64000);
    upload.signal({ op: 'ack', id, offset: 64000 });
    assert.equal(upload.receiver.transfer.acked, 0);
    upload.receiver.interacting = () => true;
    upload.signal({ op: 'ack', id, offset: 16000 });
    pump();
    assert.equal(upload.receiver.transfer.offset, 64000);
    upload.receiver.interacting = () => false;
    pump();
    assert.equal(upload.receiver.transfer.offset, 64001);
    for (const offset of [32000,48000,64000,64001]) upload.signal({ op: 'ack', id, offset });
    pump();
    assert.equal(upload.sent.at(-1).op, 'finish');
    const fast = setup({ read: (_sid, _id, n) => Buffer.alloc(n, 17).toString('base64') }, 2);
    const sample = { path: 'direct', protocol: 'udp', decodedFps: 30, rttMs: 4, lossPercent: 0, bufferMs: 12 };
    fast.receiver.metrics = () => sample;
    assert(fast.receiver.command({ ...offer, size: 200000, op: 'send', digest }));
    fast.signal({ op: 'accept', id });
    const t = fast.receiver.transfer;
    for (let i = 1; i <= 8; i++) {
        fast.receiver.sendBurst();
        assert.equal(t.interval, 10);
        fast.receiver.sendBurst();
        t.receipts[0] = performance.now() - 10;
        fast.signal({ op: 'ack', id, offset: i * 16000 });
    }
    fast.receiver.sendBurst();
    assert.equal(t.interval, 4);
    assert.equal(t.offset, 140000);
    fast.receiver.interacting = () => true;
    fast.receiver.sendBurst();
    assert.equal(t.interval, 10);
    assert.equal(t.offset, 141000);
    t.next = 0;
    fast.receiver.interacting = () => false;
    sample.lossPercent = 3;
    fast.receiver.sendBurst();
    assert.equal(t.interval, 10);
    assert.equal(t.offset, 142000);
    console.log('Receiver file tests passed for synchronous and asynchronous storage, version limits and pipelined ACKs.');
}
exercise().catch(error => { console.error(error); process.exitCode = 1; });
