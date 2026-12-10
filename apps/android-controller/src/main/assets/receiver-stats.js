class ReceiverStats {
    constructor() {
        this.reset();
    }

    reset() {
        this.previousVideo = null;
        this.previousAudio = null;
        this.previousPair = null;
    }

    sample(video, audio, transport, pair, local, remote) {
        const videoDelta = statsDelta(video, this.previousVideo);
        const audioDelta = statsDelta(audio, this.previousAudio);
        const samePair = pair && pair.id === this.previousPair;
        this.previousVideo = video;
        this.previousAudio = audio;
        this.previousPair = pair?.id;

        const path = local?.candidateType === 'relay' || remote?.candidateType === 'relay'
            ? 'relay' : (local?.candidateType && remote?.candidateType ? 'direct' : '');
        const protocol = local?.candidateType === 'relay' ? local.relayProtocol : path === 'direct' ? local.protocol : '';
        const address = local?.address ?? '';
        const family = address.includes(':') ? 6 : /^(?:\d{1,3}\.){3}\d{1,3}$/.test(address) ? 4 : null;
        const received = videoDelta.read('packetsReceived');
        // 迟到包可使累计丢包数下降。保留其余速率指标，只把该窗口的丢包数视为 0。
        const lost = videoDelta.read('packetsLost', true);
        const emitted = videoDelta.read('jitterBufferEmittedCount');
        const decoded = videoDelta.read('framesDecoded');
        return {
            path,
            protocol: ['udp', 'tcp', 'tls'].includes(protocol) ? protocol : '',
            family,
            rttMs: statsNumber(pair?.currentRoundTripTime * 1000),
            jitterMs: statsNumber(video.jitter * 1000),
            lossPercent: samePair && received >= 0 && lost >= 0 && received + lost > 0
                ? statsNumber(100 * lost / (received + lost)) : null,
            decodedFps: statsNumber(1000 * decoded / videoDelta.elapsed),
            renderedFps: statsNumber(1000 * videoDelta.read('framesRendered') / videoDelta.elapsed),
            videoKbps: statsNumber(8 * videoDelta.read('bytesReceived') / videoDelta.elapsed),
            audioKbps: statsNumber(8 * audioDelta.read('bytesReceived') / audioDelta.elapsed),
            decodeMs: decoded > 0 ? statsNumber(1000 * videoDelta.read('totalDecodeTime') / decoded) : null,
            bufferMs: emitted > 0 ? statsNumber(1000 * videoDelta.read('jitterBufferDelay') / emitted) : null,
            framesDropped: statsNumber(video.framesDropped),
            freezeCount: statsNumber(video.freezeCount),
            freezeSeconds: statsNumber(video.totalFreezesDuration),
            transportBytes: statsNumber(transport?.bytesReceived)
        };
    }
}

function statsDelta(current, previous) {
    const elapsed = current?.timestamp - previous?.timestamp;
    const comparable = current?.id === previous?.id && elapsed > 0 && elapsed <= 3000;
    function read(field, allowNegative = false) {
        if (!comparable) return NaN;
        const before = previous[field];
        const after = current[field];
        if (!Number.isFinite(before) || !Number.isFinite(after) ||
            (!allowNegative && (before < 0 || after < before))) return NaN;
        return Math.max(0, after - before);
    }
    return { elapsed: comparable ? elapsed : NaN, read };
}

function statsNumber(value) {
    return Number.isFinite(value) && value >= 0 && value <= Number.MAX_SAFE_INTEGER ? value : null;
}
