// Test APK only. Read frame metadata, never CPU-copy a desktop texture.
(() => {
    const capabilities = RTCRtpReceiver.getCapabilities('video')?.codecs || [];
    const offers = kind => capabilities.some(c => c.mimeType.toLowerCase() === 'video/' + kind);
    RomateLink.testVideoFormats(capabilities.some(c => c.mimeType.toLowerCase() === 'video/h264' &&
        /profile-level-id=64/i.test(c.sdpFmtpLine) && /packetization-mode=1/i.test(c.sdpFmtpLine)),
        offers('h265'), offers('av1'), offers('flexfec-03') || offers('ulpfec'));
    setInterval(async () => {
        const peer = session?.peer;
        if (peer?.connectionState !== 'connected') return;
        const stats = await peer.getStats();
        const inbound = [...stats.values()].find(r => r.kind === 'video' && r.type === 'inbound-rtp' && r.framesDecoded > 0);
        if (!inbound) return;
        const answer = peer.currentRemoteDescription?.sdp || '';
        const mask = (/a=ssrc-group:FEC-FR /i.test(answer) ? 1 : 0) |
            (/a=rtpmap:\d+ flexfec-03\/90000/i.test(answer) ? 2 : 0) | (offers('flexfec-03') ? 4 : 0);
        RomateLink.testRepair(mask, inbound.fecPacketsReceived ?? -1,
            inbound.fecPacketsDiscarded ?? -1, inbound.nackCount ?? -1);
    }, 2500);
    const video = document.querySelector('video');
    // Both timestamps use the controller's renderer clock. The user's
    // consent, signaling and candidate exchange precede this interval.
    const accept = window.acceptReceiverAnswer;
    let answerAt, answerSession;
    window.acceptReceiverAnswer = (id, sdp) => {
        if (session?.id === id) {
            answerSession = session;
            answerAt = performance.now();
        }
        return accept(id, sdp);
    };
    video.addEventListener('pointerdown', event => {
        if (event.pointerType !== 'touch') return;
        const box = video.getBoundingClientRect();
        const code = Math.floor((event.clientX - box.left) * 16 / box.width);
        if (code > 0 && code < 15) RomateLink.testMarker(0, code, event.timeStamp);
    }, true);
    function frame(now, metadata) {
        video.requestVideoFrameCallback(frame);
        if (!Number.isInteger(metadata.rtpTimestamp)) return;
        if (answerSession === session && answerAt !== undefined && now >= answerAt) {
            RomateLink.testMarker(5, 0, now - answerAt);
            answerSession = answerAt = undefined;
        }
        RomateLink.testStamp(metadata.rtpTimestamp >>> 0, now);
    }
    video.requestVideoFrameCallback(frame);
})();
