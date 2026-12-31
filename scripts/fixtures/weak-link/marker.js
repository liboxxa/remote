// Staged only in the isolated latency-test APK. A pointer code is not reused
// until 14 taps later. Reject replies >= 8 s old rather than mispair them.
(() => {
    const video = document.querySelector('video');
    const canvas = document.createElement('canvas');
    canvas.width = 10;
    canvas.height = 1;
    const ctx = canvas.getContext('2d', { willReadFrequently: true });
    ctx.imageSmoothingEnabled = false;
    let last = -1, seen = 0, samplingUs = 0;
    const pending = new Map();
    video.addEventListener('pointerdown', event => {
        if (event.pointerType !== 'touch') return;
        const box = video.getBoundingClientRect();
        const code = Math.floor((event.clientX - box.left) * 16 / box.width);
        if (code <= 0 || code >= 15) return;
        const start = event.timeStamp;
        pending.set(code, start);
        RemoteLink.testMarker(0, code, start);
    }, true);
    function frame(now) {
        video.requestVideoFrameCallback(frame);
        const w = video.videoWidth, h = video.videoHeight;
        for (const [code, start] of pending) {
            if (now - start >= 8000) pending.delete(code);
        }
        if (!w || !h || (seen && pending.size === 0)) return;
        const before = performance.now();
        const unit = Math.floor(w / 16), height = Math.floor(h / 32);
        ctx.drawImage(video, Math.floor((w - 10 * unit) / 2), Math.floor((h - height) / 2),
            10 * unit, height, 0, 0, 10, 1);
        const samples = ctx.getImageData(0, 0, 10, 1).data;
        samplingUs += (performance.now() - before) * 1000;
        let bits = 0;
        for (let i = 0; i < 10; ++i) {
            const level = samples[i * 4 + 1];
            if (level > 75 && level < 180) return;
            bits |= (level >= 180 ? 1 : 0) << i;
        }
        const code = (bits >> 1) & 15;
        if ((bits & 513) !== 1 || (code ^ ((bits >> 5) & 15)) !== 15 || code === last) return;
        last = code;
        if (!seen++) {
            RemoteLink.testMarker(2, code, now);
            samplingUs = 0;
        }
        const start = pending.get(code);
        if (start === undefined || now < start) return;
        pending.delete(code);
        if (now - start < 8000) {
            RemoteLink.testMarker(1, code, now - start);
            RemoteLink.testMarker(3, code, samplingUs);
            samplingUs = 0;
        }
    }
    video.requestVideoFrameCallback(frame);
})();
